// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Tulir Asokan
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

package igconv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"slices"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/format"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

const XMATextBodyPartID networkid.PartID = "xma-text-body"

func (mc *MessageConverter) getBasicUserInfo(ctx context.Context, user networkid.UserID) (id.UserID, string, error) {
	ghost, err := mc.Bridge.GetGhostByID(ctx, user)
	if err != nil {
		return "", "", fmt.Errorf("failed to get ghost by ID: %w", err)
	}
	login := mc.Bridge.GetCachedUserLoginByID(networkid.UserLoginID(user))
	if login != nil {
		return login.UserMXID, ghost.Name, nil
	}
	return ghost.Intent.GetMXID(), ghost.Name, nil
}

func (mc *MessageConverter) ToMatrix(
	ctx context.Context,
	portal *bridgev2.Portal,
	client *instameow.Client,
	userLogin *bridgev2.UserLogin,
	intent bridgev2.MatrixAPI,
	messageID networkid.MessageID,
	msg *slidetypes.Message,
	disableXMA bool,
) *bridgev2.ConvertedMessage {
	ctx = context.WithValue(ctx, mediadl.ContextKeyIGClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, intent)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyFetchXMA, !disableXMA)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, messageID)
	cm := &bridgev2.ConvertedMessage{
		Parts: make([]*bridgev2.ConvertedMessagePart, 0),
	}
	if msg.RepliedToMessageID != "" {
		cm.ReplyTo = &networkid.MessageOptionalPartID{
			MessageID: metaid.MakeFBMessageID(msg.RepliedToMessageID),
		}
		if msg.RepliedToMessage != nil {
			cm.ReplyToUser = metaid.MakeUserID(msg.RepliedToMessage.SenderFBID)
			cm.ReplyToLogin = metaid.MakeUserLoginID(msg.RepliedToMessage.SenderFBID)
		}
	}
	switch content := msg.Content.Content.(type) {
	case *slidetypes.MessageContentText:
		cm.Parts = append(cm.Parts, mc.wrapText(ctx, content.TextBody, msg.Mentions))
	case *slidetypes.MessageContentPoll:
		cm.Parts = append(cm.Parts, convertPollStart(msg, content))
	case *slidetypes.MessageContentAdminText:
		adminText := mc.wrapAdminText(content.TextFragments, msg.IGDSnippet)
		mc.mutateWrappedAdminText(ctx, adminText, msg, content)
		cm.Parts = append(cm.Parts, adminText)
	case *slidetypes.MessageContentImage:
		for i, att := range content.Attachments {
			if !mc.DirectMedia {
				mc.resolveAttachmentFallback(ctx, client, att)
			}
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "image", i, mc.attachmentReuploadParams(att, table.AttachmentTypeImage)))
		}
	case *slidetypes.MessageContentVideo:
		for i, att := range content.Videos {
			if !mc.DirectMedia {
				mc.resolveAttachmentFallback(ctx, client, att)
			}
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "video", i, mc.attachmentReuploadParams(att, table.AttachmentTypeVideo)))
		}
	case *slidetypes.MessageContentAudio:
		for i, att := range content.AudioAttachments {
			if client != nil && client.HasNativeSession() && !mediadl.IsValidHTTPURL(att.AttachmentCDNURL) && mediadl.IsValidHTTPURL(att.IGFallbackURL) {
				if fallbackURL, err := client.FetchMediaFallback(ctx, att.IGFallbackURL); err != nil {
					zerolog.Ctx(ctx).Err(err).Msg("Failed to fetch audio through its fallback URL")
				} else if mediadl.IsValidHTTPURL(fallbackURL) {
					att.AttachmentCDNURL = fallbackURL
				}
			}
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "audio", i, mc.audioReuploadParams(att)))
		}
	case *slidetypes.MessageContentFile:
		mc.resolveAttachmentFallback(ctx, client, content.Attachment)
		params := mc.attachmentReuploadParams(content.Attachment, table.AttachmentTypeFile)
		params.FileName = content.FileName
		cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "file", 0, params))
	case *slidetypes.MessageContentMultiMedia:
		for i, att := range content.Attachments {
			if !mc.DirectMedia {
				mc.resolveAttachmentFallback(ctx, client, att)
			}
			attType := table.AttachmentTypeNone
			if att != nil {
				switch {
				case table.AttachmentType(att.AttachmentType) == table.AttachmentTypeVideo || att.DashManifest != "" || strings.Contains(att.Typename, "Video"):
					attType = table.AttachmentTypeVideo
				case table.AttachmentType(att.AttachmentType) == table.AttachmentTypeImage || strings.Contains(att.Typename, "Image") || strings.Contains(att.Typename, "Photo"):
					attType = table.AttachmentTypeImage
				}
			}
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "multimedia", i, mc.attachmentReuploadParams(att, attType)))
		}
	case *slidetypes.MessageContentAnimatedMedia:
		for i, att := range content.AnimatedMedia {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "animated media", i, mc.animatedMediaReuploadParams(att)))
		}
	case *slidetypes.MessageContentRavenImage:
		if (content.Attachment == nil || mc.DisableViewOnce) && content.ViewMode.ViewType() != "" {
			cm.Parts = append(cm.Parts, mc.makeViewOnceError("image", content.ViewMode.ViewType()))
		} else {
			if !mc.DirectMedia {
				mc.resolveAttachmentFallback(ctx, client, content.Attachment)
			}
			cm.Parts = append(cm.Parts, mc.viewLimited(mc.wrapMedia(ctx, "raven image", 0, mc.attachmentReuploadParams(content.Attachment, table.AttachmentTypeImage)), msg, content.ViewMode))
		}
	case *slidetypes.MessageContentRavenVideo:
		if (content.Attachment == nil || mc.DisableViewOnce) && content.ViewMode.ViewType() != "" {
			cm.Parts = append(cm.Parts, mc.makeViewOnceError("video", content.ViewMode.ViewType()))
		} else {
			if !mc.DirectMedia {
				mc.resolveAttachmentFallback(ctx, client, content.Attachment)
			}
			cm.Parts = append(cm.Parts, mc.viewLimited(mc.wrapMedia(ctx, "raven video", 0, mc.attachmentReuploadParams(content.Attachment, table.AttachmentTypeVideo)), msg, content.ViewMode))
		}
	case *slidetypes.MessageContentSticker:
		cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "sticker", 0, mc.stickerReuploadParams(content)))
	case *slidetypes.MessageContentMusicSticker:
		cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "music sticker", 0, mc.musicStickerReuploadParams(content)))
	case *slidetypes.MessageContentXMA:
		if content.XMATextBody != "" && (content.XMA == nil || content.XMA.TargetID == "") {
			part := mc.wrapText(ctx, content.XMATextBody, msg.Mentions)
			preview, dbMeta, err := mc.wrapLinkPreview(ctx, content.XMA)
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Msg("Failed to wrap XMA link preview")
			} else if preview != nil {
				part.Content.BeeperLinkPreviews = []*event.BeeperLinkPreview{preview}
				part.DBMetadata = dbMeta
			} else if content.XMA == nil {
				// The XMA attachment being nil is unexpected, so add the raw content even though there's some text
				part.Extra = unsupportedContentToExtra(content)
			}
			// Replies to instants don't have any media on web, but do have the quote text
			if content.XMA != nil && content.XMA.EyebrowText != "" {
				part.Content.FormattedBody = fmt.Sprintf(
					"<blockquote>%s</blockquote>%s",
					html.EscapeString(content.XMA.EyebrowText),
					part.Content.FormattedBody,
				)
			}
			cm.Parts = append(cm.Parts, part)
		} else if xmaPart := mc.wrapXMA(ctx, content.XMA); xmaPart != nil {
			cm.Parts = append(cm.Parts, xmaPart)
			if content.XMATextBody != "" {
				textPart := mc.wrapText(ctx, content.XMATextBody, msg.Mentions)
				textPart.ID = XMATextBodyPartID
				cm.Parts = append(cm.Parts, textPart)
			}
		} else {
			unrecognizedPart := mc.wrapUnsupportedContent(content)
			unrecognizedPart.DontBridge = xmaLooksLikeWhatsAppButton(content.XMA)
			cm.Parts = append(cm.Parts, unrecognizedPart)
		}
	case *slidetypes.MessageContentAIRichResponse:
		// TODO the AI types haven't been observed in the wild to confirm the schema
		cm.Parts = append(cm.Parts, mc.wrapText(ctx, content.UnifiedResponse, nil))
	case *slidetypes.MessageContentAISearchResponse:
		cm.Parts = append(cm.Parts, mc.wrapText(ctx, content.MessageTextBody, nil))
	case slidetypes.MessageContentUnknown:
		cm.Parts = append(cm.Parts, mc.wrapUnsupportedContent(content))
	default:
		// This shouldn't happen since all the structs are defined in our code
		zerolog.Ctx(ctx).Warn().Type("content_struct", content).Msg("Unrecognized content struct in message")
		cm.Parts = append(cm.Parts, mc.wrapUnsupportedContent(content))
	}
	if msg.IGItemID != "" {
		for _, part := range cm.Parts {
			if part.DBMetadata == nil {
				part.DBMetadata = &metaid.MessageMetadata{}
			}
			partMeta := part.DBMetadata.(*metaid.MessageMetadata)
			partMeta.IGItemID = msg.IGItemID
			partMeta.IGClientContext = msg.OfflineThreadingID
			partMeta.IGItemType = msg.IGItemType
		}
	}
	return cm
}

