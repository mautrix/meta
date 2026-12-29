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
	"errors"
	"fmt"
	"html"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"
	_ "golang.org/x/image/webp"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

func isProbablyURLPreview(xma *table.WrappedXMA) bool {
	return xma.CTA != nil &&
		xma.CTA.Type_ == "xma_web_url" &&
		xma.CTA.TargetId == 0 &&
		xma.CTA.NativeUrl == "" &&
		strings.Contains(xma.CTA.ActionUrl, "/l.php?")
}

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

// The fake stickers that are sent when someone presses the thumbs-up
// button in Messenger. They are handled specially by the Messenger
// web client instead of being displayed as normal stickers. There are
// three variants depending on how long the sending user held down the
// send button.
const (
	facebookThumbsUpSmallStickerID  = 369239263222822
	facebookThumbsUpMediumStickerID = 369239343222814
	facebookThumbsUpLargeStickerID  = 369239383222810
)

func (mc *MessageConverter) MetaToMatrixText(ctx context.Context, text string, mentions []socket.Mention) *event.MessageEventContent {
	return textfmt.MetaToMatrixText(ctx, text, mentions, mc.getBasicUserInfo)
}

func (mc *MessageConverter) ToMatrix(
	ctx context.Context,
	portal *bridgev2.Portal,
	client *messagix.Client,
	userLogin *bridgev2.UserLogin,
	intent bridgev2.MatrixAPI,
	messageID networkid.MessageID,
	msg *table.WrappedMessage,
) (*bridgev2.ConvertedMessage, error) {
	ctx = context.WithValue(ctx, mediadl.ContextKeyFBClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, intent)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, messageID)
	cm := &bridgev2.ConvertedMessage{
		Parts: make([]*bridgev2.ConvertedMessagePart, 0),
	}
	if msg.IsUnsent {
		return cm, nil
	}
	if msg.PollID != 0 {
		return mc.convertPoll(ctx, portal, msg)
	}
	// Display the thumbs-up sticker as a simple emoji message,
	// which is the same way that it is displayed for encrypted
	// chats, to be consistent between the two types of chats.
	switch msg.StickerId {
	case facebookThumbsUpLargeStickerID, facebookThumbsUpMediumStickerID, facebookThumbsUpSmallStickerID:
		if len(msg.Stickers) == 1 {
			msg.Text = "👍"
			msg.Stickers = nil
		}
	}
	// Keep track of any part IDs that are important and must be
	// kept the same in order for the message to render correctly.
	// We have to ensure that these part IDs are not overwritten
	// by later code.
	importantPartIDs := []networkid.PartID{}
	seenBlobFBIDs := map[string]bool{}
	for i, blobAtt := range msg.BlobAttachments {
		// Sometimes Facebook literally sends two exact copies
		// of LSInsertBlobAttachment, byte for byte identical,
		// for the same media, one right after the other. This
		// in particular seems to happen with the initial
		// Lightspeed table if the latest message in a thread
		// in your inbox happens to be a media. Detect this
		// and don't include two copies of the media. Note: if
		// you literally attach the exact same image to your
		// message twice, it shows up as different fbids in
		// LSInsertBlobAttachment, so that use case won't be
		// affected by this check.
		if blobAtt.AttachmentFbid != "" && seenBlobFBIDs[blobAtt.AttachmentFbid] {
			continue
		} else {
			seenBlobFBIDs[blobAtt.AttachmentFbid] = true
		}
		partID := networkid.PartID(fmt.Sprintf("blob_attachment_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		cm.Parts = append(cm.Parts, mc.blobAttachmentToMatrix(ctx, blobAtt, i))
		importantPartIDs = append(importantPartIDs, partID)
	}
	for i, legacyAtt := range msg.Attachments {
		partID := networkid.PartID(fmt.Sprintf("attachment_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		cm.Parts = append(cm.Parts, mc.legacyAttachmentToMatrix(ctx, legacyAtt, i))
		importantPartIDs = append(importantPartIDs, partID)
	}
	var urlPreviews []*table.WrappedXMA
	for i, xmaAtt := range msg.XMAAttachments {
		partID := networkid.PartID(fmt.Sprintf("xma_attachment_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		if isProbablyURLPreview(xmaAtt) {
			// URL previews are handled in the text section
			urlPreviews = append(urlPreviews, xmaAtt)
			continue
		} else if xmaAtt.CTA != nil && strings.HasPrefix(xmaAtt.CTA.Type_, "xma_poll_") {
			continue
		}
		cm.Parts = append(cm.Parts, mc.xmaAttachmentToMatrix(ctx, xmaAtt)...)
		importantPartIDs = append(importantPartIDs, partID)
	}
	for i, sticker := range msg.Stickers {
		partID := networkid.PartID(fmt.Sprintf("sticker_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		cm.Parts = append(cm.Parts, mc.stickerToMatrix(ctx, sticker))
		importantPartIDs = append(importantPartIDs, partID)
	}
	hasRelationSnippet := msg.ReplySnippet != "" && len(msg.XMAAttachments) > 0 && len(msg.XMAAttachments) != len(urlPreviews)
	if msg.Text != "" || hasRelationSnippet || len(urlPreviews) > 0 {
		mentions, _ := (&socket.MentionData{
			MentionIDs:     msg.MentionIds,
			MentionOffsets: msg.MentionOffsets,
			MentionLengths: msg.MentionLengths,
			MentionTypes:   msg.MentionTypes,
		}).Parse()
		content := mc.MetaToMatrixText(ctx, msg.Text, mentions)
		if msg.IsAdminMessage {
			content.MsgType = event.MsgNotice
		}
		if len(urlPreviews) > 0 {
			content.BeeperLinkPreviews = make([]*event.BeeperLinkPreview, len(urlPreviews))
			previewLinks := make([]string, len(urlPreviews))
			for i, preview := range urlPreviews {
				content.BeeperLinkPreviews[i] = urlPreviewToBeeper(preview)
				previewLinks[i] = content.BeeperLinkPreviews[i].CanonicalURL
			}
			// TODO do more fancy detection of whether the link is in the body?
			if len(content.Body) == 0 {
				content.Body = strings.Join(previewLinks, "\n")
			}
		}
		extra := make(map[string]any)
		if hasRelationSnippet {
			extra["com.beeper.relation_snippet"] = msg.ReplySnippet
			// This is extremely hacky
			isReaction := strings.Contains(msg.ReplySnippet, "Reacted")
			if isReaction {
				extra["com.beeper.raw_reaction"] = content.Body
			} else if msg.Text != "" {
				extra["com.beeper.raw_reply_text"] = content.Body
			}
			content.Body = strings.TrimSpace(fmt.Sprintf("%s\n\n%s", msg.ReplySnippet, content.Body))
			if content.FormattedBody != "" {
				content.FormattedBody = strings.TrimSpace(fmt.Sprintf("%s\n\n%s", html.EscapeString(msg.ReplySnippet), content.FormattedBody))
			}
			switch msg.ReplySourceTypeV2 {
			case table.ReplySourceTypeIGStoryShare:
				if isReaction {
					extra["com.beeper.relation_preview_type"] = "story_reaction"
				} else if msg.Text != "" {
					extra["com.beeper.relation_preview_type"] = "story_reply"
				} else {
					extra["com.beeper.relation_preview_type"] = "story"
				}
			default:
			}
		}

		cm.Parts = append(cm.Parts, &bridgev2.ConvertedMessagePart{
			Type:    event.EventMessage,
			Content: content,
			Extra:   extra,
			// These duplicate information about people joining and leaving a room,
			// which would generally be rendered already by a Matrix client. There may
			// be other "admin" messages that are important, but there is no structured
			// data from Meta about what kind of message it is, so we can't really tell.
			// Drop them all for now.
			DontBridge: msg.IsAdminMessage,
		})
	}
	if len(cm.Parts) == 0 {
		cm.Parts = append(cm.Parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    "Unsupported message",
			},
			Extra: map[string]any{
				"fi.mau.unsupported": true,
			},
			DontBridge: msg.IsAdminMessage,
		})
	}
	if msg.ReplySourceId != "" {
		cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: metaid.MakeFBMessageID(msg.ReplySourceId)}
		if msg.IsSubthreadStart {
			cm.ThreadRoot = &cm.ReplyTo.MessageID
			cm.ReplyTo = nil
		}
	}
	if msg.ThreadID != "" {
		cm.ThreadRoot = ptr.Ptr(metaid.MakeFBMessageID(msg.ThreadID))
	}

	for i, part := range cm.Parts {
		if part.DBMetadata == nil {
			part.DBMetadata = &metaid.MessageMetadata{}
		}
		part.DBMetadata.(*metaid.MessageMetadata).FBThreadKey = msg.ThreadKey
		// If part ID is already assigned, use the one that is given, as some code paths
		// above generate message fragments with specific part IDs so that media can refer
		// to those part IDs. Otherwise, assign a sequential integer. It is okay to my
		// knowledge for two different schemas to co-exist in the same message for part IDs,
		// as long as they are all mutually unique.
		if part.ID == "" {
			part.ID = metaid.MakeMessagePartID(i)
		}
		_, hasExternalURL := part.Extra["external_url"]
		unsupported, _ := part.Extra["fi.mau.unsupported"].(bool)
		if unsupported && !hasExternalURL {
			var threadURL, protocolName string
			if client.GetPlatform().IsInstagram() {
				threadURL = fmt.Sprintf("https://www.instagram.com/direct/t/%s/", portal.ID)
				protocolName = "Instagram"
			} else if client.GetPlatform().IsViaFacebook() {
				threadURL = fmt.Sprintf("https://www.facebook.com/messages/t/%d/", msg.ThreadKey)
				protocolName = "Facebook"
			} else if client.GetPlatform().IsViaMessenger() {
				threadURL = fmt.Sprintf("https://www.messenger.com/t/%d/", msg.ThreadKey)
				protocolName = "Messenger"
			}
			if threadURL != "" {
				part.Content.Body = fmt.Sprintf("%s\n\nOpen in %s: %s", part.Content.Body, protocolName, threadURL)
				part.Content.FormattedBody = fmt.Sprintf("%s<br><br><a href=\"%s\">Click here to open in %s</a>", part.Content.FormattedBody, threadURL, protocolName)
			}
		}
		if part.Content.Mentions == nil {
			part.Content.Mentions = &event.Mentions{}
		}
	}

	if cm.MergeCaption() {
		// The MergeCaption method only does something if there are exactly two
		// parts in the message, and we don't add text parts to the "important"
		// slice, so we are safe to assume that if it returns true, then there is
		// exactly one item in the slice and it is the media part ID.
		cm.Parts[0].ID = importantPartIDs[0]
	}
	if len(urlPreviews) > 0 {
		mc.reuploadURLPreviewImages(ctx, cm.Parts[len(cm.Parts)-1], urlPreviews)
	}
	return cm, nil
}

func errorToNotice(err error, attachmentContainerType string) *bridgev2.ConvertedMessagePart {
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
		Extra: map[string]any{
			"fi.mau.unsupported": true,
		},
	}
}

func selectAttachmentURL(
	attType table.AttachmentType,
	playableURL, playableMime string, playableExp int64,
	previewURL, previewLargeURL, previewMime string, previewW, previewH, previewExp int64,
) (string, string, int64, int64, int64) {
	if mediadl.IsValidHTTPURL(playableURL) {
		return playableURL, playableMime, 0, 0, playableExp
	}
	if mediadl.AllowsPreviewFallback(attType) {
		if url := mediadl.FirstValidHTTPURL(previewURL, previewLargeURL); url != "" {
			return url, previewMime, previewW, previewH, previewExp
		}
	}
	if playableURL != "" || !mediadl.AllowsPreviewFallback(attType) {
		return playableURL, playableMime, 0, 0, playableExp
	}
	return cmp.Or(previewURL, previewLargeURL), previewMime, previewW, previewH, previewExp
}

func (mc *MessageConverter) blobAttachmentToMatrix(ctx context.Context, att *table.LSInsertBlobAttachment, partIndex int) *bridgev2.ConvertedMessagePart {
	playableMime := cmp.Or(att.PlayableUrlMimeType, att.AttachmentMimeType)
	url, mime, width, height, expiresAt := selectAttachmentURL(
		att.AttachmentType,
		att.PlayableUrl, playableMime, att.PlayableUrlExpirationTimestampMs,
		att.PreviewUrl, att.PreviewUrlLarge, att.PreviewUrlMimeType, att.PreviewWidth, att.PreviewHeight, att.PreviewUrlExpirationTimestampMs,
	)
	duration := att.PlayableDurationMs

	refreshMeta := &mediadl.MediaRefreshMeta{
		ExpiresAt:      jsontime.UMInt(expiresAt),
		AttachmentFBID: att.AttachmentFbid,
		PartIndex:      partIndex,
	}

	converted, err := mc.reuploadAttachment(
		ctx, att.AttachmentType, url, att.Filename, mime, int(att.Filesize), int(width), int(height), int(duration),
		refreshMeta,
	)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer blob media")
		return errorToNotice(err, "blob")
	}
	return converted
}

func appName(ctx context.Context) string {
	if ctx.Value(mediadl.ContextKeyFBClient).(*messagix.Client).GetPlatform().IsInstagram() {
		return "Instagram app"
	}
	return "Messenger app"
}

func (mc *MessageConverter) makeViewOnceError(ctx context.Context, mediaType, viewed string) *bridgev2.ConvertedMessagePart {
	body := fmt.Sprintf("This %s can only be %s once. Use the %s to view.", mediaType, viewed, appName(ctx))
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgNotice,
			Body:    body,
		},
	}
}

