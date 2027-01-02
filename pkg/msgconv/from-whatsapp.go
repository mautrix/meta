// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2024 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package msgconv

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exmime"
	"go.mau.fi/util/ffmpeg"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/armadilloutil"
	"go.mau.fi/whatsmeow/proto/instamadilloAddMessage"
	"go.mau.fi/whatsmeow/proto/waArmadilloApplication"
	"go.mau.fi/whatsmeow/proto/waArmadilloXMA"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waMediaTransport"
	"go.mau.fi/whatsmeow/proto/waMsgApplication"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

func (mc *MessageConverter) WhatsAppTextToMatrix(ctx context.Context, text *waCommon.MessageText) *bridgev2.ConvertedMessagePart {
	content := textfmt.MetaToMatrixText(ctx, text.GetText(), nil, mc.getBasicUserInfo)
	silent := false
	if len(text.GetCommands()) > 0 {
		for _, cmd := range text.GetCommands() {
			switch cmd.GetCommandType() {
			case waCommon.Command_SILENT:
				silent = true
				content.Mentions.Room = false
			case waCommon.Command_EVERYONE:
				if !silent {
					content.Mentions.Room = true
				}
			case waCommon.Command_AI:
				// TODO ???
			}
		}
	}
	if len(text.GetMentionedJID()) > 0 {
		content.Format = event.FormatHTML
		content.FormattedBody = event.TextToHTML(content.Body)
		for _, jid := range text.GetMentionedJID() {
			parsed, err := types.ParseJID(jid)
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Str("jid", jid).Msg("Failed to parse mentioned JID")
				continue
			}
			mxid, displayname, err := mc.getBasicUserInfo(ctx, metaid.MakeWAUserID(parsed))
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Str("jid", jid).Msg("Failed to get user info for mentioned JID")
				continue
			}
			if !silent {
				content.Mentions.UserIDs = append(content.Mentions.UserIDs, mxid)
			}
			mentionText := "@" + jid
			content.Body = strings.ReplaceAll(content.Body, mentionText, displayname)
			content.FormattedBody = strings.ReplaceAll(content.FormattedBody, mentionText, fmt.Sprintf(`<a href="%s">%s</a>`, mxid.URI().MatrixToURL(), event.TextToHTML(displayname)))
		}
	}
	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: content,
	}
}

type MediaTransportContainer interface {
	GetTransport() *waMediaTransport.WAMediaTransport
}

type AttachmentTransport[Integral MediaTransportContainer, Ancillary any] interface {
	GetIntegral() Integral
	GetAncillary() Ancillary
}

type AttachmentMessage[Integral MediaTransportContainer, Ancillary any, Transport AttachmentTransport[Integral, Ancillary]] interface {
	Decode() (Transport, error)
}

type AttachmentMessageWithCaption[Integral MediaTransportContainer, Ancillary any, Transport AttachmentTransport[Integral, Ancillary]] interface {
	GetCaption() *waCommon.MessageText
}

type DirectMediaWhatsApp struct {
	Key             []byte              `json:"key"`
	Type            whatsmeow.MediaType `json:"type"`
	SHA256          []byte              `json:"sha256"`
	EncSHA256       []byte              `json:"enc_sha256"`
	DirectPath      string              `json:"direct_path"`
	ObjectID        string              `json:"object_id,omitempty"`
	ServerMediaType string              `json:"server_media_type,omitempty"`
}

func (f *DirectMediaWhatsApp) GetDirectPath() string {
	return f.DirectPath
}

func (f *DirectMediaWhatsApp) GetMediaType() whatsmeow.MediaType {
	return f.Type
}

func (f *DirectMediaWhatsApp) GetMediaKey() []byte {
	return f.Key
}

func (f *DirectMediaWhatsApp) GetFileSHA256() []byte {
	return f.SHA256
}

func (f *DirectMediaWhatsApp) GetFileEncSHA256() []byte {
	return f.EncSHA256
}

var (
	_ whatsmeow.DownloadableMessage = (*DirectMediaWhatsApp)(nil)
	_ whatsmeow.MediaTypeable       = (*DirectMediaWhatsApp)(nil)
)

type convertFunc func(ctx context.Context, data []byte, mimeType, fileName string) ([]byte, string, string, error)

type userVisibleError struct {
	Message string
}

func (u userVisibleError) Error() string {
	return u.Message
}

