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

package directtypes

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exmaps"
	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type Item struct {
	ItemID            string             `json:"item_id"`
	MessageID         string             `json:"message_id"`
	ClientContext     string             `json:"client_context"`
	UserID            int64              `json:"user_id"`
	Timestamp         jsontime.UnixMicro `json:"timestamp"`
	ItemType          string             `json:"item_type"`
	IsSentByViewer    bool               `json:"is_sent_by_viewer"`
	EditCount         int                `json:"edit_count"`
	Text              string             `json:"text"`
	MentionedEntities []*MentionedEntity `json:"mentioned_entities"`
	RepliedToMessage  *Item              `json:"replied_to_message"`
	Media             *Media             `json:"media"`
	VisualMedia       *VisualMedia       `json:"visual_media"`
	AuxiliaryText     string             `json:"auxiliary_text"`
	OriginalMediaIGID int64              `json:"original_media_igid"`
	MediaShare        *Media             `json:"media_share"`
	Profile           *User              `json:"profile"`
	Link              *struct {
		Text        string `json:"text"`
		LinkContext *struct {
			LinkURL      string `json:"link_url"`
			LinkTitle    string `json:"link_title"`
			LinkSummary  string `json:"link_summary"`
			LinkImageURL string `json:"link_image_url"`
		} `json:"link_context"`
	} `json:"link"`
	VoiceMedia *struct {
		Media *struct {
			ID    types.StringOrNumber `json:"id"`
			Audio *struct {
				AudioSrc   string `json:"audio_src"`
				DurationMS int    `json:"duration"`
				Fallback   *struct {
					AudioSrc string `json:"audio_src"`
				} `json:"fallback"`
			} `json:"audio"`
		} `json:"media"`
	} `json:"voice_media"`
	AnimatedMedia *struct {
		Images map[string]*struct {
			URL    string `json:"url"`
			MP4    string `json:"mp4"`
			WebP   string `json:"webp"`
			Width  string `json:"width"`
			Height string `json:"height"`
		} `json:"images"`
		IsSticker bool   `json:"is_sticker"`
		AltText   string `json:"alt_text"`
	} `json:"animated_media"`
	ActionLog          *ActionLog   `json:"action_log"`
	VideoCallEvent     *ActionLog   `json:"video_call_event"`
	DirectGroupPoll    []*GroupPoll `json:"direct_group_poll_v1"`
	Placeholder        *Placeholder `json:"placeholder"`
	ExpiredPlaceholder *Placeholder `json:"expired_placeholder"`
	Clip               *struct {
		Clip *Media `json:"clip"`
	} `json:"clip"`
	FelixShare *struct {
		Video *Media `json:"video"`
	} `json:"felix_share"`
	StoreSticker *struct {
		ImageURL    string `json:"image_url"`
		ImageWidth  int    `json:"image_width"`
		ImageHeight int    `json:"image_height"`
		AltText     string `json:"alt_text"`
	} `json:"store_sticker"`
	Like      string `json:"like"`
	Reaction  string `json:"reaction"`
	LegacyXMA *XMA   `json:"xma"`
	XMA       []*XMA `json:"-"`
	Reactions *struct {
		Emojis []*struct {
			Timestamp jsontime.UnixMicro `json:"timestamp"`
			SenderID  int64              `json:"sender_id"`
			Emoji     string             `json:"emoji"`
		} `json:"emojis"`
	} `json:"reactions"`
}

type Placeholder struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

type ActionLog struct {
	Description string `json:"description"`
}

type XMA struct {
	slidetypes.XMAContent
	VerifiedType      int                         `json:"verified_type"`
	PreviewLayoutType int                         `json:"preview_layout_type"`
	XMALayoutType     int                         `json:"xma_layout_type"`
	IGTemplateType    string                      `json:"ig_template_type"`
	PreviewURL        string                      `json:"preview_url"`
	PreviewWidth      int                         `json:"preview_width"`
	PreviewHeight     int                         `json:"preview_height"`
	PreviewMediaFBID  types.StringOrNumber        `json:"preview_media_fbid"`
	PreviewURLInfo    *slidetypes.XMAPreviewImage `json:"preview_url_info"`
	PlayableURLInfo   *slidetypes.XMAPreviewImage `json:"playable_url_info"`
	ImageVersions2    responses.ImageVersions2    `json:"image_versions2"`
}