func (mc *MessageConverter) legacyAttachmentToMatrix(ctx context.Context, att *table.LSInsertAttachment, partIndex int) *bridgev2.ConvertedMessagePart {
	if mc.DisableViewOnce && (att.EphemeralMediaViewMode == table.EphemeralMediaViewOnce || att.EphemeralMediaViewMode == table.EphemeralMediaReplayable) {
		mediaType := "photo"
		viewed := "viewed"
		if att.EphemeralMediaViewMode == table.EphemeralMediaReplayable {
			viewed = "replayed"
		}
		if att.AttachmentType == table.AttachmentTypeEphemeralVideo {
			mediaType = "video"
		}
		return mc.makeViewOnceError(ctx, mediaType, viewed)
	}
	playableMime := cmp.Or(att.PlayableUrlMimeType, att.AttachmentMimeType)
	url, mime, width, height, expiresAt := selectAttachmentURL(
		att.AttachmentType,
		att.PlayableUrl, playableMime, att.PlayableUrlExpirationTimestampMs,
		att.PreviewUrl, "", att.PreviewUrlMimeType, att.PreviewWidth, att.PreviewHeight, att.PreviewUrlExpirationTimestampMs,
	)
	duration := att.PlayableDurationMs

	refreshMeta := &mediadl.MediaRefreshMeta{
		ExpiresAt:      jsontime.UMInt(expiresAt),
		AttachmentFBID: att.AttachmentFbid,
		PartIndex:      partIndex,
	}

	converted, err := mc.reuploadAttachment(
		ctx, att.AttachmentType, url, att.Filename, mime, int(att.Filesize), int(width), int(height), int(duration),
		refreshMeta,
	)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer media")
		return errorToNotice(err, "generic")
	}
	return converted
}

