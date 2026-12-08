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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.mau.fi/util/jsontime"
)

type InboxResponse struct {
	Inbox        Inbox              `json:"inbox"`
	Viewer       *User              `json:"viewer"`
	SeqID        int64              `json:"seq_id"`
	SnapshotAtMS jsontime.UnixMilli `json:"snapshot_at_ms"`
	Status       string             `json:"status"`
}

type Inbox struct {
	Threads      []*Thread `json:"threads"`
	HasOlder     bool      `json:"has_older"`
	OldestCursor string    `json:"oldest_cursor"`
}

func (resp *InboxResponse) Parse() (*InboxSnapshot, error) {
	snapshot := &InboxSnapshot{
		InboxPage:  InboxPage{Threads: resp.Inbox.Threads},
		Viewer:     resp.Viewer,
		SeqID:      resp.SeqID,
		SnapshotAt: resp.SnapshotAtMS.Time,
	}
	if resp.Inbox.HasOlder {
		cursor, err := ParseInboxCursor(resp.Inbox.OldestCursor)
		if err != nil {
			return nil, err
		}
		snapshot.OlderCursor = cursor
	}
	return snapshot, nil
}

type Thread struct {
	ThreadID           string               `json:"thread_id"`
	ThreadV2ID         string               `json:"thread_v2_id"`
	MessagingThreadKey int64                `json:"messaging_thread_key"`
	ThreadTitle        string               `json:"thread_title"`
	IsGroup            bool                 `json:"is_group"`
	Users              []*User              `json:"users"`
	AdminUserIDs       []json.Number        `json:"admin_user_ids"`
	LastActivityAt     jsontime.UnixMicro   `json:"last_activity_at"`
	LastSeenAt         map[string]*LastSeen `json:"last_seen_at"`
	Muted              *bool                `json:"muted"`
	IsPin              *bool                `json:"is_pin"`
	Pending            bool                 `json:"pending"`
	Spam               bool                 `json:"spam"`
	MarkedAsUnread     bool                 `json:"marked_as_unread"`
	Items              []*Item              `json:"items"`
	HasOlder           bool                 `json:"has_older"`
	OldestCursor       string               `json:"oldest_cursor"`
}

type LastSeen struct {
	CreatedAt jsontime.UnixMicroString `json:"created_at"`
}

type User struct {
	PK                       int64  `json:"pk"`
	Username                 string `json:"username"`
	FullName                 string `json:"full_name"`
	ProfilePicURL            string `json:"profile_pic_url"`
	IsVerified               bool   `json:"is_verified"`
	InteropMessagingUserFBID int64  `json:"interop_messaging_user_fbid"`
	FriendshipStatus         *struct {
		Blocking *bool `json:"blocking"`
	} `json:"friendship_status"`
}

func (thread *Thread) OlderCursor() string {
	if !thread.HasOlder || thread.OldestCursor == "MINCURSOR" {
		return ""
	}
	return thread.OldestCursor
}

type Item struct {
	ItemID    string             `json:"item_id"`
	MessageID string             `json:"message_id"`
	UserID    int64              `json:"user_id"`
	Timestamp jsontime.UnixMicro `json:"timestamp"`
	ItemType  string             `json:"item_type"`

	Text              string             `json:"text"`
	MentionedEntities []*MentionedEntity `json:"mentioned_entities"`
	AuxiliaryText     string             `json:"auxiliary_text"`
	OriginalMediaIGID int64              `json:"original_media_igid"`
	RepliedToMessage  *Item              `json:"replied_to_message"`
	Link              *Link              `json:"link"`
	Media             *Media             `json:"media"`
	VoiceMedia        *VoiceMedia        `json:"voice_media"`
	AnimatedMedia     *AnimatedMedia     `json:"animated_media"`
	VisualMedia       *VisualMedia       `json:"visual_media"`
	ActionLog         *ActionLog         `json:"action_log"`
	VideoCallEvent    *ActionLog         `json:"video_call_event"`
	Placeholder       *Placeholder       `json:"placeholder"`
	DirectGroupPoll   []*Poll            `json:"direct_group_poll_v1"`
	AvatarSticker     []*XMA             `json:"avatar_sticker"`
	XMAMediaShare     []*XMA             `json:"xma_media_share"`
	XMAClip           []*XMA             `json:"xma_clip"`
	XMAStoryShare     []*XMA             `json:"xma_story_share"`
	XMAReelShare      []*XMA             `json:"xma_reel_share"`
	XMAProfile        []*XMA             `json:"xma_profile"`
	XMALink           []*XMA             `json:"xma_link"`
	GenericXMA        []*XMA             `json:"generic_xma"`
	Reactions         *ItemReactions     `json:"reactions"`

	raw json.RawMessage
}

func (item *Item) UnmarshalJSON(data []byte) error {
	type plainItem Item
	if err := json.Unmarshal(data, (*plainItem)(item)); err != nil {
		return err
	}
	item.raw = bytes.Clone(data)
	return nil
}

type ItemReactions struct {
	Emojis []*ItemReaction `json:"emojis"`
}

type ItemReaction struct {
	Timestamp jsontime.UnixMicro `json:"timestamp"`
	SenderID  int64              `json:"sender_id"`
	Emoji     string             `json:"emoji"`
}

