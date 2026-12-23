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
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/weburl"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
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

func (c *Client) fetchInbox(ctx context.Context, folder, fetchReason string) (*directtypes.InboxResponse, error) {
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/"+folder+"/", orderedQuery(
		"include_old_mrs", "false",
		"igd_request_log_tracking_id", uuid.NewString(),
		"thread_message_limit", "5",
		"limit", "15",
		"fetch_reason", fetchReason,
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

func (c *Client) FetchNativeThread(ctx context.Context, threadID string) (*directtypes.Thread, error) {
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/threads/"+threadID+"/", orderedQuery(
		"limit", "20",
		"visual_message_return_type", "unseen",
		"igd_request_log_tracking_id", uuid.NewString(),
	), nil, types.NONE)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch thread: %w", err)
	}
	var thread directtypes.ThreadResponse
	if err = json.Unmarshal(body, &thread); err != nil {
		return nil, fmt.Errorf("failed to parse thread response: %w", err)
	} else if thread.Thread == nil {
		return nil, errors.New("thread missing from response")
	}
	return thread.Thread, nil
}

func (c *Client) FetchNativeItem(ctx context.Context, threadID, messageID string, ts time.Time) (*directtypes.Item, error) {
	items, _, err := c.FetchThreadPage(ctx, threadID, directtypes.ItemIDAt(ts.Add(time.Millisecond)))
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.MessageID == messageID {
			return item, nil
		}
	}
	return nil, fmt.Errorf("item of message %s not found", messageID)
}

func (c *Client) FetchNativeMailbox(ctx context.Context) (*slidetypes.Mailbox, time.Time, error) {
	mailbox, snapshotAt, err := c.fetchNativeMailbox(ctx)
	return mailbox, snapshotAt, err
}

func (c *Client) fetchNativeMailbox(ctx context.Context) (*slidetypes.Mailbox, time.Time, error) {
	inbox, err := c.fetchInbox(ctx, "inbox", "initial_snapshot")
	if err != nil {
		return nil, time.Time{}, err
	} else if inbox.Viewer == nil || inbox.Viewer.InteropMessagingUserFBID == 0 {
		return nil, time.Time{}, ErrInboxMissingViewer
	} else if session := c.GetInstagramNativeSession(); session == nil || strconv.FormatInt(inbox.Viewer.PK, 10) != session.UserID {
		return nil, time.Time{}, fmt.Errorf("native inbox viewer %d doesn't match the native session", inbox.Viewer.PK)
	} else if ownFBID := c.GetOwnFBID(); ownFBID != 0 && inbox.Viewer.InteropMessagingUserFBID != ownFBID {
		return nil, time.Time{}, fmt.Errorf("native inbox viewer %d doesn't match the logged-in user %d", inbox.Viewer.InteropMessagingUserFBID, ownFBID)
	} else if inbox.SeqID == 0 {
		return nil, time.Time{}, errors.New("native inbox has no seq ID")
	}
	// The lastReload timestamp is intentionally blank, as we don't have any state that would expire.
	c.lastReload = time.Time{}
	c.ownFBID.CompareAndSwap(0, inbox.Viewer.InteropMessagingUserFBID)
	c.setNativeViewer(inbox.Viewer)
	mailbox := &slidetypes.Mailbox{UQSeqID: inbox.SeqID, Native: true}
	mailbox.ThreadsByFolder = nativeThreadList(ctx, inbox.Inbox.Threads, inbox.Viewer, inbox.Inbox.OldestCursor)
	mailbox.ThreadsByFolder.PageInfo.HasNextPage = inbox.Inbox.HasOlder

	state, err := c.DumpState()
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("failed to dump state: %w", err)
	}
	err = c.eventHandler(ctx, &slidetypes.ReconnectionStateUpdate{State: state})
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to send reconnection state update")
	}

	return mailbox, inbox.SnapshotAtMS.Time, nil
}

func (c *Client) FetchNativeRequests(ctx context.Context) ([]*directtypes.Thread, error) {
	inbox, err := c.fetchInbox(ctx, "pending_inbox", "secondary_snapshot")
	if err != nil {
		return nil, err
	}
	return inbox.Inbox.Threads, nil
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
		return list, fmt.Errorf("inbox page returned an error: %w", err)
	} else if resp.Data.Inbox == nil {
		return list, errors.New("inbox missing from response")
	}
	threads, olderCursor, err := resp.Data.Inbox.Parse()
	if err != nil {
		return list, err
	}
	return nativeThreadList(ctx, threads, &directtypes.User{PK: viewerPK, InteropMessagingUserFBID: viewerFBID}, olderCursor), nil
}