// All stickers are rendered in the Messenger web client as 96x96
// pixels no matter what. For example you'll have a 240x240 pixel
// sticker image, and the PreviewWidth attribute says it's 128x128,
// nonetheless it's displayed at 96x96 like everything else.
const stickerSize = 96

func (mc *MessageConverter) stickerToMatrix(ctx context.Context, att *table.LSInsertStickerAttachment) *bridgev2.ConvertedMessagePart {
	url, mime, _, _, _ := selectAttachmentURL(
		table.AttachmentTypeSticker,
		att.PlayableUrl, att.PlayableUrlMimeType, 0,
		att.PreviewUrl, "", att.PreviewUrlMimeType, 0, 0, 0,
	)
	// Stickers don't typically expire, so no refresh metadata needed
	converted, err := mc.reuploadAttachment(
		ctx, table.AttachmentTypeSticker, url, att.AccessibilitySummaryText, mime, 0, stickerSize, stickerSize, 0,
		nil,
	)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer sticker media")
		return errorToNotice(err, "sticker")
	}
	return converted
}

func (mc *MessageConverter) xmaLocationToMatrix(ctx context.Context, att *table.WrappedXMA) *bridgev2.ConvertedMessagePart {
	if att.CTA.NativeUrl == "" {
		// This happens for live locations
		// TODO figure out how to support them properly
		return &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgNotice,
				Body:    fmt.Sprintf("%s\n%s", att.TitleText, att.SubtitleText),
			},
		}
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgLocation,
			GeoURI:  fmt.Sprintf("geo:%s", att.CTA.NativeUrl),
			Body:    fmt.Sprintf("%s\n%s", att.TitleText, att.SubtitleText),
		},
	}
}