func convertWhatsAppAttachment[
	Transport AttachmentTransport[Integral, Ancillary],
	Integral MediaTransportContainer,
	Ancillary any,
](
	ctx context.Context,
	mc *MessageConverter,
	msg AttachmentMessage[Integral, Ancillary, Transport],
	mediaType whatsmeow.MediaType,
	fileName string,
	convert convertFunc,
) (metadata Ancillary, media, caption *bridgev2.ConvertedMessagePart, err error) {
	var typedTransport Transport
	typedTransport, err = msg.Decode()
	if err != nil {
		return
	}
	untypedTransport := any(typedTransport)
	if stickerTransport, ok := untypedTransport.(*waMediaTransport.StickerTransport); ok {
		if receiverFetchID := stickerTransport.Ancillary.GetReceiverFetchID(); receiverFetchID != "" {
			metadata = typedTransport.GetAncillary()
			media, err = mc.reuploadReceiverFetchSticker(ctx, receiverFetchID)
			return
		}
	}
	msgWithCaption, ok := msg.(AttachmentMessageWithCaption[Integral, Ancillary, Transport])
	if ok && len(msgWithCaption.GetCaption().GetText()) > 0 {
		caption = mc.WhatsAppTextToMatrix(ctx, msgWithCaption.GetCaption())
		caption.Content.MsgType = event.MsgText
	}
	serverMediaType := "file"
	switch typed := untypedTransport.(type) {
	case *waMediaTransport.ImageTransport:
		serverMediaType = "image"
	case *waMediaTransport.StickerTransport:
		serverMediaType = "sticker"
	case *waMediaTransport.VideoTransport:
		serverMediaType = "video"
		if typed.GetAncillary().GetGifPlayback() {
			serverMediaType = "gif"
		}
	case *waMediaTransport.AudioTransport:
		serverMediaType = "audio"
	}
	metadata = typedTransport.GetAncillary()
	transport := typedTransport.GetIntegral().GetTransport()
	media, err = mc.reuploadWhatsAppAttachment(ctx, transport, mediaType, serverMediaType, fileName, convert)
	return
}

func (mc *MessageConverter) reuploadReceiverFetchSticker(ctx context.Context, receiverFetchID string) (*bridgev2.ConvertedMessagePart, error) {
	client := ctx.Value(mediadl.ContextKeyFBClient).(*messagix.Client)
	media, err := client.FetchReceiverFetchMedia(ctx, receiverFetchID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch sticker %s: %w", receiverFetchID, err)
	}
	return mediadl.ReuploadFileToMatrix(ctx, mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeSticker,
		URL:            media.URL,
		MimeType:       media.MimeType,
		Width:          media.Width,
		Height:         media.Height,
		MaxFileSize:    mc.MaxFileSize,
	})
}

func (mc *MessageConverter) reuploadWhatsAppAttachment(
	ctx context.Context,
	transport *waMediaTransport.WAMediaTransport,
	mediaType whatsmeow.MediaType,
	serverMediaType string,
	fileName string,
	convert convertFunc,
) (*bridgev2.ConvertedMessagePart, error) {
	client := ctx.Value(mediadl.ContextKeyWAClient).(*whatsmeow.Client)
	intent := ctx.Value(mediadl.ContextKeyIntent).(bridgev2.MatrixAPI)
	portal := ctx.Value(mediadl.ContextKeyPortal).(*bridgev2.Portal)
	paths, _ := ctx.Value(mediadl.ContextKeyWAMediaPaths).(map[string]string)
	if transport.GetIntegral() == nil {
		return nil, fmt.Errorf("%w: missing media transport", bridgev2.ErrMediaDownloadFailed)
	}
	if path := paths[transport.GetAncillary().GetObjectID()]; path != "" {
		transport = proto.CloneOf(transport)
		transport.Integral.DirectPath = proto.String(path)
	}
	mimeType := transport.GetAncillary().GetMimetype()
	if !strings.ContainsRune(fileName, '.') {
		fileName += exmime.ExtensionFromMimetype(mimeType)
	}

	if mc.DirectMedia {
		msgID := ctx.Value(mediadl.ContextKeyMsgID).(networkid.MessageID)
		var partID networkid.PartID
		if ctx.Value(mediadl.ContextKeyPartID) != nil {
			partID = ctx.Value(mediadl.ContextKeyPartID).(networkid.PartID)
		}
		loginID := portal.Receiver
		login, ok := ctx.Value(mediadl.ContextKeyUserLogin).(*bridgev2.UserLogin)
		if ok {
			loginID = login.ID
		}
		mediaID := metaid.MakeMediaID(metaid.DirectMediaTypeWhatsAppV2, loginID, msgID, partID)
		content := &event.MessageEventContent{
			Body: fileName,
			Info: &event.FileInfo{
				MimeType: mimeType,
				Size:     int(transport.GetAncillary().GetFileLength()),
			},
		}
		var err error
		content.URL, err = mc.Bridge.Matrix.GenerateContentURI(ctx, mediaID)
		if err != nil {
			return nil, err
		}
		directMediaMeta, err := json.Marshal(DirectMediaWhatsApp{
			Key:             transport.Integral.MediaKey,
			Type:            mediaType,
			SHA256:          transport.Integral.FileSHA256,
			EncSHA256:       transport.Integral.FileEncSHA256,
			DirectPath:      transport.GetIntegral().GetDirectPath(),
			ObjectID:        transport.GetAncillary().GetObjectID(),
			ServerMediaType: serverMediaType,
		})
		if err != nil {
			return nil, err
		}
		return &bridgev2.ConvertedMessagePart{
			Type:    event.EventMessage,
			Content: content,
			DBMetadata: &metaid.MessageMetadata{
				DirectMediaMeta: directMediaMeta,
			},
			Extra: make(map[string]any),
		}, nil
	}
	data, err := client.DownloadFB(ctx, transport.GetIntegral(), mediaType)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", bridgev2.ErrMediaDownloadFailed, err)
	}
	if convert != nil {
		data, mimeType, fileName, err = convert(ctx, data, mimeType, fileName)
		if err != nil {
			return nil, err
		}
	}
	mxc, file, err := intent.UploadMedia(ctx, portal.MXID, data, fileName, mimeType)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", bridgev2.ErrMediaReuploadFailed, err)
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			Body: fileName,
			URL:  mxc,
			Info: &event.FileInfo{
				MimeType: mimeType,
				Size:     len(data),
			},
			File: file,
		},
		Extra: make(map[string]any),
	}, nil
}

