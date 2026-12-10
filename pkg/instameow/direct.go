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
	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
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

func (c *Client) FetchNativeMailbox(ctx context.Context) (*slidetypes.Mailbox, time.Time, error) {
	inbox, err := c.fetchInbox(ctx, "inbox", "initial_snapshot")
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