func removeLPHP(addr string) string {
	parsed, _ := url.Parse(addr)
	if parsed != nil && parsed.Path == "/l.php" {
		return parsed.Query().Get("u")
	}
	return addr
}

func addExternalURLCaption(content *event.MessageEventContent, externalURL string) {
	if content.FileName == "" {
		content.FileName = content.Body
		content.Body = externalURL
		content.Format = event.FormatHTML
		content.FormattedBody = fmt.Sprintf(`<a href="%s">%s</a>`, externalURL, externalURL)
	} else {
		content.EnsureHasHTML()
		content.Body = fmt.Sprintf("%s\n\n%s", content.Body, externalURL)
		content.FormattedBody = fmt.Sprintf(`%s<br><br><a href="%s">%s</a>`, content.FormattedBody, externalURL, externalURL)
	}
}

func urlPreviewToBeeper(att *table.WrappedXMA) *event.BeeperLinkPreview {
	return &event.BeeperLinkPreview{
		LinkPreview: event.LinkPreview{
			CanonicalURL: removeLPHP(att.CTA.ActionUrl),
			Title:        att.TitleText,
			Description:  att.SubtitleText,
		},
	}
}

func (mc *MessageConverter) reuploadURLPreviewImages(ctx context.Context, part *bridgev2.ConvertedMessagePart, urlPreviews []*table.WrappedXMA) {
	previews := part.Content.BeeperLinkPreviews[len(part.Content.BeeperLinkPreviews)-len(urlPreviews):]
	meta := part.DBMetadata.(*metaid.MessageMetadata)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPartID, part.ID)
	for i, att := range urlPreviews {
		previewURL := mediadl.FirstValidHTTPURL(att.PreviewUrl, att.PreviewUrlLarge)
		if previewURL == "" {
			continue
		}
		ctx := context.WithValue(ctx, mediadl.ContextKeyLinkPreviewIndex, i)
		converted, err := mc.reuploadAttachment(
			ctx, att.AttachmentType, previewURL, "preview", att.PreviewUrlMimeType, 0, int(att.PreviewWidth), int(att.PreviewHeight), 0,
			nil,
		)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to reupload URL preview image")
			continue
		}
		previews[i].ImageEncryption = converted.Content.File
		previews[i].ImageURL = converted.Content.URL
		previews[i].ImageWidth = event.IntOrString(converted.Content.Info.Width)
		previews[i].ImageHeight = event.IntOrString(converted.Content.Info.Height)
		previews[i].ImageSize = event.IntOrString(converted.Content.Info.Size)
		if dmm := converted.DBMetadata.(*metaid.MessageMetadata).DirectMediaMeta; dmm != nil {
			if meta.LinkPreviewMediaMeta == nil {
				meta.LinkPreviewMediaMeta = make([]json.RawMessage, len(urlPreviews))
			}
			meta.LinkPreviewMediaMeta[i] = dmm
		}
	}
}