func (mc *MessageConverter) MetaToMatrixText(ctx context.Context, text string, mentions slidetypes.MentionList) *event.MessageEventContent {
	return textfmt.MetaToMatrixText(ctx, text, mentions.ToSocket(), mc.getBasicUserInfo)
}

func (mc *MessageConverter) viewLimited(part *bridgev2.ConvertedMessagePart, msg *slidetypes.Message, mode slidetypes.RavenViewMode) *bridgev2.ConvertedMessagePart {
	if !mc.Bridge.Config.ViewLimitedMedia || msg.IGItemID == "" || mode.ViewType() == "" ||
		(part.Content.MsgType != event.MsgImage && part.Content.MsgType != event.MsgVideo) {
		return part
	}
	limit := 1
	if mode == slidetypes.RavenViewModeViewTwice {
		limit = 2
	}
	part.Content.BeeperViewLimited = &event.BeeperViewLimitedMedia{Type: "count", Count: limit}
	if part.DBMetadata == nil {
		part.DBMetadata = &metaid.MessageMetadata{}
	}
	part.DBMetadata.(*metaid.MessageMetadata).ViewLimit = limit
	return part
}

func (mc *MessageConverter) makeViewOnceError(mediaType, viewed string) *bridgev2.ConvertedMessagePart {
	body := fmt.Sprintf("This %s can only be %s once. Use the Instagram app to view.", mediaType, viewed)
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgNotice,
			Body:    body,
		},
	}
}

