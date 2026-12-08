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
	"encoding/json"
	"strconv"
	"time"

	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
)

func (item *Item) ToSlide(userFBIDs map[int64]int64) *slidetypes.Message {
	msg := &slidetypes.Message{
		ID:          item.MessageID,
		SenderFBID:  userFBIDs[item.UserID],
		TimestampMS: toMilli(item.Timestamp),
		Mentions:    item.mentions(),
		IGItemID:    item.ItemID,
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
					ReactionTimestampMS: toMilli(react.Timestamp),
					SenderFBID:          fbid,
				})
			}
		}
	}
	msg.Content.Content = item.slideContent(msg)
	return msg
}

func (item *Item) mentions() slidetypes.MentionList {
	var mentions slidetypes.MentionList
	for _, entity := range item.MentionedEntities {
		if entity == nil || entity.InteropUserType != 0 {
			continue
		}
		fbid, _ := strconv.ParseInt(entity.FBID, 10, 64)
		if fbid == 0 {
			continue
		}
		mentions = append(mentions, &slidetypes.Mention{
			Offset:           entity.Offset,
			Length:           entity.Length,
			ProfileRangeType: slidetypes.ProfileRangeTypeProfile,
			UserFBID:         fbid,
		})
	}
	return mentions
}

func (item *Item) slideContent(msg *slidetypes.Message) slidetypes.MessageContent {
	switch item.ItemType {
	case "text":
		return &slidetypes.MessageContentText{TextBody: item.Text}
	case "link":
		if item.Link == nil {
			break
		} else if lc := item.Link.LinkContext; lc == nil || lc.LinkURL == "" {
			return &slidetypes.MessageContentText{TextBody: item.Link.Text}
		} else {
			return &slidetypes.MessageContentXMA{
				XMATextBody: item.Link.Text,
				XMA: &slidetypes.XMAContent{
					TargetURL:    lc.LinkURL,
					TitleText:    lc.LinkTitle,
					SubtitleText: lc.LinkSummary,
					PreviewImage: previewImage(lc.LinkImageURL, 0, 0),
				},
			}
		}
	case "media":
		if att := item.Media.attachment(); att == nil {
			break
		} else if item.Media.MediaType == MediaTypeVideo {
			return &slidetypes.MessageContentVideo{Videos: []*slidetypes.Attachment{att}}
		} else {
			return &slidetypes.MessageContentImage{Attachments: []*slidetypes.Attachment{att}}
		}
	case "voice_media":
		if item.VoiceMedia == nil || item.VoiceMedia.Media == nil || item.VoiceMedia.Media.Audio == nil {
			break
		}
		audio := item.VoiceMedia.Media.Audio
		return &slidetypes.MessageContentAudio{AudioAttachments: []*slidetypes.AudioAttachment{{
			AttachmentCDNURL:   audio.AudioSrc,
			PlayableDurationMS: audio.DurationMS,
		}}}
	case "animated_media":
		if att := item.AnimatedMedia.attachment(); att != nil {
			return &slidetypes.MessageContentAnimatedMedia{AnimatedMedia: []*slidetypes.AnimatedAttachment{att}}
		}
	case "raven_media":
		if item.VisualMedia == nil {
			break
		}
		raven := slidetypes.MessageContentRavenImage{
			ViewMode:   item.VisualMedia.viewMode(),
			Attachment: item.VisualMedia.Media.attachment(),
		}
		if item.VisualMedia.Media != nil && item.VisualMedia.Media.MediaType == MediaTypeVideo {
			return ptr.Ptr(slidetypes.MessageContentRavenVideo(raven))
		}
		return &raven
	case "action_log":
		if item.ActionLog != nil {
			msg.IGDSnippet = item.ActionLog.Description
			return &slidetypes.MessageContentAdminText{}
		}
	case "video_call_event":
		if item.VideoCallEvent != nil {
			msg.ContentType = slidetypes.ContentTypeVideoCall
			msg.IGDSnippet = item.VideoCallEvent.Description
			return &slidetypes.MessageContentAdminText{}
		}
	case "direct_group_poll_v1":
		if len(item.DirectGroupPoll) > 0 && item.DirectGroupPoll[0] != nil && item.DirectGroupPoll[0].ActionLog != nil {
			msg.ContentType = slidetypes.ContentTypeGroupPoll
			msg.IGDSnippet = item.DirectGroupPoll[0].ActionLog.Description
			return &slidetypes.MessageContentAdminText{}
		}
	case "placeholder":
		if item.Placeholder != nil {
			return &slidetypes.MessageContentXMA{XMA: &slidetypes.XMAContent{
				TitleText:       item.Placeholder.Title,
				CaptionBodyText: item.Placeholder.Message,
			}}
		}
	case "avatar_sticker":
		if len(item.AvatarSticker) > 0 && item.AvatarSticker[0] != nil {
			if img := item.AvatarSticker[0].previewImage(); img != nil {
				return &slidetypes.MessageContentSticker{PreviewURL: img.URL, PreviewWidth: img.Width, PreviewHeight: img.Height}
			}
		}
	case "generic_xma":
		if len(item.GenericXMA) > 0 && item.GenericXMA[0] != nil && item.GenericXMA[0].XMALayoutType == XMALayoutMultiPhoto {
			content := &slidetypes.MessageContentMultiMedia{}
			for _, xma := range item.GenericXMA {
				if xma == nil {
					continue
				} else if att := xma.attachment(); att != nil {
					content.Attachments = append(content.Attachments, att)
				}
			}
			if len(content.Attachments) > 0 {
				return content
			}
			break
		}
		fallthrough
	default:
		if xmas := item.xmaList(); len(xmas) > 0 && xmas[0] != nil {
			return &slidetypes.MessageContentXMA{XMA: xmas[0].toSlide(item), XMATextBody: item.Text}
		}
	}
	var unknown slidetypes.MessageContentUnknown
	_ = json.Unmarshal(item.raw, &unknown)
	return unknown
}