func (mc *MessageConverter) xmaAttachmentToMatrix(ctx context.Context, att *table.WrappedXMA) []*bridgev2.ConvertedMessagePart {
	if att.CTA != nil && att.CTA.Type_ == "xma_live_location_sharing" {
		return []*bridgev2.ConvertedMessagePart{mc.xmaLocationToMatrix(ctx, att)}
	}
	if isXMACallLog(att) {
		return []*bridgev2.ConvertedMessagePart{xmaCallLogToMatrix(att)}
	}
	url, mime, width, height, expiresAt := selectAttachmentURL(
		att.AttachmentType,
		att.PlayableUrl, att.PlayableUrlMimeType, att.PlayableUrlExpirationTimestampMs,
		att.PreviewUrl, att.PreviewUrlLarge, att.PreviewUrlMimeType, att.PreviewWidth, att.PreviewHeight, att.PreviewUrlExpirationTimestampMs,
	)
	if !mediadl.IsValidHTTPURL(url) && att.TitleText == "" {
		if att.XmaDataclass != "" {
			if parts := mc.xmaBloksTemplatesToMatrix(ctx, att.AttachmentFbid, att.XmaDataclass); len(parts) > 0 {
				return parts
			}
		}
		if len(att.Items) > 0 {
			var ctaURL string
			if att.CTA != nil && len(att.Items) == 1 {
				ctaURL = att.CTA.ActionUrl
			}
			if parts := mc.xmaItemsToMatrix(ctx, att.Items, ctaURL); len(parts) > 0 {
				return parts
			}
		}
	}
	// Slightly hacky hack to make reuploadAttachment add gif metadata if the shouldAutoplayVideo flag is set.
	// No idea why Instagram has two different ways of flagging gifs.
	if att.ShouldAutoplayVideo {
		att.AttachmentType = table.AttachmentTypeAnimatedImage
	}
	converted, err := mc.reuploadAttachment(
		ctx, att.AttachmentType, url, att.Filename, mime, int(att.Filesize), int(width), int(height), 0,
		&mediadl.MediaRefreshMeta{
			ExpiresAt:      jsontime.UMInt(expiresAt),
			AttachmentFBID: att.AttachmentFbid,
		},
	)
	noURL := errors.Is(err, mediadl.ErrURLNotFound) || errors.Is(err, mediadl.ErrInvalidURL)
	if noURL && att.TitleText != "" {
		return []*bridgev2.ConvertedMessagePart{{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgText,
				Body:    att.TitleText,
			},
		}}
	}
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer XMA media")
		converted = errorToNotice(err, "XMA")
	}
	_, hasExternalURL := converted.Extra["external_url"]
	if !hasExternalURL && att.CTA != nil && att.CTA.ActionUrl != "" {
		externalURL := removeLPHP(att.CTA.ActionUrl)
		converted.Extra["external_url"] = externalURL
		addExternalURLCaption(converted.Content, externalURL)
	}
	parts := []*bridgev2.ConvertedMessagePart{converted}
	if att.TitleText != "" || att.CaptionBodyText != "" {
		converted.Extra["com.beeper.meta.full_post_title"] = att.TitleText
		converted.Extra["com.beeper.meta.caption_body_text"] = att.CaptionBodyText
	}
	return parts
}

type xmaCustomTemplateData struct {
	Payload string `json:"payload"`
}

// xmaTemplateDataclass is the content of an XMA dataclass: XMSGXmaSingleContent has one
// custom_template_data, XMSGXmaMultiContent has a list of items that each have one.
type xmaTemplateDataclass struct {
	Content struct {
		CustomTemplateData *xmaCustomTemplateData `json:"custom_template_data"`
		List               []struct {
			CustomTemplateData *xmaCustomTemplateData `json:"custom_template_data"`
		} `json:"list"`
	} `json:"content"`
}

func findBloksCall(node *bloks.BloksScriptNode, scripts map[bloks.BloksScriptID]bloks.BloksTreeScript, fn bloks.BloksFunctionID, visited map[bloks.BloksScriptID]struct{}) *bloks.BloksScriptFuncall {
	if node == nil {
		return nil
	}
	call, ok := node.Content.(*bloks.BloksScriptFuncall)
	if !ok {
		return nil
	} else if call.Function == fn {
		return call
	}
	if call.Function == "bk.action.bloks.GetScript" && len(call.Args) > 0 {
		if lit, ok := call.Args[0].Content.(*bloks.BloksScriptLiteral); ok {
			id, _ := lit.Value().(string)
			script, ok := scripts[bloks.BloksScriptID(id)]
			if _, seen := visited[bloks.BloksScriptID(id)]; ok && !seen {
				visited[bloks.BloksScriptID(id)] = struct{}{}
				if found := findBloksCall(&script.AST, scripts, fn, visited); found != nil {
					return found
				}
			}
		}
	}
	for idx := range call.Args {
		if found := findBloksCall(&call.Args[idx], scripts, fn, visited); found != nil {
			return found
		}
	}
	return nil
}

