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
	"fmt"
	"slices"
	"strconv"
	"time"

	"go.mau.fi/util/exslices"
	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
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
	Status       string             `json:"status"`
}

type Thread struct {
	ThreadID           string                `json:"thread_id"`
	ThreadV2ID         string                `json:"thread_v2_id"`
	MessagingThreadKey int64                 `json:"messaging_thread_key"`
	ThreadTitle        string                `json:"thread_title"`
	IsGroup            bool                  `json:"is_group"`
	Users              []*User               `json:"users"`
	AdminUserIDs       []json.Number         `json:"admin_user_ids"`
	LastActivityAt     jsontime.UnixMicro    `json:"last_activity_at"`
	Muted              *bool                 `json:"muted"`
	IsPin              *bool                 `json:"is_pin"`
	Pending            bool                  `json:"pending"`
	Spam               bool                  `json:"spam"`
	Nicknames          []slidetypes.Nickname `json:"nicknames"`
	ThreadImage        *struct {
		ImageVersions2 struct {
			Candidates []struct {
				URL string `json:"url"`
			} `json:"candidates"`
		} `json:"image_versions2"`
	} `json:"thread_image"`
}

type User struct {
	PK                       int64  `json:"pk"`
	Username                 string `json:"username"`
	FullName                 string `json:"full_name"`
	ProfilePicURL            string `json:"profile_pic_url"`
	InteropMessagingUserFBID int64  `json:"interop_messaging_user_fbid"`
	AIAgentType              string `json:"ai_agent_type"`
	FriendshipStatus         *struct {
		Blocking *bool `json:"blocking"`
	} `json:"friendship_status"`
}

func (thread *Thread) ToSlide(viewer *User) *slidetypes.ThreadInfo {
	info := &slidetypes.ThreadInfo{
		ID:          thread.ThreadV2ID,
		ThreadFBID:  thread.ThreadV2ID,
		ThreadID:    thread.ThreadID,
		ThreadKey:   thread.MessagingThreadKey,
		IsGroup:     thread.IsGroup,
		ThreadTitle: thread.ThreadTitle,
		Viewer:      viewer.toSlide(),
		IsMuted:     thread.Muted,
		IsPin:       thread.IsPin,
		Nicknames:   thread.Nicknames,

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
			info.Users = append(info.Users, user.toSlide())
		}
	}
	if thread.IsGroup && thread.AdminUserIDs != nil {
		info.AdminUserIDs = exslices.CastFunc(thread.AdminUserIDs, json.Number.String)
	}
	return info
}

type PandoInbox struct {
	Threads struct {
		Edges []struct {
			Node struct {
				FullJSONThreadDict string `json:"full_json_thread_dict"`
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

func (user *User) toSlide() *slidetypes.User {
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
