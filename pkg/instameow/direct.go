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
	"net/url"
	"strconv"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

var ErrNoNativeSession = errors.New("no native Instagram session")

type directErrorResponse struct {
	Message string `json:"message"`
}

func (c *Client) FetchInbox(ctx context.Context, cursor string, limit, messageLimit int) (*directtypes.InboxResponse, error) {
	query := url.Values{}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if messageLimit > 0 {
		query.Set("thread_message_limit", strconv.Itoa(messageLimit))
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var resp directtypes.InboxResponse
	if err := c.makeDirectRequest(ctx, "direct_v2/inbox/", query, &resp); err != nil {
		return nil, err
	} else if resp.Status != "ok" {
		return nil, fmt.Errorf("unexpected inbox response status %q", resp.Status)
	}
	return &resp, nil
}

func (c *Client) FetchThread(ctx context.Context, threadID, cursor string, limit int) (*directtypes.Thread, error) {
	if threadID == "" {
		return nil, errors.New("thread ID is empty")
	}
	query := url.Values{"visual_message_return_type": {"unseen"}}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		query.Set("cursor", cursor)
		query.Set("direction", "older")
	}
	var resp directtypes.ThreadResponse
	if err := c.makeDirectRequest(ctx, "direct_v2/threads/"+url.PathEscape(threadID)+"/", query, &resp); err != nil {
		return nil, err
	} else if resp.Status != "ok" {
		return nil, fmt.Errorf("unexpected thread response status %q", resp.Status)
	} else if resp.Thread == nil {
		return nil, errors.New("thread missing from response")
	}
	return resp.Thread, nil
}

func (c *Client) makeDirectRequest(ctx context.Context, path string, query url.Values, into any) error {
	if c == nil {
		return ErrClientIsNil
	} else if session := c.GetInstagramNativeSession(); session == nil || session.Authorization == "" {
		return ErrNoNativeSession
	}
	resp, body, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+path+"?"+query.Encode(), http.MethodGet, c.instagramAccountManagerHeaders(), nil, types.NONE)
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
