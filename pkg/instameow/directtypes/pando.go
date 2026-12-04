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
	"encoding/json"
	"fmt"
	"strconv"
)

type InboxCursor struct {
	ThreadV2ID       int64 `json:"cursor_thread_v2_id"`
	RelevancyScore   int64 `json:"cursor_relevancy_score"`
	TimestampSeconds int64 `json:"cursor_timestamp_seconds"`
}

func (inbox *Inbox) Cursor() (*InboxCursor, error) {
	if !inbox.HasOlder || inbox.OldestCursor == "" {
		return nil, nil
	}
	var cursor InboxCursor
	if err := json.Unmarshal([]byte(inbox.OldestCursor), &cursor); err != nil {
		return nil, fmt.Errorf("failed to parse inbox cursor: %w", err)
	}
	return &cursor, nil
}

type InboxPage struct {
	Threads []*Thread
	Next    *InboxCursor
}

type ThreadPage struct {
	Items        []*Item
	HasOlder     bool
	OldestItemID string
}

type PandoPageInfo struct {
	HasNextPage     bool   `json:"has_next_page"`
	HasPreviousPage bool   `json:"has_previous_page"`
	StartCursor     string `json:"start_cursor"`
	EndCursor       string `json:"end_cursor"`
}

type PandoMessageList struct {
	Edges []struct {
		Node struct {
			FullItemDict string `json:"full_item_dict"`
		} `json:"node"`
	} `json:"edges"`
	PageInfo PandoPageInfo `json:"page_info"`
}

func (list *PandoMessageList) Items() ([]*Item, error) {
	if list == nil {
		return nil, nil
	}
	items := make([]*Item, 0, len(list.Edges))
	for _, edge := range list.Edges {
		if edge.Node.FullItemDict == "" {
			continue
		}
		var item Item
		if err := json.Unmarshal([]byte(edge.Node.FullItemDict), &item); err != nil {
			return nil, fmt.Errorf("failed to parse item: %w", err)
		}
		items = append(items, &item)
	}
	return items, nil
}

type PandoThread struct {
	PrevCursor           string            `json:"prev_cursor"`
	PaginatedMessageList *PandoMessageList `json:"paginated_message_list"`
}

func (pt *PandoThread) Parse() (*ThreadPage, error) {
	items, err := pt.PaginatedMessageList.Items()
	if err != nil {
		return nil, err
	}
	page := &ThreadPage{Items: items, OldestItemID: pt.PrevCursor}
	if pt.PaginatedMessageList != nil {
		page.HasOlder = pt.PaginatedMessageList.PageInfo.HasPreviousPage
		page.OldestItemID = cmp.Or(pt.PaginatedMessageList.PageInfo.StartCursor, page.OldestItemID)
	}
	return page, nil
}

type PandoInbox struct {
	Threads struct {
		PrevCursorV2 *struct {
			RelevancyScore string `json:"relevancy_score"`
			TimestampMS    string `json:"timestamp_ms"`
			ThreadFBID     string `json:"thread_fbid"`
		} `json:"prev_cursor_v2"`
		Edges []struct {
			Node struct {
				FullJSONThreadDict   string            `json:"full_json_thread_dict"`
				PaginatedMessageList *PandoMessageList `json:"paginated_message_list"`
			} `json:"node"`
		} `json:"edges"`
		PageInfo PandoPageInfo `json:"page_info"`
	} `json:"threads"`
}

func (pi *PandoInbox) Parse() (*InboxPage, error) {
	page := &InboxPage{Threads: make([]*Thread, 0, len(pi.Threads.Edges))}
	for _, edge := range pi.Threads.Edges {
		var thread Thread
		if err := json.Unmarshal([]byte(edge.Node.FullJSONThreadDict), &thread); err != nil {
			return nil, fmt.Errorf("failed to parse thread: %w", err)
		}
		items, err := edge.Node.PaginatedMessageList.Items()
		if err != nil {
			return nil, err
		} else if len(items) > 0 {
			thread.Items = items
		}
		page.Threads = append(page.Threads, &thread)
	}
	if cur := pi.Threads.PrevCursorV2; cur != nil && pi.Threads.PageInfo.HasPreviousPage {
		threadID, _ := strconv.ParseInt(cur.ThreadFBID, 10, 64)
		timestampMS, _ := strconv.ParseInt(cur.TimestampMS, 10, 64)
		relevancy, _ := strconv.ParseInt(cur.RelevancyScore, 10, 64)
		if threadID != 0 && timestampMS != 0 {
			page.Next = &InboxCursor{ThreadV2ID: threadID, TimestampSeconds: timestampMS / 1000, RelevancyScore: relevancy}
		}
	}
	return page, nil
}