type MentionedEntity struct {
	FBID            string `json:"fbid"`
	Offset          int    `json:"offset"`
	Length          int    `json:"length"`
	InteropUserType int    `json:"interop_user_type"`
	IGID            string `json:"igid"`
}

type Media struct {
	ID             types.StringOrNumber      `json:"id"`
	MediaType      int                       `json:"media_type"`
	ImageVersions2 responses.ImageVersions2  `json:"image_versions2"`
	VideoVersions  []responses.VideoVersions `json:"video_versions"`
	FileVersions   []*FileVersion            `json:"file_versions"`
}

type FileVersion struct {
	TitleText           string `json:"title_text"`
	PlayableURL         string `json:"playable_url"`
	PlayableURLFallback string `json:"playable_url_fallback"`
}

type VisualMedia struct {
	Media    *Media `json:"media"`
	ViewMode string `json:"view_mode"`
}

const EndCursor = "MINCURSOR"

var ErrEmptyItemDict = errors.New("empty item dict")

type PandoMessageList struct {
	Edges []struct {
		Node struct {
			FullItemDict string `json:"full_item_dict"`
		} `json:"node"`
	} `json:"edges"`
	PageInfo struct {
		HasPreviousPage bool   `json:"has_previous_page"`
		StartCursor     string `json:"start_cursor"`
	} `json:"page_info"`
}

func (list *PandoMessageList) Parse() (items []*Item, olderCursor string, err error) {
	items = make([]*Item, 0, len(list.Edges))
	for _, edge := range list.Edges {
		if edge.Node.FullItemDict == "" {
			return nil, "", ErrEmptyItemDict
		}
		var item Item
		if err = json.Unmarshal([]byte(edge.Node.FullItemDict), &item); err != nil {
			return nil, "", fmt.Errorf("failed to parse item: %w", err)
		}
		items = append(items, &item)
	}
	slices.Reverse(items)
	if list.PageInfo.HasPreviousPage && list.PageInfo.StartCursor != EndCursor {
		olderCursor = list.PageInfo.StartCursor
	}
	return items, olderCursor, nil
}

type GroupPoll struct {
	ListItemsID json.Number        `json:"list_items_id"`
	Question    string             `json:"list_items_description_text"`
	ActionLog   *ActionLog         `json:"action_log"`
	Options     []*GroupPollOption `json:"-"`
}

type GroupPollOption struct {
	ID         json.Number   `json:"id"`
	Title      string        `json:"text"`
	VoteCount  int           `json:"-"`
	VoterIGIDs []json.Number `json:"voter_igids"`
}

type GroupPollVote struct {
	ID      int64 `json:"id"`
	IsVoted bool  `json:"is_voted"`
}

type GroupPollDetails struct {
	PollID   json.Number        `json:"poll_question_id"`
	Question string             `json:"poll_question_text"`
	Options  []*GroupPollOption `json:"options"`
}

func (d *GroupPollDetails) GroupPoll() *GroupPoll {
	return &GroupPoll{ListItemsID: d.PollID, Question: d.Question, Options: d.Options}
}

func (gp *GroupPoll) UnmarshalJSON(data []byte) error {
	type plainGroupPoll GroupPoll
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, (*plainGroupPoll)(gp)); err != nil {
		return err
	} else if err = json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for i := 1; fields["list_item_id_"+strconv.Itoa(i)] != nil; i++ {
		field := func(key string, into any) error {
			if raw, ok := fields[key+"_"+strconv.Itoa(i)]; ok {
				return json.Unmarshal(raw, into)
			}
			return nil
		}
		var option GroupPollOption
		err := cmp.Or(
			field("list_item_id", &option.ID),
			field("list_item_title_text", &option.Title),
			field("list_item_total_votes_count", &option.VoteCount),
			field("list_item_voter_igids", &option.VoterIGIDs),
		)
		if err != nil {
			gp.Options = nil
			return nil
		}
		gp.Options = append(gp.Options, &option)
	}
	return nil
}

