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
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

func (c *Client) fetchInbox(ctx context.Context) (*directtypes.InboxResponse, error) {
	path := "direct_v2/inbox/"
	query := orderedQuery(
		"include_old_mrs", "false",
		"igd_request_log_tracking_id", uuid.NewString(),
		"thread_message_limit", "5",
		"limit", "15",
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
	return &inbox, nil
}

func (c *Client) FetchNativeThread(ctx context.Context, threadID, cursor string) (*directtypes.Thread, error) {
	path := "direct_v2/threads/" + threadID + "/"
	query := orderedQuery(
		"cursor", cursor,
		"direction", "older",
		"limit", "1",
	)
	resp, body, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+path+"?"+query, http.MethodGet, c.nativeAPIHeaders(path), nil, types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return nil, fmt.Errorf("failed to fetch thread: %w", err)
	}
	c.updateNativeSession(ctx, resp)
	var thread directtypes.ThreadResponse
	if err = json.Unmarshal(body, &thread); err != nil {
		return nil, fmt.Errorf("failed to parse thread response: %w", err)
	} else if thread.Status != "ok" || thread.Thread == nil {
		return nil, fmt.Errorf("unexpected thread response status %q", thread.Status)
	}
	return thread.Thread, nil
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
	mailbox := &slidetypes.Mailbox{UQSeqID: inbox.SeqID, Native: true}
	mailbox.ThreadsByFolder = nativeThreadList(ctx, inbox.Inbox.Threads, inbox.Viewer, inbox.Inbox.OldestCursor)
	mailbox.ThreadsByFolder.PageInfo.HasNextPage = inbox.Inbox.HasOlder
	return mailbox, inbox.SnapshotAtMS.Time, nil
}

func nativeThreadList(
	ctx context.Context, threads []*directtypes.Thread, viewer *directtypes.User, olderCursor string,
) (list slidetypes.Edged[slidetypes.Node[slidetypes.WrappedThreadInfo]]) {
	for _, thread := range threads {
		if thread == nil || thread.MessagingThreadKey == 0 || thread.ThreadV2ID == "" {
			continue
		}
		info := thread.ToSlide(ctx, viewer)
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
		return list, err
	} else if resp.Data.Inbox == nil {
		return list, errors.New("inbox missing from response")
	}
	threads, olderCursor, err := resp.Data.Inbox.Parse()
	if err != nil {
		return list, err
	}
	return nativeThreadList(ctx, threads, &directtypes.User{PK: viewerPK, InteropMessagingUserFBID: viewerFBID}, olderCursor), nil
}

type threadPageVariables struct {
	MinUQSeqID       int64  `json:"min_uq_seq_id"`
	MessageLimit     int    `json:"message_limit"`
	PrevCursorItemID string `json:"prev_cursor_item_id"`
	IGThreadID       string `json:"ig_thread_id"`
}

func (c *Client) FetchThreadPage(ctx context.Context, igThreadID, beforeItemID string) (items []*directtypes.Item, olderCursor string, err error) {
	if !c.HasNativeSession() {
		return nil, "", ErrNativeSessionMissing
	}
	seqID := c.seqID.Load()
	if seqID == 0 {
		return nil, "", errors.New("no seq ID for thread page")
	}
	body, err := c.makeIGraphQLRequest(ctx, "IGDirectGetThreadAndPaginatedMessageListQuery", "ig_direct_get_thread_and_messages", &threadPageVariables{
		MinUQSeqID:       seqID,
		MessageLimit:     20,
		PrevCursorItemID: beforeItemID,
		IGThreadID:       igThreadID,
	})
	if err != nil {
		return nil, "", fmt.Errorf("failed to fetch thread page: %w", err)
	}
	var resp graphql.Response[struct {
		Thread *struct {
			PaginatedMessageList *directtypes.PandoMessageList `json:"paginated_message_list"`
		} `json:"ig_direct_get_thread_and_messages"`
	}]
	if err = json.Unmarshal(body, &resp); err != nil {
		return nil, "", fmt.Errorf("failed to parse thread page: %w", err)
	} else if err = resp.AsError(); err != nil {
		return nil, "", err
	} else if resp.Data.Thread == nil || resp.Data.Thread.PaginatedMessageList == nil {
		return nil, "", errors.New("message list missing from thread page")
	}
	items, olderCursor, err = resp.Data.Thread.PaginatedMessageList.Parse()
	if err != nil {
		return nil, "", err
	}
	items = slices.DeleteFunc(items, func(item *directtypes.Item) bool {
		return item.ItemID == beforeItemID
	})
	if olderCursor == beforeItemID {
		olderCursor = ""
	}
	return items, olderCursor, nil
}

