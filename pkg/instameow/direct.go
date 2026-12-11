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
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func (c *Client) makeNativeRequest(
	ctx context.Context, method, path, query string, body []byte, contentType types.ContentType,
) (*http.Response, []byte, error) {
	reqURL := instagramMobileAPIBase + path
	if query != "" {
		reqURL += "?" + query
	}
	resp, respBody, err := c.http.MakeRequest(ctx, reqURL, method, c.nativeAPIHeaders(path), body, contentType)
	if err != nil {
		c.checkResponseError(err)
		return resp, respBody, err
	}
	c.updateNativeSession(ctx, resp)
	var status struct {
		Status string `json:"status"`
	}
	if err = json.Unmarshal(respBody, &status); err != nil {
		return resp, respBody, fmt.Errorf("failed to parse response status: %w", err)
	} else if status.Status != "ok" {
		return resp, respBody, fmt.Errorf("unexpected response status %q", status.Status)
	}
	return resp, respBody, nil
}

func (c *Client) fetchInbox(ctx context.Context) (*directtypes.InboxResponse, error) {
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/inbox/", orderedQuery(
		"include_old_mrs", "false",
		"igd_request_log_tracking_id", uuid.NewString(),
		"thread_message_limit", "5",
		"limit", "15",
		"fetch_reason", "initial_snapshot",
	), nil, types.NONE)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch inbox: %w", err)
	}
	var inbox directtypes.InboxResponse
	if err = json.Unmarshal(body, &inbox); err != nil {
		return nil, fmt.Errorf("failed to parse inbox response: %w", err)
	}
	return &inbox, nil
}

func (c *Client) FetchNativeMailbox(ctx context.Context) (*slidetypes.Mailbox, time.Time, error) {
	inbox, err := c.fetchInbox(ctx)
	if err != nil {
		return nil, time.Time{}, err
	} else if inbox.Viewer == nil || inbox.Viewer.InteropMessagingUserFBID == 0 {
		return nil, time.Time{}, errors.New("native inbox has no viewer")
	} else if session := c.GetInstagramNativeSession(); session == nil || strconv.FormatInt(inbox.Viewer.PK, 10) != session.UserID {
		return nil, time.Time{}, fmt.Errorf("native inbox viewer %d doesn't match the native session", inbox.Viewer.PK)
	} else if ownFBID := c.GetOwnFBID(); ownFBID != 0 && inbox.Viewer.InteropMessagingUserFBID != ownFBID {
		return nil, time.Time{}, fmt.Errorf("native inbox viewer %d doesn't match the logged-in user %d", inbox.Viewer.InteropMessagingUserFBID, ownFBID)
	} else if inbox.SeqID == 0 {
		return nil, time.Time{}, errors.New("native inbox has no seq ID")
	}
	mailbox := &slidetypes.Mailbox{UQSeqID: inbox.SeqID}
	mailbox.ThreadsByFolder = nativeThreadList(inbox.Inbox.Threads, inbox.Viewer, inbox.Inbox.OldestCursor)
	mailbox.ThreadsByFolder.PageInfo.HasNextPage = inbox.Inbox.HasOlder
	return mailbox, inbox.SnapshotAtMS.Time, nil
}

func nativeThreadList(
	threads []*directtypes.Thread, viewer *directtypes.User, olderCursor string,
) (list slidetypes.Edged[slidetypes.Node[slidetypes.WrappedThreadInfo]]) {
	for _, thread := range threads {
		if thread == nil || thread.MessagingThreadKey == 0 || thread.ThreadV2ID == "" {
			continue
		}
		info := thread.ToSlide(viewer)
		list.Edges = append(list.Edges, slidetypes.Node[slidetypes.WrappedThreadInfo]{
			Node: slidetypes.WrappedThreadInfo{AsIGDirectThread: info, ID: info.ID},
		})
	}
	if olderCursor != "" {
		list.PageInfo.HasNextPage = true
		list.PageInfo.EndCursor = NativeCursorPrefix + olderCursor
	}
	return
}

const NativeCursorPrefix = "igd:"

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

func (c *Client) FetchNativeInboxPage(
	ctx context.Context, cursor string, viewerFBID int64,
) (list slidetypes.Edged[slidetypes.Node[slidetypes.WrappedThreadInfo]], err error) {
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" {
		return list, ErrNativeSessionMissing
	}
	viewerPK, err := strconv.ParseInt(session.UserID, 10, 64)
	if err != nil {
		return list, fmt.Errorf("invalid native session user ID: %w", err)
	}
	var parsed struct {
		ThreadV2ID       json.Number `json:"cursor_thread_v2_id"`
		TimestampSeconds int64       `json:"cursor_timestamp_seconds"`
		RelevancyScore   int64       `json:"cursor_relevancy_score"`
	}
	if err = json.Unmarshal([]byte(strings.TrimPrefix(cursor, NativeCursorPrefix)), &parsed); err != nil {
		return list, fmt.Errorf("failed to parse inbox cursor: %w", err)
	} else if _, err = strconv.ParseUint(parsed.ThreadV2ID.String(), 10, 64); err != nil {
		return list, fmt.Errorf("invalid thread ID in inbox cursor: %w", err)
	} else if parsed.TimestampSeconds == 0 {
		return list, errors.New("inbox cursor is missing the timestamp")
	}
	body, err := c.makeIGraphQLRequest(ctx, "IGDirectGetInboxQuery", "ig_direct_get_inbox", &inboxPageVariables{
		Folder: "INBOX",
		ClientInputParams: inboxClientInputParams{
			IGDRequestLogTrackingID:       uuid.NewString(),
			ThreadMessageLimit:            5,
			FetchReason:                   "page_scroll",
			ThreadLimit:                   15,
			CursorTimestampSeconds:        strconv.FormatInt(parsed.TimestampSeconds, 10),
			MessageRequestSelectedFilters: []string{},
			CursorThreadV2ID:              parsed.ThreadV2ID.String(),
			CursorRelevancyScore:          parsed.RelevancyScore,
		},
	})
	if err != nil {
		return list, fmt.Errorf("failed to fetch inbox page: %w", err)
	}
	var resp graphql.Response[struct {
		Inbox *directtypes.PandoInbox `json:"ig_direct_get_inbox"`
	}]
	if err = json.Unmarshal(body, &resp); err != nil {
		return list, fmt.Errorf("failed to parse inbox page: %w", err)
	} else if err = resp.AsError(); err != nil {
		return list, fmt.Errorf("inbox page returned an error: %w", err)
	} else if resp.Data.Inbox == nil {
		return list, errors.New("inbox missing from response")
	}
	threads, olderCursor, err := resp.Data.Inbox.Parse()
	if err != nil {
		return list, err
	}
	return nativeThreadList(threads, &directtypes.User{PK: viewerPK, InteropMessagingUserFBID: viewerFBID}, olderCursor), nil
}