func (gp *GroupPoll) ToSlide(userFBIDs map[int64]int64) *slidetypes.MessageContentPoll {
	pollID, _ := gp.ListItemsID.Int64()
	if pollID == 0 || len(gp.Options) == 0 {
		return nil
	}
	poll := &slidetypes.MessageContentPoll{PollID: pollID, Question: gp.Question}
	for _, option := range gp.Options {
		optionID, _ := option.ID.Int64()
		converted := slidetypes.PollOption{ID: optionID, Text: option.Title, Truncated: option.VoteCount > len(option.VoterIGIDs)}
		for _, voter := range option.VoterIGIDs {
			pk, _ := voter.Int64()
			if fbid := userFBIDs[pk]; fbid != 0 {
				converted.VoterFBIDs = append(converted.VoterFBIDs, fbid)
			} else {
				converted.Truncated = true
			}
		}
		poll.Options = append(poll.Options, converted)
	}
	return poll
}

func ItemIDAt(ts time.Time) string {
	return new(big.Int).Lsh(big.NewInt(ts.UnixMilli()*1000), 64).String()
}

func ItemIDTime(id string) (time.Time, bool) {
	parsed, ok := new(big.Int).SetString(id, 10)
	if !ok {
		return time.Time{}, false
	}
	return time.UnixMicro(parsed.Rsh(parsed, 64).Int64()), true
}

func ItemUserPKs(items []*Item) []int64 {
	var pks []int64
	for _, item := range items {
		if !item.IsSentByViewer {
			pks = append(pks, item.UserID)
		}
		if item.RepliedToMessage != nil {
			pks = append(pks, item.RepliedToMessage.UserID)
		}
		if item.Reactions != nil {
			for _, react := range item.Reactions.Emojis {
				pks = append(pks, react.SenderID)
			}
		}
	}
	return pks
}

func ItemPollVoterPKs(items []*Item) []int64 {
	var pks []int64
	for _, item := range items {
		if len(item.DirectGroupPoll) > 0 && item.DirectGroupPoll[0] != nil {
			pks = append(pks, item.DirectGroupPoll[0].VoterPKs()...)
		}
	}
	return pks
}

func (gp *GroupPoll) VoterPKs() []int64 {
	var pks []int64
	for _, option := range gp.Options {
		for _, voter := range option.VoterIGIDs {
			if pk, _ := voter.Int64(); pk != 0 {
				pks = append(pks, pk)
			}
		}
	}
	return pks
}

var ErrUnresolvedSender = errors.New("item sender isn't resolved")

func ItemsToSlide(
	ctx context.Context, items []*Item, userFBIDs map[int64]int64, viewerFBID int64, olderCursor string,
) (*slidetypes.SlideMessages, error) {
	out := &slidetypes.SlideMessages{}
	for _, item := range items {
		if item.Ignored() {
			continue
		} else if _, ok := userFBIDs[item.UserID]; !ok && !item.IsSentByViewer {
			return nil, fmt.Errorf("%w (user %d in %s item %s)", ErrUnresolvedSender, item.UserID, item.ItemType, item.MessageID)
		}
		msg := item.ToSlide(userFBIDs, viewerFBID)
		if msg == nil {
			zerolog.Ctx(ctx).Warn().Str("item_type", item.ItemType).Msg("Skipping native item without a message ID")
			continue
		}
		out.Edges = append(out.Edges, slidetypes.Node[*slidetypes.Message]{Node: msg})
	}
	if len(items) > 0 {
		out.PageInfo.EndCursor = olderCursor
		out.PageInfo.HasNextPage = olderCursor != ""
	}
	return out, nil
}

