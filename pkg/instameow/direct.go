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

package instameow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

const (
	directInboxThreadLimit  = 15
	directInboxMessageLimit = 5
	directThreadPageLimit   = 20
)

func (c *Client) HasNativeSession() bool {
	session := c.GetInstagramNativeSession()
	return session != nil && session.Authorization != ""
}

func (c *Client) requireNativeSession() error {
	if !c.HasNativeSession() {
		return ErrNativeSessionMissing
	}
	return nil
}

func (c *Client) FetchInbox(ctx context.Context) (*directtypes.InboxSnapshot, error) {
	if err := c.requireNativeSession(); err != nil {
		return nil, err
	}
	path := "direct_v2/inbox/"
	query := orderedQuery(
		"include_old_mrs", "false",
		"igd_request_log_tracking_id", uuid.NewString(),
		"thread_message_limit", strconv.Itoa(directInboxMessageLimit),
		"limit", strconv.Itoa(directInboxThreadLimit),
		"fetch_reason", "initial_snapshot",
	)
	resp, body, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+path+"?"+query, http.MethodGet, c.nativeAPIHeaders(path), nil, types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return nil, fmt.Errorf("failed to fetch inbox: %w", err)
	}
	c.updateNativeSession(ctx, resp)
	var inbox directtypes.InboxResponse
	if err = json.Unmarshal(body, &inbox); err != nil {
		return nil, fmt.Errorf("failed to parse inbox response: %w", err)
	} else if inbox.Status != "ok" {
		return nil, fmt.Errorf("unexpected inbox response status %q", inbox.Status)
	}
	return inbox.Parse()
}

type inboxPageVariables struct {
	UseSchematizedQuery  bool                   `json:"use_schematized_query"`
	IncludeOldMRsExist   bool                   `json:"include_old_mrs_exist"`
	Folder               string                 `json:"folder"`
	SkipInboxUserFields  bool                   `json:"skip_inbox_user_fields"`
	DeferInboxUserFields bool                   `json:"defer_inbox_user_fields"`
	ClientInputParams    inboxClientInputParams `json:"client_input_params"`
}

type inboxClientInputParams struct {
	SortOrder                     any      `json:"sort_order"`
	InboxMode                     any      `json:"inbox_mode"`
	IGDRequestLogTrackingID       string   `json:"igd_request_log_tracking_id"`
	ThreadMessageLimit            int      `json:"thread_message_limit"`
	ThreadAgeLimitDays            any      `json:"thread_age_limit_days"`
	FetchReason                   string   `json:"fetch_reason"`
	IsInboxIAEnabled              any      `json:"is_inbox_ia_enabled"`
	ThreadLimit                   int      `json:"thread_limit"`
	CustomFolderID                any      `json:"custom_folder_id_str"`
	EBDeviceID                    any      `json:"eb_device_id"`
	CursorTimestampSeconds        string   `json:"cursor_timestamp_seconds_str"`
	IncludeOldMRs                 bool     `json:"include_old_mrs"`
	MessageRequestSelectedFilters []string `json:"message_request_selected_filters"`
	CursorThreadV2ID              string   `json:"cursor_thread_v2_id_str"`
	SelectedFilterJSON            any      `json:"selected_filter_json"`
	IGInboxFolder                 any      `json:"ig_inbox_folder"`
	UnseenVisualMessageLimit      any      `json:"unseen_visual_message_limit"`
	SelectedFilter                any      `json:"selected_filter"`
	CursorRelevancyScore          int64    `json:"cursor_relevancy_score"`
}

func (c *Client) FetchInboxPage(ctx context.Context, cursor *directtypes.InboxCursor) (*directtypes.InboxPage, error) {
	if cursor == nil {
		return nil, errors.New("inbox cursor is required")
	} else if err := c.requireNativeSession(); err != nil {
		return nil, err
	}
	resp, err := makePandoRequest[*struct {
		Inbox *directtypes.PandoInbox `json:"ig_direct_get_inbox"`
	}](ctx, c, "IGDirectGetInboxQuery", "ig_direct_get_inbox", &inboxPageVariables{
		Folder: "INBOX",
		ClientInputParams: inboxClientInputParams{
			IGDRequestLogTrackingID:       uuid.NewString(),
			ThreadMessageLimit:            directInboxMessageLimit,
			FetchReason:                   "page_scroll",
			ThreadLimit:                   directInboxThreadLimit,
			CursorTimestampSeconds:        strconv.FormatInt(cursor.TimestampSeconds, 10),
			MessageRequestSelectedFilters: []string{},
			CursorThreadV2ID:              cursor.ThreadV2ID,
			CursorRelevancyScore:          cursor.RelevancyScore,
		},
	})
	if err != nil {
		return nil, err
	} else if resp == nil || resp.Inbox == nil {
		return nil, errors.New("inbox missing from response")
	}
	return resp.Inbox.Parse()
}

type threadPageVariables struct {
	MinUQSeqID       int64  `json:"min_uq_seq_id"`
	MessageLimit     int    `json:"message_limit"`
	PrevCursorItemID string `json:"prev_cursor_item_id"`
	IGThreadID       string `json:"ig_thread_id"`
}

func (c *Client) FetchThreadPage(ctx context.Context, igThreadID string, seqID int64, beforeItemID string) (*directtypes.ThreadPage, error) {
	if igThreadID == "" {
		return nil, errors.New("thread ID is required")
	} else if beforeItemID == "" {
		return nil, errors.New("thread cursor is required")
	} else if err := c.requireNativeSession(); err != nil {
		return nil, err
	}
	resp, err := makePandoRequest[*struct {
		Thread *directtypes.PandoThread `json:"ig_direct_get_thread_and_messages"`
	}](ctx, c, "IGDirectGetThreadAndPaginatedMessageListQuery", "ig_direct_get_thread_and_messages", &threadPageVariables{
		MinUQSeqID:       seqID,
		MessageLimit:     directThreadPageLimit,
		PrevCursorItemID: beforeItemID,
		IGThreadID:       igThreadID,
	})
	if err != nil {
		return nil, err
	} else if resp == nil || resp.Thread == nil {
		return nil, errors.New("thread missing from response")
	}
	page, err := resp.Thread.Parse()
	if err != nil {
		return nil, err
	}
	page.Items = slices.DeleteFunc(page.Items, func(item *directtypes.Item) bool {
		return item.ItemID == beforeItemID
	})
	if page.OlderCursor == beforeItemID {
		page.OlderCursor = ""
	}
	return page, nil
}