func (mc *MessageConverter) wrapText(ctx context.Context, text string, mentions slidetypes.MentionList) *bridgev2.ConvertedMessagePart {
	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: mc.MetaToMatrixText(ctx, text, mentions),
	}
}

func (mc *MessageConverter) mutateWrappedAdminText(ctx context.Context, part *bridgev2.ConvertedMessagePart, msg *slidetypes.Message, content *slidetypes.MessageContentAdminText) {
	switch msg.ContentType {
	case "IG_VIDEO_CALL_XMAT", "GROUP_POLL_XMAT":
		// TODO include call metadata if possible
	default:
		part.DontBridge = true
		zerolog.Ctx(ctx).Debug().
			Str("content_type", msg.ContentType).
			Bool("reaction_action_log", content.IsReactionActionLog).
			Int("fragment_count", len(content.TextFragments)).
			Bool("has_link", slices.ContainsFunc(content.TextFragments, func(f slidetypes.TextFragment) bool {
				return f.LinkFragment != nil
			})).
			Msg("Not bridging admin text")
	}
}

func (mc *MessageConverter) wrapAdminText(fragments []slidetypes.TextFragment, snippet string) *bridgev2.ConvertedMessagePart {
	if len(fragments) == 0 {
		return &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    snippet,
			},
		}
	}
	var buf strings.Builder
	for _, f := range fragments {
		htmlText := event.TextToHTML(f.Plaintext)
		uri := ptr.Val(f.LinkFragment).URI
		// TODO convert instagram://user?username=... links into mentions?
		if strings.HasPrefix(uri, "http") {
			_, _ = buf.WriteString(fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(uri), htmlText))
		} else {
			buf.WriteString(htmlText)
		}
	}
	content := format.HTMLToContent(buf.String())
	content.MsgType = event.MsgNotice
	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: &content,
	}
}