func (item *Item) ToSlide(userFBIDs map[int64]int64, viewerFBID int64) *slidetypes.Message {
	if item.MessageID == "" {
		return nil
	}
	msg := &slidetypes.Message{
		ID:                 item.MessageID,
		SenderFBID:         userFBIDs[item.UserID],
		SenderIGID:         item.UserID,
		TimestampMS:        jsontime.UnixMilliString{Time: item.Timestamp.Truncate(time.Millisecond)},
		OfflineThreadingID: item.ClientContext,
		IGItemID:           item.ItemID,
		IGItemType:         item.ItemType,
	}
	if item.IsSentByViewer {
		msg.SenderFBID = viewerFBID
	}
	msg.Content.Content = item.slideContent(msg, userFBIDs)
	if msg.Content.Content == nil {
		msg.Content.Content = slidetypes.MessageContentUnknown{"item_type": item.ItemType}
	}
	for _, entity := range item.MentionedEntities {
		if fbid, _ := strconv.ParseInt(entity.FBID, 10, 64); fbid != 0 && entity.InteropUserType == 0 {
			msg.Mentions = append(msg.Mentions, &slidetypes.Mention{
				Offset:           entity.Offset,
				Length:           entity.Length,
				ProfileRangeType: slidetypes.ProfileRangeTypeProfile,
				UserFBID:         fbid,
			})
		}
	}
	if reply := item.RepliedToMessage; reply != nil && reply.MessageID != "" {
		msg.RepliedToMessageID = reply.MessageID
		if fbid := userFBIDs[reply.UserID]; fbid != 0 {
			msg.RepliedToMessage = &slidetypes.Message{SenderFBID: fbid}
		}
	}
	if item.Reactions != nil {
		for _, react := range item.Reactions.Emojis {
			if fbid := userFBIDs[react.SenderID]; fbid != 0 {
				msg.Reactions = append(msg.Reactions, &slidetypes.Reaction{
					Reaction:            react.Emoji,
					ReactionTimestampMS: jsontime.UnixMilliString{Time: react.Timestamp.Truncate(time.Millisecond)},
					SenderFBID:          fbid,
				})
			}
		}
	}
	return msg
}