func (c *Client) FetchNativeUser(ctx context.Context, igid string) (*directtypes.User, error) {
	if !c.HasNativeSession() {
		return nil, ErrNativeSessionMissing
	}
	resp, body, err := c.makeNativeRequest(ctx, http.MethodGet, "users/"+igid+"/info/", "", nil, types.NONE)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", ErrNativeUserNotFound, igid)
	} else if err != nil {
		return nil, fmt.Errorf("failed to fetch user %s: %w", igid, err)
	}
	var user struct {
		User *directtypes.User `json:"user"`
	}
	if err = json.Unmarshal(body, &user); err != nil {
		return nil, fmt.Errorf("failed to parse user response: %w", err)
	} else if user.User == nil {
		return nil, errors.New("user missing from response")
	}
	return user.User, nil
}

func (c *Client) FetchNativeGroupPoll(ctx context.Context, pollID int64) (*directtypes.GroupPoll, error) {
	if !c.HasNativeSession() {
		return nil, ErrNativeSessionMissing
	}
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/group_poll/"+strconv.FormatInt(pollID, 10)+"/", "", nil, types.NONE)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch group poll %d: %w", pollID, err)
	}
	var details directtypes.GroupPollDetails
	if err = json.Unmarshal(body, &details); err != nil {
		return nil, fmt.Errorf("failed to parse group poll response: %w", err)
	}
	return details.GroupPoll(), nil
}

type groupPollOption struct {
	Text      string `json:"text"`
	MediaFBID *int64 `json:"media_fbid"`
}

type groupPollPayload struct {
	Question        string                      `json:"question,omitempty"`
	Options         []groupPollOption           `json:"options,omitempty"`
	ExistingOptions []directtypes.GroupPollVote `json:"existing_options,omitempty"`
}

func (c *Client) CreateNativeGroupPoll(
	ctx context.Context, threadID, clientContext, question string, options []string, ephemeral *slidetypes.DMSettings,
) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	payload := groupPollPayload{Question: question, Options: make([]groupPollOption, len(options))}
	for i, option := range options {
		payload.Options[i].Text = option
	}
	pollJSON, err := json.Marshal(&payload)
	if err != nil {
		return err
	}
	form := appendEphemeralFields([]string{
		"poll", string(pollJSON),
		"thread_id", threadID,
		"thread_ids", "[" + threadID + "]",
		"offline_threading_id", clientContext,
		"client_context", clientContext,
		"action", "send_item",
		"device_id", session.Device.AndroidDeviceID,
		"mutation_token", clientContext,
		"_uuid", session.Device.DeviceID,
	}, ephemeral)
	_, err = c.makeNativePostRequest(ctx, "direct_v2/threads/broadcast/create_group_poll/", orderedQuery(form...))
	if err != nil {
		return fmt.Errorf("failed to create poll: %w", err)
	}
	return nil
}

func (c *Client) VoteNativeGroupPoll(ctx context.Context, threadID string, pollID int64, votes []directtypes.GroupPollVote) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	pollJSON, err := json.Marshal(&groupPollPayload{ExistingOptions: votes})
	if err != nil {
		return err
	}
	_, err = c.makeNativePostRequest(ctx, "direct_v2/threads/broadcast/edit_group_poll/", orderedQuery(
		"poll", string(pollJSON),
		"thread_id", threadID,
		"poll_question_id", strconv.FormatInt(pollID, 10),
		"thread_ids", "["+threadID+"]",
		"offline_threading_id", "",
		"client_context", "",
		"action", "send_item",
		"device_id", session.Device.AndroidDeviceID,
		"_uuid", session.Device.DeviceID,
	))
	if err != nil {
		return fmt.Errorf("failed to vote in poll %d: %w", pollID, err)
	}
	return nil
}

type threadPageVariables struct {
	MinUQSeqID       int64  `json:"min_uq_seq_id"`
	MessageLimit     int    `json:"message_limit"`
	PrevCursorItemID string `json:"prev_cursor_item_id"`
	IGThreadID       string `json:"ig_thread_id"`
}

const threadPageInterval = 2 * time.Second

func (c *Client) waitThreadPage(ctx context.Context) (done func(), err error) {
	c.threadPageLock.Lock()
	select {
	case <-time.After(time.Until(c.lastThreadPage.Add(threadPageInterval))):
	case <-ctx.Done():
		c.threadPageLock.Unlock()
		return nil, ctx.Err()
	}
	return func() {
		c.lastThreadPage = time.Now()
		c.threadPageLock.Unlock()
	}, nil
}