type InboxCursor struct {
	ThreadV2ID       string
	TimestampSeconds int64
	RelevancyScore   int64
}

func (cursor *InboxCursor) String() string {
	data, _ := json.Marshal(struct {
		ThreadV2ID       string `json:"cursor_thread_v2_id"`
		TimestampSeconds int64  `json:"cursor_timestamp_seconds"`
		RelevancyScore   int64  `json:"cursor_relevancy_score"`
	}{cursor.ThreadV2ID, cursor.TimestampSeconds, cursor.RelevancyScore})
	return string(data)
}

func ParseInboxCursor(raw string) (*InboxCursor, error) {
	var parsed struct {
		ThreadV2ID       json.Number `json:"cursor_thread_v2_id"`
		TimestampSeconds int64       `json:"cursor_timestamp_seconds"`
		RelevancyScore   int64       `json:"cursor_relevancy_score"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("failed to parse inbox cursor: %w", err)
	} else if _, err = strconv.ParseUint(parsed.ThreadV2ID.String(), 10, 64); err != nil {
		return nil, fmt.Errorf("invalid thread ID in inbox cursor: %w", err)
	} else if parsed.TimestampSeconds == 0 {
		return nil, errors.New("inbox cursor is missing the timestamp")
	}
	return &InboxCursor{
		ThreadV2ID:       parsed.ThreadV2ID.String(),
		TimestampSeconds: parsed.TimestampSeconds,
		RelevancyScore:   parsed.RelevancyScore,
	}, nil
}

type InboxPage struct {
	Threads     []*Thread
	OlderCursor *InboxCursor
}

type InboxSnapshot struct {
	InboxPage
	Viewer     *User
	SeqID      int64
	SnapshotAt time.Time
}

type ThreadPage struct {
	Items       []*Item
	OlderCursor string
}

type MentionedEntity struct {
	FBID            string `json:"fbid"`
	InteropUserType int    `json:"interop_user_type"`
	Offset          int    `json:"offset"`
	Length          int    `json:"length"`
}

type Poll struct {
	ActionLog *ActionLog `json:"action_log"`
}

type Link struct {
	Text        string       `json:"text"`
	LinkContext *LinkContext `json:"link_context"`
}

type LinkContext struct {
	LinkURL      string `json:"link_url"`
	LinkTitle    string `json:"link_title"`
	LinkSummary  string `json:"link_summary"`
	LinkImageURL string `json:"link_image_url"`
}

type Media struct {
	MediaType      int            `json:"media_type"`
	VideoDuration  float64        `json:"video_duration"`
	ImageVersions2 *ImageVersions `json:"image_versions2"`
	VideoVersions  []*Version     `json:"video_versions"`
	Audio          *Audio         `json:"audio"`
}

type ImageVersions struct {
	Candidates []*Version `json:"candidates"`
}

type Version struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type Audio struct {
	AudioSrc   string `json:"audio_src"`
	DurationMS int    `json:"duration"`
}

type VoiceMedia struct {
	Media *Media `json:"media"`
}

type AnimatedMedia struct {
	Images    map[string]*AnimatedImage `json:"images"`
	IsSticker bool                      `json:"is_sticker"`
	AltText   string                    `json:"alt_text"`
}

type AnimatedImage struct {
	URL    string `json:"url"`
	MP4    string `json:"mp4"`
	WebP   string `json:"webp"`
	Width  string `json:"width"`
	Height string `json:"height"`
}

type VisualMedia struct {
	Media    *Media `json:"media"`
	ViewMode string `json:"view_mode"`
}

type ActionLog struct {
	Description string `json:"description"`
}

type Placeholder struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

type XMA struct {
	XMALayoutType      int            `json:"xma_layout_type"`
	TargetURL          string         `json:"target_url"`
	TitleText          string         `json:"title_text"`
	SubtitleText       string         `json:"subtitle_text"`
	HeaderTitleText    string         `json:"header_title_text"`
	HeaderSubtitleText string         `json:"header_subtitle_text"`
	CaptionBodyText    string         `json:"caption_body_text"`
	PreviewURL         string         `json:"preview_url"`
	PreviewWidth       int            `json:"preview_width"`
	PreviewHeight      int            `json:"preview_height"`
	PreviewURLInfo     *XMAURLInfo    `json:"preview_url_info"`
	PlayableURLInfo    *XMAURLInfo    `json:"playable_url_info"`
	ImageVersions2     *ImageVersions `json:"image_versions2"`
}

type XMAURLInfo struct {
	URL      string `json:"url"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Fallback *struct {
		URL string `json:"url"`
	} `json:"fallback"`
}

func (item *Item) xmaList() []*XMA {
	switch {
	case len(item.XMAMediaShare) > 0:
		return item.XMAMediaShare
	case len(item.XMAClip) > 0:
		return item.XMAClip
	case len(item.XMAStoryShare) > 0:
		return item.XMAStoryShare
	case len(item.XMAReelShare) > 0:
		return item.XMAReelShare
	case len(item.XMAProfile) > 0:
		return item.XMAProfile
	case len(item.XMALink) > 0:
		return item.XMALink
	case len(item.GenericXMA) > 0:
		return item.GenericXMA
	}
	return nil
}