func (mc *MessageConverter) convertWhatsAppImage(ctx context.Context, image *waConsumerApplication.ConsumerApplication_ImageMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.ImageTransport](ctx, mc, image, whatsmeow.MediaImage, "image", nil)
	addImageMetadata(converted, metadata)
	return
}

func addImageMetadata(converted *bridgev2.ConvertedMessagePart, metadata *waMediaTransport.ImageTransport_Ancillary) {
	if converted == nil || metadata == nil {
		return
	}
	converted.Content.MsgType = event.MsgImage
	converted.Content.Info.Width = int(metadata.GetWidth())
	converted.Content.Info.Height = int(metadata.GetHeight())
}

func (mc *MessageConverter) convertWhatsAppSticker(ctx context.Context, sticker *waConsumerApplication.ConsumerApplication_StickerMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.StickerTransport](ctx, mc, sticker, whatsmeow.MediaImage, "sticker", nil)
	addStickerMetadata(converted, metadata)
	return
}

func addStickerMetadata(converted *bridgev2.ConvertedMessagePart, metadata *waMediaTransport.StickerTransport_Ancillary) {
	if converted == nil || metadata == nil {
		return
	}
	converted.Type = event.EventSticker
	if metadata.GetReceiverFetchID() == "" || converted.Content.Info.Width == 0 {
		converted.Content.Info.Width = int(metadata.GetWidth())
	}
	if metadata.GetReceiverFetchID() == "" || converted.Content.Info.Height == 0 {
		converted.Content.Info.Height = int(metadata.GetHeight())
	}
	fixStickerDimensions(converted.Content.Info)
}

func fixStickerDimensions(info *event.FileInfo) {
	if info.Width <= 0 || info.Height <= 0 || info.Width == info.Height {
		info.Width = stickerSize
		info.Height = stickerSize
	} else if info.Width > info.Height {
		info.Height = max(1, info.Height*stickerSize/info.Width)
		info.Width = stickerSize
	} else {
		info.Width = max(1, info.Width*stickerSize/info.Height)
		info.Height = stickerSize
	}
}

func (mc *MessageConverter) convertWhatsAppDocument(ctx context.Context, document *waConsumerApplication.ConsumerApplication_DocumentMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	_, converted, caption, err = convertWhatsAppAttachment[*waMediaTransport.DocumentTransport](ctx, mc, document, whatsmeow.MediaDocument, cmp.Or(document.GetFileName(), "file"), nil)
	if converted != nil {
		converted.Content.MsgType = event.MsgFile
	}
	return
}

func (mc *MessageConverter) convertWhatsAppAudio(ctx context.Context, audio *waConsumerApplication.ConsumerApplication_AudioMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	// Treat all audio messages as voice messages, official clients don't set the flag for some reason
	isVoiceMessage := true // audio.GetPTT()
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.AudioTransport](ctx, mc, audio, whatsmeow.MediaAudio, "audio", func(ctx context.Context, data []byte, mimeType, fileName string) ([]byte, string, string, error) {
		if isVoiceMessage && !strings.HasPrefix(mimeType, "audio/ogg") {
			demuxer := ffmpeg.DemuxerFromMime(mimeType)
			if demuxer == "" {
				return data, mimeType, fileName, fmt.Errorf("%w: no demuxer found for mimetype %s", bridgev2.ErrMediaConvertFailed, mimeType)
			}
			data, err = ffmpeg.ConvertBytes(ctx, data, ".ogg", []string{"-f", demuxer}, []string{"-c:a", "libopus"}, mimeType)
			if err != nil {
				return data, mimeType, fileName, fmt.Errorf("%w audio to ogg/opus: %w", bridgev2.ErrMediaConvertFailed, err)
			}
			fileName += ".ogg"
			mimeType = "audio/ogg"
		}
		return data, mimeType, fileName, nil
	})
	if converted != nil {
		converted.Content.MsgType = event.MsgAudio
		converted.Content.Info.Duration = int(metadata.GetSeconds() * 1000)
		if isVoiceMessage {
			converted.Content.MSC3245Voice = &event.MSC3245Voice{}
			converted.Content.MSC1767Audio = &event.MSC1767Audio{
				Duration: converted.Content.Info.Duration,
				Waveform: []int{},
			}
		}
	}
	return
}

func (mc *MessageConverter) convertWhatsAppVideo(ctx context.Context, video *waConsumerApplication.ConsumerApplication_VideoMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.VideoTransport](ctx, mc, video, whatsmeow.MediaVideo, "video", nil)
	addVideoMetadata(converted, metadata)
	return
}

func addVideoMetadata(converted *bridgev2.ConvertedMessagePart, metadata *waMediaTransport.VideoTransport_Ancillary) {
	if converted == nil || metadata == nil {
		return
	}
	converted.Content.MsgType = event.MsgVideo
	converted.Content.Info.Width = int(metadata.GetWidth())
	converted.Content.Info.Height = int(metadata.GetHeight())
	converted.Content.Info.Duration = int(metadata.GetSeconds() * 1000)
	// FB is annoying and sends images in video containers sometimes
	if strings.HasPrefix(converted.Content.Info.MimeType, "image/") {
		converted.Content.MsgType = event.MsgImage
	} else if metadata.GetGifPlayback() {
		converted.Extra["info"] = map[string]any{
			"fi.mau.gif":           true,
			"fi.mau.loop":          true,
			"fi.mau.autoplay":      true,
			"fi.mau.hide_controls": true,
			"fi.mau.no_audio":      true,
		}
	}
}

