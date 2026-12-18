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
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

func (mc *MessageConverter) ToInstagram(
	ctx context.Context,
	client *instameow.Client,
	evt *event.Event,
	content *event.MessageEventContent,
	replyTo *database.Message,
	otid int64,
	relaybotFormatted bool,
	portal *bridgev2.Portal,
	nativeStickerID string,
) (any, error) {
	threadID := metaid.ParseFBPortalID(portal.ID)
	meta := portal.Metadata.(*metaid.PortalMetadata)
	var replyToMsgID *string
	if replyTo != nil {
		msgID, ok := metaid.ParseMessageID(replyTo.ID).(metaid.ParsedFBMessageID)
		if ok {
			replyToMsgID = &msgID.ID
		} // TODO log warning in else case?
	}
	if evt.Type == event.EventSticker {
		if nativeStickerID != "" {
			if client.HasNativeSession() {
				return &directtypes.SendStoreStickerRequest{
					ThreadID:      meta.IGThreadID,
					ClientContext: strconv.FormatInt(otid, 10),
					StickerID:     nativeStickerID,
					Ephemeral:     meta.IGDMSettings,
				}, nil
			} else if meta.IGID == "" {
				return nil, fmt.Errorf("no IGID for thread saved")
			}
			return &slidetypes.SendStoreStickerRequest{
				Data: slidetypes.StoreStickerData{StickerID: nativeStickerID},
				SendData: slidetypes.StickerSendData{
					ThreadID:           meta.IGID,
					OfflineThreadingID: strconv.FormatInt(otid, 10),
					ReplyToMessageID:   replyToMsgID,
				},
			}, nil
		}
		content.MsgType = event.MsgImage
	}
	if content.MsgType == event.MsgEmote && !relaybotFormatted {
		content.Body = "/me " + content.Body
		if content.FormattedBody != "" {
			content.FormattedBody = "/me " + content.FormattedBody
		}
	}
	switch content.MsgType {
	case event.MsgText, event.MsgNotice, event.MsgEmote:
		text, mentions := mc.HTMLParser.Parse(ctx, content, portal)
		if content.Mentions != nil && content.Mentions.Room && portal.RoomType != database.RoomTypeDM {
			text, mentions = textfmt.RoomMentionToMeta(text, mentions, threadID)
		}
		if client.HasNativeSession() {
			return mc.toNativeText(ctx, portal, text, mentions, otid)
		}
		realMentions, mentionedUserIDs, commands := slidetypes.SocketMentionsToInput(mentions)
		textReq := slidetypes.SendTextRequest{
			OfflineThreadingID: strconv.FormatInt(otid, 10),
			ReplyToMessageID:   replyToMsgID,
			Text:               slidetypes.SensitiveString{Value: text},
			Mentions:           realMentions,
			MentionedUserIDs:   mentionedUserIDs,
			Commands:           commands,
			SendAttribution:    ptr.Ptr("igd_web_chat_tab:in_thread"),
		}
		if meta.IGID != "" {
			textReq.IGThreadIGID = &meta.IGID
		} else if portal.RoomType == database.RoomTypeDM {
			recipientIGID, err := mc.DB.GetIGUserForFBID(ctx, threadID)
			if err != nil {
				return nil, fmt.Errorf("failed to get IGID of DM recipient: %w", err)
			} else if recipientIGID == "" {
				resp, err := client.GetUserForNewDM(ctx, threadID)
				if err != nil {
					return nil, fmt.Errorf("failed to get IGID of DM recipient: %w", err)
				} else if resp.Data == nil || resp.Data.ID == "" {
					return nil, fmt.Errorf("IGID of DM recipient not found")
				}
				recipientIGID = resp.Data.ID
				err = mc.DB.PutFBIDForIGUser(ctx, recipientIGID, threadID)
				if err != nil {
					zerolog.Ctx(ctx).Err(err).Msg("Failed to save IGID of DM recipient")
				}
			}
			textReq.RecipientIGIDs = []string{recipientIGID}
		} else {
			// TODO use recipients in groups?
			return nil, fmt.Errorf("no IGID for group thread saved")
		}
		return &textReq, nil
	case event.MsgImage, event.MsgVideo, event.MsgAudio, event.MsgFile:
		if content.BeeperViewLimited != nil && replyTo != nil {
			return nil, bridgev2.ErrUnsupportedViewLimitedType
		} else if content.BeeperViewLimited != nil || client.HasNativeSession() {
			data, err := portal.Bridge.Bot.DownloadMedia(ctx, content.URL, content.File)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", bridgev2.ErrMediaDownloadFailed, err)
			}
			mimeType := cmp.Or(content.GetInfo().MimeType, http.DetectContentType(data))
			if content.BeeperViewLimited == nil {
				if mimeType == "image/gif" {
					if data, err = mediadl.DownscaleGIF(ctx, data); err != nil {
						return nil, fmt.Errorf("%w (downscale gif): %w", bridgev2.ErrMediaConvertFailed, err)
					}
				}
				isVoice := content.MsgType == event.MsgAudio && content.MSC3245Voice != nil
				isFile := content.MsgType == event.MsgFile || (content.MsgType == event.MsgAudio && !isVoice)
				req := &directtypes.SendMediaRequest{
					ThreadID:      meta.IGThreadID,
					ClientContext: strconv.FormatInt(otid, 10),
					Data:          data,
					MimeType:      mimeType,
					FileName:      content.GetFileName(),
					IsFile:        isFile,
					IsVoice:       isVoice,
				}
				if !isFile {
					req.Ephemeral = meta.IGDMSettings
				}
				if isVoice {
					waveform := mediadl.VoiceWaveform(content)
					req.Waveform, req.WaveformFrequency = waveform.Amplitudes, waveform.SamplingFrequency
				}
				return req, nil
			}
			return &directtypes.SendRavenRequest{
				ThreadID:      meta.IGThreadID,
				ClientContext: strconv.FormatInt(otid, 10),
				Data:          data,
				MimeType:      mimeType,
				Width:         content.GetInfo().Width,
				Height:        content.GetInfo().Height,
				Replayable:    content.BeeperViewLimited.Count == 2,
				Video:         content.MsgType == event.MsgVideo,
			}, nil
		}
		mediaReq := slidetypes.SendMediaRequest{
			OfflineThreadingID: strconv.FormatInt(otid, 10),
			ReplyToMessageID:   replyToMsgID,
		}
		if meta.IGID != "" {
			mediaReq.ThreadID = meta.IGID
		} else {
			return nil, fmt.Errorf("no IGID for thread saved")
		}
		attachmentID, err := mediadl.ReuploadFileToMeta(ctx, client.GetHTTP(), nil, portal, content)
		if errors.Is(err, types.ErrPleaseReloadPage) {
			zerolog.Ctx(ctx).Warn().Err(err).
				Msg("Got please reload page error while reuploading media, reloading index and retrying")
			didReload, reloadErr := client.ReloadIndex(ctx)
			if reloadErr != nil {
				zerolog.Ctx(ctx).Err(reloadErr).Msg("Failed to reload page to retry media upload")
			} else if didReload {
				zerolog.Ctx(ctx).Debug().Msg("Successfully reloaded index, retrying media upload")
				attachmentID, err = mediadl.ReuploadFileToMeta(ctx, client.GetHTTP(), nil, portal, content)
			} else {
				zerolog.Ctx(ctx).Debug().Msg("Didn't reload index, not retrying media upload")
			}
		}
		if err != nil {
			return nil, err
		}
		mediaReq.AttachmentFBID = strconv.FormatInt(attachmentID, 10)
		return &mediaReq, nil
	default:
		return nil, fmt.Errorf("%w %s", bridgev2.ErrUnsupportedMessageType, content.MsgType)
	}
}