func (c *Client) makeNativeSignedRequest(ctx context.Context, session *types.InstagramNativeSession, path string, payload map[string]any) ([]byte, error) {
	payload["_uid"] = session.UserID
	payload["_uuid"] = session.Device.DeviceID
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return c.makeNativeRequest(ctx, http.MethodPost, path, []byte("signed_body=SIGNATURE."+url.QueryEscape(string(payloadJSON))))
}

func (c *Client) makeNativeFormRequest(ctx context.Context, session *types.InstagramNativeSession, path string, form ...string) ([]byte, error) {
	return c.makeNativeRequest(ctx, http.MethodPost, path, []byte(orderedQuery(append(form, "_uuid", session.Device.DeviceID)...)))
}

func (c *Client) makeNativeRequest(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	if !c.HasNativeSession() {
		return nil, ErrNativeSessionMissing
	}
	endpoint, _, _ := strings.Cut(path, "?")
	resp, respBody, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+path, method, c.nativeAPIHeaders(endpoint), body, types.FORM)
	if err != nil {
		c.checkResponseError(err)
		return nil, err
	}
	c.updateNativeSession(ctx, resp)
	var status struct {
		Status string `json:"status"`
	}
	if err = json.Unmarshal(respBody, &status); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	} else if status.Status != "ok" {
		return nil, fmt.Errorf("unexpected response status %q", status.Status)
	}
	return respBody, nil
}

func (c *Client) SendRaven(ctx context.Context, req *directtypes.SendRavenRequest) (*slidetypes.SendMediaResponse, error) {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	path := "direct_v2/threads/broadcast/raven_attachment/"
	if req.Video {
		path += "?video=1"
	}
	viewMode := "once"
	if req.Replayable {
		viewMode = "replayable"
	}
	attachmentFBID, err := c.uploadRavenMedia(ctx, req)
	if err != nil {
		return nil, err
	}
	threadIDs, _ := json.Marshal([]string{req.ThreadID})
	body, err := c.makeNativeSignedRequest(ctx, session, path, map[string]any{
		"upload_id":       req.ClientContext,
		"device_id":       session.Device.AndroidDeviceID,
		"client_context":  req.ClientContext,
		"mutation_token":  req.ClientContext,
		"thread_ids":      string(threadIDs),
		"view_mode":       viewMode,
		"attachment_fbid": attachmentFBID,
		"configure_mode":  "2",
		"source_type":     "4",
		"device": map[string]any{
			"manufacturer":    "Google",
			"model":           "Pixel 8 Pro",
			"android_version": 34,
			"android_release": useragent.IGAndroidOSVersion,
		},
		"extra": map[string]any{"source_width": req.Width, "source_height": req.Height},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to send raven media: %w", err)
	}
	var resp struct {
		Payload struct {
			MessageID string                   `json:"msg_id"`
			Timestamp jsontime.UnixMicroString `json:"timestamp"`
		} `json:"payload"`
	}
	if err = json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse raven send response: %w", err)
	} else if resp.Payload.MessageID == "" {
		return nil, errors.New("raven send response has no message ID")
	}
	return &slidetypes.SendMediaResponse{Message: slidetypes.SentMessage{
		ID:          resp.Payload.MessageID,
		TimestampMS: jsontime.UnixMilliString{Time: resp.Payload.Timestamp.Time},
	}}, nil
}

func (c *Client) uploadRavenMedia(ctx context.Context, req *directtypes.SendRavenRequest) (string, error) {
	kind := "image"
	if req.Video {
		kind = "video"
	}
	viewMode := "0"
	if req.Replayable {
		viewMode = "1"
	}
	entityName := fmt.Sprintf("%s_0_%d", req.ClientContext, rand.Int64N(9e9)+1e9)
	headers := c.instagramAccountManagerHeaders()
	headers.Set("content-type", "application/octet-stream")
	headers.Set(kind+"_type", "FILE_ATTACHMENT")
	headers.Set("ig_raven_metadata", "{}")
	headers.Set("ephemeral_media_view_mode", viewMode)
	headers.Set("x-entity-name", entityName)
	headers.Set("x-entity-length", strconv.Itoa(len(req.Data)))
	headers.Set("x-entity-type", req.MimeType)
	headers.Set("offset", "0")
	resp, body, err := c.http.MakeRequest(ctx, "https://rupload.facebook.com/messenger_"+kind+"/"+entityName, http.MethodPost, headers, req.Data, types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return "", fmt.Errorf("failed to upload raven media: %w", err)
	}
	c.updateNativeSession(ctx, resp)
	var result httpclient.RUploadResponse
	if err = json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("failed to parse raven upload response: %w", err)
	} else if result.MediaID == 0 {
		return "", errors.New("raven upload response has no media ID")
	}
	return strconv.FormatInt(result.MediaID, 10), nil
}