func (mc *MessageConverter) wrapLinkPreview(ctx context.Context, xma *slidetypes.XMAContent) (*event.BeeperLinkPreview, any, error) {
	if xma == nil || xma.TargetURL == "" {
		return nil, nil, nil
	}
	parsedURL, err := url.Parse(xma.TargetURL)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse XMA target URL: %w", err)
	}
	parsedURL = unwrapLinkShim(parsedURL)
	if (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return nil, nil, nil
	}
	realURL := parsedURL.String()
	img, imgURL := firstValidXMAPreviewImage(xma.PreviewImage, xma.XMAPreviewImage)
	if img == nil {
		return &event.BeeperLinkPreview{
			LinkPreview: event.LinkPreview{
				CanonicalURL: realURL,
				Title:        xma.TitleText,
				Description:  xma.SubtitleText,
			},
			MatchedURL: realURL,
		}, nil, nil
	}
	res, err := mediadl.ReuploadFileToMatrix(ctx, mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeImage,
		URL:            imgURL,
		PreviewWidth:   img.Width,
		PreviewHeight:  img.Height,
		RefreshMeta:    &mediadl.MediaRefreshMeta{},
		DirectMedia:    mc.DirectMedia,
		MaxFileSize:    mc.MaxFileSize,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to reupload XMA preview image: %w", err)
	}
	return &event.BeeperLinkPreview{
		LinkPreview: event.LinkPreview{
			CanonicalURL: realURL,
			Title:        xma.TitleText,
			Description:  xma.SubtitleText,
			ImageURL:     res.Content.URL,
			ImageSize:    event.IntOrString(res.Content.GetInfo().Size),
			ImageWidth:   event.IntOrString(res.Content.GetInfo().Width),
			ImageHeight:  event.IntOrString(res.Content.GetInfo().Height),
			ImageType:    res.Content.GetInfo().MimeType,
		},
		MatchedURL:      realURL,
		ImageEncryption: res.Content.File,
		ImageBlurhash:   res.Content.GetInfo().Blurhash,
	}, res.DBMetadata, nil
}

func (mc *MessageConverter) wrapMedia(
	ctx context.Context,
	typeName string,
	index int,
	params mediadl.ReuploadParams,
) *bridgev2.ConvertedMessagePart {
	partID := networkid.PartID(fmt.Sprintf("%s-%d", strings.ReplaceAll(typeName, " ", ""), index))
	if index == 0 {
		partID = ""
	}
	if params.URL == "" && (!mc.DirectMedia || params.RefreshMeta == nil || !mediadl.IsValidHTTPURL(params.RefreshMeta.FallbackURL)) {
		return &bridgev2.ConvertedMessagePart{
			ID:   partID,
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    fmt.Sprintf("Unrecognized %s attachment message. Use the Instagram app to view.", typeName),
			},
		}
	}
	params.DirectMedia = mc.DirectMedia
	params.MaxFileSize = mc.MaxFileSize
	if params.RefreshMeta == nil {
		params.RefreshMeta = &mediadl.MediaRefreshMeta{}
	}
	params.RefreshMeta.PartIndex = index
	ctx = context.WithValue(ctx, mediadl.ContextKeyPartID, partID)

	res, err := mediadl.ReuploadFileToMatrix(ctx, params)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to reupload attachment")
		notice := errorToNotice(err, typeName, params)
		notice.ID = partID
		return notice
	}
	res.ID = partID
	return res
}

func (mc *MessageConverter) resolveAttachmentFallback(ctx context.Context, client *instameow.Client, att *slidetypes.Attachment) {
	if att == nil || client == nil || !client.HasNativeSession() ||
		mediadl.FirstValidHTTPURL(att.AttachmentCDNURL, att.AttachmentCDNFallbackURL) != "" ||
		!mediadl.IsValidHTTPURL(att.IGFallbackURL) {
		return
	}
	if fallbackURL, err := client.FetchMediaFallback(ctx, att.IGFallbackURL); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to fetch attachment through its fallback URL")
	} else if mediadl.IsValidHTTPURL(fallbackURL) {
		att.AttachmentCDNURL = fallbackURL
	}
}

