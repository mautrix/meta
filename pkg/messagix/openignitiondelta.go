package messagix

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type openInt = types.StringOrInt

type openPayloadHeader struct {
	TypeName string  `json:"__typename"`
	SeqID    openInt `json:"uq_seq_id"`
}

type openNewMessagePayload struct {
	ThreadKey  openInt `json:"thread_key"`
	ThreadFBID openInt `json:"thread_fbid"`
	BumpThread *struct {
		ParentThreadKey openInt `json:"parent_thread_key"`
	} `json:"bump_thread"`
	ThreadListsByFolder []struct {
		Folder *struct {
			SystemFolder string `json:"system_folder"`
		} `json:"folder"`
	} `json:"thread_lists_by_folder"`
	Message *openMessage `json:"message"`
}

type openMessage struct {
	MessageID          string  `json:"message_id"`
	OfflineThreadingID string  `json:"offline_threading_id"`
	SenderFBID         openInt `json:"sender_fbid"`
	TimestampMs        openInt `json:"timestamp_ms"`
	EditCount          openInt `json:"edit_count"`
	ForwardScore       openInt `json:"forward_score"`
	IsForwarded        bool    `json:"is_forwarded"`
	IsUnsent           bool    `json:"is_unsent"`
	UnsentTimestampMs  openInt `json:"unsent_timestamp_ms"`
	RepliedToMessageID string  `json:"replied_to_message_id"`
	ReplySnippet       string  `json:"reply_snippet"`
	RepliedToMessage   *struct {
		SenderFBID openInt `json:"sender_fbid"`
		Sender     *struct {
			ID openInt `json:"id"`
		} `json:"sender"`
		TimestampMs openInt `json:"timestamp_ms"`
	} `json:"replied_to_message"`
	Mentions []struct {
		Length           openInt `json:"length"`
		Offset           openInt `json:"offset"`
		ProfileRangeType string  `json:"profile_range_type"`
		UserFBID         openInt `json:"user_fbid"`
	} `json:"mentions"`
	Content *openMessageContent `json:"content"`
}

type openMessageContent struct {
	TypeName     string `json:"__typename"`
	TextBody     string `json:"text_body"`
	TextHasLinks bool   `json:"text_has_links"`

	Images              []*openBlob `json:"images"`
	Audios              []*openBlob `json:"audios"`
	Videos              []*openBlob `json:"videos"`
	Files               []*openBlob `json:"files"`
	OrderedImagesVideos []*openBlob `json:"ordered_images_videos"`
	AnimatedMedia       []*openGIF  `json:"animated_media"`

	StickerFBID                     string   `json:"sticker_fbid"`
	PreviewURL                      string   `json:"preview_url"`
	PreviewURLExpirationTimestampS  openInt  `json:"preview_url_expiration_timestamp_seconds"`
	PreviewWidth                    openInt  `json:"preview_width"`
	PreviewHeight                   openInt  `json:"preview_height"`
	AltText                         string   `json:"alt_text"`
	AnimatedURL                     string   `json:"animated_url"`
	AnimatedURLExpirationTimestampS openInt  `json:"animated_url_expiration_timestamp_seconds"`
	XMA                             *openXMA `json:"xma"`
	XMAT                            *struct {
		Text string `json:"text"`
	} `json:"xmat"`
}

