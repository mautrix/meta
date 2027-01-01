package messagix

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	"github.com/tidwall/gjson"

	"go.mau.fi/util/shape"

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
			log.Warn().Err(err).Str("type_name", gjson.GetBytes(raw, "__typename").Str).Strs("payload_keys", shape.JSON(raw, 4)).Msg("Failed to parse open ignition payload")
			continue
		}
		seqID = max(seqID, delta.UQSeqID)
		if handled, err := addOpenDelta(tbl, &delta); err != nil {
			log.Warn().Err(err).Str("type_name", delta.TypeName).Int64("seq_id", delta.UQSeqID).Strs("payload_keys", shape.JSON(raw, 4)).Msg("Failed to convert open ignition payload")
		} else if !handled {
			log.Debug().Str("type_name", delta.TypeName).Int64("seq_id", delta.UQSeqID).Msg("Ignoring open ignition payload")
		}
	}
	return seqID, tbl, nil
}

func parseOpenInt(raw json.RawMessage) int64 {
	s := strings.TrimSpace(string(raw))
	if len(s) == 0 || s == "null" {
		return 0
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func addOpenDelta(tbl *table.LSTable, delta *slidetypes.Delta) (bool, error) {
	threadKey := parseOpenInt(delta.ThreadKey)
	switch evt := delta.Data.(type) {
	case *slidetypes.NewMessageEvent:
		return true, addOpenNewMessage(tbl, delta, evt)
	case *slidetypes.EditMessageEvent:
		tbl.LSEditMessage = append(tbl.LSEditMessage, &table.LSEditMessage{
			MessageID: evt.MessageID,
			Text:      evt.TextBody,
			EditCount: gjson.GetBytes(delta.Raw, "edit_count").Int(),
		})
	case *slidetypes.ReplaceMessageEvent:
		if evt.Message == nil {
			return false, nil
		}
		msgID := cmp.Or(evt.ReplacedMessageID, evt.Message.MessageID)
		text := evt.Message.Content.TextBody
		if text == "" {
			if xma, ok := evt.Message.Content.Content.(*slidetypes.MessageContentXMA); ok && xma.XMA != nil && xma.XMA.UnifiedResponsePayload != "" {
				text = gjson.Get(xma.XMA.UnifiedResponsePayload, "sections.0.view_model.primitive.text").Str
			}
		}
		if msgID == "" || text == "" {
			return false, nil
		}
		tbl.LSEditMessage = append(tbl.LSEditMessage, &table.LSEditMessage{
			MessageID: msgID,
			Text:      text,
			EditCount: gjson.GetBytes(delta.Raw, "message.edit_count").Int(),
		})
	case *slidetypes.DeleteMessageEvent:
		tbl.LSDeleteThenInsertMessage = append(tbl.LSDeleteThenInsertMessage, &table.LSDeleteThenInsertMessage{
			ThreadKey: threadKey,
			MessageId: cmp.Or(evt.RecallMessageID, evt.MessageID),
			IsUnsent:  true,
		})
	case *slidetypes.FBDeleteMessageEvent:
		if evt.MessageID == "" {
			return false, nil
		}
		tbl.LSDeleteMessage = append(tbl.LSDeleteMessage, &table.LSDeleteMessage{
			ThreadKey: threadKey,
			MessageId: evt.MessageID,
		})
	case *slidetypes.CreateReactionEvent:
		if evt.MessageID == "" || evt.Reaction.AttachmentFBID != "" || evt.Reaction.Reaction == "" || evt.Reaction.SenderFBID == 0 {
			return false, nil
		}
		tbl.LSDeleteReaction = slices.DeleteFunc(tbl.LSDeleteReaction, func(r *table.LSDeleteReaction) bool {
			return r.ThreadKey == threadKey && r.MessageId == evt.MessageID && r.ActorId == evt.Reaction.SenderFBID
		})
		tbl.LSUpsertReaction = slices.DeleteFunc(tbl.LSUpsertReaction, func(r *table.LSUpsertReaction) bool {
			return r.ThreadKey == threadKey && r.MessageId == evt.MessageID && r.ActorId == evt.Reaction.SenderFBID
		})
		tbl.LSUpsertReaction = append(tbl.LSUpsertReaction, &table.LSUpsertReaction{
			ThreadKey:   threadKey,
			TimestampMs: evt.Reaction.ReactionTimestampMS.UnixMilli(),
			MessageId:   evt.MessageID,
			ActorId:     evt.Reaction.SenderFBID,
			Reaction:    evt.Reaction.Reaction,
		})
	case *slidetypes.DeleteReactionEvent:
		actorID := cmp.Or(parseOpenInt(evt.ActorFBID), evt.Reaction.SenderFBID)
		if evt.MessageID == "" || evt.AttachmentFBID != "" || actorID == 0 {
			return false, nil
		}
		tbl.LSUpsertReaction = slices.DeleteFunc(tbl.LSUpsertReaction, func(r *table.LSUpsertReaction) bool {
			return r.ThreadKey == threadKey && r.MessageId == evt.MessageID && r.ActorId == actorID
		})
		if !slices.ContainsFunc(tbl.LSDeleteReaction, func(r *table.LSDeleteReaction) bool {
			return r.ThreadKey == threadKey && r.MessageId == evt.MessageID && r.ActorId == actorID
		}) {
			tbl.LSDeleteReaction = append(tbl.LSDeleteReaction, &table.LSDeleteReaction{
				ThreadKey: threadKey,
				MessageId: evt.MessageID,
				ActorId:   actorID,
			})
		}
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
	case *slidetypes.UpdateThreadNameEvent:
		tbl.LSSyncUpdateThreadName = append(tbl.LSSyncUpdateThreadName, &table.LSSyncUpdateThreadName{
			ThreadKey:   threadKey,
			ThreadName:  evt.ThreadName,
			ThreadName1: evt.ThreadName,
		})
		addOpenEmbeddedAdminMessage(tbl, threadKey, evt.Message)
	case *slidetypes.UpdateThreadImageEvent:
		row := &table.LSSetThreadImageURL{
			ThreadKey:             threadKey,
			IsCustomThreadPicture: evt.IsCustomThreadPicture,
		}
		if img := evt.ThreadImageWithFallback; img != nil {
			row.ImageURL = img.URI
			row.ImageFallbackURL = img.FallbackURI
			row.ImageURLExpiryTimeMS = int64(img.ExpirationTimestampS) * 1000
		} else {
			row.ImageURL = evt.ThreadImage.URI
		}
		tbl.LSSetThreadImageURL = append(tbl.LSSetThreadImageURL, row)
		addOpenEmbeddedAdminMessage(tbl, threadKey, evt.Message)
	case *slidetypes.ParticipantJoinEvent:
		if evt.AddedParticipants != nil {
			for _, p := range evt.AddedParticipants.ParticipantList {
				contactID := int64(p.ContactID)
				if contactID == 0 && p.Participant != nil {
					contactID = int64(p.Participant.ID)
				}
				if contactID != 0 {
					tbl.LSAddParticipantIdToGroupThread = append(tbl.LSAddParticipantIdToGroupThread, &table.LSAddParticipantIdToGroupThread{
						ThreadKey: threadKey,
						ContactId: contactID,
					})
				}
			}
		}
		addOpenEmbeddedAdminMessage(tbl, threadKey, evt.Message)
	case *slidetypes.ParticipantLeaveEvent:
		if evt.LeftParticipantFBID != 0 {
			tbl.LSRemoveParticipantFromThread = append(tbl.LSRemoveParticipantFromThread, &table.LSRemoveParticipantFromThread{
				ThreadKey:     threadKey,
				ParticipantId: evt.LeftParticipantFBID,
			})
		}
		addOpenEmbeddedAdminMessage(tbl, threadKey, evt.Message)
	case *slidetypes.MuteThreadEvent:
		if evt.MuteUntilTimeMS == nil {
			return false, nil
		}
		tbl.LSUpdateThreadMuteSetting = append(tbl.LSUpdateThreadMuteSetting, &table.LSUpdateThreadMuteSetting{
			ThreadKey:        threadKey,
			MuteExpireTimeMS: int64(*evt.MuteUntilTimeMS),
		})
	default:
		return false, nil
	}
	return true, nil
}

func addOpenEmbeddedAdminMessage(tbl *table.LSTable, threadKey int64, msg *slidetypes.Message) {
	if msg == nil || msg.MessageID == "" {
		return
	}
	admin, ok := msg.Content.Content.(*slidetypes.MessageContentAdminText)
	if !ok || admin.XMAT == nil || admin.XMAT.Text == "" {
		return
	}
	tbl.LSInsertMessage = append(tbl.LSInsertMessage, &table.LSInsertMessage{
		Text:               admin.XMAT.Text,
		ThreadKey:          threadKey,
		TimestampMs:        msg.TimestampMS.UnixMilli(),
		MessageId:          msg.MessageID,
		OfflineThreadingId: msg.OfflineThreadingID,
		SenderId:           msg.SenderFBID,
		IsAdminMessage:     true,
	})
}

func addOpenNewMessage(tbl *table.LSTable, delta *slidetypes.Delta, evt *slidetypes.NewMessageEvent) error {
	msg := evt.Message
	if msg == nil || msg.MessageID == "" {
		return fmt.Errorf("new message payload has no message")
	}
	threadKey := parseOpenInt(delta.ThreadKey)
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
		switch list.Folder.SystemFolder {
		case "PENDING":
			vte.FolderName = "pending"
			vte.ParentThreadKey = -1
		case "INTEROP":
			vte.FolderName = "interop"
			vte.ParentThreadKey = -19
		}
	}
	tbl.LSVerifyThreadExists = append(tbl.LSVerifyThreadExists, vte)

	row := &table.LSInsertMessage{
		Text:               msg.Content.TextBody,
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
				Filename:        "gif-" + gif.AttachmentFBID,
				HasMedia:        true,
				PlayableUrl:     gif.AttachmentMP4URL,
				PreviewUrl:      gif.AttachmentWebpURL,
				PreviewWidth:    int64(gif.PreviewWidth),
				PreviewHeight:   int64(gif.PreviewHeight),
				AttachmentIndex: int64(i),
				ThreadKey:       threadKey,
				AttachmentType:  table.AttachmentTypeAnimatedImage,
				TimestampMs:     row.TimestampMs,
				MessageId:       row.MessageId,
				AttachmentFbid:  gif.AttachmentFBID,
				TitleText:       gif.TitleText,
			})
		}
	case *slidetypes.MessageContentSticker:
		if content.StickerFBID != "" {
			row.StickerId, _ = strconv.ParseInt(content.StickerFBID, 10, 64)
			tbl.LSInsertStickerAttachment = append(tbl.LSInsertStickerAttachment, &table.LSInsertStickerAttachment{
				PlayableUrl:              content.AnimatedURL,
				PreviewUrl:               content.PreviewURL,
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
		if content.XMAT != nil {
			row.Text = content.XMAT.Text
		}
		if content.PollV1 != nil || content.PollV2 != nil {
			addOpenPoll(tbl, row, msg, content)
		} else if content.CompanionXMA != nil {
			addOpenCompanionXMA(tbl, row, content.CompanionXMA)
		}
	}
	return nil
}

func openPollUpdateEventType(newOpts, addedVotes, removedVotes []string) table.PollEventType {
	hasVotes := len(addedVotes) > 0 || len(removedVotes) > 0
	hasNewOpts := len(newOpts) > 0
	if !hasVotes && !hasNewOpts {
		return 0
	} else if hasVotes && !hasNewOpts {
		if len(addedVotes) > 0 && len(removedVotes) > 0 && len(addedVotes) != len(removedVotes) {
			return table.PollEventMultipleUpdates
		}
		return table.PollEventVote
	} else if hasVotes {
		return table.PollEventMultipleUpdates
	}
	return table.PollEventAddOption
}

func addOpenPoll(tbl *table.LSTable, row *table.LSInsertMessage, msg *slidetypes.Message, content *slidetypes.MessageContentAdminText) {
	poll := content.PollV1
	if poll == nil {
		poll = content.PollV2
	}
	if poll == nil || poll.Question == nil || poll.Question.PollID == 0 {
		return
	}
	pollID := int64(poll.Question.PollID)
	pollIDStr := strconv.FormatInt(pollID, 10)

	validOpts := make([]*slidetypes.OpenPollOption, 0, len(poll.Options))
	optsByID := make(map[string]*slidetypes.OpenPollOption, len(poll.Options))
	for _, opt := range poll.Options {
		if opt == nil || opt.OptionID == 0 {
			continue
		}
		validOpts = append(validOpts, opt)
		optsByID[strconv.FormatInt(int64(opt.OptionID), 10)] = opt
	}

	topOpts := slices.Clone(validOpts)
	slices.SortStableFunc(topOpts, func(a, b *slidetypes.OpenPollOption) int {
		return cmp.Compare(b.TotalVoteCount, a.TotalVoteCount)
	})
	xma := &table.LSInsertXmaAttachment{
		ThreadKey:                row.ThreadKey,
		AttachmentType:           table.AttachmentTypeXMA,
		TimestampMs:              row.TimestampMs,
		MessageId:                row.MessageId,
		AttachmentFbid:           pollIDStr,
		ListItemsDescriptionText: poll.Question.PollQuestionText,
		ListItemsId:              pollID,
	}
	if len(topOpts) > 0 {
		xma.ListItemId1 = int64(topOpts[0].OptionID)
		xma.ListItemTitleText1 = topOpts[0].OptionText
		xma.ListItemTotalCount1 = topOpts[0].TotalVoteCount
	}
	if len(topOpts) > 1 {
		xma.ListItemId2 = int64(topOpts[1].OptionID)
		xma.ListItemTitleText2 = topOpts[1].OptionText
		xma.ListItemTotalCount2 = topOpts[1].TotalVoteCount
	}
	if len(topOpts) > 2 {
		xma.ListItemId3 = int64(topOpts[2].OptionID)
		xma.ListItemTitleText3 = topOpts[2].OptionText
		xma.ListItemTotalCount3 = topOpts[2].TotalVoteCount
	}
	tbl.LSInsertXmaAttachment = append(tbl.LSInsertXmaAttachment, xma)
	tbl.LSInsertAttachmentCta = append(tbl.LSInsertAttachmentCta, &table.LSInsertAttachmentCta{
		AttachmentFbid: pollIDStr,
		ThreadKey:      row.ThreadKey,
		MessageId:      row.MessageId,
		Title:          "Vote",
		Type_:          "xma_poll_details_card",
		TargetId:       pollID,
	})

	if content.PollV1 == nil {
		return
	}

	isPollUpdate := msg.MessageRenderingType != "NON_COLLAPSIBLE_ADMIN_MESSAGE"
	if isPollUpdate {
		eventType := openPollUpdateEventType(content.PollNewOptionIDs, content.PollAddedVoteOptionIDs, content.PollRemovedVoteOptionIDs)
		if eventType == 0 {
			return
		}
		tbl.LSUpdatePollAdminMessageSummary = append(tbl.LSUpdatePollAdminMessageSummary, &table.LSUpdatePollAdminMessageSummary{
			PollID:           pollID,
			ThreadKey:        row.ThreadKey,
			MessageID:        row.MessageId,
			TimestampMS:      row.TimestampMs,
			MessageEventType: eventType,
			MessageText:      content.PollAdminMessageSummaryText,
		})
		for _, idStr := range content.PollNewOptionIDs {
			optID, err := strconv.ParseInt(idStr, 10, 64)
			if err != nil || optID == 0 {
				continue
			}
			var optText string
			var sortKey int64
			if opt := optsByID[idStr]; opt != nil {
				optText = opt.OptionText
				sortKey = int64(opt.SortKeyCreationTimestampMS)
			}
			tbl.LSAddPollOptionV2 = append(tbl.LSAddPollOptionV2, &table.LSAddPollOptionV2{
				OptionID:                 optID,
				PollID:                   pollID,
				OptionText:               optText,
				SortKeyCreationTimestamp: sortKey,
				ThreadKey:                row.ThreadKey,
				MessageTimestampMS:       row.TimestampMs,
				MessageID:                row.MessageId,
				MessageEventType:         eventType,
			})
		}
		for _, idStr := range content.PollAddedVoteOptionIDs {
			optID, err := strconv.ParseInt(idStr, 10, 64)
			if err != nil || optID == 0 {
				continue
			}
			var voteCount int64
			if opt := optsByID[idStr]; opt != nil {
				voteCount = opt.TotalVoteCount
			}
			tbl.LSAddPollVoteV2 = append(tbl.LSAddPollVoteV2, &table.LSAddPollVote{
				OptionID:         optID,
				PollID:           pollID,
				ContactID:        row.SenderId,
				TimestampMS:      row.TimestampMs,
				VoteCount:        voteCount,
				ThreadKey:        row.ThreadKey,
				MessageID:        row.MessageId,
				MessageEventType: eventType,
			})
		}
		for _, idStr := range content.PollRemovedVoteOptionIDs {
			optID, err := strconv.ParseInt(idStr, 10, 64)
			if err != nil || optID == 0 {
				continue
			}
			var voteCount int64
			if opt := optsByID[idStr]; opt != nil {
				voteCount = opt.TotalVoteCount
			}
			tbl.LSRemovePollVoteV2 = append(tbl.LSRemovePollVoteV2, &table.LSAddPollVote{
				OptionID:         optID,
				PollID:           pollID,
				ContactID:        row.SenderId,
				TimestampMS:      row.TimestampMs,
				VoteCount:        voteCount,
				ThreadKey:        row.ThreadKey,
				MessageID:        row.MessageId,
				MessageEventType: eventType,
			})
		}
		return
	}

	tbl.LSAddPollForThread = append(tbl.LSAddPollForThread, &table.LSAddPollForThread{
		PollID:                       pollID,
		ThreadKey:                    row.ThreadKey,
		LastUpdateMessageID:          row.MessageId,
		LastUpdateMessageTimestampMS: row.TimestampMs,
		LastUpdateMessageEventType:   table.PollEventCreate,
	})
	for _, opt := range validOpts {
		tbl.LSAddPollOption = append(tbl.LSAddPollOption, &table.LSAddPollOption{
			OptionID:                 int64(opt.OptionID),
			PollID:                   pollID,
			OptionText:               opt.OptionText,
			SortKeyCreationTimestamp: int64(opt.SortKeyCreationTimestampMS),
		})
	}
}

func addOpenBlobs(tbl *table.LSTable, msg *table.LSInsertMessage, atts []*slidetypes.Attachment, attType table.AttachmentType) {
	for i, att := range atts {
		tbl.LSInsertBlobAttachment = append(tbl.LSInsertBlobAttachment, openBlobRow(msg, att, attType, i))
	}
}

func openBlobRow(msg *table.LSInsertMessage, att *slidetypes.Attachment, attType table.AttachmentType, index int) *table.LSInsertBlobAttachment {
	return &table.LSInsertBlobAttachment{
		Filename:                         att.Filename,
		Filesize:                         parseOpenInt(att.Filesize),
		HasMedia:                         attType != table.AttachmentTypeFile,
		PlayableUrl:                      att.AttachmentCDNURL,
		PlayableUrlFallback:              att.AttachmentCDNFallbackURL,
		PlayableUrlExpirationTimestampMs: parseOpenInt(att.AttachmentCDNURLExpiration) * 1000,
		PlayableUrlMimeType:              att.MimeType,
		DashManifest:                     att.DashManifest,
		PreviewUrl:                       att.PreviewCDNURL,
		PreviewUrlFallback:               att.PreviewCDNFallbackURL,
		PreviewUrlExpirationTimestampMs:  parseOpenInt(att.PreviewCDNURLExpiration) * 1000,
		PreviewWidth:                     int64(att.PreviewWidth),
		PreviewHeight:                    int64(att.PreviewHeight),
		PlayableDurationMs:               parseOpenInt(att.PlayableDurationMS),
		AttachmentIndex:                  int64(index),
		ThreadKey:                        msg.ThreadKey,
		AttachmentType:                   attType,
		TimestampMs:                      msg.TimestampMs,
		MessageId:                        msg.MessageId,
		AttachmentFbid:                   att.AttachmentFBID,
	}
}

func isOpenCallLogLayout(contentType string) bool {
	switch contentType {
	case "RTC_AUDIO_CALL",
		"RTC_VIDEO_CALL",
		"RTC_MISSED_AUDIO_CALL",
		"RTC_MISSED_VIDEO_CALL",
		"RTC_GROUP_AUDIO_CALL",
		"RTC_GROUP_VIDEO_CALL":
		return true
	default:
		return false
	}
}

func addOpenXMA(tbl *table.LSTable, msg *table.LSInsertMessage, xma *slidetypes.XMAContent) {
	switch xma.Typename {
	case "MessageStandardXMALayout", "MessageStandardDXMALayout":
		addOpenStandardXMA(tbl, msg, xma)
	case "MessageDataclassXMALayout":
		addOpenDataclassXMA(tbl, msg, xma)
	case "MessageGenAIUnifiedResponseXMALayout":
		addOpenGenAIXMA(tbl, msg, xma)
	}
}

func openCollapsibleID(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case json.Number:
		return v.String()
	default:
		return ""
	}
}