func (mc *MessageConverter) attachmentReuploadParams(att *slidetypes.Attachment, typ table.AttachmentType) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	url := mediadl.FirstValidHTTPURL(att.AttachmentCDNURL, att.AttachmentCDNFallbackURL)
	if url == "" && mediadl.AllowsPreviewFallback(typ) {
		url = mediadl.FirstValidHTTPURL(att.PreviewCDNURL, att.PreviewCDNFallbackURL)
	}
	if url == "" {
		url = att.AttachmentCDNURL
		if url == "" && mediadl.AllowsPreviewFallback(typ) {
			url = att.PreviewCDNURL
		}
	}
	var fallbackURL string
	if mediadl.IsValidHTTPURL(att.IGFallbackURL) {
		fallbackURL = att.IGFallbackURL
	}
	return mediadl.ReuploadParams{
		AttachmentType: typ,
		URL:            url,
		PreviewWidth:   att.PreviewWidth,
		PreviewHeight:  att.PreviewHeight,
		RefreshMeta:    &mediadl.MediaRefreshMeta{AttachmentFBID: att.AttachmentFBID, FallbackURL: fallbackURL},
	}
}

func (mc *MessageConverter) audioReuploadParams(att *slidetypes.AudioAttachment) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	var fallbackURL string
	if mediadl.IsValidHTTPURL(att.IGFallbackURL) {
		fallbackURL = att.IGFallbackURL
	}
	return mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeAudio,
		URL:            att.AttachmentCDNURL,
		Duration:       att.PlayableDurationMS,
		RefreshMeta:    &mediadl.MediaRefreshMeta{AttachmentFBID: att.AttachmentFBID, FallbackURL: fallbackURL},
	}
}

func (mc *MessageConverter) animatedMediaReuploadParams(att *slidetypes.AnimatedAttachment) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	var typ table.AttachmentType
	var filename, url, mimeType string
	if mediadl.IsValidHTTPURL(att.AttachmentWebpURL) && (att.IsSticker || !mediadl.IsValidHTTPURL(att.AttachmentMP4URL)) {
		typ = table.AttachmentTypeSticker
		filename = att.AltText
		url = att.AttachmentWebpURL
		mimeType = "image/webp"
	} else if mediadl.IsValidHTTPURL(att.AttachmentMP4URL) {
		typ = table.AttachmentTypeAnimatedImage
		url = att.AttachmentMP4URL
		mimeType = "video/mp4"
	} else if mediadl.IsValidHTTPURL(att.PreviewCDNURL) {
		typ = table.AttachmentTypeImage
		url = att.PreviewCDNURL
	}
	return mediadl.ReuploadParams{
		AttachmentType: typ,
		URL:            url,
		PreviewWidth:   att.PreviewWidth,
		PreviewHeight:  att.PreviewHeight,
		MimeType:       mimeType,
		FileName:       filename,
	}
}

func (mc *MessageConverter) stickerReuploadParams(att *slidetypes.MessageContentSticker) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	return mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeSticker,
		URL:            att.PreviewURL,
		FileName:       att.AltText,
		PreviewWidth:   att.PreviewWidth,
		PreviewHeight:  att.PreviewHeight,
	}
}

func (mc *MessageConverter) musicStickerReuploadParams(att *slidetypes.MessageContentMusicSticker) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	return mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeAudio,
		URL:            att.AudioTrack.Web30SPreviewDownloadURL,
		RefreshMeta:    &mediadl.MediaRefreshMeta{AttachmentFBID: att.MediaContentFBID},
	}
}

func errorToNotice(err error, attachmentContainerType string, content any) *bridgev2.ConvertedMessagePart {
	errMsg := "Failed to transfer attachment"
	if errors.Is(err, mediadl.ErrURLNotFound) {
		errMsg = fmt.Sprintf("Unrecognized %s attachment type", attachmentContainerType)
	} else if errors.Is(err, mediadl.ErrTooLargeFile) {
		errMsg = "Too large attachment"
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgNotice,
			Body:    errMsg,
		},
		Extra: unsupportedContentToExtra(content),
	}
}

func unsupportedContentToExtra(content any) map[string]any {
	if marshaled, _ := json.Marshal(content); len(marshaled) > 50000 {
		return map[string]any{
			"fi.mau.meta.unsupported_slide_content_too_long": true,
		}
	}
	return map[string]any{
		"fi.mau.meta.unsupported_slide_content": content,
	}
}

func (mc *MessageConverter) wrapUnsupportedContent(content any) *bridgev2.ConvertedMessagePart {
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgNotice,
			Body:    "Unsupported message. Use the Instagram app to view.",
		},
		Extra: unsupportedContentToExtra(content),
	}
}