type openBlob struct {
	TypeName                     string    `json:"__typename"`
	AttachmentFBID               string    `json:"attachment_fbid"`
	CDNURL                       string    `json:"attachment_cdn_url"`
	CDNURLMimeType               string    `json:"attachment_cdn_url_mime_type"`
	CDNURLExpirationTimestampS   openInt   `json:"attachment_cdn_url_expiration_timestamp_seconds"`
	CDNFallbackURL               string    `json:"attachment_cdn_fallback_url"`
	Filename                     string    `json:"filename"`
	Filesize                     openInt   `json:"filesize"`
	MimeType                     string    `json:"mime_type"`
	PreviewCDNURL                string    `json:"preview_cdn_url"`
	PreviewCDNURLMimeType        string    `json:"preview_cdn_url_mime_type"`
	PreviewCDNURLExpirationTimeS openInt   `json:"preview_cdn_url_expiration_timestamp_seconds"`
	PreviewCDNFallbackURL        string    `json:"preview_cdn_fallback_url"`
	PreviewWidth                 openInt   `json:"preview_width"`
	PreviewHeight                openInt   `json:"preview_height"`
	PlayableDurationMs           openInt   `json:"playable_duration_ms"`
	DashManifest                 string    `json:"dash_manifest"`
	WaveformData                 []float64 `json:"waveform_data"`
	SamplingFrequencyHz          openInt   `json:"sampling_frequency_hz"`
}

type openGIF struct {
	AttachmentFBID string `json:"attachment_fbid"`
	Attribution    *struct {
		AppIcon string  `json:"app_icon"`
		AppID   openInt `json:"app_id"`
		AppName string  `json:"app_name"`
	} `json:"attribution"`
	TitleText              string  `json:"title_text"`
	MP4URL                 string  `json:"attachment_mp4_url"`
	MP4URLExpirationTimeS  openInt `json:"attachment_mp4_url_expiration_timestamp_seconds"`
	WebPURL                string  `json:"attachment_webp_url"`
	WebPURLExpirationTimeS openInt `json:"attachment_webp_url_expiration_timestamp_seconds"`
	PreviewWidth           openInt `json:"preview_width"`
	PreviewHeight          openInt `json:"preview_height"`
}

type openXMA struct {
	TypeName        string  `json:"__typename"`
	TitleText       string  `json:"title_text"`
	SubtitleText    string  `json:"subtitle_text"`
	DescriptionText string  `json:"description_text"`
	SourceText      string  `json:"source_text"`
	HeaderTitleText string  `json:"header_title_text"`
	CaptionBodyText string  `json:"caption_body_text"`
	TargetURL       string  `json:"target_url"`
	TargetID        openInt `json:"target_id"`
	CollapsibleID   openInt `json:"collapsible_id"`
	PreviewImage    *struct {
		URL                      string  `json:"url"`
		FallbackURL              string  `json:"fallback_url"`
		MimeType                 string  `json:"mime_type"`
		Width                    openInt `json:"width"`
		Height                   openInt `json:"height"`
		URLExpirationTimestampMs openInt `json:"url_expiration_timestamp_ms"`
	} `json:"preview_image"`
	Favicon *struct {
		URL         string `json:"url"`
		FallbackURL string `json:"fallback_url"`
	} `json:"favicon"`
	DefaultCTA *struct {
		ActionURL         string  `json:"action_url"`
		NativeURL         string  `json:"native_url"`
		CTAType           string  `json:"cta_type"`
		TargetID          openInt `json:"target_id"`
		Title             string  `json:"title"`
		ActionContentBlob string  `json:"action_content_blob"`
	} `json:"default_cta"`
}

type openEditMessagePayload struct {
	ThreadKey openInt `json:"thread_key"`
	MessageID string  `json:"message_id"`
	TextBody  string  `json:"text_body"`
	EditCount openInt `json:"edit_count"`
}

type openRecallMessagePayload struct {
	ThreadKey          openInt `json:"thread_key"`
	OfflineThreadingID string  `json:"offline_threading_id"`
	MessageID          string  `json:"recall_message_id"`
	SenderID           openInt `json:"sender_id"`
	MessageTimestampMs openInt `json:"message_timestamp_ms"`
	ActionTimestampMs  openInt `json:"action_timestamp_ms"`
}