func (item *Item) slideContent(msg *slidetypes.Message, userFBIDs map[int64]int64) slidetypes.MessageContent {
	switch item.ItemType {
	case "text":
		return &slidetypes.MessageContentText{TextBody: item.Text}
	case "media", "media_share", "clip", "felix_share":
		media := item.sharedMedia()
		if media != nil && len(media.FileVersions) > 0 {
			return media.FileVersions[0].file(mediaFBID(media.ID))
		}
		att := media.attachment()
		if att == nil {
			return nil
		} else if media.MediaType == 2 {
			return &slidetypes.MessageContentVideo{Videos: []*slidetypes.Attachment{att}}
		}
		return &slidetypes.MessageContentImage{Attachments: []*slidetypes.Attachment{att}}
	case "raven_media", "visual_media":
		if item.VisualMedia == nil {
			return nil
		}
		raven := slidetypes.MessageContentRavenImage{
			ViewMode:   item.VisualMedia.viewMode(),
			Attachment: item.VisualMedia.Media.attachment(),
		}
		if item.VisualMedia.Media != nil && item.VisualMedia.Media.MediaType == 2 {
			return new(slidetypes.MessageContentRavenVideo(raven))
		}
		return &raven
	case "link":
		if item.Link == nil {
			return nil
		}
		lc := item.Link.LinkContext
		if lc == nil || lc.LinkURL == "" {
			return &slidetypes.MessageContentText{TextBody: item.Link.Text}
		}
		return &slidetypes.MessageContentXMA{
			XMATextBody: item.Link.Text,
			XMA: &slidetypes.XMAContent{
				TargetURL:    lc.LinkURL,
				TitleText:    lc.LinkTitle,
				SubtitleText: lc.LinkSummary,
				PreviewImage: previewImage(lc.LinkImageURL, 0, 0),
			},
		}
	case "voice_media":
		if item.VoiceMedia == nil || item.VoiceMedia.Media == nil || item.VoiceMedia.Media.Audio == nil {
			return nil
		}
		audio := item.VoiceMedia.Media.Audio
		att := &slidetypes.AudioAttachment{
			AttachmentFBID:     mediaFBID(item.VoiceMedia.Media.ID),
			AttachmentCDNURL:   audio.AudioSrc,
			PlayableDurationMS: audio.DurationMS,
		}
		if audio.Fallback != nil {
			att.IGFallbackURL = audio.Fallback.AudioSrc
		}
		if att.AttachmentCDNURL == "" && att.IGFallbackURL == "" {
			return nil
		}
		return &slidetypes.MessageContentAudio{AudioAttachments: []*slidetypes.AudioAttachment{att}}
	case "animated_media":
		if item.AnimatedMedia == nil || item.AnimatedMedia.Images["fixed_height"] == nil {
			return nil
		}
		img := item.AnimatedMedia.Images["fixed_height"]
		width, _ := strconv.Atoi(img.Width)
		height, _ := strconv.Atoi(img.Height)
		return &slidetypes.MessageContentAnimatedMedia{AnimatedMedia: []*slidetypes.AnimatedAttachment{{
			PreviewCDNURL:     img.URL,
			AttachmentWebpURL: img.WebP,
			AttachmentMP4URL:  img.MP4,
			PreviewWidth:      width,
			PreviewHeight:     height,
			IsSticker:         item.AnimatedMedia.IsSticker,
			AltText:           item.AnimatedMedia.AltText,
		}}}
	case "action_log":
		if item.ActionLog != nil {
			msg.IGDSnippet = item.ActionLog.Description
			return &slidetypes.MessageContentAdminText{}
		}
	case "video_call_event":
		if item.VideoCallEvent != nil {
			msg.ContentType = "IG_VIDEO_CALL_XMAT"
			msg.IGDSnippet = item.VideoCallEvent.Description
			return &slidetypes.MessageContentAdminText{}
		}
	case "direct_group_poll_v1":
		if len(item.DirectGroupPoll) > 0 && item.DirectGroupPoll[0] != nil && item.DirectGroupPoll[0].ActionLog != nil {
			msg.ContentType = "GROUP_POLL_XMAT"
			msg.IGDSnippet = item.DirectGroupPoll[0].ActionLog.Description
			if poll := item.DirectGroupPoll[0].ToSlide(userFBIDs); poll != nil {
				return poll
			}
			return &slidetypes.MessageContentAdminText{}
		}
	case "like":
		return &slidetypes.MessageContentText{TextBody: item.Like}
	case "reaction":
		return &slidetypes.MessageContentText{TextBody: item.Reaction}
	case "placeholder", "expired_placeholder":
		if ph := cmp.Or(item.Placeholder, item.ExpiredPlaceholder); ph != nil {
			return ph.toSlide()
		}
	case "profile":
		if item.Profile != nil && item.Profile.Username != "" {
			return &slidetypes.MessageContentXMA{XMA: &slidetypes.XMAContent{
				TargetURL:    "https://www.instagram.com/" + item.Profile.Username + "/",
				TitleText:    cmp.Or(item.Profile.FullName, item.Profile.Username),
				PreviewImage: previewImage(item.Profile.ProfilePicURL, 0, 0),
			}}
		}
	case "store_sticker":
		if item.StoreSticker == nil || item.StoreSticker.ImageURL == "" {
			return nil
		}
		return &slidetypes.MessageContentSticker{
			AltText:       item.StoreSticker.AltText,
			PreviewURL:    item.StoreSticker.ImageURL,
			PreviewWidth:  item.StoreSticker.ImageWidth,
			PreviewHeight: item.StoreSticker.ImageHeight,
		}
	case "avatar_sticker":
		if len(item.XMA) > 0 && item.XMA[0] != nil {
			if img := item.XMA[0].previewImage(); img != nil {
				return &slidetypes.MessageContentSticker{PreviewURL: img.URL, PreviewWidth: img.Width, PreviewHeight: img.Height}
			}
		}
	case "generic_xma":
		if len(item.XMA) > 0 && item.XMA[0] != nil && item.XMA[0].XMALayoutType == xmaLayoutMultiMedia {
			content := &slidetypes.MessageContentMultiMedia{}
			for _, xma := range item.XMA {
				if att := xma.attachment(); att != nil {
					att.AttachmentFBID = mediaFBID(xma.PreviewMediaFBID)
					content.Attachments = append(content.Attachments, att)
				}
			}
			if len(content.Attachments) == 0 {
				return nil
			}
			return content
		}
		xma := item.LegacyXMA
		if xma == nil && len(item.XMA) > 0 {
			xma = item.XMA[0]
		}
		if xma != nil {
			content := xma.toSlide(item)
			switch {
			case xma.XMALayoutType == xmaLayoutNoteReply || strings.HasPrefix(xma.TargetURL, "instagram://direct-notes"):
				msg.ContentType = "INSTAGRAM_MESSAGING_NOTE_XMA"
				content.EyebrowText = item.AuxiliaryText
				content.PreviewImage = nil
			case xma.XMALayoutType == xmaLayoutExpiredPlaceholder && content.PreviewImage == nil && xma.IGTemplateType == "expired_remix_reply_placeholder":
				content.EyebrowText = item.AuxiliaryText
			case content.PreviewImage != nil && ((xma.XMALayoutType == xmaLayoutPortrait && xma.IsQuoted) || (xma.XMALayoutType == 0 && item.Text != "" && item.AuxiliaryText != "" && xma.TitleText != "" && xma.SubtitleText != "")):
				msg.ContentType = "INSTAGRAM_MESSAGING_MEDIA_NOTE"
				content.IsQuoted = true
				content.EyebrowText = item.AuxiliaryText
			}
			return &slidetypes.MessageContentXMA{XMA: content, XMATextBody: item.Text}
		}
		fallthrough
	default:
		xma := item.LegacyXMA
		if xma == nil && len(item.XMA) > 0 {
			xma = item.XMA[0]
		}
		if xma != nil {
			return &slidetypes.MessageContentXMA{XMA: xma.toSlide(item), XMATextBody: item.Text}
		} else if item.Placeholder != nil {
			return item.Placeholder.toSlide()
		}
	}
	return nil
}