func addOpenCompanionXMA(tbl *table.LSTable, msg *table.LSInsertMessage, xma *slidetypes.XMAContent) {
	if xma.Typename != "MessageStandardXMALayout" && xma.Typename != "MessageStandardDXMALayout" {
		return
	}
	collapsibleID := openCollapsibleID(xma.CollapsibleID)
	if collapsibleID == "" {
		return
	}
	addOpenStandardXMAWithFBID(tbl, msg, xma, collapsibleID)
}

func addOpenStandardXMA(tbl *table.LSTable, msg *table.LSInsertMessage, xma *slidetypes.XMAContent) {
	attachmentFBID := "ee." + msg.MessageId
	if isOpenCallLogLayout(xma.XMAContentType) {
		attachmentFBID = "cl." + msg.MessageId
	}
	addOpenStandardXMAWithFBID(tbl, msg, xma, attachmentFBID)
}

func addOpenStandardXMAWithFBID(tbl *table.LSTable, msg *table.LSInsertMessage, xma *slidetypes.XMAContent, attachmentFBID string) {
	if xma.TitleText == "" && (xma.PreviewImage == nil || xma.PreviewImage.URL == "") {
		return
	}
	isCallLog := isOpenCallLogLayout(xma.XMAContentType)
	targetID, _ := strconv.ParseInt(xma.TargetID, 10, 64)
	isShareable := true
	if xma.IsShareable != nil {
		isShareable = *xma.IsShareable
	}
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
		IsSharable:      isShareable,
	}
	if img := xma.PreviewImage; img != nil {
		row.PreviewUrl = img.URL
		row.PreviewUrlFallback = img.FallbackURL
		row.PreviewUrlMimeType = img.MimeType
		row.PreviewUrlLarge = img.URL
		row.PreviewWidth = int64(img.Width)
		row.PreviewHeight = int64(img.Height)
	}
	tbl.LSInsertXmaAttachment = append(tbl.LSInsertXmaAttachment, row)

	cta := xma.DefaultCTA
	if isCallLog && len(xma.CTAButtons) > 0 {
		cta = xma.CTAButtons[0]
	} else if cta == nil && len(xma.CTAButtons) > 0 {
		cta = xma.CTAButtons[0]
	}
	if cta != nil {
		row.ActionUrl = cmp.Or(cta.ActionURL, row.ActionUrl)
		tbl.LSInsertAttachmentCta = append(tbl.LSInsertAttachmentCta, &table.LSInsertAttachmentCta{
			AttachmentFbid: attachmentFBID,
			ThreadKey:      msg.ThreadKey,
			MessageId:      msg.MessageId,
			Title:          cta.Title,
			Type_:          cmp.Or(cta.CTAType, "fallback"),
			ActionUrl:      cta.ActionURL,
			NativeUrl:      cta.NativeURL,
			TargetId:       parseOpenInt(cta.TargetID),
		})
	}
}