func (c *Client) FetchThreadPage(ctx context.Context, igThreadID, beforeItemID string) (items []*directtypes.Item, olderCursor string, err error) {
	if !c.HasNativeSession() {
		return nil, "", ErrNativeSessionMissing
	}
	seqID := c.seqID.Load()
	if seqID == 0 {
		return nil, "", errors.New("no seq ID for thread page")
	}
	done, err := c.waitThreadPage(ctx)
	if err != nil {
		return nil, "", err
	}
	defer done()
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
		return nil, "", fmt.Errorf("thread page returned an error: %w", err)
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

type nativeUserIDs struct {
	UID  string `json:"_uid"`
	UUID string `json:"_uuid"`
}

func newNativeUserIDs(session *types.InstagramNativeSession) nativeUserIDs {
	return nativeUserIDs{UID: session.UserID, UUID: session.Device.DeviceID}
}

func (c *Client) makeNativeSignedRequest(ctx context.Context, path string, payload any) ([]byte, error) {
	body, err := signedBody(payload)
	if err != nil {
		return nil, err
	}
	path, query, _ := strings.Cut(path, "?")
	_, respBody, err := c.makeNativeRequest(ctx, http.MethodPost, path, query, body, types.FORM)
	return respBody, err
}

func (c *Client) makeNativePostRequest(ctx context.Context, path, body string) ([]byte, error) {
	_, respBody, err := c.makeNativeRequest(ctx, http.MethodPost, path, "", []byte(body), types.FORM)
	return respBody, err
}

func parseItemAck(body []byte, itemType string) (msg slidetypes.SentMessage, err error) {
	var resp struct {
		Payload struct {
			ClientContext string                   `json:"client_context"`
			ItemID        string                   `json:"item_id"`
			MessageID     string                   `json:"msg_id"`
			Timestamp     jsontime.UnixMicroString `json:"timestamp"`
		} `json:"payload"`
	}
	if err = json.Unmarshal(body, &resp); err != nil {
		return
	} else if resp.Payload.MessageID == "" {
		return msg, errors.New("response has no message ID")
	}
	return slidetypes.SentMessage{
		ID:              resp.Payload.MessageID,
		TimestampMS:     jsontime.UnixMilliString{Time: resp.Payload.Timestamp.Truncate(time.Millisecond)},
		IGItemID:        resp.Payload.ItemID,
		IGClientContext: resp.Payload.ClientContext,
		IGItemType:      itemType,
	}, nil
}

func (c *Client) SendNativeText(ctx context.Context, req *directtypes.SendTextRequest) (*slidetypes.SendTextResponse, error) {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	target := []string{"thread_ids", "[" + req.ThreadID + "]"}
	if req.ThreadID == "" {
		target = []string{"recipient_users", "[[" + req.RecipientID + "]]"}
	}
	itemType := "text"
	var form []string
	if req.ReplyTo == nil && weburl.IsLinkText(req.Text) {
		itemType = "link"
		linksJSON, _ := json.Marshal(weburl.FindLinks(req.Text))
		form = slices.Concat([]string{
			"action", "send_item",
			"is_x_transport_forward", "false",
		}, target, []string{
			"send_attribution", "inbox",
			"client_context", req.ClientContext,
			"link_text", req.Text,
			"link_urls", string(linksJSON),
		})
	} else {
		form = slices.Concat([]string{
			"is_written_with_ai", "0",
			"action", "send_item",
			"is_x_transport_forward", "false",
			"send_silently", "false",
		}, target, []string{
			"send_attribution", "inbox",
			"client_context", req.ClientContext,
			"text", req.Text,
		})
	}
	form = append(form,
		"device_id", session.Device.AndroidDeviceID,
		"mutation_token", req.ClientContext,
		"_uuid", session.Device.DeviceID,
		"offline_threading_id", req.ClientContext,
	)
	form = appendEphemeralFields(form, req.Ephemeral)
	if itemType == "text" {
		form = appendJSONField(form, "mentioned_user_ids", req.MentionedUserIDs)
		if req.ReplyTo != nil {
			form = append(form,
				"replied_to_client_context", req.ReplyTo.ClientContext,
				"replied_to_action_source", "long_press",
				"replied_to_item_id", req.ReplyTo.ItemID,
				"replied_to_target_type", req.ReplyTo.ItemType,
			)
			if req.ReplyToUserID != "" {
				form = append(form, "replied_to_user_id", req.ReplyToUserID)
			}
		}
		form = appendJSONField(form, "mentioned_entities", req.MentionedEntities)
		form = appendJSONField(form, "commands", req.Commands)
	}
	body, err := c.makeNativePostRequest(ctx, "direct_v2/threads/broadcast/"+itemType+"/", orderedQuery(form...))
	if err != nil {
		return nil, fmt.Errorf("failed to send %s: %w", itemType, err)
	}
	msg, err := parseItemAck(body, itemType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse %s send response: %w", itemType, err)
	}
	return &slidetypes.SendTextResponse{Message: msg}, nil
}

func appendEphemeralFields(form []string, settings *slidetypes.DMSettings) []string {
	if settings == nil || !settings.Mode {
		return form
	}
	if settings.TTLSec > 0 {
		form = append(form, "ephemeral_duration_sec", strconv.Itoa(settings.TTLSec))
	}
	if settings.ViewTTLSec >= 0 {
		form = append(form, "ephemeral_view_duration_sec", strconv.Itoa(settings.ViewTTLSec))
	}
	return form
}

func dropEmptyReplyFields(form []string) []string {
	out := form[:0]
	for i := 0; i+1 < len(form); i += 2 {
		if form[i+1] != "" || !strings.HasPrefix(form[i], "replied_to_") {
			out = append(out, form[i], form[i+1])
		}
	}
	return out
}

func appendJSONField[T any](form []string, key string, value []T) []string {
	if len(value) == 0 {
		return form
	}
	valueJSON, _ := json.Marshal(value)
	return append(form, key, string(valueJSON))
}

func (c *Client) SendNativeReaction(ctx context.Context, threadID string, target *directtypes.ItemRef, emoji string, remove bool) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	otid := strconv.FormatInt(methods.GenerateEpochID(), 10)
	form := []string{
		"item_type", "reaction",
		"reaction_type", "like",
		"action", "send_item",
		"thread_ids", "[" + threadID + "]",
		"send_attribution", "inbox",
		"client_context", otid,
	}
	status := "deleted"
	if !remove {
		status = "created"
		form = append(form, "super_react_type", "none")
	}
	form = append(form,
		"reaction_action_source", "emoji_tray",
		"device_id", session.Device.AndroidDeviceID,
		"mutation_token", otid,
		"_uuid", session.Device.DeviceID,
		"emoji", emoji,
		"node_type", "item",
		"original_message_client_context", target.ClientContext,
		"offline_threading_id", otid,
		"reaction_status", status,
		"item_id", target.ItemID,
	)
	if target.ItemType == "raven_media" || target.ItemType == "voice_media" {
		form = append(form, "target_item_type", target.ItemType)
	}
	_, err := c.makeNativePostRequest(ctx, "direct_v2/threads/broadcast/reaction/", orderedQuery(form...))
	return err
}

