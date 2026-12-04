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
	"go.mau.fi/util/ptr"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

var ErrNoNativeSession = errors.New("no native Instagram session")

const (
	directInboxThreadLimit  = 15
	directInboxMessageLimit = 5
	directThreadPageLimit   = 20
)

type directErrorResponse struct {
	Message string `json:"message"`
}

func (c *Client) FetchInbox(ctx context.Context) (*directtypes.InboxResponse, error) {
	query := orderedQuery(
		"include_old_mrs", "false",
		"igd_request_log_tracking_id", uuid.NewString(),
		"thread_message_limit", strconv.Itoa(directInboxMessageLimit),
		"limit", strconv.Itoa(directInboxThreadLimit),
		"fetch_reason", "initial_snapshot",
	)
	var resp directtypes.InboxResponse
	if err := c.makeDirectRequest(ctx, "direct_v2/inbox/", query, &resp); err != nil {
		return nil, err
	} else if resp.Status != "ok" {
		return nil, fmt.Errorf("unexpected inbox response status %q", resp.Status)
	}
	return &resp, nil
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
	CursorThreadV2ID              *string  `json:"cursor_thread_v2_id_str"`
	CursorTimestampSeconds        *string  `json:"cursor_timestamp_seconds_str"`
	CursorRelevancyScore          *int64   `json:"cursor_relevancy_score"`
	ThreadLimit                   int      `json:"thread_limit"`
	ThreadMessageLimit            int      `json:"thread_message_limit"`
	FetchReason                   string   `json:"fetch_reason"`
	IGInboxFolder                 any      `json:"ig_inbox_folder"`
	InboxMode                     any      `json:"inbox_mode"`
	SortOrder                     any      `json:"sort_order"`
	SelectedFilter                any      `json:"selected_filter"`
	SelectedFilterJSON            any      `json:"selected_filter_json"`
	MessageRequestSelectedFilters []string `json:"message_request_selected_filters"`
	CustomFolderID                any      `json:"custom_folder_id_str"`
	ThreadAgeLimitDays            any      `json:"thread_age_limit_days"`
	IncludeOldMRs                 bool     `json:"include_old_mrs"`
	IsInboxIAEnabled              *bool    `json:"is_inbox_ia_enabled"`
	IGDRequestLogTrackingID       string   `json:"igd_request_log_tracking_id"`
	EBDeviceID                    any      `json:"eb_device_id"`
	UnseenVisualMessageLimit      any      `json:"unseen_visual_message_limit"`
}

func (c *Client) FetchInboxPage(ctx context.Context, cursor *directtypes.InboxCursor) (*directtypes.InboxPage, error) {
	params := inboxClientInputParams{
		ThreadLimit:                   directInboxThreadLimit,
		ThreadMessageLimit:            directInboxMessageLimit,
		FetchReason:                   "manual_refresh",
		MessageRequestSelectedFilters: []string{},
		IGDRequestLogTrackingID:       uuid.NewString(),
	}
	if cursor != nil {
		params.FetchReason = "page_scroll"
		params.CursorThreadV2ID = ptr.Ptr(strconv.FormatInt(cursor.ThreadV2ID, 10))
		params.CursorTimestampSeconds = ptr.Ptr(strconv.FormatInt(cursor.TimestampSeconds, 10))
		params.CursorRelevancyScore = ptr.Ptr(cursor.RelevancyScore)
	}
	var resp struct {
		Inbox *directtypes.PandoInbox `json:"ig_direct_get_inbox"`
	}
	err := c.makeDirectPandoRequest(ctx, "IGDirectGetInboxQuery", "ig_direct_get_inbox", &inboxPageVariables{
		Folder:            "INBOX",
		ClientInputParams: params,
	}, &resp)
	if err != nil {
		return nil, err
	} else if resp.Inbox == nil {
		return nil, errors.New("inbox missing from response")
	}
	return resp.Inbox.Parse()
}

type threadPageVariables struct {
	MinUQSeqID       int64   `json:"min_uq_seq_id"`
	MessageLimit     int     `json:"message_limit"`
	PrevCursorItemID *string `json:"prev_cursor_item_id"`
	IGThreadID       string  `json:"ig_thread_id"`
}

func (c *Client) FetchThreadPage(ctx context.Context, igThreadID string, minSeqID int64, beforeItemID string) (*directtypes.ThreadPage, error) {
	if igThreadID == "" {
		return nil, errors.New("thread ID is empty")
	}
	vars := &threadPageVariables{
		MinUQSeqID:   minSeqID,
		MessageLimit: directThreadPageLimit,
		IGThreadID:   igThreadID,
	}
	if beforeItemID != "" {
		vars.PrevCursorItemID = &beforeItemID
	}
	var resp struct {
		Thread *directtypes.PandoThread `json:"ig_direct_get_thread_and_messages"`
	}
	err := c.makeDirectPandoRequest(ctx, "IGDirectGetThreadAndPaginatedMessageListQuery", "ig_direct_get_thread_and_messages", vars, &resp)
	if err != nil {
		return nil, err
	} else if resp.Thread == nil {
		return nil, errors.New("thread missing from response")
	}
	page, err := resp.Thread.Parse()
	if err != nil {
		return nil, err
	}
	page.Items = slices.DeleteFunc(page.Items, func(item *directtypes.Item) bool {
		return item.ItemID == beforeItemID
	})
	return page, nil
}

func (c *Client) makeDirectPandoRequest(ctx context.Context, docName, rootField string, variables, into any) error {
	if c == nil {
		return ErrClientIsNil
	} else if session := c.GetInstagramNativeSession(); session == nil || session.Authorization == "" {
		return ErrNoNativeSession
	}
	body, err := c.makeIGraphQLRequest(ctx, docName, rootField, variables)
	if err != nil {
		return err
	}
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err = json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("failed to parse %s response: %w", docName, err)
	} else if len(resp.Errors) > 0 {
		return fmt.Errorf("%s returned an error: %s", docName, resp.Errors[0].Message)
	} else if err = json.Unmarshal(resp.Data, into); err != nil {
		return fmt.Errorf("failed to parse %s data: %w", docName, err)
	}
	return nil
}

func (c *Client) makeDirectRequest(ctx context.Context, path, query string, into any) error {
	if c == nil {
		return ErrClientIsNil
	} else if session := c.GetInstagramNativeSession(); session == nil || session.Authorization == "" {
		return ErrNoNativeSession
	}
	resp, body, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+path+"?"+query, http.MethodGet, c.nativeAPIHeaders(path), nil, types.NONE)
	if err != nil {
		var errResp directErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Message != "" {
			switch errResp.Message {
			case "login_required":
				err = fmt.Errorf("%w: %w", httpclient.ErrTokenInvalidated, err)
			case "challenge_required":
				err = fmt.Errorf("%w: %w", httpclient.ErrChallengeRequired, err)
			case "checkpoint_required":
				err = fmt.Errorf("%w: %w", httpclient.ErrCheckpointRequired, err)
			default:
				err = fmt.Errorf("%w: %s", err, errResp.Message)
			}
		}
		c.checkResponseError(err)
		return err
	}
	c.updateNativeSession(ctx, resp)
	if err = json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("failed to parse %s response: %w", path, err)
	}
	return nil
}