func (mc *MessageConverter) convertWhatsAppMedia(ctx context.Context, rawContent *waConsumerApplication.ConsumerApplication_Content) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	switch content := rawContent.GetContent().(type) {
	case *waConsumerApplication.ConsumerApplication_Content_ImageMessage:
		return mc.convertWhatsAppImage(ctx, content.ImageMessage)
	case *waConsumerApplication.ConsumerApplication_Content_StickerMessage:
		return mc.convertWhatsAppSticker(ctx, content.StickerMessage)
	case *waConsumerApplication.ConsumerApplication_Content_ViewOnceMessage:
		if mc.DisableViewOnce {
			mediaType := "photo"
			if content.ViewOnceMessage.GetVideoMessage() != nil {
				mediaType = "video"
			}
			return mc.makeViewOnceError(ctx, mediaType, "viewed"), nil, nil
		}
		switch realContent := content.ViewOnceMessage.GetViewOnceContent().(type) {
		case *waConsumerApplication.ConsumerApplication_ViewOnceMessage_ImageMessage:
			return mc.convertWhatsAppImage(ctx, realContent.ImageMessage)
		case *waConsumerApplication.ConsumerApplication_ViewOnceMessage_VideoMessage:
			return mc.convertWhatsAppVideo(ctx, realContent.VideoMessage)
		default:
			return nil, nil, fmt.Errorf("unrecognized view once message type %T", realContent)
		}
	case *waConsumerApplication.ConsumerApplication_Content_DocumentMessage:
		return mc.convertWhatsAppDocument(ctx, content.DocumentMessage)
	case *waConsumerApplication.ConsumerApplication_Content_AudioMessage:
		return mc.convertWhatsAppAudio(ctx, content.AudioMessage)
	case *waConsumerApplication.ConsumerApplication_Content_VideoMessage:
		return mc.convertWhatsAppVideo(ctx, content.VideoMessage)
	default:
		return nil, nil, fmt.Errorf("unrecognized media message type %T", content)
	}
}

func wrapError(errmsg string, err error) *bridgev2.ConvertedMessagePart {
	if _, ok := err.(userVisibleError); ok {
		errmsg = err.Error()
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgNotice,
			Body:    errmsg,
		},
	}
}

func (mc *MessageConverter) waConsumerToMatrix(ctx context.Context, rawContent *waConsumerApplication.ConsumerApplication_Content) (parts []*bridgev2.ConvertedMessagePart) {
	parts = make([]*bridgev2.ConvertedMessagePart, 0, 2)
	switch content := rawContent.GetContent().(type) {
	case *waConsumerApplication.ConsumerApplication_Content_MessageText:
		parts = append(parts, mc.WhatsAppTextToMatrix(ctx, content.MessageText))
	case *waConsumerApplication.ConsumerApplication_Content_ExtendedTextMessage:
		part := mc.WhatsAppTextToMatrix(ctx, content.ExtendedTextMessage.GetText())
		// TODO convert url previews
		parts = append(parts, part)
	case *waConsumerApplication.ConsumerApplication_Content_ImageMessage,
		*waConsumerApplication.ConsumerApplication_Content_StickerMessage,
		*waConsumerApplication.ConsumerApplication_Content_ViewOnceMessage,
		*waConsumerApplication.ConsumerApplication_Content_DocumentMessage,
		*waConsumerApplication.ConsumerApplication_Content_AudioMessage,
		*waConsumerApplication.ConsumerApplication_Content_VideoMessage:
		converted, caption, err := mc.convertWhatsAppMedia(ctx, rawContent)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to convert media message")
			converted = wrapError("Failed to transfer media", err)
		}
		parts = append(parts, converted)
		if caption != nil {
			parts = append(parts, caption)
		}
	case *waConsumerApplication.ConsumerApplication_Content_LocationMessage:
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgLocation,
				Body:    content.LocationMessage.GetLocation().GetName() + "\n" + content.LocationMessage.GetAddress(),
				GeoURI:  fmt.Sprintf("geo:%f,%f", content.LocationMessage.GetLocation().GetDegreesLatitude(), content.LocationMessage.GetLocation().GetDegreesLongitude()),
			},
		})
	case *waConsumerApplication.ConsumerApplication_Content_LiveLocationMessage:
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgLocation,
				Body:    "Live location sharing started\n\nYou can see the location in the " + appName(ctx),
				GeoURI:  fmt.Sprintf("geo:%f,%f", content.LiveLocationMessage.GetLocation().GetDegreesLatitude(), content.LiveLocationMessage.GetLocation().GetDegreesLongitude()),
			},
		})
	case *waConsumerApplication.ConsumerApplication_Content_ContactMessage:
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    "Unsupported message (contact)\n\nPlease open in the " + appName(ctx),
			},
		})
	case *waConsumerApplication.ConsumerApplication_Content_ContactsArrayMessage:
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    "Unsupported message (contacts array)\n\nPlease open in the " + appName(ctx),
			},
		})
	default:
		zerolog.Ctx(ctx).Warn().Type("content_type", content).Msg("Unrecognized content type")
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    fmt.Sprintf("Unsupported message (%T)\n\nPlease open in the %s", content, appName(ctx)),
			},
		})
	}
	return
}