func (c *Client) DeleteNativeItem(ctx context.Context, threadID string, target *directtypes.ItemRef) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	_, err := c.makeNativePostRequest(ctx, "direct_v2/threads/"+threadID+"/items/"+target.ItemID+"/delete/", orderedQuery(
		"send_attribution", "inbox",
		"_uuid", session.Device.DeviceID,
		"original_message_client_context", target.ClientContext,
	))
	return err
}

type editItemVariables struct {
	OfflineThreadingID string                     `json:"offline_threading_id"`
	IGThreadIGID       string                     `json:"ig_thread_igid"`
	TargetItemID       string                     `json:"target_item_id"`
	Body               slidetypes.SensitiveString `json:"body"`
}

func makeNativeGraphQLRequest[T any](ctx context.Context, c *Client, docName, rootFieldName string, variables any) (resp T, err error) {
	if !c.HasNativeSession() {
		err = ErrNativeSessionMissing
		return
	}
	body, err := c.makeIGraphQLRequest(ctx, docName, rootFieldName, variables)
	if err != nil {
		return
	}
	var wrappedResp graphql.Response[T]
	if err = json.Unmarshal(body, &wrappedResp); err != nil {
		err = fmt.Errorf("failed to unmarshal %T: %w", resp, err)
		return
	}
	return wrappedResp.Data, wrappedResp.AsError()
}

func (c *Client) EditNativeItem(ctx context.Context, threadID string, target *directtypes.ItemRef, text string) error {
	resp, err := makeNativeGraphQLRequest[struct {
		Edited bool `json:"direct_edit_message"`
	}](ctx, c, "IGDirectEditMessageMutationPando", "direct_edit_message", &editItemVariables{
		OfflineThreadingID: target.ClientContext,
		IGThreadIGID:       threadID,
		TargetItemID:       target.ItemID,
		Body:               slidetypes.SensitiveString{Value: text},
	})
	if err != nil {
		return fmt.Errorf("failed to edit message: %w", err)
	} else if !resp.Edited {
		return errors.New("edit response wasn't true")
	}
	return nil
}

type itemSeenVariables struct {
	Metadata struct {
		Sampled            bool   `json:"sampled"`
		OfflineThreadingID string `json:"offline_threading_id"`
		IGThreadIGID       string `json:"ig_thread_igid"`
	} `json:"metadata"`
	Data struct {
		SHHItemID                  *string `json:"shh_item_id"`
		ItemID                     string  `json:"item_id"`
		MessageID                  *string `json:"message_id"`
		DisappearingMessagesOTID   *string `json:"disappearing_messages_otid"`
		DisappearingMessagesItemID *string `json:"disappearing_messages_item_id"`
	} `json:"data"`
}

func (c *Client) MarkNativeItemSeen(ctx context.Context, threadID, itemID string, disappearing *directtypes.ItemRef) error {
	var vars itemSeenVariables
	vars.Metadata.OfflineThreadingID = strconv.FormatInt(methods.GenerateEpochID(), 10)
	vars.Metadata.IGThreadIGID = threadID
	vars.Data.ItemID = itemID
	if disappearing != nil && disappearing.ItemID != "" {
		vars.Data.DisappearingMessagesItemID = &disappearing.ItemID
		if disappearing.ClientContext != "" {
			vars.Data.DisappearingMessagesOTID = &disappearing.ClientContext
		}
	}
	resp, err := makeNativeGraphQLRequest[struct {
		Seen bool `json:"xig_direct_item_seen"`
	}](ctx, c, "IGDirectItemSeenMutation", "xig_direct_item_seen", &vars)
	if err != nil {
		return fmt.Errorf("failed to mark item seen: %w", err)
	} else if !resp.Seen {
		return errors.New("item seen response wasn't true")
	}
	return nil
}