func findBloksOnClick(comp *bloks.BloksTreeComponent, scripts map[bloks.BloksScriptID]bloks.BloksTreeScript, fn bloks.BloksFunctionID) *bloks.BloksScriptFuncall {
	handlers := []*bloks.BloksTreeScript{comp.GetScript("on_click")}
	for _, ext := range comp.GetChildren("extensions") {
		handlers = append(handlers, ext.GetScript("on_touch_up"))
	}
	for _, handler := range handlers {
		if handler == nil {
			continue
		} else if call := findBloksCall(&handler.AST, scripts, fn, map[bloks.BloksScriptID]struct{}{}); call != nil {
			return call
		}
	}
	return nil
}

func xmaBloksTemplates(dataclass string) []*xmaCustomTemplateData {
	var dc xmaTemplateDataclass
	if err := json.Unmarshal([]byte(dataclass), &dc); err != nil {
		return nil
	}
	templates := []*xmaCustomTemplateData{dc.Content.CustomTemplateData}
	for _, item := range dc.Content.List {
		templates = append(templates, item.CustomTemplateData)
	}
	return templates
}

func bloksTemplateImageURL(bundle *bloks.BloksBundle) string {
	return bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Image"
	}).GetAttribute("url")
}

// XMABloksTemplateImageURLs returns the image URL of each template in an XMA dataclass,
// keyed by the template index used in MediaRefreshMeta.TemplateIndex.
func XMABloksTemplateImageURLs(dataclass string) map[int]string {
	urls := make(map[int]string)
	for i, template := range xmaBloksTemplates(dataclass) {
		if template == nil {
			continue
		}
		var bundle bloks.BloksBundle
		if json.Unmarshal([]byte(template.Payload), &bundle) != nil {
			continue
		}
		if imageURL := bloksTemplateImageURL(&bundle); imageURL != "" {
			urls[i] = imageURL
		}
	}
	return urls
}

func (mc *MessageConverter) xmaBloksTemplatesToMatrix(ctx context.Context, attachmentFBID, dataclass string) []*bridgev2.ConvertedMessagePart {
	basePartID, _ := ctx.Value(mediadl.ContextKeyPartID).(networkid.PartID)
	var parts []*bridgev2.ConvertedMessagePart
	mediaParts := 0
	for i, template := range xmaBloksTemplates(dataclass) {
		if template == nil {
			continue
		}
		itemCtx := ctx
		if mediaParts > 0 && basePartID != "" {
			itemCtx = context.WithValue(ctx, mediadl.ContextKeyPartID, networkid.PartID(fmt.Sprintf("%s_%d", basePartID, mediaParts)))
		}
		refreshMeta := &mediadl.MediaRefreshMeta{AttachmentFBID: attachmentFBID, TemplateIndex: ptr.Ptr(i)}
		if part := mc.xmaBloksTemplateToMatrix(itemCtx, template.Payload, refreshMeta); part != nil {
			parts = append(parts, part)
			if isMediaPart(part) {
				mediaParts++
			}
		}
	}
	return parts
}

func isMediaPart(part *bridgev2.ConvertedMessagePart) bool {
	return part.Content.URL != "" || part.Content.File != nil
}

func (mc *MessageConverter) xmaBloksTemplateToMatrix(ctx context.Context, payload string, refreshMeta *mediadl.MediaRefreshMeta) *bridgev2.ConvertedMessagePart {
	var bundle bloks.BloksBundle
	if err := json.Unmarshal([]byte(payload), &bundle); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to parse XMA Bloks template")
		return nil
	}
	var lines, buttons []string
	texts := bundle.FindDescendants(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Text"
	})
	boundTexts := bloksOnBindTexts(ctx, &bundle, texts)
	for _, text := range texts {
		str := text.GetAttribute("text")
		if str == "" {
			str = boundTexts[text]
		}
		if str == "" {
			continue
		}
		isButton := text.FindAncestor(func(comp *bloks.BloksTreeComponent) bool {
			return findBloksOnClick(comp, bundle.Layout.Payload.Scripts, "bk.action.xs.SendTextMessageCTA") != nil
		}) != nil
		if isButton {
			buttons = append(buttons, fmt.Sprintf("<%s>", str))
		} else {
			lines = append(lines, str)
		}
	}
	if len(lines) == 0 && len(buttons) == 0 {
		return nil
	}
	var externalURL string
	bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		if call := findBloksOnClick(comp, bundle.Layout.Payload.Scripts, "bk.action.navigation.OpenUrlV2"); call != nil && len(call.Args) > 0 {
			if lit, ok := call.Args[0].Content.(*bloks.BloksScriptLiteral); ok {
				externalURL, _ = lit.Value().(string)
			}
		}
		return externalURL != ""
	})
	var imageURL string
	if u := bloksTemplateImageURL(&bundle); mediadl.IsValidHTTPURL(u) {
		imageURL = u
	}
	image := xmaCardImage{URL: imageURL, RefreshMeta: refreshMeta}
	return mc.xmaCardToMatrix(ctx, lines, buttons, externalURL, image)
}

