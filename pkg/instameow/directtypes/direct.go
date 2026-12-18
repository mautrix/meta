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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exslices"
	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type InboxResponse struct {
	Inbox struct {
		Threads      []*Thread `json:"threads"`
		HasOlder     bool      `json:"has_older"`
		OldestCursor string    `json:"oldest_cursor"`
	} `json:"inbox"`
	Viewer       *User              `json:"viewer"`
	SeqID        int64              `json:"seq_id"`
	SnapshotAtMS jsontime.UnixMilli `json:"snapshot_at_ms"`
}

type ThreadResponse struct {
	Thread *Thread `json:"thread"`
	Users  []*User `json:"users"`
}

type SendRavenRequest struct {
	ThreadID      string
	ClientContext string
	Data          []byte
	MimeType      string
	Width         int
	Height        int
	Replayable    bool
	Video         bool
}

type SendMediaRequest struct {
	ThreadID          string
	ClientContext     string
	Data              []byte
	MimeType          string
	FileName          string
	IsFile            bool
	IsVoice           bool
	Waveform          []float64
	WaveformFrequency int
	ReplyTo           *ItemRef
	ReplyToUserID     string
	Ephemeral         *slidetypes.DMSettings
}

type SendStoreStickerRequest struct {
	ThreadID      string
	ClientContext string
	StickerID     string
	ReplyTo       *ItemRef
	Ephemeral     *slidetypes.DMSettings
}

type SendTextRequest struct {
	ThreadID          string
	RecipientID       string
	ClientContext     string
	Text              string
	MentionedEntities []MentionedEntity
	Commands          []Command
	MentionedUserIDs  []string
	ReplyTo           *ItemRef
	ReplyToUserID     string
	Ephemeral         *slidetypes.DMSettings
}

type CommandType int

const CommandTypeEveryone CommandType = 3

type Command struct {
	Offset int         `json:"offset"`
	Length int         `json:"length"`
	Type   CommandType `json:"type"`
}

type ItemRef struct {
	ItemID        string
	ClientContext string
	ItemType      string
}

type Thread struct {
	ThreadID           string                 `json:"thread_id"`
	ThreadV2ID         string                 `json:"thread_v2_id"`
	MessagingThreadKey int64                  `json:"messaging_thread_key"`
	ThreadTitle        string                 `json:"thread_title"`
	IsGroup            bool                   `json:"is_group"`
	Users              []*User                `json:"users"`
	LeftUsers          []*User                `json:"left_users"`
	AdminUserIDs       []json.Number          `json:"admin_user_ids"`
	LastActivityAt     jsontime.UnixMicro     `json:"last_activity_at"`
	Muted              *bool                  `json:"muted"`
	IsPin              *bool                  `json:"is_pin"`
	DMSettings         *slidetypes.DMSettings `json:"dm_settings"`
	Pending            bool                   `json:"pending"`
	Spam               bool                   `json:"spam"`
	MarkedAsUnread     bool                   `json:"marked_as_unread"`
	Nicknames          []slidetypes.Nickname  `json:"nicknames"`
	ThreadImage        *Media                 `json:"thread_image"`
	LastSeenAt         map[string]*struct {
		CreatedAt                     jsontime.UnixMicroString `json:"created_at"`
		DisappearingMessagesSeenState *struct {
			CreatedAt types.StringOrInt `json:"created_at"`
		} `json:"disappearing_messages_seen_state"`
	} `json:"last_seen_at"`
	Items        []*Item `json:"items"`
	HasOlder     bool    `json:"has_older"`
	OldestCursor string  `json:"oldest_cursor"`
}

type User struct {
	PK                       int64                `json:"pk"`
	Username                 string               `json:"username"`
	FullName                 string               `json:"full_name"`
	ProfilePicURL            string               `json:"profile_pic_url"`
	InteropMessagingUserFBID int64                `json:"interop_messaging_user_fbid"`
	FBIDV2                   types.StringOrNumber `json:"fbid_v2"`
	AIAgentType              string               `json:"ai_agent_type"`
	FriendshipStatus         *struct {
		Blocking *bool `json:"blocking"`
	} `json:"friendship_status"`
}

func (thread *Thread) ToSlide(ctx context.Context, viewer *User) *slidetypes.ThreadInfo {
	info := thread.ToSlideInfo(viewer)
	if len(thread.Items) == 0 {
		return info
	}
	messages, err := ItemsToSlide(ctx, thread.Items, thread.UserFBIDs(viewer), viewer.InteropMessagingUserFBID, thread.OlderCursor())
	if err != nil {
		zerolog.Ctx(ctx).Debug().Err(err).Str("thread_id", thread.ThreadID).Msg("Leaving native thread preview messages to backfill")
		return info
	}
	info.SlideMessages = messages
	return info
}

func (thread *Thread) UserFBIDs(viewer *User) map[int64]int64 {
	fbids := map[int64]int64{viewer.PK: viewer.InteropMessagingUserFBID}
	for _, user := range slices.Concat(thread.Users, thread.LeftUsers) {
		if user != nil {
			fbids[user.PK] = user.InteropMessagingUserFBID
		}
	}
	return fbids
}