type storeStickerVariables struct {
	Data struct {
		StickerID                string   `json:"sticker_id"`
		EphemeralDurationSec     *int     `json:"ephemeral_duration_sec"`
		EphemeralViewDurationSec *int     `json:"ephemeral_view_duration_sec"`
		IGThreadIGID             string   `json:"ig_thread_igid"`
		OfflineThreadingID       string   `json:"offline_threading_id"`
		RecipientIGIDs           []string `json:"recipient_igids"`
		RepliedToClientContext   *string  `json:"replied_to_client_context"`
		RepliedToItemID          *string  `json:"replied_to_item_id"`
		SendAttribution          *string  `json:"send_attribution"`
	} `json:"data"`
}

func (c *Client) SendNativeStoreSticker(ctx context.Context, req *directtypes.SendStoreStickerRequest) error {
	var vars storeStickerVariables
	vars.Data.StickerID = req.StickerID
	vars.Data.IGThreadIGID = req.ThreadID
	vars.Data.OfflineThreadingID = req.ClientContext
	if req.ReplyTo != nil {
		vars.Data.RepliedToClientContext = &req.ReplyTo.ClientContext
		vars.Data.RepliedToItemID = &req.ReplyTo.ItemID
	}
	if settings := req.Ephemeral; settings != nil && settings.Mode {
		if settings.TTLSec > 0 {
			vars.Data.EphemeralDurationSec = &settings.TTLSec
		}
		if settings.ViewTTLSec >= 0 {
			vars.Data.EphemeralViewDurationSec = &settings.ViewTTLSec
		}
	}
	resp, err := makeNativeGraphQLRequest[struct {
		Sent bool `json:"xig_direct_store_sticker_send"`
	}](ctx, c, "IGDirectStoreStickerSendMutationPando", "xig_direct_store_sticker_send", &vars)
	if err != nil {
		return fmt.Errorf("failed to send sticker: %w", err)
	} else if !resp.Sent {
		return errors.New("sticker send response wasn't true")
	}
	return nil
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
	threadIDs, err := json.Marshal([]string{req.ThreadID})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal raven thread IDs: %w", err)
	}
	body, err := c.makeNativeSignedRequest(ctx, path, &ravenConfigurePayload{
		nativeUserIDs:  newNativeUserIDs(session),
		AttachmentFBID: attachmentFBID,
		ClientContext:  req.ClientContext,
		ConfigureMode:  "2",
		Device: nativeDeviceInfo{
			AndroidRelease: useragent.IGAndroidOSVersion,
			AndroidVersion: useragent.IGAndroidSDKVersion,
			Manufacturer:   useragent.IGAndroidManufacturer,
			Model:          useragent.IGAndroidModel,
		},
		DeviceID:      session.Device.AndroidDeviceID,
		Extra:         ravenExtra{SourceHeight: req.Height, SourceWidth: req.Width},
		MutationToken: req.ClientContext,
		SourceType:    "4",
		ThreadIDs:     string(threadIDs),
		UploadID:      req.ClientContext,
		ViewMode:      viewMode,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to send raven media: %w", err)
	}
	msg, err := parseItemAck(body, "raven_media")
	if err != nil {
		return nil, fmt.Errorf("failed to parse raven send response: %w", err)
	}
	return &slidetypes.SendMediaResponse{Message: msg}, nil
}