func (c *Client) MarkVisualItemSeen(ctx context.Context, threadID, itemID string, replay bool) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	action := "item_seen"
	if replay {
		action = "item_replayed"
	}
	_, err := c.makeNativeSignedRequest(ctx, session, "direct_v2/visual_threads/"+threadID+"/"+action+"/", map[string]any{
		"item_ids": "[" + itemID + "]",
	})
	return err
}

func (c *Client) makeNativeMutation(ctx context.Context, docName, rootFieldName string, variables any) error {
	if !c.HasNativeSession() {
		return ErrNativeSessionMissing
	}
	body, err := c.makeIGraphQLRequest(ctx, docName, rootFieldName, variables)
	if err != nil {
		return err
	}
	var resp graphql.Response[map[string]json.RawMessage]
	if err = json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("failed to parse %s response: %w", docName, err)
	} else if err = resp.AsError(); err != nil {
		return err
	} else if root := resp.Data[rootFieldName]; len(root) == 0 || string(root) == "null" {
		return fmt.Errorf("%s missing from %s response", rootFieldName, docName)
	}
	return nil
}

type muteThreadVariables struct {
	OfflineThreadingID string `json:"offline_threading_id"`
	IGThreadIGID       string `json:"ig_thread_igid"`
	Mute               bool   `json:"mute"`
	MuteSeconds        int    `json:"mute_seconds,omitempty"`
}

func (c *Client) MuteNativeThread(ctx context.Context, threadID, otid string, muteSeconds int) error {
	return c.makeNativeMutation(ctx, "IGDirectMuteThread", "xig_direct_mute_thread", &muteThreadVariables{
		OfflineThreadingID: otid,
		IGThreadIGID:       threadID,
		Mute:               muteSeconds != 0,
		MuteSeconds:        max(muteSeconds, 0),
	})
}

type pinThreadVariables struct {
	ThreadID string `json:"thread_id"`
	Pin      bool   `json:"pin"`
}

func (c *Client) PinNativeThread(ctx context.Context, threadID string, pin bool) error {
	return c.makeNativeMutation(ctx, "IGPinThreadMutation", "xdt_pin_thread", &pinThreadVariables{
		ThreadID: threadID,
		Pin:      pin,
	})
}

func (c *Client) HideNativeThread(ctx context.Context, threadID string) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	_, err := c.makeNativeFormRequest(ctx, session, "direct_v2/threads/"+threadID+"/hide/",
		"should_move_future_requests_to_spam", "false",
	)
	return err
}

func (c *Client) LeaveNativeThread(ctx context.Context, threadID string) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	_, err := c.makeNativeFormRequest(ctx, session, "direct_v2/threads/"+threadID+"/leave/",
		"client_context", strconv.FormatInt(methods.GenerateEpochID(), 10),
		"send_next_group_add_to_spam_opt_in_status", "did_not_get_choice",
	)
	return err
}

func (c *Client) UpdateNativeThreadTitle(ctx context.Context, threadID, title string) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	_, err := c.makeNativeFormRequest(ctx, session, "direct_v2/threads/"+threadID+"/update_title/",
		"title", strings.TrimSpace(title),
	)
	return err
}

func (c *Client) AddNativeThreadUsers(ctx context.Context, threadID string, userIDs ...string) error {
	return c.updateNativeThreadUsers(ctx, threadID, "add_user", userIDs)
}

func (c *Client) RemoveNativeThreadUsers(ctx context.Context, threadID string, userIDs ...string) error {
	return c.updateNativeThreadUsers(ctx, threadID, "remove_users", userIDs)
}