func bloksOnBindTexts(ctx context.Context, bundle *bloks.BloksBundle, texts []*bloks.BloksTreeComponent) map[*bloks.BloksTreeComponent]string {
	var pending []*bloks.BloksTreeComponent
	for _, text := range texts {
		if text.GetAttribute("text") == "" && text.Attributes["on_bind"] != nil {
			pending = append(pending, text)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	result := make(chan map[*bloks.BloksTreeComponent]string, 1)
	go func() {
		out := make(map[*bloks.BloksTreeComponent]string)
		defer func() {
			recover()
			result <- out
		}()
		interp, err := bloks.NewInterpreter(ctx, bundle, &bloks.InterpBridge{}, nil, true)
		if err != nil {
			return
		}
		for _, text := range pending {
			if str := evalBloksOnBind(ctx, interp, text); str != "" {
				out[text] = str
			}
		}
	}()
	select {
	case out := <-result:
		return out
	case <-ctx.Done():
		return nil
	}
}

func evalBloksOnBind(ctx context.Context, interp *bloks.Interpreter, text *bloks.BloksTreeComponent) string {
	var scripts []*bloks.BloksTreeScript
	switch content := text.Attributes["on_bind"].BloksTreeNodeContent.(type) {
	case *bloks.BloksTreeScript:
		scripts = append(scripts, content)
	case *bloks.BloksTreeScriptSet:
		for _, script := range content.Scripts {
			script := script
			scripts = append(scripts, &script)
		}
	}
	bindCtx := bloks.InterpBindThis(ctx, text)
	for _, script := range scripts {
		lit, err := interp.Evaluate(bindCtx, &script.AST)
		if err != nil || lit == nil {
			continue
		}
		if str, ok := lit.Value().(string); ok && str != "" {
			return str
		}
	}
	return ""
}

type xmaCardImage struct {
	URL            string
	MimeType       string
	Width, Height  int
	AttachmentType table.AttachmentType
	RefreshMeta    *mediadl.MediaRefreshMeta
}

func (mc *MessageConverter) xmaCardToMatrix(ctx context.Context, lines, buttons []string, externalURL string, image xmaCardImage) *bridgev2.ConvertedMessagePart {
	body := strings.Join(lines, "\n")
	if len(buttons) > 0 {
		body = strings.TrimSpace(fmt.Sprintf("%s\n\n%s\nUse the %s to click buttons", body, strings.Join(buttons, " - "), appName(ctx)))
	}
	var converted *bridgev2.ConvertedMessagePart
	if image.URL != "" {
		var err error
		converted, err = mc.reuploadAttachment(
			ctx, cmp.Or(image.AttachmentType, table.AttachmentTypeImage), image.URL, "", image.MimeType, 0, image.Width, image.Height, 0, image.RefreshMeta,
		)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer XMA template image")
		} else if body != "" {
			converted.Content.FileName = converted.Content.Body
			converted.Content.Body = body
		}
	}
	if converted == nil {
		converted = &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgText,
				Body:    body,
			},
			Extra: map[string]any{},
		}
		if externalURL != "" {
			converted.Extra["external_url"] = externalURL
			converted.Content.Body = fmt.Sprintf("%s\n\n%s", body, externalURL)
		}
	} else if externalURL != "" {
		converted.Extra["external_url"] = externalURL
		addExternalURLCaption(converted.Content, externalURL)
	}
	return converted
}