func (c *Client) SendNativeMedia(ctx context.Context, req *directtypes.SendMediaRequest) (*slidetypes.SendMediaResponse, error) {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	uploadID := strconv.FormatInt(time.Now().UnixMilli(), 10)
	var namespace, path, itemType string
	h := c.instagramAccountManagerHeaders()
	h.Set("x-fb-friendly-name", "undefined:media-upload")
	switch {
	case req.IsVoice:
		namespace, path, itemType = "messenger_audio", "voice_attachment/", "voice_media"
	case !req.IsFile && strings.HasPrefix(req.MimeType, "video/"):
		namespace, path, itemType = "messenger_video", "video_attachment/", "media"
	case !req.IsFile && strings.HasPrefix(req.MimeType, "image/"):
		namespace, path, itemType = "messenger_image", "photo_attachment/", "media"
		h.Set("X-Instagram-Rupload-Params", `{"is_optimistic_upload":"true"}`)
		if req.MimeType == "image/gif" {
			itemType = "animated_media"
		}
	default:
		namespace, path, itemType = "messenger_file", "file_attachment/", "media"
		h.Set("x-entity-name", strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return -1
			}
			return r
		}, req.FileName))
	}
	mediaID, err := c.uploadNativeMedia(ctx, uploadID, namespace, req.Data, req.MimeType, h)
	if err != nil {
		return nil, fmt.Errorf("failed to upload media: %w", err)
	}
	attachmentFBID := strconv.FormatInt(mediaID, 10)
	var replyCC, replyAction, replyItemID, replyType string
	if req.ReplyTo != nil {
		replyCC, replyAction, replyItemID, replyType = req.ReplyTo.ClientContext, "long_press", req.ReplyTo.ItemID, req.ReplyTo.ItemType
	}
	var form []string
	switch path {
	case "file_attachment/":
		form = []string{
			"thread_id", req.ThreadID,
			"send_attribution", "inbox",
			"attachment_fbid", attachmentFBID,
			"mutation_token", req.ClientContext,
			"_uuid", session.Device.DeviceID,
		}
	case "voice_attachment/":
		waveform, _ := json.Marshal(req.Waveform)
		form = []string{
			"action", "send_item",
			"thread_ids", "[" + req.ThreadID + "]",
			"send_attribution", "inbox",
			"client_context", req.ClientContext,
			"replied_to_client_context", replyCC,
			"attachment_fbid", attachmentFBID,
			"replied_to_action_source", replyAction,
			"replied_to_item_id", replyItemID,
			"device_id", session.Device.AndroidDeviceID,
			"mutation_token", req.ClientContext,
			"replied_to_target_type", replyType,
			"_uuid", session.Device.DeviceID,
			"waveform", string(waveform),
			"waveform_sampling_frequency_hz", strconv.Itoa(req.WaveformFrequency),
			"upload_id", uploadID,
			"replied_to_user_id", req.ReplyToUserID,
			"offline_threading_id", req.ClientContext,
		}
	case "video_attachment/":
		form = []string{
			"action", "send_item",
			"thread_ids", "[" + req.ThreadID + "]",
			"send_attribution", "inbox",
			"client_context", req.ClientContext,
			"is_duplicate_attachment", "false",
			"replied_to_client_context", replyCC,
			"attachment_fbid", attachmentFBID,
			"meta_gallery_media_info", "[]",
			"replied_to_action_source", replyAction,
			"replied_to_item_id", replyItemID,
			"video_result", "",
			"device_id", session.Device.AndroidDeviceID,
			"mutation_token", req.ClientContext,
			"replied_to_target_type", replyType,
			"_uuid", session.Device.DeviceID,
			"replied_to_user_id", req.ReplyToUserID,
			"offline_threading_id", req.ClientContext,
		}
	default:
		form = []string{
			"action", "send_item",
			"thread_ids", "[" + req.ThreadID + "]",
			"send_attribution", "inbox",
			"client_context", req.ClientContext,
			"is_duplicate_attachment", "false",
			"replied_to_client_context", replyCC,
			"attachment_fbid", attachmentFBID,
			"meta_gallery_media_info", "[]",
			"replied_to_action_source", replyAction,
			"replied_to_item_id", replyItemID,
			"device_id", session.Device.AndroidDeviceID,
			"mutation_token", req.ClientContext,
			"replied_to_target_type", replyType,
			"_uuid", session.Device.DeviceID,
			"allow_full_aspect_ratio", "true",
			"replied_to_user_id", req.ReplyToUserID,
			"offline_threading_id", req.ClientContext,
		}
	}
	form = dropEmptyReplyFields(form)
	if path != "file_attachment/" {
		form = appendEphemeralFields(form, req.Ephemeral)
	}
	body, err := c.makeNativePostRequest(ctx, "direct_v2/threads/broadcast/"+path, orderedQuery(form...))
	if err != nil {
		return nil, fmt.Errorf("failed to send media: %w", err)
	}
	msg, err := parseItemAck(body, itemType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse media send response: %w", err)
	}
	return &slidetypes.SendMediaResponse{Message: msg}, nil
}

func (c *Client) uploadRavenMedia(ctx context.Context, req *directtypes.SendRavenRequest) (string, error) {
	namespace := "messenger_image"
	if req.Video {
		namespace = "messenger_video"
	}
	viewMode := "0"
	if req.Replayable {
		viewMode = "1"
	}
	h := c.instagramAccountManagerHeaders()
	h.Set("x-fb-friendly-name", "undefined:media-upload")
	h.Set("ig_raven_metadata", "{}")
	h.Set("ephemeral_media_view_mode", viewMode)
	mediaID, err := c.uploadNativeMedia(ctx, req.ClientContext, namespace, req.Data, req.MimeType, h)
	if err != nil {
		return "", fmt.Errorf("failed to upload raven media: %w", err)
	}
	return strconv.FormatInt(mediaID, 10), nil
}

func (c *Client) MarkVisualItemSeen(ctx context.Context, threadID, itemID string, replay bool) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	action, targetItemType := "item_seen", "raven_media"
	if replay {
		action, targetItemType = "item_replayed", ""
	}
	itemIDs, err := json.Marshal([]json.Number{json.Number(itemID)})
	if err != nil {
		return fmt.Errorf("failed to marshal item IDs: %w", err)
	}
	_, err = c.makeNativeSignedRequest(ctx, "direct_v2/visual_threads/"+threadID+"/"+action+"/", &visualItemSeenPayload{
		nativeUserIDs:  newNativeUserIDs(session),
		ItemIDs:        string(itemIDs),
		TargetItemType: targetItemType,
	})
	return err
}