func (thread *Thread) ToSlideInfo(viewer *User) *slidetypes.ThreadInfo {
	info := &slidetypes.ThreadInfo{
		ID:             thread.ThreadV2ID,
		ThreadFBID:     thread.ThreadV2ID,
		ThreadID:       thread.ThreadID,
		ThreadKey:      thread.MessagingThreadKey,
		IsGroup:        thread.IsGroup,
		ThreadTitle:    thread.ThreadTitle,
		Viewer:         viewer.ToSlide(),
		IsMuted:        thread.Muted,
		IsPin:          thread.IsPin,
		DMSettings:     thread.DMSettings,
		MarkedAsUnread: thread.MarkedAsUnread,
		Nicknames:      thread.Nicknames,

		LastActivityTimestampMS: jsontime.UnixMilliString{Time: thread.LastActivityAt.Truncate(time.Millisecond)},
	}
	if thread.ThreadImage != nil && len(thread.ThreadImage.ImageVersions2.Candidates) > 0 {
		info.ThreadImageURL = thread.ThreadImage.ImageVersions2.Candidates[0].URL
	}
	if thread.Spam {
		info.SystemFolder = "SPAM"
	} else if thread.Pending {
		info.SystemFolder = "PENDING"
	}
	info.Users = make([]*slidetypes.User, 0, len(thread.Users))
	for _, user := range thread.Users {
		if user != nil {
			info.Users = append(info.Users, user.ToSlide())
		}
	}
	for _, user := range thread.LeftUsers {
		if user != nil {
			info.LeftUsers = append(info.LeftUsers, user.ToSlide())
		}
	}
	if thread.IsGroup && thread.AdminUserIDs != nil {
		info.AdminUserIDs = exslices.CastFunc(thread.AdminUserIDs, json.Number.String)
	}
	fbids := thread.UserFBIDs(viewer)
	for pk, seen := range thread.LastSeenAt {
		userPK, _ := strconv.ParseInt(pk, 10, 64)
		if fbid := fbids[userPK]; fbid != 0 && seen != nil {
			createdAt := seen.CreatedAt.Time
			if dm := seen.DisappearingMessagesSeenState; dm != nil && dm.CreatedAt > 0 {
				if dmTime := time.UnixMicro(int64(dm.CreatedAt)); dmTime.After(createdAt) {
					createdAt = dmTime
				}
			}
			info.SlideReadReceipts = append(info.SlideReadReceipts, slidetypes.ReadReceipt{
				ParticipantFBID:      fbid,
				WatermarkTimestampMS: jsontime.UnixMilliString{Time: createdAt.Truncate(time.Millisecond)},
			})
		}
	}
	return info
}

func (thread *Thread) OlderCursor() string {
	if thread.HasOlder && thread.OldestCursor != EndCursor {
		return thread.OldestCursor
	}
	return ""
}

type PandoInbox struct {
	Threads struct {
		Edges []struct {
			Node struct {
				FullJSONThreadDict   string            `json:"full_json_thread_dict"`
				PaginatedMessageList *PandoMessageList `json:"paginated_message_list"`
			} `json:"node"`
		} `json:"edges"`
		PageInfo struct {
			HasPreviousPage bool   `json:"has_previous_page"`
			StartCursor     string `json:"start_cursor"`
		} `json:"page_info"`
	} `json:"threads"`
}

func (pi *PandoInbox) Parse() (threads []*Thread, olderCursor string, err error) {
	threads = make([]*Thread, 0, len(pi.Threads.Edges))
	for _, edge := range pi.Threads.Edges {
		if edge.Node.FullJSONThreadDict == "" {
			continue
		}
		var thread Thread
		if err = json.Unmarshal([]byte(edge.Node.FullJSONThreadDict), &thread); err != nil {
			return nil, "", fmt.Errorf("failed to parse thread: %w", err)
		}
		if list := edge.Node.PaginatedMessageList; list != nil && len(list.Edges) > 0 {
			if items, oldestCursor, err := list.Parse(); err == nil {
				thread.Items, thread.OldestCursor, thread.HasOlder = items, oldestCursor, oldestCursor != ""
			} else if !errors.Is(err, ErrEmptyItemDict) {
				return nil, "", err
			}
		}
		threads = append(threads, &thread)
	}
	slices.SortStableFunc(threads, func(a, b *Thread) int {
		return b.LastActivityAt.Compare(a.LastActivityAt.Time)
	})
	if pi.Threads.PageInfo.HasPreviousPage {
		olderCursor = pi.Threads.PageInfo.StartCursor
	}
	return threads, olderCursor, nil
}

func (user *User) ToSlide() *slidetypes.User {
	pk := strconv.FormatInt(user.PK, 10)
	slideUser := &slidetypes.User{
		ID:                       pk,
		PK:                       pk,
		InteropMessagingUserFBID: user.InteropMessagingUserFBID,
		Username:                 user.Username,
		FullName:                 user.FullName,
		ProfilePicURL:            user.ProfilePicURL,
		AIAgentType:              user.AIAgentType,
	}
	if user.FriendshipStatus != nil {
		slideUser.FriendshipStatus.Blocking = user.FriendshipStatus.Blocking
	}
	return slideUser
}
