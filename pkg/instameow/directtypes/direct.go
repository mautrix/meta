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
	"errors"
	"fmt"
	"strconv"
)

type InboxResponse struct {
	Inbox  Inbox  `json:"inbox"`
	SeqID  int64  `json:"seq_id"`
	Status string `json:"status"`
}

type Inbox struct {
	Threads      []*Thread `json:"threads"`
	HasOlder     bool      `json:"has_older"`
	OldestCursor string    `json:"oldest_cursor"`
}

func (resp *InboxResponse) Parse() (*InboxSnapshot, error) {
	snapshot := &InboxSnapshot{InboxPage: InboxPage{Threads: resp.Inbox.Threads}, SeqID: resp.SeqID}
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
	ThreadID     string  `json:"thread_id"`
	Items        []*Item `json:"items"`
	HasOlder     bool    `json:"has_older"`
	OldestCursor string  `json:"oldest_cursor"`
}

func (thread *Thread) OlderCursor() string {
	if !thread.HasOlder || thread.OldestCursor == "MINCURSOR" {
		return ""
	}
	return thread.OldestCursor
}

type Item struct {
	ItemID string `json:"item_id"`
}

type InboxCursor struct {
	ThreadV2ID       string
	TimestampSeconds int64
	RelevancyScore   int64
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
	SeqID int64
}

type ThreadPage struct {
	Items       []*Item
	OlderCursor string
}
