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

package igconnector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/simplevent"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

const nativeCursorPrefix = "igd:"

type nativeThreadBundle struct {
	Thread *slidetypes.ThreadInfo
}

var errNativeViewerMismatch = errors.New("native session user doesn't match login")

func (ic *IGClient) nativeViewer() (*directtypes.User, error) {
	session := ic.Client.GetInstagramNativeSession()
	if session == nil {
		return nil, instameow.ErrNativeSessionMissing
	}
	pk, _ := strconv.ParseInt(session.UserID, 10, 64)
	if pk == 0 {
		return nil, instameow.ErrNativeSessionMissing
	} else if ic.LoginMeta.IGID != "" && ic.LoginMeta.IGID != session.UserID {
		return nil, fmt.Errorf("%w (session %s, login %s)", errNativeViewerMismatch, session.UserID, ic.LoginMeta.IGID)
	}
	return &directtypes.User{PK: pk, InteropMessagingUserFBID: metaid.ParseUserLoginID(ic.UserLogin.ID)}, nil
}

func (ic *IGClient) resolveIGUsers(ctx context.Context, fbids map[int64]int64, pks []int64) []int64 {
	var missing []int64
	for _, pk := range pks {
		if _, ok := fbids[pk]; ok || pk == 0 || slices.Contains(missing, pk) {
			continue
		}
		fbid, err := ic.Main.DB.GetFBIDForIGUser(ctx, strconv.FormatInt(pk, 10))
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Int64("ig_user_id", pk).Msg("Failed to get FBID for IG user")
			missing = append(missing, pk)
		} else if fbid == 0 {
			missing = append(missing, pk)
		} else {
			fbids[pk] = fbid
		}
	}
	return missing
}

type chatListEntry struct {
	ID     string
	Thread *slidetypes.ThreadInfo
	Resync *simplevent.ChatResync
}

func wrapChatList(threads slidetypes.Edged[slidetypes.Node[slidetypes.WrappedThreadInfo]]) []chatListEntry {
	entries := make([]chatListEntry, len(threads.Edges))
	for i, edge := range threads.Edges {
		entries[i] = chatListEntry{ID: edge.Node.ID, Thread: edge.Node.AsIGDirectThread}
	}
	return entries
}

func (ic *IGClient) chatListResync(entry chatListEntry, source string) *simplevent.ChatResync {
	if entry.Resync != nil {
		return entry.Resync
	}
	return ic.wrapChatResync(entry.Thread, false, source)
}

func (ic *IGClient) wrapNativeChatList(
	ctx context.Context, threads []*directtypes.Thread, viewer *directtypes.User, next *directtypes.InboxCursor, source string,
) ([]chatListEntry, slidetypes.PageInfo) {
	entries := make([]chatListEntry, 0, len(threads))
	for _, thread := range threads {
		if thread == nil {
			continue
		} else if thread.MessagingThreadKey == 0 {
			zerolog.Ctx(ctx).Warn().Str("ig_thread_id", thread.ThreadID).Msg("Skipping native thread without messaging thread key")
			continue
		}
		fbids := thread.KnownUserFBIDs(viewer)
		missing := ic.resolveIGUsers(ctx, fbids, directtypes.ItemUserPKs(thread.Items))
		info := thread.ToSlide(viewer, fbids)
		bundle := true
		if slices.ContainsFunc(info.SlideMessages.Edges, func(msg slidetypes.Node[*slidetypes.Message]) bool {
			return msg.Node.SenderFBID == 0
		}) {
			bundle = false
			zerolog.Ctx(ctx).Warn().
				Str("ig_thread_id", thread.ThreadID).
				Ints64("unknown_user_ids", missing).
				Msg("Native thread preview has messages from unknown users, backfilling it through the web path")
		} else if len(missing) > 0 {
			zerolog.Ctx(ctx).Warn().
				Str("ig_thread_id", thread.ThreadID).
				Ints64("unknown_user_ids", missing).
				Msg("Native thread preview has reactions or replies from unknown users")
		}
		entries = append(entries, chatListEntry{
			ID:     info.ID,
			Thread: info,
			Resync: ic.wrapNativeChatResync(info, bundle, "native_"+source),
		})
	}
	var pageInfo slidetypes.PageInfo
	if next != nil {
		pageInfo.HasNextPage = true
		pageInfo.EndCursor = nativeCursorPrefix + next.String()
	}
	return entries, pageInfo
}

