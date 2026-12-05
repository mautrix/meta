package messagix

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	"github.com/tidwall/gjson"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

func parseOpenIgnitionDelta(ctx context.Context, data []byte) (int64, *table.LSTable, error) {
	var wrapper struct {
		Data struct {
			Payloads []json.RawMessage `json:"mi_realtime_messaging_payloads"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return 0, nil, err
	}
	log := zerolog.Ctx(ctx)
	tbl := &table.LSTable{}
	var seqID int64
	for _, raw := range wrapper.Data.Payloads {
		var delta slidetypes.Delta
		if err := json.Unmarshal(raw, &delta); err != nil {
			log.Warn().Err(err).Str("type_name", gjson.GetBytes(raw, "__typename").Str).Msg("Failed to parse open ignition payload")
			continue
		}
		seqID = max(seqID, delta.UQSeqID)
		if handled, err := addOpenDelta(tbl, &delta); err != nil {
			log.Warn().Err(err).Str("type_name", delta.TypeName).Int64("seq_id", delta.UQSeqID).Msg("Failed to convert open ignition payload")
		} else if !handled {
			log.Debug().Str("type_name", delta.TypeName).Int64("seq_id", delta.UQSeqID).Msg("Ignoring open ignition payload")
		}
	}
	return seqID, tbl, nil
}

func addOpenDelta(tbl *table.LSTable, delta *slidetypes.Delta) (bool, error) {
	threadKey := int64(delta.ThreadKey)
	switch evt := delta.Data.(type) {
	case *slidetypes.NewMessageEvent:
		return true, addOpenNewMessage(tbl, delta, evt)
	case *slidetypes.EditMessageEvent:
		tbl.LSEditMessage = append(tbl.LSEditMessage, &table.LSEditMessage{
			MessageID: evt.MessageID,
			Text:      evt.TextBody,
			EditCount: evt.EditCount,
		})
	case *slidetypes.DeleteMessageEvent:
		tbl.LSDeleteThenInsertMessage = append(tbl.LSDeleteThenInsertMessage, &table.LSDeleteThenInsertMessage{
			ThreadKey: threadKey,
			MessageId: cmp.Or(evt.RecallMessageID, evt.MessageID),
			IsUnsent:  true,
		})
	case *slidetypes.CreateReactionEvent:
		if evt.Reaction.AttachmentFBID != "" {
			return false, nil
		}
		tbl.LSUpsertReaction = append(tbl.LSUpsertReaction, &table.LSUpsertReaction{
			ThreadKey:   threadKey,
			TimestampMs: evt.Reaction.ReactionTimestampMS.UnixMilli(),
			MessageId:   evt.MessageID,
			ActorId:     evt.Reaction.SenderFBID,
			Reaction:    evt.Reaction.Reaction,
		})
	case *slidetypes.DeleteReactionEvent:
		if evt.AttachmentFBID != "" {
			return false, nil
		}
		tbl.LSDeleteReaction = append(tbl.LSDeleteReaction, &table.LSDeleteReaction{
			ThreadKey: threadKey,
			MessageId: evt.MessageID,
			ActorId:   cmp.Or(int64(evt.ActorFBID), evt.Reaction.SenderFBID),
		})
	case *slidetypes.ReadReceiptEvent:
		tbl.LSUpdateReadReceipt = append(tbl.LSUpdateReadReceipt, &table.LSUpdateReadReceipt{
			ThreadKey:                threadKey,
			ContactId:                evt.ReadReceipt.ParticipantFBID,
			ReadWatermarkTimestampMs: evt.ReadReceipt.WatermarkTimestampMS.UnixMilli(),
			ReadActionTimestampMs:    evt.ReadReceipt.ReadActionTimestampMS.UnixMilli(),
		})
	case *slidetypes.MarkReadEvent:
		tbl.LSMarkThreadReadV2 = append(tbl.LSMarkThreadReadV2, &table.LSMarkThreadReadV2{
			ThreadKey:                    threadKey,
			LastReadWatermarkTimestampMs: evt.ReadTimestampMS.UnixMilli(),
		})
	default:
		return false, nil
	}
	return true, nil
}

func addOpenNewMessage(tbl *table.LSTable, delta *slidetypes.Delta, evt *slidetypes.NewMessageEvent) error {
	msg := evt.Message
	if msg == nil || msg.MessageID == "" {
		return fmt.Errorf("new message payload has no message")
	}
	threadKey := int64(delta.ThreadKey)
	vte := &table.LSVerifyThreadExists{
		ThreadKey:  threadKey,
		ThreadType: table.ONE_TO_ONE,
		FolderName: "inbox",
		SyncGroup:  1,
	}
	if delta.ThreadIGID == strconv.FormatInt(threadKey, 10) {
		vte.ThreadType = table.GROUP_THREAD
	}
	if evt.BumpThread != nil {
		vte.ParentThreadKey = int64(evt.BumpThread.ParentThreadKey)
	}
	for _, list := range evt.ThreadListsByFolder {
		if list.Folder.SystemFolder == "PENDING" {
			vte.FolderName = "pending"
			vte.ParentThreadKey = -1
		}
	}
	tbl.LSVerifyThreadExists = append(tbl.LSVerifyThreadExists, vte)

	row := &table.LSInsertMessage{
		Text:               gjson.GetBytes(delta.Raw, "message.content.text_body").Str,
		ThreadKey:          threadKey,
		TimestampMs:        msg.TimestampMS.UnixMilli(),
		MessageId:          msg.MessageID,
		OfflineThreadingId: msg.OfflineThreadingID,
		SenderId:           msg.SenderFBID,
		ReplySourceId:      msg.RepliedToMessageID,
		ReplySnippet:       msg.ReplySnippet,
	}
	if mentions := socket.Mentions(msg.Mentions.ToSocket()).ToData(); mentions != nil {
		row.MentionIds = mentions.MentionIDs
		row.MentionOffsets = mentions.MentionOffsets
		row.MentionLengths = mentions.MentionLengths
		row.MentionTypes = mentions.MentionTypes
	}
	tbl.LSInsertMessage = append(tbl.LSInsertMessage, row)

	switch content := msg.Content.Content.(type) {
	case *slidetypes.MessageContentImage:
		addOpenBlobs(tbl, row, content.Images, table.AttachmentTypeImage)
	case *slidetypes.MessageContentVideo:
		addOpenBlobs(tbl, row, content.Videos, table.AttachmentTypeVideo)
	case *slidetypes.MessageContentAudio:
		addOpenBlobs(tbl, row, content.Audios, table.AttachmentTypeAudio)
	case *slidetypes.MessageContentFile:
		addOpenBlobs(tbl, row, content.Files, table.AttachmentTypeFile)
	case *slidetypes.MessageContentMultiMedia:
		for i, att := range content.OrderedImagesVideos {
			attType := table.AttachmentTypeImage
			if att.Typename == "MessageVideoAttachment" {
				attType = table.AttachmentTypeVideo
			}
			tbl.LSInsertBlobAttachment = append(tbl.LSInsertBlobAttachment, openBlobRow(row, att, attType, i))
		}
	case *slidetypes.MessageContentAnimatedMedia:
		for i, gif := range content.AnimatedMedia {
			tbl.LSInsertBlobAttachment = append(tbl.LSInsertBlobAttachment, &table.LSInsertBlobAttachment{
				Filename:            "gif-" + gif.AttachmentFBID,
				HasMedia:            true,
				PlayableUrl:         gif.AttachmentMP4URL,
				PlayableUrlMimeType: "video/mp4",
				PreviewUrl:          gif.AttachmentWebpURL,
				PreviewUrlMimeType:  "image/webp",
				PreviewWidth:        int64(gif.PreviewWidth),
				PreviewHeight:       int64(gif.PreviewHeight),
				AttachmentIndex:     int64(i),
				ThreadKey:           threadKey,
				AttachmentType:      table.AttachmentTypeAnimatedImage,
				TimestampMs:         row.TimestampMs,
				MessageId:           row.MessageId,
				AttachmentFbid:      gif.AttachmentFBID,
				TitleText:           gif.TitleText,
			})
		}
	case *slidetypes.MessageContentSticker:
		if content.StickerFBID != "" {
			row.StickerId, _ = strconv.ParseInt(content.StickerFBID, 10, 64)
			tbl.LSInsertStickerAttachment = append(tbl.LSInsertStickerAttachment, &table.LSInsertStickerAttachment{
				PlayableUrl:              content.AnimatedURL,
				PlayableUrlMimeType:      "image/webp",
				PreviewUrl:               content.PreviewURL,
				PreviewUrlMimeType:       "image/png",
				PreviewWidth:             int64(content.PreviewWidth),
				PreviewHeight:            int64(content.PreviewHeight),
				AccessibilitySummaryText: content.AltText,
				ThreadKey:                threadKey,
				TimestampMs:              row.TimestampMs,
				MessageId:                row.MessageId,
				AttachmentFbid:           content.StickerFBID,
			})
		}
	case *slidetypes.MessageContentXMA:
		if content.XMA != nil {
			addOpenXMA(tbl, row, content.XMA)
		}
	case *slidetypes.MessageContentAdminText:
		row.IsAdminMessage = true
		row.Text = gjson.GetBytes(delta.Raw, "message.content.xmat.text").Str
	}
	return nil
}

func addOpenBlobs(tbl *table.LSTable, msg *table.LSInsertMessage, atts []*slidetypes.Attachment, attType table.AttachmentType) {
	for i, att := range atts {
		tbl.LSInsertBlobAttachment = append(tbl.LSInsertBlobAttachment, openBlobRow(msg, att, attType, i))
	}
}

func openMimeType(cdnMimeType string) string {
	if cdnMimeType == "" {
		return ""
	} else if cdnMimeType == "MP4" {
		return "video/mp4"
	}
	return "image/" + strings.ToLower(cdnMimeType)
}

func openBlobRow(msg *table.LSInsertMessage, att *slidetypes.Attachment, attType table.AttachmentType, index int) *table.LSInsertBlobAttachment {
	row := &table.LSInsertBlobAttachment{
		Filename:                         att.Filename,
		Filesize:                         int64(att.Filesize),
		HasMedia:                         attType != table.AttachmentTypeFile,
		PlayableUrl:                      att.AttachmentCDNURL,
		PlayableUrlFallback:              att.AttachmentCDNFallbackURL,
		PlayableUrlExpirationTimestampMs: int64(att.AttachmentCDNURLExpiration) * 1000,
		PlayableUrlMimeType:              cmp.Or(att.MimeType, openMimeType(att.AttachmentCDNURLMimeType)),
		DashManifest:                     att.DashManifest,
		PreviewUrl:                       att.PreviewCDNURL,
		PreviewUrlFallback:               att.PreviewCDNFallbackURL,
		PreviewUrlExpirationTimestampMs:  int64(att.PreviewCDNURLExpiration) * 1000,
		PreviewUrlMimeType:               openMimeType(att.PreviewCDNURLMimeType),
		PreviewWidth:                     int64(att.PreviewWidth),
		PreviewHeight:                    int64(att.PreviewHeight),
		PlayableDurationMs:               int64(att.PlayableDurationMS),
		AttachmentIndex:                  int64(index),
		ThreadKey:                        msg.ThreadKey,
		AttachmentType:                   attType,
		TimestampMs:                      msg.TimestampMs,
		MessageId:                        msg.MessageId,
		AttachmentFbid:                   att.AttachmentFBID,
	}
	if attType == table.AttachmentTypeImage {
		row.PlayableUrlMimeType = "image/jpeg"
		row.PreviewUrlMimeType = "image/jpeg"
	}
	return row
}

func addOpenXMA(tbl *table.LSTable, msg *table.LSInsertMessage, xma *slidetypes.XMAContent) {
	if xma.Typename != "MessageStandardXMALayout" && xma.Typename != "MessageStandardDXMALayout" {
		return
	} else if xma.TitleText == "" && (xma.PreviewImage == nil || xma.PreviewImage.URL == "") {
		return
	}
	attachmentFBID := "ee." + msg.MessageId
	targetID, _ := strconv.ParseInt(xma.TargetID, 10, 64)
	row := &table.LSInsertXmaAttachment{
		ThreadKey:       msg.ThreadKey,
		AttachmentType:  table.AttachmentTypeXMA,
		TimestampMs:     msg.TimestampMs,
		MessageId:       msg.MessageId,
		AttachmentFbid:  attachmentFBID,
		ActionUrl:       xma.TargetURL,
		TitleText:       xma.TitleText,
		SubtitleText:    xma.SubtitleText,
		DescriptionText: xma.DescriptionText,
		SourceText:      xma.SourceText,
		HeaderTitle:     xma.HeaderTitleText,
		CaptionBodyText: xma.CaptionBodyText,
		TargetId:        targetID,
		IsSharable:      true,
	}
	if img := xma.PreviewImage; img != nil {
		row.PreviewUrl = img.URL
		row.PreviewUrlFallback = img.FallbackURL
		row.PreviewUrlMimeType = cmp.Or(img.MimeType, "image/jpeg")
		row.PreviewUrlLarge = img.URL
		row.PreviewWidth = int64(img.Width)
		row.PreviewHeight = int64(img.Height)
	}
	tbl.LSInsertXmaAttachment = append(tbl.LSInsertXmaAttachment, row)
	if cta := xma.DefaultCTA; cta != nil {
		row.ActionUrl = cmp.Or(cta.ActionURL, row.ActionUrl)
		tbl.LSInsertAttachmentCta = append(tbl.LSInsertAttachmentCta, &table.LSInsertAttachmentCta{
			AttachmentFbid: attachmentFBID,
			ThreadKey:      msg.ThreadKey,
			MessageId:      msg.MessageId,
			Title:          cta.Title,
			Type_:          cmp.Or(cta.CTAType, "fallback"),
			ActionUrl:      cta.ActionURL,
			NativeUrl:      cta.NativeURL,
			TargetId:       int64(cta.TargetID),
		})
	}
}