type muteThreadVariables struct {
	OfflineThreadingID string `json:"offline_threading_id"`
	IGThreadIGID       string `json:"ig_thread_igid"`
	Mute               bool   `json:"mute"`
	MuteSeconds        int    `json:"mute_seconds,omitzero"`
}

func (c *Client) MuteNativeThread(ctx context.Context, threadID, otid string, muteSeconds int) error {
	resp, err := makeNativeGraphQLRequest[struct {
		OK bool `json:"xig_direct_mute_thread"`
	}](ctx, c, "IGDirectMuteThread", "xig_direct_mute_thread", &muteThreadVariables{
		OfflineThreadingID: otid,
		IGThreadIGID:       threadID,
		Mute:               muteSeconds != 0,
		MuteSeconds:        max(muteSeconds, 0),
	})
	if err != nil {
		return fmt.Errorf("failed to mute thread: %w", err)
	} else if !resp.OK {
		return errors.New("mute response wasn't true")
	}
	return nil
}

type pinThreadVariables struct {
	ThreadID string `json:"thread_id"`
	Pin      bool   `json:"pin"`
}

func (c *Client) PinNativeThread(ctx context.Context, threadID string, pin bool) error {
	resp, err := makeNativeGraphQLRequest[struct {
		Pin *struct{} `json:"xdt_pin_thread"`
	}](ctx, c, "IGPinThreadMutation", "xdt_pin_thread", &pinThreadVariables{
		ThreadID: threadID,
		Pin:      pin,
	})
	if err != nil {
		return fmt.Errorf("failed to pin thread: %w", err)
	} else if resp.Pin == nil {
		return errors.New("pin response missing")
	}
	return nil
}

func (c *Client) makeNativeThreadAction(ctx context.Context, threadID, action string, form ...string) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	_, err := c.makeNativePostRequest(ctx, "direct_v2/threads/"+threadID+"/"+action+"/", orderedQuery(append(form, "_uuid", session.Device.DeviceID)...))
	if err != nil {
		return fmt.Errorf("failed to %s thread: %w", action, err)
	}
	return nil
}

type disappearingSettingsPayload struct {
	nativeUserIDs
	Mode       string `json:"mode"`
	TTLSec     *int   `json:"ttl_sec,omitempty"`
	ViewTTLSec *int   `json:"view_ttl_sec,omitempty"`
}

func (c *Client) SetNativeDisappearingSettings(ctx context.Context, threadID string, settings *slidetypes.DMSettings) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	payload := disappearingSettingsPayload{
		nativeUserIDs: newNativeUserIDs(session),
		Mode:          "0",
	}
	if settings != nil && settings.Mode {
		payload.Mode = "1"
		if settings.TTLSec > 0 {
			payload.TTLSec = &settings.TTLSec
		}
		if settings.ViewTTLSec >= -1 {
			payload.ViewTTLSec = &settings.ViewTTLSec
		}
	}
	_, err := c.makeNativeSignedRequest(ctx, "direct_v2/threads/"+threadID+"/set_disappearing_messages_settings/", &payload)
	if err != nil {
		return fmt.Errorf("failed to set disappearing settings: %w", err)
	}
	return nil
}

func (c *Client) HideNativeThread(ctx context.Context, threadID string) error {
	return c.makeNativeThreadAction(ctx, threadID, "hide", "should_move_future_requests_to_spam", "false")
}

func (c *Client) ApproveNativeThread(ctx context.Context, threadID string) error {
	return c.makeNativeThreadAction(ctx, threadID, "approve", "folder", "0")
}

func (c *Client) LeaveNativeThread(ctx context.Context, threadID string) error {
	return c.makeNativeThreadAction(ctx, threadID, "leave",
		"client_context", strconv.FormatInt(methods.GenerateEpochID(), 10),
		"send_next_group_add_to_spam_opt_in_status", "did_not_get_choice",
	)
}

func (c *Client) UpdateNativeThreadTitle(ctx context.Context, threadID, title string) error {
	return c.makeNativeThreadAction(ctx, threadID, "update_title", "title", strings.TrimSpace(title))
}

func (c *Client) AddNativeThreadUser(ctx context.Context, threadID, userID string) error {
	return c.makeNativeThreadAction(ctx, threadID, "add_user", "user_ids", `["`+userID+`"]`)
}

func (c *Client) RemoveNativeThreadUser(ctx context.Context, threadID, userID string) error {
	return c.makeNativeThreadAction(ctx, threadID, "remove_users", "user_ids", `["`+userID+`"]`)
}