func (ph *Placeholder) toSlide() *slidetypes.MessageContentXMA {
	return &slidetypes.MessageContentXMA{XMA: &slidetypes.XMAContent{
		TitleText:       ph.Title,
		CaptionBodyText: ph.Message,
	}}
}

func (vm *VisualMedia) viewMode() slidetypes.RavenViewMode {
	switch vm.ViewMode {
	case "once", "":
		return slidetypes.RavenViewModeViewOnce
	case "replayable":
		return slidetypes.RavenViewModeViewTwice
	case "permanent":
		return slidetypes.RavenViewModeKeepInChat
	default:
		return slidetypes.RavenViewMode(-1)
	}
}

func (item *Item) sharedMedia() *Media {
	switch {
	case item.Clip != nil:
		return item.Clip.Clip
	case item.FelixShare != nil:
		return item.FelixShare.Video
	}
	return cmp.Or(item.Media, item.MediaShare)
}

func (media *Media) attachment() *slidetypes.Attachment {
	if media == nil {
		return nil
	}
	url, width, height, fallbackURL := responses.BestURL(media.VideoVersions, media.ImageVersions2)
	if url == "" {
		return nil
	}
	return &slidetypes.Attachment{
		AttachmentFBID:   mediaFBID(media.ID),
		AttachmentCDNURL: url,
		PreviewWidth:     width,
		PreviewHeight:    height,
		IGFallbackURL:    fallbackURL,
	}
}

func (fv *FileVersion) file(fbid string) slidetypes.MessageContent {
	fileURL := fv.PlayableURL
	if parsed, err := url.Parse(fileURL); err == nil && parsed.Host == "l.facebook.com" {
		fileURL = parsed.Query().Get("u")
	}
	if fileURL == "" && fv.PlayableURLFallback == "" {
		return nil
	}
	return &slidetypes.MessageContentFile{
		Attachment: &slidetypes.Attachment{AttachmentFBID: fbid, AttachmentCDNURL: fileURL, IGFallbackURL: fv.PlayableURLFallback},
		FileName:   fv.TitleText,
	}
}

func mediaFBID(id types.StringOrNumber) string {
	fbid, _, _ := strings.Cut(string(id), "_")
	return fbid
}