func isOpenDataclassFallbackTemplate(typename string) bool {
	switch typename {
	case "XMSGXmaGamePredictionLeaderboardTemplateData",
		"XMSGXmaGamePredictionTemplateData",
		"XMSGXmaWatchPartyBasketballEventTemplateData",
		"XMSGXmaWatchPartySoccerEventTemplateData",
		"XMSGXmaWatchPartyTennisEventTemplateData":
		return true
	default:
		return false
	}
}

func openGJSONString(res gjson.Result) string {
	if res.Type == gjson.String {
		return res.Str
	}
	return ""
}

func addOpenDataclassXMA(tbl *table.LSTable, msg *table.LSInsertMessage, xma *slidetypes.XMAContent) {
	if xma.XMADataclass == "" || !gjson.Valid(xma.XMADataclass) {
		return
	}
	parsed := gjson.Parse(xma.XMADataclass)
	content := parsed.Get("content")
	template := content.Get("custom_template_data")
	allowFallback := isOpenDataclassFallbackTemplate(openGJSONString(template.Get("__typename")))

	title := openGJSONString(content.Get("body.title"))
	if title == "" && allowFallback {
		title = openGJSONString(template.Get("title"))
	}
	if title == "" {
		return
	}
	subtitle := openGJSONString(content.Get("body.subtitle"))
	if subtitle == "" && allowFallback {
		subtitle = openGJSONString(template.Get("subtitle"))
	}

	attachmentFBID := "ee." + msg.MessageId
	isShareable := parsed.Get("is_shareable").Bool()
	if xma.IsShareable != nil {
		isShareable = *xma.IsShareable
	}
	row := &table.LSInsertXmaAttachment{
		ThreadKey:      msg.ThreadKey,
		AttachmentType: table.AttachmentTypeXMA,
		TimestampMs:    msg.TimestampMs,
		MessageId:      msg.MessageId,
		AttachmentFbid: attachmentFBID,
		TitleText:      title,
		SubtitleText:   subtitle,
		XmaDataclass:   xma.XMADataclass,
		IsSharable:     isShareable,
	}
	if media := template.Get("preview.medias.0"); media.IsObject() {
		if mediaURL := openGJSONString(media.Get("url")); mediaURL != "" {
			row.PreviewUrl = mediaURL
			row.PreviewUrlLarge = mediaURL
			row.PreviewUrlMimeType = openGJSONString(media.Get("mime_type"))
			row.PreviewWidth = media.Get("width").Int()
			row.PreviewHeight = media.Get("height").Int()
		}
	}
	tbl.LSInsertXmaAttachment = append(tbl.LSInsertXmaAttachment, row)
	if cta := content.Get("default_cta"); cta.IsObject() {
		actionURL := openGJSONString(cta.Get("action_url"))
		row.ActionUrl = actionURL
		tbl.LSInsertAttachmentCta = append(tbl.LSInsertAttachmentCta, &table.LSInsertAttachmentCta{
			AttachmentFbid: attachmentFBID,
			ThreadKey:      msg.ThreadKey,
			MessageId:      msg.MessageId,
			Title:          openGJSONString(cta.Get("title")),
			Type_:          cmp.Or(strings.ToLower(openGJSONString(cta.Get("cta_type"))), "fallback"),
			ActionUrl:      actionURL,
			NativeUrl:      openGJSONString(cta.Get("native_url")),
		})
	}
}

func addOpenGenAIXMA(tbl *table.LSTable, msg *table.LSInsertMessage, xma *slidetypes.XMAContent) {
	if xma.UnifiedResponsePayload == "" {
		return
	}
	text := openGJSONString(gjson.Get(xma.UnifiedResponsePayload, "sections.0.view_model.primitive.text"))
	if text == "" {
		return
	}
	msg.Text = ""
	isShareable := false
	if xma.IsShareable != nil {
		isShareable = *xma.IsShareable
	}
	tbl.LSInsertXmaAttachment = append(tbl.LSInsertXmaAttachment, &table.LSInsertXmaAttachment{
		ThreadKey:      msg.ThreadKey,
		AttachmentType: table.AttachmentTypeXMA,
		TimestampMs:    msg.TimestampMs,
		MessageId:      msg.MessageId,
		AttachmentFbid: "ee." + msg.MessageId,
		TitleText:      text,
		IsSharable:     isShareable,
	})
}
