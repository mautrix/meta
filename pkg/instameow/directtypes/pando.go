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
	"slices"
)

type PandoPageInfo struct {
	HasPreviousPage bool   `json:"has_previous_page"`
	StartCursor     string `json:"start_cursor"`
}

type PandoMessageEdge struct {
	Node struct {
		FullItemDict string `json:"full_item_dict"`
	} `json:"node"`
}

type PandoMessageList struct {
	Edges    []PandoMessageEdge `json:"edges"`
	PageInfo PandoPageInfo      `json:"page_info"`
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
	slices.Reverse(items)
	return items, nil
}

type PandoThread struct {
	PaginatedMessageList *PandoMessageList `json:"paginated_message_list"`
}

func (pt *PandoThread) Parse() (*ThreadPage, error) {
	if pt.PaginatedMessageList == nil {
		return nil, errors.New("paginated_message_list missing from thread")
	}
	items, err := pt.PaginatedMessageList.Items()
	if err != nil {
		return nil, err
	}
	page := &ThreadPage{Items: items}
	if info := pt.PaginatedMessageList.PageInfo; info.HasPreviousPage && info.StartCursor != "MINCURSOR" {
		page.OlderCursor = info.StartCursor
	}
	return page, nil
}

type PandoThreadEdge struct {
	Node struct {
		FullJSONThreadDict   string            `json:"full_json_thread_dict"`
		PaginatedMessageList *PandoMessageList `json:"paginated_message_list"`
	} `json:"node"`
}

type PandoInbox struct {
	Threads struct {
		Edges    []PandoThreadEdge `json:"edges"`
		PageInfo PandoPageInfo     `json:"page_info"`
	} `json:"threads"`
}

func (pi *PandoInbox) Parse() (*InboxPage, error) {
	page := &InboxPage{Threads: make([]*Thread, 0, len(pi.Threads.Edges))}
	for _, edge := range pi.Threads.Edges {
		if edge.Node.FullJSONThreadDict == "" {
			continue
		}
		var thread Thread
		if err := json.Unmarshal([]byte(edge.Node.FullJSONThreadDict), &thread); err != nil {
			return nil, fmt.Errorf("failed to parse thread: %w", err)
		}
		items, err := edge.Node.PaginatedMessageList.Items()
		if err != nil {
			return nil, err
		} else if len(items) > 0 {
			info := edge.Node.PaginatedMessageList.PageInfo
			thread.Items = items
			thread.HasOlder = info.HasPreviousPage
			thread.OldestCursor = info.StartCursor
		}
		page.Threads = append(page.Threads, &thread)
	}
	slices.SortStableFunc(page.Threads, func(a, b *Thread) int {
		return b.LastActivityAt.Compare(a.LastActivityAt.Time)
	})
	if pi.Threads.PageInfo.HasPreviousPage {
		cursor, err := ParseInboxCursor(pi.Threads.PageInfo.StartCursor)
		if err != nil {
			return nil, err
		}
		page.OlderCursor = cursor
	}
	return page, nil
}