var xmaItemTypes = exmaps.NewSetWithItems([]string{
	"xma_media_share", "xma_clip", "xma_story_share", "xma_reel_share", "xma_reel_mention", "xma_profile", "xma_link",
	"xma_live_viewer_invite", "xma_product_share", "xma_felix_share", "xma_ar_effect", "generic_xma", "generic_template",
	"hscroll_share", "ig_rooms_xma", "location_share_xma", "reels_audio_share", "music", "ig_ai_music_clip",
	"shop_share", "shops_collection_share", "collections_share", "public_collections_share", "appointment_booking",
	"book_now_link_share", "p2p_payment", "p2b_order", "fbpay_referral", "fundraiser", "info_center", "info_center_fact",
	"destination", "avatar_sticker", "animated_avatar_sticker", "ai_sticker", "memu_sticker", "comment_reshare",
	"repost_reply", "cutout_sticker", "ify_content", "ai_group_activity",
})

var ignoredItemTypes = exmaps.NewSetWithItems([]string{"avatar_reaction", "drag_and_drop_reaction", "profile_picture_reaction"})

func (item *Item) Ignored() bool {
	return ignoredItemTypes.Has(item.ItemType)
}

func (item *Item) UnmarshalJSON(data []byte) error {
	type plainItem Item
	if err := json.Unmarshal(data, (*plainItem)(item)); err != nil || !xmaItemTypes.Has(item.ItemType) {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	} else if json.Unmarshal(fields[item.ItemType], &item.XMA) != nil {
		item.XMA = nil
	}
	return nil
}

func (xma *XMA) attachment() *slidetypes.Attachment {
	if xma == nil {
		return nil
	} else if info := xma.PlayableURLInfo; info != nil && info.URL != "" {
		return &slidetypes.Attachment{AttachmentCDNURL: info.URL, PreviewWidth: info.Width, PreviewHeight: info.Height}
	} else if url, width, height, _ := responses.BestURL(nil, xma.ImageVersions2); url != "" {
		return &slidetypes.Attachment{AttachmentCDNURL: url, PreviewWidth: width, PreviewHeight: height}
	} else if img := xma.previewImage(); img != nil {
		return &slidetypes.Attachment{AttachmentCDNURL: img.URL, PreviewWidth: img.Width, PreviewHeight: img.Height}
	}
	return nil
}

func (xma *XMA) previewImage() *slidetypes.XMAPreviewImage {
	if info := xma.PreviewURLInfo; info != nil && info.URL != "" {
		return previewImage(info.URL, info.Width, info.Height)
	}
	return previewImage(xma.PreviewURL, xma.PreviewWidth, xma.PreviewHeight)
}

const (
	xmaLayoutPortrait           = 4
	xmaLayoutExpiredPlaceholder = 7
	xmaLayoutMultiMedia         = 9
	xmaLayoutNoteReply          = 19
)

func (xma *XMA) toSlide(item *Item) *slidetypes.XMAContent {
	content := &slidetypes.XMAContent{
		TargetURL:          xma.TargetURL,
		TitleText:          xma.TitleText,
		HeaderTitleText:    xma.HeaderTitleText,
		HeaderSubtitleText: xma.HeaderSubtitleText,
		SubtitleText:       xma.SubtitleText,
		CaptionBodyText:    xma.CaptionBodyText,
		PreviewImage:       xma.previewImage(),
		CTAButtons:         xma.CTAButtons,
	}
	for _, cta := range xma.CTAButtons {
		if content.TargetURL == "" && cta != nil && cta.CTAType == "xma_ig_comment_media_action_url" {
			content.TargetURL = cta.ActionURL
		}
	}
	switch item.ItemType {
	case "xma_story_share":
		content.EyebrowText = item.AuxiliaryText
	case "xma_clip", "xma_media_share":
		if item.OriginalMediaIGID != 0 {
			content.TargetID = strconv.FormatInt(item.OriginalMediaIGID, 10)
		}
	}
	return content
}

func previewImage(url string, width, height int) *slidetypes.XMAPreviewImage {
	if url == "" {
		return nil
	}
	return &slidetypes.XMAPreviewImage{URL: url, Width: width, Height: height}
}