func (mc *MessageConverter) waLocationMessageToMatrix(ctx context.Context, content *waArmadilloXMA.ExtendedContentMessage, parsedURL *url.URL) (parts []*bridgev2.ConvertedMessagePart) {
	lat := parsedURL.Query().Get("lat")
	long := parsedURL.Query().Get("long")
	return []*bridgev2.ConvertedMessagePart{{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgLocation,
			GeoURI:  fmt.Sprintf("geo:%s,%s", lat, long),
			Body:    fmt.Sprintf("%s\n%s", content.GetTitleText(), content.GetSubtitleText()),
		},
	}}
}

func (mc *MessageConverter) waStoryReplyMessageToMatrix(ctx context.Context, content *waArmadilloXMA.ExtendedContentMessage) (parts []*bridgev2.ConvertedMessagePart, err error) {
	var assocMsg waMsgApplication.MessageApplication
	_, err = armadilloutil.Unmarshal(&assocMsg, content.AssociatedMessage, 2)
	if err != nil {
		return
	}
	var consMsg waConsumerApplication.ConsumerApplication
	_, err = armadilloutil.Unmarshal(&consMsg, assocMsg.GetPayload().GetSubProtocol().GetConsumerMessage(), 1)
	if err != nil {
		return
	}
	parts = mc.waConsumerToMatrix(ctx, consMsg.GetPayload().GetContent())
	return
}

func (mc *MessageConverter) waExternalLinkShareToMatrix(ctx context.Context, content *waArmadilloXMA.ExtendedContentMessage) *bridgev2.ConvertedMessagePart {
	var link string
	for _, cta := range content.GetCtas() {
		for _, candidate := range []string{cta.GetNativeURL(), cta.GetActionURL()} {
			parsed, err := url.Parse(candidate)
			if err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != "" {
				link = candidate
				break
			}
		}
		if link != "" {
			break
		}
	}
	if link == "" {
		return nil
	}
	body := content.GetMessageText()
	if !strings.Contains(body, link) {
		if body == "" {
			body = link
		} else {
			body += "\n\n" + link
		}
	}
	part := mc.WhatsAppTextToMatrix(ctx, &waCommon.MessageText{
		Text:         &body,
		MentionedJID: content.GetMentionedJID(),
		Commands:     content.GetCommands(),
		Mentions:     content.GetMentions(),
	})
	preview := &event.BeeperLinkPreview{
		LinkPreview: event.LinkPreview{
			CanonicalURL: link,
			Title:        content.GetTitleText(),
			Description:  content.GetSubtitleText(),
		},
		MatchedURL: link,
	}
	part.Content.BeeperLinkPreviews = []*event.BeeperLinkPreview{preview}
	for _, rawPreview := range content.GetPreviews() {
		image, err := armadilloutil.Unmarshal(&waMediaTransport.ImageTransport{}, rawPreview, 2)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to decode external link preview image")
			continue
		}
		transport := image.GetIntegral().GetTransport()
		if transport.GetIntegral().GetDirectPath() == "" {
			continue
		}
		converted, err := mc.reuploadWhatsAppAttachment(ctx, transport, whatsmeow.MediaImage, "xma", "preview", nil)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to reupload external link preview image")
			continue
		}
		addImageMetadata(converted, image.GetAncillary())
		preview.ImageURL = converted.Content.URL
		preview.ImageEncryption = converted.Content.File
		preview.ImageWidth = event.IntOrString(converted.Content.Info.Width)
		preview.ImageHeight = event.IntOrString(converted.Content.Info.Height)
		preview.ImageSize = event.IntOrString(converted.Content.Info.Size)
		preview.ImageType = converted.Content.Info.MimeType
		part.DBMetadata = converted.DBMetadata
		break
	}
	return part
}

func (mc *MessageConverter) waExtendedContentMessageToMatrix(ctx context.Context, content *waArmadilloXMA.ExtendedContentMessage) (parts []*bridgev2.ConvertedMessagePart) {
	body := content.GetMessageText()
	nativeURL := ""
	for _, cta := range content.GetCtas() {
		parsedURL, err := url.Parse(cta.GetNativeURL())
		if err != nil {
			continue
		}
		if (parsedURL.Scheme == "https" || parsedURL.Scheme == "http") && parsedURL.Host != "" {
			nativeURL = parsedURL.String()
		}
		if parsedURL.Scheme == "messenger" && parsedURL.Host == "location_share" {
			return mc.waLocationMessageToMatrix(ctx, content, parsedURL)
		}
		if parsedURL.Scheme == "https" && !strings.Contains(body, cta.GetNativeURL()) {
			if body == "" {
				body = cta.GetNativeURL()
			} else {
				body = fmt.Sprintf("%s\n\n%s", body, cta.GetNativeURL())
			}
		}
	}
	msgtype := event.MsgText
	if body == "" {
		body = fmt.Sprintf("Unsupported message\n\nPlease open in the %s", appName(ctx))
		msgtype = event.MsgNotice
	}
	switch content.GetTargetType() {
	case waArmadilloXMA.ExtendedContentMessage_MSG_EXTERNAL_LINK_SHARE:
		if part := mc.waExternalLinkShareToMatrix(ctx, content); part != nil {
			return []*bridgev2.ConvertedMessagePart{part}
		}
	case waArmadilloXMA.ExtendedContentMessage_FB_STORY_REPLY:
		parts, err := mc.waStoryReplyMessageToMatrix(ctx, content)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to parse story reply message")
			break
		}
		for _, part := range parts {
			part.Content.EnsureHasHTML()
			if nativeURL != "" {
				part.Content.FormattedBody = fmt.Sprintf(
					`<blockquote>Reply to <a href="%s">Facebook story</a>:</blockquote><p>%s</p>`,
					html.EscapeString(nativeURL),
					part.Content.FormattedBody,
				)
			} else {
				part.Content.FormattedBody = fmt.Sprintf(
					`<blockquote>Reply to Facebook story:</blockquote><p>%s</p>`,
					part.Content.FormattedBody,
				)
			}
		}
		return parts
	}
	return []*bridgev2.ConvertedMessagePart{{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: msgtype,
			Body:    body,
		},
		Extra: map[string]any{
			"fi.mau.meta.temporary_unsupported_type": "Armadillo ExtendedContentMessage",
		},
	}}
}