func (ic *IGClient) fetchChatListPage(ctx context.Context, cursor, source string) (entries []chatListEntry, pageInfo slidetypes.PageInfo, restarted bool, err error) {
	nativeCursor, isNativeCursor := strings.CutPrefix(cursor, nativeCursorPrefix)
	if isNativeCursor || (cursor == "" && ic.isNative()) {
		entries, pageInfo, err = ic.fetchNativeChatListPage(ctx, nativeCursor, source)
		if err == nil || ctx.Err() != nil {
			return
		}
		zerolog.Ctx(ctx).Warn().Err(err).Str("cursor", cursor).Msg("Failed to fetch native chat list page, restarting from the web inbox")
		restarted = cursor != ""
		cursor = ""
	}
	if cursor == "" {
		resp, err := ic.Client.GetMailbox(ctx)
		if err != nil {
			return nil, pageInfo, false, err
		} else if resp.Mailbox == nil {
			return nil, pageInfo, false, instameow.ErrMailboxMissing
		}
		return wrapChatList(resp.Mailbox.ThreadsByFolder), resp.Mailbox.ThreadsByFolder.PageInfo, restarted, nil
	}
	viewerFBID := metaid.ParseUserLoginID(ic.UserLogin.ID)
	resp, err := ic.Client.PaginateMailbox(ctx, slidetypes.MakePaginateMailboxRequest(viewerFBID, cursor, "INBOX", nil))
	if err != nil && resp != nil && resp.Mailbox != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Chat list page contained errors, ignoring")
		err = nil
	}
	if err != nil {
		return nil, pageInfo, false, err
	} else if resp.Mailbox == nil {
		return nil, pageInfo, false, errors.New("pagination response didn't contain a mailbox")
	}
	return wrapChatList(resp.Mailbox.ThreadsByFolder), resp.Mailbox.ThreadsByFolder.PageInfo, false, nil
}

func (ic *IGClient) fetchNativeChatListPage(ctx context.Context, cursor, source string) ([]chatListEntry, slidetypes.PageInfo, error) {
	if cursor == "" {
		snapshot, err := ic.Client.FetchNativeSnapshot(ctx)
		if err != nil {
			return nil, slidetypes.PageInfo{}, err
		}
		entries, pageInfo := ic.wrapNativeChatList(ctx, snapshot.Threads, snapshot.Viewer, snapshot.OlderCursor, source)
		return entries, pageInfo, nil
	}
	parsed, err := directtypes.ParseInboxCursor(cursor)
	if err != nil {
		return nil, slidetypes.PageInfo{}, err
	}
	viewer, err := ic.nativeViewer()
	if err != nil {
		return nil, slidetypes.PageInfo{}, err
	}
	page, err := ic.Client.FetchInboxPage(ctx, parsed)
	if err != nil {
		return nil, slidetypes.PageInfo{}, err
	}
	entries, pageInfo := ic.wrapNativeChatList(ctx, page.Threads, viewer, page.OlderCursor, source)
	return entries, pageInfo, nil
}

func (ic *IGClient) wrapNativeChatResync(info *slidetypes.ThreadInfo, bundle bool, source string) *simplevent.ChatResync {
	evt := ic.wrapChatResync(info, false, source)
	if bundle {
		evt.BundledBackfillData = &nativeThreadBundle{Thread: info}
	}
	nativeInfo := evt.ChatInfo
	nativeInfo.Avatar = nil
	if nativeInfo.Members != nil {
		for _, member := range nativeInfo.Members.MemberMap {
			if member.UserInfo != nil {
				member.UserInfo.IsBot = nil
			}
		}
	}
	evt.ChatInfo = nil
	evt.GetChatInfoFunc = func(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
		if portal.MXID != "" {
			return nativeInfo, nil
		}
		resp, err := ic.Client.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(info.ID))
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to fetch web thread info for new native room, using native info")
			return nativeInfo, nil
		} else if resp.ThreadInfo.AsIGDirectThread == nil {
			zerolog.Ctx(ctx).Warn().Msg("Web thread info for new native room was empty, using native info")
			return nativeInfo, nil
		}
		webInfo := ic.wrapChatInfo(resp.ThreadInfo.AsIGDirectThread)
		// Single-thread queries don't include mute and pin
		webInfo.UserLocal = nativeInfo.UserLocal
		return webInfo, nil
	}
	return evt
}