const (
	MediaTypeVideo      = 2
	XMALayoutMultiPhoto = 9
)

func (media *Media) attachment() *slidetypes.Attachment {
	if media == nil {
		return nil
	}
	best := bestVersion(media.VideoVersions)
	if best == nil && media.ImageVersions2 != nil {
		best = bestVersion(media.ImageVersions2.Candidates)
	}
	if best == nil {
		return nil
	}
	return &slidetypes.Attachment{
		AttachmentCDNURL: best.URL,
		PreviewWidth:     best.Width,
		PreviewHeight:    best.Height,
	}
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

func (am *AnimatedMedia) attachment() *slidetypes.AnimatedAttachment {
	if am == nil || am.Images["fixed_height"] == nil {
		return nil
	}
	img := am.Images["fixed_height"]
	width, _ := strconv.Atoi(img.Width)
	height, _ := strconv.Atoi(img.Height)
	return &slidetypes.AnimatedAttachment{
		PreviewCDNURL:     img.URL,
		AttachmentWebpURL: img.WebP,
		AttachmentMP4URL:  img.MP4,
		PreviewWidth:      width,
		PreviewHeight:     height,
		IsSticker:         am.IsSticker,
		AltText:           am.AltText,
	}
}

func (xma *XMA) attachment() *slidetypes.Attachment {
	if info := xma.PlayableURLInfo; info != nil && info.URL != "" {
		return &slidetypes.Attachment{AttachmentCDNURL: info.URL, PreviewWidth: info.Width, PreviewHeight: info.Height}
	}
	if xma.ImageVersions2 != nil {
		if best := bestVersion(xma.ImageVersions2.Candidates); best != nil {
			return &slidetypes.Attachment{AttachmentCDNURL: best.URL, PreviewWidth: best.Width, PreviewHeight: best.Height}
		}
	}
	if img := xma.previewImage(); img != nil {
		return &slidetypes.Attachment{AttachmentCDNURL: img.URL, PreviewWidth: img.Width, PreviewHeight: img.Height}
	}
	return nil
}

func (xma *XMA) previewImage() *slidetypes.XMAPreviewImage {
	if info := xma.PreviewURLInfo; info != nil && info.URL != "" {
		img := previewImage(info.URL, info.Width, info.Height)
		if info.Fallback != nil {
			img.FallbackURL = info.Fallback.URL
		}
		return img
	}
	return previewImage(xma.PreviewURL, xma.PreviewWidth, xma.PreviewHeight)
}

func (xma *XMA) toSlide(item *Item) *slidetypes.XMAContent {
	content := &slidetypes.XMAContent{
		TargetURL:          xma.TargetURL,
		TitleText:          xma.TitleText,
		SubtitleText:       xma.SubtitleText,
		HeaderTitleText:    xma.HeaderTitleText,
		HeaderSubtitleText: xma.HeaderSubtitleText,
		CaptionBodyText:    xma.CaptionBodyText,
		PreviewImage:       xma.previewImage(),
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

func bestVersion(versions []*Version) *Version {
	var best *Version
	for _, v := range versions {
		if v != nil && v.URL != "" && (best == nil || v.Width*v.Height > best.Width*best.Height) {
			best = v
		}
	}
	return best
}

func toMilli(ts jsontime.UnixMicro) jsontime.UnixMilliString {
	if ts.IsZero() {
		return jsontime.UnixMilliString{}
	}
	return jsontime.UnixMilliString{Time: time.UnixMilli(ts.UnixMilli())}
}

func (thread *Thread) KnownUserFBIDs(viewer *User) map[int64]int64 {
	fbids := make(map[int64]int64, len(thread.Users)+1)
	for _, user := range thread.Users {
		if user != nil && user.InteropMessagingUserFBID != 0 {
			fbids[user.PK] = user.InteropMessagingUserFBID
		}
	}
	if viewer != nil && viewer.InteropMessagingUserFBID != 0 {
		fbids[viewer.PK] = viewer.InteropMessagingUserFBID
	}
	return fbids
}

func ItemUserPKs(items []*Item) []int64 {
	var pks []int64
	for _, item := range items {
		if item == nil {
			continue
		}
		pks = append(pks, item.UserID)
		if item.RepliedToMessage != nil {
			pks = append(pks, item.RepliedToMessage.UserID)
		}
		if item.Reactions != nil {
			for _, react := range item.Reactions.Emojis {
				if react != nil {
					pks = append(pks, react.SenderID)
				}
			}
		}
	}
	return pks
}

func (thread *Thread) ToSlide(viewer *User, userFBIDs map[int64]int64) *slidetypes.ThreadInfo {
	info := &slidetypes.ThreadInfo{
		ID:         thread.ThreadV2ID,
		ThreadFBID: thread.ThreadV2ID,
		ThreadID:   thread.ThreadID,
		// The portal key: in 1:1 threads it's the other user's FBID, not thread_v2_id
		ThreadKey:               thread.MessagingThreadKey,
		IsGroup:                 thread.IsGroup,
		ThreadTitle:             thread.ThreadTitle,
		Viewer:                  viewer.toSlide(),
		LastActivityTimestampMS: toMilli(thread.LastActivityAt),
		MarkedAsUnread:          thread.MarkedAsUnread,
		IsMuted:                 thread.Muted,
		IsPin:                   thread.IsPin,
		SlideMessages:           &slidetypes.SlideMessages{},
	}
	if thread.Spam {
		info.SystemFolder = "SPAM"
	} else if thread.Pending {
		info.SystemFolder = "PENDING"
	}
	info.Users = make([]*slidetypes.User, 0, len(thread.Users))
	for _, user := range thread.Users {
		if user != nil {
			info.Users = append(info.Users, user.toSlide())
		}
	}
	if thread.IsGroup && thread.AdminUserIDs != nil {
		info.AdminUserIDs = make([]string, len(thread.AdminUserIDs))
		for i, pk := range thread.AdminUserIDs {
			info.AdminUserIDs[i] = pk.String()
		}
	}
	for pk, seen := range thread.LastSeenAt {
		userPK, _ := strconv.ParseInt(pk, 10, 64)
		if fbid := userFBIDs[userPK]; fbid != 0 && seen != nil {
			info.SlideReadReceipts = append(info.SlideReadReceipts, slidetypes.ReadReceipt{
				ParticipantFBID:      fbid,
				WatermarkTimestampMS: jsontime.UnixMilliString{Time: time.UnixMilli(seen.CreatedAt.UnixMilli())},
			})
		}
	}
	for _, item := range thread.Items {
		if item != nil && item.MessageID != "" {
			info.SlideMessages.Edges = append(info.SlideMessages.Edges, slidetypes.Node[*slidetypes.Message]{Node: item.ToSlide(userFBIDs)})
		}
	}
	info.SlideMessages.PageInfo.EndCursor = thread.OlderCursor()
	info.SlideMessages.PageInfo.HasNextPage = info.SlideMessages.PageInfo.EndCursor != ""
	return info
}

func (user *User) toSlide() *slidetypes.User {
	if user == nil {
		return &slidetypes.User{}
	}
	pk := strconv.FormatInt(user.PK, 10)
	slideUser := &slidetypes.User{
		ID:                       pk,
		PK:                       pk,
		InteropMessagingUserFBID: user.InteropMessagingUserFBID,
		Username:                 user.Username,
		FullName:                 user.FullName,
		ProfilePicURL:            user.ProfilePicURL,
		IsVerified:               user.IsVerified,
	}
	if user.FriendshipStatus != nil {
		slideUser.FriendshipStatus.Blocking = user.FriendshipStatus.Blocking
	}
	return slideUser
}