func (mc *MessageConverter) waRavenMessageToMatrix(ctx context.Context, message *waArmadilloApplication.Armadillo_Content_RavenMessage) (*bridgev2.ConvertedMessagePart, error) {
	if mc.DisableViewOnce && (message.GetEphemeralType() == waArmadilloApplication.Armadillo_Content_RavenMessage_VIEW_ONCE || message.GetEphemeralType() == waArmadilloApplication.Armadillo_Content_RavenMessage_ALLOW_REPLAY) {
		mediaType := "photo"
		viewed := "viewed"
		if message.GetEphemeralType() == waArmadilloApplication.Armadillo_Content_RavenMessage_ALLOW_REPLAY {
			viewed = "replayed"
		}
		if message.GetVideoMessage() != nil {
			mediaType = "video"
		}
		return mc.makeViewOnceError(ctx, mediaType, viewed), nil
	}
	switch message.GetMediaContent().(type) {
	case *waArmadilloApplication.Armadillo_Content_RavenMessage_ImageMessage:
		img, err := message.DecodeImageMessage()
		if err != nil {
			return nil, fmt.Errorf("failed to decode raven image message: %w", err)
		}
		converted, err := mc.reuploadWhatsAppAttachment(ctx, img.GetIntegral().GetTransport(), whatsmeow.MediaImage, "image", "image", nil)
		if err != nil {
			return nil, err
		}
		addImageMetadata(converted, img.GetAncillary())
		return converted, nil
	case *waArmadilloApplication.Armadillo_Content_RavenMessage_VideoMessage:
		video, err := message.DecodeVideoMessage()
		if err != nil {
			return nil, fmt.Errorf("failed to decode raven video message: %w", err)
		}
		converted, err := mc.reuploadWhatsAppAttachment(ctx, video.GetIntegral().GetTransport(), whatsmeow.MediaVideo, "video", "video", nil)
		if err != nil {
			return nil, err
		}
		addVideoMetadata(converted, video.GetAncillary())
		return converted, nil
	default:
		return &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    fmt.Sprintf("Unsupported message (%T)\n\nPlease open in the %s", message.GetMediaContent(), appName(ctx)),
			},
		}, nil
	}
}

func (mc *MessageConverter) waArmadilloGalleryToMatrix(ctx context.Context, message *waArmadilloApplication.Armadillo_Content_ImageGalleryMessage) []*bridgev2.ConvertedMessagePart {
	images, err := message.Decode()
	if err != nil {
		return []*bridgev2.ConvertedMessagePart{wrapError("Failed to decode media message", err)}
	}
	parts := make([]*bridgev2.ConvertedMessagePart, len(images))
	for i, img := range images {
		converted, err := mc.reuploadWhatsAppAttachment(ctx, img.GetIntegral().GetTransport(), whatsmeow.MediaImage, "image", "image", nil)
		if err != nil {
			parts[i] = wrapError("Failed to transfer media", err)
		} else {
			addImageMetadata(converted, img.GetAncillary())
			parts[i] = converted
		}
	}
	return parts
}

