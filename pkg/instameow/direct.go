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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	return c.makeNativePostRequest(ctx, path, "signed_body=SIGNATURE."+url.QueryEscape(string(payloadJSON)))
}

func (c *Client) makeNativeFormRequest(ctx context.Context, session *types.InstagramNativeSession, path string, form url.Values) ([]byte, error) {
	form.Set("_uuid", session.Device.DeviceID)
	pairs := make([]string, 0, len(form)*2)
	for _, key := range slices.SortedFunc(maps.Keys(form), func(a, b string) int {
		return cmp.Compare(javaStringHash(a), javaStringHash(b))
	}) {
		pairs = append(pairs, key, form.Get(key))
	}
	return c.makeNativePostRequest(ctx, path, orderedQuery(pairs...))
}

func javaStringHash(s string) (hash int32) {
	for i := range len(s) {
		hash = 31*hash + int32(s[i])
	}
	return
}

func (c *Client) makeNativePostRequest(ctx context.Context, path, body string) ([]byte, error) {
	endpoint, _, _ := strings.Cut(path, "?")
	resp, respBody, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+path, http.MethodPost, c.nativeAPIHeaders(endpoint), []byte(body), types.FORM)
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
	kind := "image"
	if req.Video {
		path += "?video=1"
		kind = "video"
	}
	viewMode := "once"
	uploadViewMode := "0"
	if req.Replayable {
		viewMode = "replayable"
		uploadViewMode = "1"
	}
	attachmentFBID, err := c.uploadNativeMedia(ctx, req.ClientContext, "messenger_"+kind, req.Data, req.MimeType, map[string]string{
		kind + "_type":              "FILE_ATTACHMENT",
		"ig_raven_metadata":         "{}",
		"ephemeral_media_view_mode": uploadViewMode,
	})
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
	return parseItemAck(body)
}

const nativeSendAttribution = "inbox"

func sendItemForm(session *types.InstagramNativeSession, threadID, clientContext string) url.Values {
	threadIDs, _ := json.Marshal([]string{threadID})
	return url.Values{
		"action":               {"send_item"},
		"thread_ids":           {string(threadIDs)},
		"client_context":       {clientContext},
		"offline_threading_id": {clientContext},
		"mutation_token":       {clientContext},
		"device_id":            {session.Device.AndroidDeviceID},
		"send_attribution":     {nativeSendAttribution},
	}
}

func (c *Client) SendNativeMedia(ctx context.Context, req *directtypes.SendMediaRequest) (*slidetypes.SendMediaResponse, error) {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	uploadID := strconv.FormatInt(time.Now().UnixMilli(), 10)
	var namespace, path string
	var form url.Values
	headers := map[string]string{}
	switch {
	case req.VoiceWaveform != nil:
		namespace, path = "messenger_audio", "voice_attachment/"
		headers["audio_type"] = "FILE_ATTACHMENT"
		amplitudes := make([]string, len(req.VoiceWaveform.Amplitudes))
		for i, amp := range req.VoiceWaveform.Amplitudes {
			amplitudes[i] = javaFloatString(amp)
		}
		form = sendItemForm(session, req.ThreadID, req.ClientContext)
		form.Set("upload_id", uploadID)
		form.Set("waveform", "["+strings.Join(amplitudes, ",")+"]")
		form.Set("waveform_sampling_frequency_hz", strconv.Itoa(req.VoiceWaveform.SamplingFrequency))
	case strings.HasPrefix(req.MimeType, "image/") || strings.HasPrefix(req.MimeType, "video/"):
		form = sendItemForm(session, req.ThreadID, req.ClientContext)
		form.Set("meta_gallery_media_info", "[]")
		form.Set("is_duplicate_attachment", "false")
		switch {
		case strings.HasPrefix(req.MimeType, "video/"):
			namespace, path = "messenger_video", "video_attachment/"
			headers["video_type"] = "FILE_ATTACHMENT"
			form.Set("video_result", "")
		case req.MimeType == "image/gif":
			namespace, path = "messenger_gif", "animated_image_attachment/"
			headers["image_type"] = "FILE_ATTACHMENT"
			form.Set("allow_full_aspect_ratio", "true")
		default:
			namespace, path = "messenger_image", "photo_attachment/"
			headers["image_type"] = "FILE_ATTACHMENT"
			headers["X-Instagram-Rupload-Params"] = `{"is_optimistic_upload":"true"}`
			form.Set("allow_full_aspect_ratio", "true")
		}
	default:
		namespace, path = "messenger_file", "file_attachment/"
		headers["file_type"] = "FILE_ATTACHMENT"
		headers["x-entity-name"] = req.FileName
		form = url.Values{
			"thread_id":        {req.ThreadID},
			"mutation_token":   {req.ClientContext},
			"send_attribution": {nativeSendAttribution},
		}
	}
	attachmentFBID, err := c.uploadNativeMedia(ctx, uploadID, namespace, req.Data, req.MimeType, headers)
	if err != nil {
		return nil, err
	}
	form.Set("attachment_fbid", attachmentFBID)
	body, err := c.makeNativeFormRequest(ctx, session, "direct_v2/threads/broadcast/"+path, form)
	if err != nil {
		return nil, fmt.Errorf("failed to send media: %w", err)
	}
	return parseItemAck(body)
}

func javaFloatString(f float64) string {
	str := strconv.FormatFloat(f, 'f', -1, 32)
	if !strings.Contains(str, ".") {
		str += ".0"
	}
	return str
}

func parseItemAck(body []byte) (*slidetypes.SendMediaResponse, error) {
	var resp struct {
		Payload struct {
			MessageID string                   `json:"msg_id"`
			Timestamp jsontime.UnixMicroString `json:"timestamp"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse send response: %w", err)
	} else if resp.Payload.MessageID == "" {
		return nil, errors.New("send response has no message ID")
	}
	return &slidetypes.SendMediaResponse{Message: slidetypes.SentMessage{
		ID:          resp.Payload.MessageID,
		TimestampMS: jsontime.UnixMilliString{Time: resp.Payload.Timestamp.Time},
	}}, nil
}

func (c *Client) uploadNativeMedia(ctx context.Context, uploadID, namespace string, data []byte, mimeType string, extraHeaders map[string]string) (string, error) {
	entityName := fmt.Sprintf("%s_0_%d", uploadID, int32(rand.Uint32()))
	headers := c.instagramAccountManagerHeaders()
	headers.Set("content-type", "application/octet-stream")
	headers.Set("x-fb-friendly-name", "undefined:media-upload")
	headers.Set("x-entity-name", entityName)
	headers.Set("x-entity-length", strconv.Itoa(len(data)))
	headers.Set("x-entity-type", mimeType)
	headers.Set("offset", "0")
	for key, value := range extraHeaders {
		headers.Set(key, value)
	}
	resp, body, err := c.http.MakeRequest(ctx, "https://rupload.facebook.com/"+namespace+"/"+entityName, http.MethodPost, headers, data, types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return "", fmt.Errorf("failed to upload media: %w", err)
	}
	c.updateNativeSession(ctx, resp)
	var result httpclient.RUploadResponse
	if err = json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("failed to parse upload response: %w", err)
	} else if result.MediaID == 0 {
		return "", errors.New("upload response has no media ID")
	}
	return strconv.FormatInt(result.MediaID, 10), nil
}

const NativeMediaFallbackURL = "https://i.instagram.com/api/v1/direct_v2/media_fallback/"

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