func (mc *MessageConverter) toNativeText(
	ctx context.Context,
	portal *bridgev2.Portal,
	text string,
	mentions socket.Mentions,
	otid int64,
) (*directtypes.SendTextRequest, error) {
	meta := portal.Metadata.(*metaid.PortalMetadata)
	req := &directtypes.SendTextRequest{
		ThreadID:      meta.IGThreadID,
		ClientContext: strconv.FormatInt(otid, 10),
		Text:          text,
		Ephemeral:     meta.IGDMSettings,
	}
	if req.ThreadID == "" {
		if portal.RoomType != database.RoomTypeDM {
			return nil, fmt.Errorf("no IG thread ID for group thread saved")
		}
		recipientIGID, err := mc.DB.GetIGUserForFBID(ctx, metaid.ParseFBPortalID(portal.ID))
		if err != nil {
			return nil, fmt.Errorf("failed to get IGID of DM recipient: %w", err)
		} else if recipientIGID == "" {
			return nil, fmt.Errorf("IGID of DM recipient not found")
		}
		req.RecipientID = recipientIGID
	}
	shift := 0
	for _, mention := range mentions {
		switch mention.Type {
		case socket.MentionTypePerson:
			req.MentionedEntities = append(req.MentionedEntities, directtypes.MentionedEntity{
				FBID:   strconv.FormatInt(mention.ID, 10),
				Offset: mention.Offset + shift,
				Length: mention.Length,
			})
		case socket.MentionTypeThread:
			utf16Text := textfmt.NewUTF16String(req.Text)
			req.Text = slices.Concat(utf16Text[:mention.Offset+1], textfmt.UTF16String{0x200d}, utf16Text[mention.Offset+1:]).String()
			req.Commands = []directtypes.Command{{Offset: mention.Offset, Length: mention.Length + 1, Type: directtypes.CommandTypeEveryone}}
			shift = 1
		}
	}
	return req, nil
}