func (mc *MessageConverter) waNoteReplyMessageToMatrix(ctx context.Context, msg *waArmadilloApplication.Armadillo_Content_NoteReplyMessage) []*bridgev2.ConvertedMessagePart {
	noteText := strings.TrimSpace(msg.GetNoteText().GetText())
	mediaCtx := ctx
	if noteText != "" {
		mediaCtx = context.WithValue(ctx, mediadl.ContextKeyPartID, metaid.MakeMessagePartID(1))
	}
	var part *bridgev2.ConvertedMessagePart
	var isMedia bool
	switch content := msg.GetNoteReplyContent().(type) {
	case *waArmadilloApplication.Armadillo_Content_NoteReplyMessage_TextContent:
		part = mc.WhatsAppTextToMatrix(ctx, content.TextContent)
		if noteText != "" {
			part.Content.EnsureHasHTML()
			part.Content.Body = fmt.Sprintf("> %s\n\n%s", strings.ReplaceAll(noteText, "\n", "\n> "), part.Content.Body)
			part.Content.FormattedBody = fmt.Sprintf(
				`<blockquote>Replied to note: %s</blockquote><p>%s</p>`,
				event.TextToHTML(noteText),
				part.Content.FormattedBody,
			)
		}
	case *waArmadilloApplication.Armadillo_Content_NoteReplyMessage_StickerContent:
		isMedia = true
		converted, _, err := mc.convertWhatsAppSticker(mediaCtx, &waConsumerApplication.ConsumerApplication_StickerMessage{Sticker: content.StickerContent})
		if err != nil {
			converted = wrapError("Failed to transfer media", err)
		}
		part = converted
	case *waArmadilloApplication.Armadillo_Content_NoteReplyMessage_VideoContent:
		isMedia = true
		converted, _, err := mc.convertWhatsAppVideo(mediaCtx, &waConsumerApplication.ConsumerApplication_VideoMessage{Video: content.VideoContent})
		if err != nil {
			converted = wrapError("Failed to transfer media", err)
		}
		part = converted
	default:
		body := "Replied to a note"
		if noteText != "" {
			body = fmt.Sprintf("Replied to note: %s", noteText)
		}
		part = &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    body,
			},
		}
	}
	if isMedia && noteText != "" {
		return []*bridgev2.ConvertedMessagePart{
			{
				Type: event.EventMessage,
				Content: &event.MessageEventContent{
					MsgType:       event.MsgNotice,
					Body:          fmt.Sprintf("Replied to note: %s", noteText),
					Format:        event.FormatHTML,
					FormattedBody: fmt.Sprintf("<blockquote>Replied to note: %s</blockquote>", event.TextToHTML(noteText)),
				},
			},
			part,
		}
	}
	return []*bridgev2.ConvertedMessagePart{part}
}

func (mc *MessageConverter) waArmadilloToMatrix(ctx context.Context, rawContent *waArmadilloApplication.Armadillo_Content) (parts []*bridgev2.ConvertedMessagePart, replyOverride *waCommon.MessageKey) {
	parts = make([]*bridgev2.ConvertedMessagePart, 0, 2)
	switch content := rawContent.GetContent().(type) {
	case *waArmadilloApplication.Armadillo_Content_ExtendedContentMessage:
		return mc.waExtendedContentMessageToMatrix(ctx, content.ExtendedContentMessage), nil
	case *waArmadilloApplication.Armadillo_Content_BumpExistingMessage_:
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgText,
				Body:    "Bumped a message",
			},
		})
		replyOverride = content.BumpExistingMessage.GetKey()
	case *waArmadilloApplication.Armadillo_Content_RavenMessage_:
		part, err := mc.waRavenMessageToMatrix(ctx, content.RavenMessage)
		if err != nil {
			part = wrapError("Failed to transfer media", err)
		}
		parts = append(parts, part)
	case *waArmadilloApplication.Armadillo_Content_RavenMessageMsgr:
		part, err := mc.waRavenMessageToMatrix(ctx, content.RavenMessageMsgr)
		if err != nil {
			part = wrapError("Failed to transfer media", err)
		}
		parts = append(parts, part)
	case *waArmadilloApplication.Armadillo_Content_ImageGalleryMessage_:
		return mc.waArmadilloGalleryToMatrix(ctx, content.ImageGalleryMessage), nil
	case *waArmadilloApplication.Armadillo_Content_NoteReplyMessage_:
		return mc.waNoteReplyMessageToMatrix(ctx, content.NoteReplyMessage), nil
	case *waArmadilloApplication.Armadillo_Content_ScreenshotAction_:
		body := "Took a screenshot"
		if content.ScreenshotAction.GetScreenshotType() == waArmadilloApplication.Armadillo_Content_ScreenshotAction_SCREEN_RECORDING {
			body = "Recorded the screen"
		}
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    body,
			},
		})
	default:
		zerolog.Ctx(ctx).Warn().Type("content_type", content).Msg("Unrecognized armadillo content type")
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    fmt.Sprintf("Unsupported message (%T)\n\nPlease open in the %s", content, appName(ctx)),
			},
		})
	}
	return
}

func (mc *MessageConverter) instamadilloToMatrix(ctx context.Context, rawContent *instamadilloAddMessage.AddMessagePayload) (parts []*bridgev2.ConvertedMessagePart, replyOverride *waCommon.MessageKey) {
	// TODO implement
	return []*bridgev2.ConvertedMessagePart{{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgNotice,
			Body:    "Unsupported encrypted Instagram message",
		},
	}}, nil
}