func (mc *MessageConverter) xmaItemsToMatrix(ctx context.Context, items []*table.LSInsertAttachmentItem, ctaURL string) []*bridgev2.ConvertedMessagePart {
	basePartID, _ := ctx.Value(mediadl.ContextKeyPartID).(networkid.PartID)
	var parts []*bridgev2.ConvertedMessagePart
	mediaParts := 0
	for _, item := range items {
		var lines, buttons []string
		for _, text := range []string{item.TitleText, item.SubtitleText} {
			if text != "" {
				lines = append(lines, text)
			}
		}
		for _, title := range []string{item.Cta1Title, item.Cta2Title, item.Cta3Title} {
			if title != "" {
				buttons = append(buttons, fmt.Sprintf("<%s>", title))
			}
		}
		var image xmaCardImage
		switch {
		case mediadl.IsValidHTTPURL(item.PreviewUrl):
			image = xmaCardImage{
				URL:      item.PreviewUrl,
				MimeType: item.PreviewUrlMimeType,
				Width:    int(item.PreviewWidth),
				Height:   int(item.PreviewHeight),
				RefreshMeta: &mediadl.MediaRefreshMeta{
					ExpiresAt:      jsontime.UMInt(item.PreviewUrlExpirationTimestampMs),
					AttachmentFBID: item.AttachmentFbid,
					ItemIndex:      ptr.Ptr(int(item.AttachmentIndex)),
				},
			}
		case mediadl.IsValidHTTPURL(item.PreviewUrlLarge):
			image = xmaCardImage{
				URL:      item.PreviewUrlLarge,
				MimeType: item.PreviewUrlMimeType,
				Width:    int(item.PreviewWidth),
				Height:   int(item.PreviewHeight),
				RefreshMeta: &mediadl.MediaRefreshMeta{
					ExpiresAt:      jsontime.UMInt(item.PreviewUrlExpirationTimestampMs),
					AttachmentFBID: item.AttachmentFbid,
					ItemIndex:      ptr.Ptr(int(item.AttachmentIndex)),
				},
			}
		case mediadl.IsValidHTTPURL(item.ImageUrl):
			image = xmaCardImage{
				URL: item.ImageUrl,
				RefreshMeta: &mediadl.MediaRefreshMeta{
					AttachmentFBID: item.AttachmentFbid,
					ItemIndex:      ptr.Ptr(int(item.AttachmentIndex)),
				},
			}
		case mediadl.IsValidHTTPURL(item.PlayableUrl):
			image = xmaCardImage{
				URL:            item.PlayableUrl,
				MimeType:       item.PlayableUrlMimeType,
				AttachmentType: table.AttachmentTypeFile,
				RefreshMeta: &mediadl.MediaRefreshMeta{
					ExpiresAt:      jsontime.UMInt(item.PlayableUrlExpirationTimestampMs),
					AttachmentFBID: item.AttachmentFbid,
					ItemIndex:      ptr.Ptr(int(item.AttachmentIndex)),
				},
			}
		}
		if len(lines) == 0 && len(buttons) == 0 && image.URL == "" && item.DefaultCtaTitle != "" {
			lines = append(lines, item.DefaultCtaTitle)
		}
		if len(lines) == 0 && len(buttons) == 0 && image.URL == "" {
			continue
		}
		itemCtx := ctx
		if mediaParts > 0 && basePartID != "" {
			itemCtx = context.WithValue(ctx, mediadl.ContextKeyPartID, networkid.PartID(fmt.Sprintf("%s_%d", basePartID, mediaParts)))
		}
		externalURL := removeLPHP(cmp.Or(item.DefaultActionUrl, ctaURL))
		if !strings.HasPrefix(externalURL, "https://") && !strings.HasPrefix(externalURL, "http://") {
			externalURL = ""
		}
		part := mc.xmaCardToMatrix(itemCtx, lines, buttons, externalURL, image)
		if !isMediaPart(part) && len(lines) == 0 && len(buttons) == 0 {
			continue
		}
		parts = append(parts, part)
		if isMediaPart(part) {
			mediaParts++
		}
	}
	return parts
}

func (mc *MessageConverter) reuploadAttachment(
	ctx context.Context, attachmentType table.AttachmentType,
	url, fileName, mimeType string,
	fileSize, width, height, duration int,
	refreshMeta *mediadl.MediaRefreshMeta,
) (*bridgev2.ConvertedMessagePart, error) {
	return mediadl.ReuploadFileToMatrix(ctx, mediadl.ReuploadParams{
		AttachmentType: attachmentType,
		URL:            url,
		FileName:       fileName,
		MimeType:       mimeType,
		FileSize:       fileSize,
		Width:          width,
		Height:         height,
		Duration:       duration,
		RefreshMeta:    refreshMeta,
		DirectMedia:    mc.DirectMedia,
		MaxFileSize:    mc.MaxFileSize,
	})
}

func xmaCallLogToMatrix(att *table.WrappedXMA) *bridgev2.ConvertedMessagePart {
	return CallLogToMatrix(att.TitleText, strings.Contains(att.CTA.Type_, "video"), strings.Contains(att.CTA.Type_, "_missed_"))
}

func CallLogToMatrix(body string, video, missed bool) *bridgev2.ConvertedMessagePart {
	callType := event.BeeperActionMessageCallTypeVoice
	if video {
		callType = event.BeeperActionMessageCallTypeVideo
	}
	if body == "" {
		body = "Audio call"
		if video {
			body = "Video call"
		}
		if missed {
			body = "Missed " + strings.ToLower(body)
		}
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgText,
			Body:    body,
			BeeperActionMessage: &event.BeeperActionMessage{
				Type:     event.BeeperActionMessageCall,
				CallType: callType,
			},
		},
	}
}

func isXMACallLog(att *table.WrappedXMA) bool {
	return att.CTA != nil && strings.HasPrefix(att.CTA.Type_, "xma_rtc_")
}