type openCreateReactionPayload struct {
	ThreadKey openInt `json:"thread_key"`
	MessageID string  `json:"message_id"`
	Reaction  *struct {
		SenderFBID          openInt `json:"sender_fbid"`
		Reaction            string  `json:"reaction"`
		ReactionTimestampMs openInt `json:"reaction_timestamp_ms"`
		AttachmentFBID      string  `json:"attachment_fbid"`
	} `json:"reaction"`
}

type openDeleteReactionPayload struct {
	ThreadKey      openInt `json:"thread_key"`
	MessageID      string  `json:"message_id"`
	ActorFBID      openInt `json:"actor_fbid"`
	AttachmentFBID string  `json:"attachment_fbid"`
}

type openReadReceiptPayload struct {
	ThreadKey   openInt `json:"thread_key"`
	ReadReceipt *struct {
		ParticipantFBID       openInt `json:"participant_fbid"`
		WatermarkTimestampMs  openInt `json:"watermark_timestamp_ms"`
		ReadActionTimestampMs openInt `json:"read_action_timestamp_ms"`
	} `json:"read_receipt"`
}

type openMarkReadPayload struct {
	ThreadKey       openInt `json:"thread_key"`
	ReadTimestampMs openInt `json:"read_timestamp_ms"`
}

func parseOpenIgnitionDelta(ctx context.Context, data []byte) (int64, *table.LSTable, error) {
	var delta struct {
		Data struct {
			Payloads []json.RawMessage `json:"mi_realtime_messaging_payloads"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &delta); err != nil {
		return 0, nil, err
	}
	log := zerolog.Ctx(ctx)
	tbl := &table.LSTable{}
	var seqID int64
	for _, raw := range delta.Data.Payloads {
		var hdr openPayloadHeader
		if err := json.Unmarshal(raw, &hdr); err != nil {
			log.Warn().Err(err).Msg("Failed to parse open ignition payload header")
			continue
		}
		seqID = max(seqID, int64(hdr.SeqID))
		handled, err := addOpenPayload(tbl, hdr.TypeName, raw)
		if err != nil {
			log.Warn().Err(err).Str("type_name", hdr.TypeName).Int64("seq_id", int64(hdr.SeqID)).Msg("Failed to convert open ignition payload")
		} else if !handled {
			log.Debug().Str("type_name", hdr.TypeName).Int64("seq_id", int64(hdr.SeqID)).Msg("Ignoring open ignition payload")
		}
	}
	return seqID, tbl, nil
}

func addOpenPayload(tbl *table.LSTable, typeName string, raw json.RawMessage) (bool, error) {
	switch typeName {
	case "FBNewMessageMessagingPayload":
		var p openNewMessagePayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return true, err
		}
		return true, addOpenNewMessage(tbl, &p)
	case "FBEditMessageMessagingPayload":
		var p openEditMessagePayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return true, err
		}
		tbl.LSEditMessage = append(tbl.LSEditMessage, &table.LSEditMessage{
			MessageID: p.MessageID,
			Text:      p.TextBody,
			EditCount: int64(p.EditCount),
		})
	case "FBRecallMessageMessagingPayload":
		var p openRecallMessagePayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return true, err
		}
		tbl.LSDeleteThenInsertMessage = append(tbl.LSDeleteThenInsertMessage, &table.LSDeleteThenInsertMessage{
			ThreadKey:          int64(p.ThreadKey),
			TimestampMs:        int64(p.MessageTimestampMs),
			MessageId:          p.MessageID,
			OfflineThreadingId: p.OfflineThreadingID,
			SenderId:           int64(p.SenderID),
			IsUnsent:           true,
			UnsentTimestampMs:  int64(p.ActionTimestampMs),
		})
	case "FBCreateReactionMessagingPayload":
		var p openCreateReactionPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return true, err
		} else if p.Reaction == nil || p.Reaction.AttachmentFBID != "" {
			return false, nil
		}
		tbl.LSUpsertReaction = append(tbl.LSUpsertReaction, &table.LSUpsertReaction{
			ThreadKey:   int64(p.ThreadKey),
			TimestampMs: int64(p.Reaction.ReactionTimestampMs),
			MessageId:   p.MessageID,
			ActorId:     int64(p.Reaction.SenderFBID),
			Reaction:    p.Reaction.Reaction,
		})
	case "FBDeleteReactionMessagingPayload":
		var p openDeleteReactionPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return true, err
		} else if p.AttachmentFBID != "" {
			return false, nil
		}
		tbl.LSDeleteReaction = append(tbl.LSDeleteReaction, &table.LSDeleteReaction{
			ThreadKey: int64(p.ThreadKey),
			MessageId: p.MessageID,
			ActorId:   int64(p.ActorFBID),
		})
	case "FBReadReceiptMessagingPayload":
		var p openReadReceiptPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return true, err
		} else if p.ReadReceipt == nil {
			return false, nil
		}
		tbl.LSUpdateReadReceipt = append(tbl.LSUpdateReadReceipt, &table.LSUpdateReadReceipt{
			ThreadKey:                int64(p.ThreadKey),
			ContactId:                int64(p.ReadReceipt.ParticipantFBID),
			ReadWatermarkTimestampMs: int64(p.ReadReceipt.WatermarkTimestampMs),
			ReadActionTimestampMs:    int64(p.ReadReceipt.ReadActionTimestampMs),
		})
	case "FBMarkReadMessagingPayload":
		var p openMarkReadPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return true, err
		}
		tbl.LSMarkThreadReadV2 = append(tbl.LSMarkThreadReadV2, &table.LSMarkThreadReadV2{
			ThreadKey:                    int64(p.ThreadKey),
			LastReadWatermarkTimestampMs: int64(p.ReadTimestampMs),
		})
	default:
		return false, nil
	}
	return true, nil
}

var openMentionTypes = map[string]string{
	"NONE":              "n",
	"COMMUNITY_CHANNEL": "cc",
	"PROFILE":           "p",
	"THREAD":            "t",
	"THREAD_ACTIVE":     "a",
	"SILENT":            "s",
	"THREAD_SHOUT":      "ts",
	"POLL":              "pl",
	"AI":                "ai",
	"ANONYMOUS":         "an",
	"ADMINS":            "ad",
}

func addOpenNewMessage(tbl *table.LSTable, p *openNewMessagePayload) error {
	msg := p.Message
	if msg == nil || msg.MessageID == "" {
		return fmt.Errorf("new message payload has no message")
	}
	threadKey := int64(p.ThreadKey)
	threadType := table.ONE_TO_ONE
	if p.ThreadFBID != 0 && p.ThreadFBID == p.ThreadKey {
		threadType = table.GROUP_THREAD
	}
	vte := &table.LSVerifyThreadExists{
		ThreadKey:  threadKey,
		ThreadType: threadType,
		FolderName: "inbox",
		SyncGroup:  1,
	}
	if p.BumpThread != nil {
		vte.ParentThreadKey = int64(p.BumpThread.ParentThreadKey)
	}
	for _, list := range p.ThreadListsByFolder {
		if list.Folder != nil && list.Folder.SystemFolder == "PENDING" {
			vte.FolderName = "pending"
			vte.ParentThreadKey = -1
			break
		}
	}
	tbl.LSVerifyThreadExists = append(tbl.LSVerifyThreadExists, vte)

	row := &table.LSInsertMessage{
		ThreadKey:          threadKey,
		TimestampMs:        int64(msg.TimestampMs),
		MessageId:          msg.MessageID,
		OfflineThreadingId: msg.OfflineThreadingID,
		SenderId:           int64(msg.SenderFBID),
		IsUnsent:           msg.IsUnsent,
		UnsentTimestampMs:  int64(msg.UnsentTimestampMs),
		IsForwarded:        msg.IsForwarded,
		ForwardScore:       int64(msg.ForwardScore),
		EditCount:          int64(msg.EditCount),
		ReplySourceId:      msg.RepliedToMessageID,
		ReplySnippet:       msg.ReplySnippet,
	}
	if reply := msg.RepliedToMessage; reply != nil {
		row.ReplySourceTimestampMs = int64(reply.TimestampMs)
		row.ReplyToUserId = int64(reply.SenderFBID)
		if reply.Sender != nil && reply.Sender.ID != 0 {
			row.ReplyToUserId = int64(reply.Sender.ID)
		}
	}
	if len(msg.Mentions) > 0 {
		ids := make([]string, len(msg.Mentions))
		offsets := make([]string, len(msg.Mentions))
		lengths := make([]string, len(msg.Mentions))
		mentionTypes := make([]string, len(msg.Mentions))
		for i, mention := range msg.Mentions {
			ids[i] = strconv.FormatInt(int64(mention.UserFBID), 10)
			offsets[i] = strconv.FormatInt(int64(mention.Offset), 10)
			lengths[i] = strconv.FormatInt(int64(mention.Length), 10)
			mentionTypes[i] = openMentionTypes[mention.ProfileRangeType]
		}
		row.MentionIds = strings.Join(ids, ",")
		row.MentionOffsets = strings.Join(offsets, ",")
		row.MentionLengths = strings.Join(lengths, ",")
		row.MentionTypes = strings.Join(mentionTypes, ",")
	}
	tbl.LSInsertMessage = append(tbl.LSInsertMessage, row)

	content := msg.Content
	if content == nil {
		return nil
	}
	row.Text = content.TextBody
	row.TextHasLinks = content.TextHasLinks
	switch content.TypeName {
	case "FBMessageImagesContent":
		addOpenBlobs(tbl, row, content.Images, table.AttachmentTypeImage)
	case "FBMessageVideosContent":
		addOpenBlobs(tbl, row, content.Videos, table.AttachmentTypeVideo)
	case "FBMessageAudiosContent":
		addOpenBlobs(tbl, row, content.Audios, table.AttachmentTypeAudio)
	case "FBMessageFilesContent":
		addOpenBlobs(tbl, row, content.Files, table.AttachmentTypeFile)
	case "FBMessageMultiMediaContent":
		for i, blob := range content.OrderedImagesVideos {
			attType := table.AttachmentTypeImage
			if blob.TypeName == "MessageVideoAttachment" {
				attType = table.AttachmentTypeVideo
			}
			tbl.LSInsertBlobAttachment = append(tbl.LSInsertBlobAttachment, openBlobRow(row, blob, attType, i))
		}
	case "FBMessageGifsContent":
		for i, gif := range content.AnimatedMedia {
			tbl.LSInsertBlobAttachment = append(tbl.LSInsertBlobAttachment, openGIFRow(row, gif, i))
		}
	case "FBMessageStickerContent":
		if content.StickerFBID != "" {
			row.StickerId, _ = strconv.ParseInt(content.StickerFBID, 10, 64)
			tbl.LSInsertStickerAttachment = append(tbl.LSInsertStickerAttachment, &table.LSInsertStickerAttachment{
				PlayableUrl:                      content.AnimatedURL,
				PlayableUrlExpirationTimestampMs: int64(content.AnimatedURLExpirationTimestampS),
				PlayableUrlMimeType:              "image/webp",
				PreviewUrl:                       content.PreviewURL,
				PreviewUrlExpirationTimestampMs:  int64(content.PreviewURLExpirationTimestampS),
				PreviewUrlMimeType:               "image/png",
				PreviewWidth:                     int64(content.PreviewWidth),
				PreviewHeight:                    int64(content.PreviewHeight),
				AccessibilitySummaryText:         content.AltText,
				ThreadKey:                        threadKey,
				TimestampMs:                      row.TimestampMs,
				MessageId:                        row.MessageId,
				AttachmentFbid:                   content.StickerFBID,
			})
		}
	case "FBMessageXMAContent":
		if content.XMA != nil {
			addOpenXMA(tbl, row, content.XMA)
		}
	case "FBMessageXMATContent":
		row.IsAdminMessage = true
		if content.XMAT != nil {
			row.Text = content.XMAT.Text
		}
	}
	return nil
}

func openSecondsToMs(s openInt) int64 {
	return int64(s) * 1000
}

func openBlobMimeType(blob *openBlob, cdnMime string) string {
	if blob.MimeType != "" {
		return blob.MimeType
	} else if cdnMime == "" {
		return ""
	} else if cdnMime == "MP4" {
		return "video/mp4"
	}
	return "image/" + strings.ToLower(cdnMime)
}

func addOpenBlobs(tbl *table.LSTable, msg *table.LSInsertMessage, blobs []*openBlob, attType table.AttachmentType) {
	for i, blob := range blobs {
		tbl.LSInsertBlobAttachment = append(tbl.LSInsertBlobAttachment, openBlobRow(msg, blob, attType, i))
	}
}

func openBlobRow(msg *table.LSInsertMessage, blob *openBlob, attType table.AttachmentType, index int) *table.LSInsertBlobAttachment {
	row := &table.LSInsertBlobAttachment{
		Filename:                         blob.Filename,
		Filesize:                         int64(blob.Filesize),
		HasMedia:                         attType != table.AttachmentTypeFile,
		PlayableUrl:                      blob.CDNURL,
		PlayableUrlFallback:              blob.CDNFallbackURL,
		PlayableUrlExpirationTimestampMs: openSecondsToMs(blob.CDNURLExpirationTimestampS),
		PlayableUrlMimeType:              openBlobMimeType(blob, blob.CDNURLMimeType),
		DashManifest:                     blob.DashManifest,
		PreviewUrl:                       blob.PreviewCDNURL,
		PreviewUrlFallback:               blob.PreviewCDNFallbackURL,
		PreviewUrlExpirationTimestampMs:  openSecondsToMs(blob.PreviewCDNURLExpirationTimeS),
		PreviewUrlMimeType:               openBlobMimeType(&openBlob{}, blob.PreviewCDNURLMimeType),
		PreviewUrlLarge:                  blob.PreviewCDNURL,
		PreviewWidth:                     int64(blob.PreviewWidth),
		PreviewHeight:                    int64(blob.PreviewHeight),
		PlayableDurationMs:               int64(blob.PlayableDurationMs),
		SamplingFrequencyHz:              int64(blob.SamplingFrequencyHz),
		AttachmentIndex:                  int64(index),
		ThreadKey:                        msg.ThreadKey,
		AttachmentType:                   attType,
		TimestampMs:                      msg.TimestampMs,
		MessageId:                        msg.MessageId,
		AttachmentFbid:                   blob.AttachmentFBID,
	}
	if attType == table.AttachmentTypeImage {
		row.PlayableUrlMimeType = "image/jpeg"
		row.PreviewUrlMimeType = "image/jpeg"
	}
	if len(blob.WaveformData) > 0 {
		points := make([]string, len(blob.WaveformData))
		for i, point := range blob.WaveformData {
			points[i] = strconv.FormatFloat(math.Round(point*1000)/1000, 'f', -1, 64)
		}
		row.WaveformData = strings.Join(points, ",")
	}
	return row
}

func openGIFRow(msg *table.LSInsertMessage, gif *openGIF, index int) *table.LSInsertBlobAttachment {
	row := &table.LSInsertBlobAttachment{
		Filename:                         "gif-" + gif.AttachmentFBID,
		HasMedia:                         true,
		PlayableUrl:                      gif.MP4URL,
		PlayableUrlExpirationTimestampMs: openSecondsToMs(gif.MP4URLExpirationTimeS),
		PlayableUrlMimeType:              "video/mp4",
		PreviewUrl:                       gif.WebPURL,
		PreviewUrlExpirationTimestampMs:  openSecondsToMs(gif.WebPURLExpirationTimeS),
		PreviewUrlMimeType:               "image/webp",
		PreviewUrlLarge:                  gif.WebPURL,
		PreviewWidth:                     int64(gif.PreviewWidth),
		PreviewHeight:                    int64(gif.PreviewHeight),
		AttachmentIndex:                  int64(index),
		ThreadKey:                        msg.ThreadKey,
		AttachmentType:                   table.AttachmentTypeAnimatedImage,
		TimestampMs:                      msg.TimestampMs,
		MessageId:                        msg.MessageId,
		AttachmentFbid:                   gif.AttachmentFBID,
		TitleText:                        gif.TitleText,
	}
	if gif.Attribution != nil {
		row.AttributionAppId = int64(gif.Attribution.AppID)
		row.AttributionAppName = gif.Attribution.AppName
		row.AttributionAppIcon = gif.Attribution.AppIcon
	}
	return row
}

func addOpenXMA(tbl *table.LSTable, msg *table.LSInsertMessage, xma *openXMA) {
	if xma.TypeName != "MessageStandardXMALayout" && xma.TypeName != "MessageStandardDXMALayout" {
		return
	} else if xma.TitleText == "" && (xma.PreviewImage == nil || xma.PreviewImage.URL == "") {
		return
	}
	attachmentFBID := "ee." + msg.MessageId
	row := &table.LSInsertXmaAttachment{
		ThreadKey:       msg.ThreadKey,
		AttachmentType:  table.AttachmentTypeXMA,
		TimestampMs:     msg.TimestampMs,
		MessageId:       msg.MessageId,
		AttachmentFbid:  attachmentFBID,
		CollapsibleId:   int64(xma.CollapsibleID),
		ActionUrl:       xma.TargetURL,
		TitleText:       xma.TitleText,
		SubtitleText:    xma.SubtitleText,
		DescriptionText: xma.DescriptionText,
		SourceText:      xma.SourceText,
		HeaderTitle:     xma.HeaderTitleText,
		CaptionBodyText: xma.CaptionBodyText,
		TargetId:        int64(xma.TargetID),
		IsSharable:      true,
	}
	if img := xma.PreviewImage; img != nil {
		row.PreviewUrl = img.URL
		row.PreviewUrlFallback = img.FallbackURL
		row.PreviewUrlMimeType = img.MimeType
		if row.PreviewUrlMimeType == "" && img.URL != "" {
			row.PreviewUrlMimeType = "image/jpeg"
		}
		row.PreviewUrlLarge = img.URL
		row.PreviewWidth = int64(img.Width)
		row.PreviewHeight = int64(img.Height)
		row.PreviewUrlExpirationTimestampMs = int64(img.URLExpirationTimestampMs)
	}
	if xma.Favicon != nil {
		row.FaviconUrl = xma.Favicon.URL
		row.FaviconUrlFallback = xma.Favicon.FallbackURL
	}
	tbl.LSInsertXmaAttachment = append(tbl.LSInsertXmaAttachment, row)
	if cta := xma.DefaultCTA; cta != nil {
		ctaType := cta.CTAType
		if ctaType == "" {
			ctaType = "fallback"
		}
		if cta.ActionURL != "" {
			row.ActionUrl = cta.ActionURL
		}
		tbl.LSInsertAttachmentCta = append(tbl.LSInsertAttachmentCta, &table.LSInsertAttachmentCta{
			AttachmentFbid:    attachmentFBID,
			ThreadKey:         msg.ThreadKey,
			MessageId:         msg.MessageId,
			Title:             cta.Title,
			Type_:             ctaType,
			ActionUrl:         cta.ActionURL,
			NativeUrl:         cta.NativeURL,
			ActionContentBlob: cta.ActionContentBlob,
			TargetId:          int64(cta.TargetID),
		})
	}
}
