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
	"time"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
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

func (c *Client) fetchNativeMailbox(ctx context.Context) (*slidetypes.Mailbox, time.Time, error) {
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
	mailbox.ThreadsByFolder.PageInfo.HasNextPage = inbox.Inbox.HasOlder
	for _, thread := range inbox.Inbox.Threads {
		if thread == nil || thread.MessagingThreadKey == 0 || thread.ThreadV2ID == "" {
			continue
		}
		info := thread.ToSlide(inbox.Viewer)
		mailbox.ThreadsByFolder.Edges = append(mailbox.ThreadsByFolder.Edges, slidetypes.Node[slidetypes.WrappedThreadInfo]{
			Node: slidetypes.WrappedThreadInfo{AsIGDirectThread: info, ID: info.ID},
		})
	}
	return mailbox, inbox.SnapshotAtMS.Time, nil
}