func (mc *MessageConverter) WhatsAppToMatrix(
	ctx context.Context,
	portal *bridgev2.Portal,
	plainClient *messagix.Client,
	client *whatsmeow.Client,
	userLogin *bridgev2.UserLogin,
	intent bridgev2.MatrixAPI,
	messageID networkid.MessageID,
	evt *events.FBMessage,
) *bridgev2.ConvertedMessage {
	ctx = context.WithValue(ctx, mediadl.ContextKeyFBClient, plainClient)
	ctx = context.WithValue(ctx, mediadl.ContextKeyWAClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, intent)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, messageID)
	cm := &bridgev2.ConvertedMessage{}
	if disappear := evt.FBApplication.GetMetadata().GetChatEphemeralSetting(); disappear != nil {
		cm.Disappear = database.DisappearingSetting{
			Timer: time.Duration(disappear.GetEphemeralExpiration()) * time.Second,
		}
		switch disappear.GetEphemeralityType() {
		case waMsgApplication.MessageApplication_EphemeralSetting_SEEN_BASED_WITH_TIMER,
			waMsgApplication.MessageApplication_EphemeralSetting_SEND_BASED_WITH_TIMER,
			waMsgApplication.MessageApplication_EphemeralSetting_UNKNOWN:
			cm.Disappear.Type = event.DisappearingTypeAfterSend
		case waMsgApplication.MessageApplication_EphemeralSetting_SEEN_ONCE:
			cm.Disappear.Timer = 5 * time.Minute
			cm.Disappear.Type = event.DisappearingTypeAfterRead
		}
		if cm.Disappear.Timer == 0 {
			cm.Disappear.Type = event.DisappearingTypeNone
		}
		meta := portal.Metadata.(*metaid.PortalMetadata)
		isBackfill, _ := ctx.Value(mediadl.ContextKeyBackfill).(bool)
		if !isBackfill && evt.Message != nil && cm.Disappear != portal.Disappear && disappear.EphemeralSettingTimestamp != nil && *disappear.EphemeralSettingTimestamp > meta.EphemeralSettingTimestamp {
			meta.EphemeralSettingTimestamp = *disappear.EphemeralSettingTimestamp
			portal.UpdateDisappearingSetting(ctx, cm.Disappear, bridgev2.UpdateDisappearingSettingOpts{
				Sender:     intent,
				Timestamp:  evt.Info.Timestamp,
				Implicit:   true,
				Save:       true,
				SendNotice: true,
			})
		}
	}

	var replyOverride *waCommon.MessageKey
	switch typedMsg := evt.Message.(type) {
	case *waConsumerApplication.ConsumerApplication:
		cm.Parts = mc.waConsumerToMatrix(ctx, typedMsg.GetPayload().GetContent())
	case *waArmadilloApplication.Armadillo:
		cm.Parts, replyOverride = mc.waArmadilloToMatrix(ctx, typedMsg.GetPayload().GetContent())
	case *instamadilloAddMessage.AddMessagePayload:
		cm.Parts, replyOverride = mc.instamadilloToMatrix(ctx, typedMsg)
		if disappear := typedMsg.GetMetadata().GetEphemeralityParams(); disappear != nil {
			cm.Disappear = database.DisappearingSetting{
				Timer: time.Duration(disappear.GetEphemeralDurationSec()) * time.Second,
				Type:  event.DisappearingTypeAfterSend,
			}
		}
	default:
		if disappear := evt.FBApplication.GetMetadata().GetChatEphemeralSetting(); evt.Message == nil && disappear != nil {
			meta := portal.Metadata.(*metaid.PortalMetadata)
			dontBridge := cm.Disappear == portal.Disappear
			if disappear.EphemeralSettingTimestamp == nil || disappear.GetEphemeralSettingTimestamp() > meta.EphemeralSettingTimestamp {
				if disappear.EphemeralSettingTimestamp != nil {
					meta.EphemeralSettingTimestamp = disappear.GetEphemeralSettingTimestamp()
				} else {
					meta.EphemeralSettingTimestamp = max(meta.EphemeralSettingTimestamp, evt.Info.Timestamp.UnixMilli())
				}
				portal.UpdateDisappearingSetting(ctx, cm.Disappear, bridgev2.UpdateDisappearingSettingOpts{
					Sender:    intent,
					Timestamp: evt.Info.Timestamp,
					Save:      true,
				})
			} else {
				dontBridge = true
				zerolog.Ctx(ctx).Debug().
					Int64("setting_timestamp", disappear.GetEphemeralSettingTimestamp()).
					Int64("portal_setting_timestamp", meta.EphemeralSettingTimestamp).
					Msg("Ignoring outdated disappearing timer change")
			}
			cm.Parts = []*bridgev2.ConvertedMessagePart{{
				Type:    event.EventMessage,
				Content: bridgev2.DisappearingMessageNotice(cm.Disappear.Timer, false),
				Extra: map[string]any{
					"com.beeper.action_message": map[string]any{
						"type":       "disappearing_timer",
						"timer":      cm.Disappear.Timer.Milliseconds(),
						"timer_type": cm.Disappear.Type,
						"implicit":   false,
					},
				},
				DontBridge: dontBridge,
			}}
		} else {
			cm.Parts = []*bridgev2.ConvertedMessagePart{{
				Type: event.EventMessage,
				Content: &event.MessageEventContent{
					MsgType: event.MsgNotice,
					Body:    "Unsupported message content type",
				},
			}}
		}
	}
	if qm := evt.FBApplication.GetMetadata().GetQuotedMessage(); qm != nil {
		pcp, _ := types.ParseJID(qm.GetParticipant())
		// TODO what if participant is not set?
		cm.ReplyTo = &networkid.MessageOptionalPartID{
			MessageID: metaid.MakeWAMessageID(evt.Info.Chat, pcp, qm.GetStanzaID()),
		}
	} else if replyOverride != nil {
		pcp, _ := types.ParseJID(replyOverride.GetParticipant())
		// TODO what if participant is not set?
		cm.ReplyTo = &networkid.MessageOptionalPartID{
			MessageID: metaid.MakeWAMessageID(evt.Info.Chat, pcp, replyOverride.GetID()),
		}
	}
	for i, part := range cm.Parts {
		part.ID = metaid.MakeMessagePartID(i)
		if part.Content.Mentions == nil {
			part.Content.Mentions = &event.Mentions{}
		}
	}
	return cm
}
