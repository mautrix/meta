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
	"go.mau.fi/util/jsontime"
)

type InboxResponse struct {
	Inbox        Inbox              `json:"inbox"`
	Viewer       User               `json:"viewer"`
	SeqID        int64              `json:"seq_id"`
	SnapshotAtMS jsontime.UnixMilli `json:"snapshot_at_ms"`
	Status       string             `json:"status"`
}

type Inbox struct {
	Threads      []*Thread `json:"threads"`
	HasOlder     bool      `json:"has_older"`
	OldestCursor string    `json:"oldest_cursor"`
	UnseenCount  int       `json:"unseen_count"`
}

type ThreadResponse struct {
	Thread *Thread `json:"thread"`
	Status string  `json:"status"`
}

type Thread struct {
	ThreadID           string               `json:"thread_id"`
	ThreadV2ID         string               `json:"thread_v2_id"`
	MessagingThreadKey int64                `json:"messaging_thread_key"`
	ThreadTitle        string               `json:"thread_title"`
	ThreadType         string               `json:"thread_type"`
	IsGroup            bool                 `json:"is_group"`
	Named              bool                 `json:"named"`
	Muted              bool                 `json:"muted"`
	Pending            bool                 `json:"pending"`
	Folder             int                  `json:"folder"`
	ViewerID           int64                `json:"viewer_id"`
	Users              []*User              `json:"users"`
	LeftUsers          []*User              `json:"left_users"`
	AdminUserIDs       []int64              `json:"admin_user_ids"`
	LastActivityAt     jsontime.UnixMicro   `json:"last_activity_at"`
	LastSeenAt         map[string]*LastSeen `json:"last_seen_at"`
	ReadState          int                  `json:"read_state"`
	Items              []*Item              `json:"items"`
	HasOlder           bool                 `json:"has_older"`
	HasNewer           bool                 `json:"has_newer"`
	OldestCursor       string               `json:"oldest_cursor"`
	NewestCursor       string               `json:"newest_cursor"`
}

type LastSeen struct {
	ItemID    string                   `json:"item_id"`
	Timestamp jsontime.UnixMicroString `json:"timestamp"`
}

type User struct {
	PK                       int64  `json:"pk"`
	Username                 string `json:"username"`
	FullName                 string `json:"full_name"`
	ProfilePicURL            string `json:"profile_pic_url"`
	IsVerified               bool   `json:"is_verified"`
	InteropMessagingUserFBID int64  `json:"interop_messaging_user_fbid"`
}

type Item struct {
	ItemID         string             `json:"item_id"`
	MessageID      string             `json:"message_id"`
	UserID         int64              `json:"user_id"`
	Timestamp      jsontime.UnixMicro `json:"timestamp"`
	ItemType       string             `json:"item_type"`
	ClientContext  string             `json:"client_context"`
	IsSentByViewer bool               `json:"is_sent_by_viewer"`
	Text           string             `json:"text,omitempty"`
}