type createGroupThreadPayload struct {
	nativeUserIDs
	ClientContext       string `json:"client_context"`
	CreationMethod      string `json:"creation_method"`
	EntryPoint          string `json:"entry_point"`
	IsPartnershipFolder string `json:"is_partnership_folder"`
	RecipientUsers      string `json:"recipient_users"`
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
	body, err := c.makeNativeSignedRequest(ctx, "direct_v2/create_group_thread/", &createGroupThreadPayload{
		nativeUserIDs:       newNativeUserIDs(session),
		ClientContext:       clientContext,
		CreationMethod:      "unknown",
		EntryPoint:          "unknown",
		IsPartnershipFolder: "false",
		RecipientUsers:      string(userIDsJSON),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create group thread: %w", err)
	}
	var thread directtypes.Thread
	if err = json.Unmarshal(body, &thread); err != nil {
		return nil, fmt.Errorf("failed to parse created group thread: %w", err)
	} else if thread.ThreadID == "" || thread.ThreadV2ID == "" || thread.MessagingThreadKey == 0 {
		return nil, errors.New("created group thread has no thread IDs")
	}
	return &thread, nil
}

type blockUserPayload struct {
	nativeUserIDs
	ClientRequestID    string `json:"client_request_id"`
	ContainerModule    string `json:"container_module"`
	IsAutoBlockEnabled string `json:"is_auto_block_enabled,omitempty"`
	Surface            string `json:"surface,omitempty"`
	UserID             string `json:"user_id"`
}

func (c *Client) SetNativeUserBlocked(ctx context.Context, userID string, blocked bool) error {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return ErrNativeSessionMissing
	}
	path := "friendships/unblock/" + userID + "/"
	payload := &blockUserPayload{
		nativeUserIDs:   newNativeUserIDs(session),
		ClientRequestID: uuid.NewString(),
		ContainerModule: "ThreadDetailsPrivacyAndSafetyFragment",
		UserID:          userID,
	}
	if blocked {
		path = "friendships/block/" + userID + "/"
		payload.IsAutoBlockEnabled = "false"
		payload.Surface = payload.ContainerModule
	}
	_, err := c.makeNativeSignedRequest(ctx, path, payload)
	return err
}

func (c *Client) SearchNativeRecipients(ctx context.Context, query string) (*slidetypes.SearchResponse, error) {
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/ranked_recipients/", orderedQuery(
		"query", query,
		"mode", "default_no_interop",
		"show_threads", "false",
		"max_ig_results", "0",
		"max_fb_results", "0",
		"max_ig_bus_results", "0",
		"max_ai_bot_results", "0",
	), nil, types.NONE)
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

func (c *Client) FetchNativeThreadByParticipant(ctx context.Context, userID string) (*directtypes.ThreadResponse, error) {
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, "direct_v2/threads/get_by_participants/", orderedQuery("recipient_users", `["`+userID+`"]`), nil, types.NONE)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch thread by participants: %w", err)
	}
	var resp directtypes.ThreadResponse
	if err = json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse thread by participants: %w", err)
	} else if resp.Thread != nil && (resp.Thread.ThreadID == "" || resp.Thread.ThreadV2ID == "" || resp.Thread.MessagingThreadKey == 0) {
		return nil, fmt.Errorf("thread by participants has no thread IDs: %w", ErrThreadNotFound)
	}
	return &resp, nil
}

type visualItemSeenPayload struct {
	nativeUserIDs
	ItemIDs        string `json:"item_ids"`
	TargetItemType string `json:"target_item_type,omitempty"`
}

type ravenConfigurePayload struct {
	nativeUserIDs
	AttachmentFBID string           `json:"attachment_fbid"`
	ClientContext  string           `json:"client_context"`
	ConfigureMode  string           `json:"configure_mode"`
	Device         nativeDeviceInfo `json:"device"`
	DeviceID       string           `json:"device_id"`
	Extra          ravenExtra       `json:"extra"`
	MutationToken  string           `json:"mutation_token"`
	SourceType     string           `json:"source_type"`
	ThreadIDs      string           `json:"thread_ids"`
	UploadID       string           `json:"upload_id"`
	ViewMode       string           `json:"view_mode"`
}

type nativeDeviceInfo struct {
	AndroidRelease string      `json:"android_release"`
	AndroidVersion json.Number `json:"android_version"`
	Manufacturer   string      `json:"manufacturer"`
	Model          string      `json:"model"`
}

type ravenExtra struct {
	SourceHeight int `json:"source_height"`
	SourceWidth  int `json:"source_width"`
}

func (c *Client) FetchMediaFallback(ctx context.Context, fallbackURL string) (string, error) {
	resp, _, err := c.http.MakeRequestOnceNoRedirect(ctx, fallbackURL, http.MethodGet, c.instagramAccountManagerHeaders(), nil, types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return "", fmt.Errorf("failed to fetch media fallback: %w", err)
	}
	c.updateNativeSession(ctx, resp)
	location := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusFound || location == "" {
		return "", fmt.Errorf("unexpected media fallback response %d", resp.StatusCode)
	}
	return location, nil
}