func (c *Client) updateNativeThreadUsers(ctx context.Context, threadID, action string, userIDs []string) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	userIDsJSON, err := json.Marshal(userIDs)
	if err != nil {
		return err
	}
	_, err = c.makeNativeFormRequest(ctx, session, "direct_v2/threads/"+threadID+"/"+action+"/",
		"user_ids", string(userIDsJSON),
	)
	return err
}

func (c *Client) CreateNativeGroupThread(ctx context.Context, clientContext string, userIDs []string) (*directtypes.Thread, error) {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	userIDsJSON, err := json.Marshal(userIDs)
	if err != nil {
		return nil, err
	}
	body, err := c.makeNativeSignedRequest(ctx, session, "direct_v2/create_group_thread/", map[string]any{
		"recipient_users":       string(userIDsJSON),
		"client_context":        clientContext,
		"is_partnership_folder": "false",
		"entry_point":           "unknown",
		"creation_method":       "unknown",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create group thread: %w", err)
	}
	var thread directtypes.Thread
	if err = json.Unmarshal(body, &thread); err != nil {
		return nil, fmt.Errorf("failed to parse created group thread: %w", err)
	} else if thread.ThreadID == "" || thread.MessagingThreadKey == 0 {
		return nil, errors.New("created group thread has no thread IDs")
	}
	return &thread, nil
}

func (c *Client) SetNativeUserBlocked(ctx context.Context, userID string, blocked bool) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	path := "friendships/unblock/" + userID + "/"
	payload := map[string]any{
		"user_id":           userID,
		"container_module":  "ThreadDetailsPrivacyAndSafetyFragment",
		"client_request_id": uuid.NewString(),
	}
	if blocked {
		path = "friendships/block/" + userID + "/"
		payload["surface"] = payload["container_module"]
		payload["is_auto_block_enabled"] = "false"
	}
	_, err := c.makeNativeSignedRequest(ctx, session, path, payload)
	return err
}

func (c *Client) searchNativeRecipients(ctx context.Context, query string) (*slidetypes.SearchResponse, error) {
	body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/ranked_recipients/?"+orderedQuery(
		"query", query,
		"mode", "default_no_interop",
		"show_threads", "false",
		"max_ig_results", "0",
		"max_fb_results", "0",
		"max_ig_bus_results", "0",
		"max_ai_bot_results", "0",
	), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to search recipients: %w", err)
	}
	var recipients struct {
		RankedRecipients []struct {
			User *directtypes.User `json:"user"`
		} `json:"ranked_recipients"`
	}
	if err = json.Unmarshal(body, &recipients); err != nil {
		return nil, fmt.Errorf("failed to parse recipient search response: %w", err)
	}
	var resp slidetypes.SearchResponse
	for _, recipient := range recipients.RankedRecipients {
		if user := recipient.User; user != nil && user.InteropMessagingUserFBID != 0 {
			resp.Data.Results = append(resp.Data.Results, &slidetypes.SearchResult{
				InteropMessagingUserFBID: user.InteropMessagingUserFBID,
				Username:                 user.Username,
				FullName:                 user.FullName,
				PK:                       strconv.FormatInt(user.PK, 10),
				ProfilePicURL:            user.ProfilePicURL,
			})
		}
	}
	return &resp, nil
}

func (c *Client) FetchNativeUser(ctx context.Context, userID string) (*directtypes.User, error) {
	body, err := c.makeNativeRequest(ctx, http.MethodGet, "users/"+userID+"/info/", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch user info: %w", err)
	}
	var resp struct {
		User *directtypes.User `json:"user"`
	}
	if err = json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse user info: %w", err)
	} else if resp.User == nil || resp.User.InteropMessagingUserFBID == 0 {
		return nil, errors.New("user info response has no messaging user ID")
	}
	return resp.User, nil
}

func (c *Client) FetchNativeThreadByParticipants(ctx context.Context, userIDs ...string) (*directtypes.Thread, error) {
	userIDsJSON, err := json.Marshal(userIDs)
	if err != nil {
		return nil, err
	}
	body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/threads/get_by_participants/?"+orderedQuery(
		"recipient_users", string(userIDsJSON),
	), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch thread by participants: %w", err)
	}
	var resp directtypes.ThreadResponse
	if err = json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse thread by participants: %w", err)
	} else if resp.Thread == nil || resp.Thread.ThreadID == "" || resp.Thread.MessagingThreadKey == 0 {
		return nil, ErrThreadNotFound
	}
	return resp.Thread, nil
}
