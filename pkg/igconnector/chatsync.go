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
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exerrors"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

var (
	chatBackfillSlotsOnce sync.Once
	chatBackfillSlots     chan struct{}
)

const messageRequestMaxAge = 30 * 24 * time.Hour

func (ic *IGClient) processMailbox(ctx, retryCtx context.Context, mailbox *slidetypes.Mailbox) {
	wait := make(chan struct{})
	waitPtr := &wait
	if ic.waitMailboxProcessed.Swap(waitPtr) != nil {
		zerolog.Ctx(ctx).Warn().Msg("Mailbox processing already in progress")
	}
	done := func() {
		ic.waitMailboxProcessed.CompareAndSwap(waitPtr, nil)
		close(wait)
	}
	startTS := time.Now()

	mailbox.ThreadsByFolder.Edges = slices.DeleteFunc(mailbox.ThreadsByFolder.Edges, func(node slidetypes.Node[slidetypes.WrappedThreadInfo]) bool {
		thread := node.Node.AsIGDirectThread
		if thread == nil || thread.Viewer == nil || slices.Contains(thread.Users, nil) {
			zerolog.Ctx(ctx).Warn().Str("thread_igid", node.Node.ID).Msg("Skipping invalid thread in mailbox")
			return true
		}
		return false
	})
	events := make([]bridgev2.RemoteEvent, 0, len(mailbox.ThreadsByFolder.Edges))
	for _, node := range mailbox.ThreadsByFolder.Edges {
		if retryCtx.Err() != nil {
			done()
			return
		}
		err := ic.saveThreadMappings(ctx, node.Node.AsIGDirectThread)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save thread mappings")
		}
		evt := ic.wrapChatResync(node.Node.AsIGDirectThread, false, "mailbox")
		if mailbox.Native {
			bundleNativeThread(evt, node.Node.AsIGDirectThread)
		}
		events = append(events, evt)
	}
	if retryCtx.Err() != nil {
		done()
		return
	}
	resyncSince := ic.resyncChatsSince.Swap(nil)
	go func() {
		defer done()

		backfilling := ic.updateChatBackfillState(ctx, mailbox, resyncSince != nil)
		for _, evt := range events {
			if ctx.Err() != nil {
				return
			}
			res := ic.UserLogin.QueueRemoteEvent(evt)
			if !res.Success {
				zerolog.Ctx(ctx).Err(res.Error).Msg("Failed to queue remote event for mailbox sync")
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		if resyncSince != nil {
			ic.checkMailboxWebPushStale(ctx, mailbox, *resyncSince)
		}
		edges := mailbox.ThreadsByFolder.Edges
		if resyncSince != nil && !backfilling && !ic.Main.Bridge.Background &&
			mailbox.ThreadsByFolder.PageInfo.HasNextPage && len(edges) > 0 &&
			!edges[len(edges)-1].Node.AsIGDirectThread.LastActivityTimestampMS.Before(*resyncSince) {
			zerolog.Ctx(ctx).Info().
				Time("since", *resyncSince).
				Msg("First inbox page doesn't cover time since last seq ID, resyncing more chats")
			go ic.doChatBackfill(ctx, mailbox.ThreadsByFolder.PageInfo.EndCursor, *resyncSince)
		}
		err := ic.Main.DB.PutIGSeqID(ctx, ic.UserLogin.ID, mailbox.UQSeqID, startTS)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save reconnection state after mailbox processing")
		}
	}()
}

func (ic *IGClient) updateChatBackfillState(ctx context.Context, mailbox *slidetypes.Mailbox, resnapshot bool) (backfilling bool) {
	ic.chatBackfillLock.Lock()
	defer ic.chatBackfillLock.Unlock()
	oldCursor, oldCompleted := ic.LoginMeta.ThreadBackfillCursor, ic.LoginMeta.BackfillCompleted
	if resnapshot {
		ic.LoginMeta.ThreadBackfillCursor = ""
	}
	if !ic.LoginMeta.BackfillCompleted && !ic.Main.Bridge.Background {
		if !mailbox.ThreadsByFolder.PageInfo.HasNextPage {
			zerolog.Ctx(ctx).Info().Msg("Only one page in inbox, marking backfill as completed")
			ic.LoginMeta.BackfillCompleted = true
		} else if ic.Main.Config.ThreadBackfill.Enabled() {
			backfilling = true
			if ic.LoginMeta.ThreadBackfillCursor == "" {
				ic.LoginMeta.ThreadBackfillCursor = mailbox.ThreadsByFolder.PageInfo.EndCursor
			}
		}
	}
	if ic.LoginMeta.ThreadBackfillCursor != oldCursor || ic.LoginMeta.BackfillCompleted != oldCompleted {
		err := ic.UserLogin.Save(ctx)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save chat backfill state after mailbox processing")
		}
	}
	return
}

func (ic *IGConnector) waitForChatBackfillSlot(ctx context.Context) (func(), error) {
	limit := ic.Config.ThreadBackfill.MaxConcurrent
	if limit <= 0 {
		return func() {}, nil
	}
	chatBackfillSlotsOnce.Do(func() {
		chatBackfillSlots = make(chan struct{}, limit)
	})
	select {
	case chatBackfillSlots <- struct{}{}:
		return func() { <-chatBackfillSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (ic *IGClient) doChatBackfill(ctx context.Context, cursor string, since time.Time) {
	defer func() {
		if v := recover(); v != nil {
			zerolog.Ctx(ctx).Err(exerrors.RecoverToError(v)).
				Bytes(zerolog.ErrorStackFieldName, debug.Stack()).
				Msg("Panic in chat backfill")
		}
	}()
	viewerFBID := metaid.ParseUserLoginID(ic.UserLogin.ID)
	if viewerFBID == 0 {
		zerolog.Ctx(ctx).Warn().Msg("No viewer FBID for chat backfill")
		return
	}
	ic.chatBackfillLock.Lock()
	defer ic.chatBackfillLock.Unlock()
	if since.IsZero() {
		if ic.LoginMeta.BackfillCompleted {
			return
		}
		cursor = ic.LoginMeta.ThreadBackfillCursor
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ic.stopChatBackfill.Store(&cancel)
	defer ic.stopChatBackfill.Store(nil)

	log := zerolog.Ctx(ctx).With().Str("action", "chat backfill").Logger()
	ctx = log.WithContext(ctx)

	if since.IsZero() && !ic.newLogin {
		release, err := ic.Main.waitForChatBackfillSlot(ctx)
		if err != nil {
			return
		}
		defer release()
	}

	processThread := func(thread *slidetypes.ThreadInfo, native bool) error {
		err := ic.saveThreadMappings(ctx, thread)
		if err != nil {
			return fmt.Errorf("failed to save thread mappings: %w", err)
		}
		source := "backfill"
		if !since.IsZero() {
			source = "resnapshot"
		}
		evt := ic.wrapChatResync(thread, false, source)
		if native {
			bundleNativeThread(evt, thread)
		}
		res := ic.UserLogin.QueueRemoteEvent(evt)
		if !res.Success {
			return res.Error
		}
		return nil
	}
	hasMore := true
	processThreads := func(threads slidetypes.Edged[slidetypes.Node[slidetypes.WrappedThreadInfo]], native bool) bool {
		cursor = threads.PageInfo.EndCursor
		hasMore = threads.PageInfo.HasNextPage
		for _, edge := range threads.Edges {
			if edge.Node.AsIGDirectThread == nil {
				log.Warn().Str("thread_igid", edge.Node.ID).Msg("Skipping null thread in chat list")
				continue
			}
			if edge.Node.AsIGDirectThread.Users == nil {
				log.Warn().Str("thread_igid", edge.Node.AsIGDirectThread.ID).Msg("Skipping thread without users in chat list")
				continue
			}
			if !since.IsZero() && edge.Node.AsIGDirectThread.LastActivityTimestampMS.Before(since) {
				hasMore = false
				return true
			}
			if err := processThread(edge.Node.AsIGDirectThread, native); err != nil {
				log.Err(err).Str("thread_igid", edge.Node.AsIGDirectThread.ID).Msg("Failed to process thread")
				return false
			}
		}
		if ctx.Err() != nil {
			return false
		} else if since.IsZero() {
			ic.LoginMeta.ThreadBackfillCursor = cursor
			if err := ic.UserLogin.Save(ctx); err != nil {
				log.Err(err).Msg("Failed to save chat backfill cursor")
			}
		}
		return true
	}

	native := ic.Client.HasNativeSession()
	loadFromScratch := func() bool {
		if native {
			mailbox, _, err := ic.Client.FetchNativeMailbox(ctx)
			if err != nil {
				log.Err(err).Msg("Failed to fetch initial native inbox")
				return false
			}
			return processThreads(mailbox.ThreadsByFolder, true)
		}
		resp, err := ic.Client.GetMailbox(ctx)
		if err != nil {
			log.Err(err).Msg("Failed to fetch initial inbox")
			return false
		} else if resp.Mailbox == nil {
			log.Warn().Msg("Initial inbox response didn't contain a mailbox")
			return false
		}
		return processThreads(resp.Mailbox.ThreadsByFolder, false)
	}

	batchCount := 0
	if cursor == "" || (native && !strings.HasPrefix(cursor, instameow.NativeCursorPrefix)) {
		log.Info().Msg("No start cursor, loading from scratch")
		if !loadFromScratch() {
			return
		}
		if native {
			batchCount++
		}
	} else {
		batchCount++
	}
	maxBatches := ic.Main.Config.ThreadBackfill.BatchCount
	for hasMore && cursor != "" && (!since.IsZero() || maxBatches < 0 || batchCount < maxBatches) {
		select {
		case <-time.After(ic.Main.Config.ThreadBackfill.BatchDelay):
		case <-ctx.Done():
			return
		}
		if strings.HasPrefix(cursor, instameow.NativeCursorPrefix) {
			threads, err := ic.Client.FetchNativeInboxPage(ctx, cursor, viewerFBID)
			if err != nil {
				log.Err(err).Msg("Failed to fetch more chats")
				return
			}
			if !processThreads(threads, true) {
				return
			}
			batchCount++
			continue
		}
		resp, err := ic.Client.PaginateMailbox(ctx, slidetypes.MakePaginateMailboxRequest(viewerFBID, cursor, "INBOX", nil))
		if err != nil && resp != nil && resp.Mailbox != nil {
			log.Warn().Err(err).Msg("Chat list page contained errors, ignoring")
			err = nil
		}
		if err != nil {
			log.Err(err).Msg("Failed to fetch more chats")
			return
		} else if resp.Mailbox == nil {
			log.Warn().Msg("Pagination response didn't contain a mailbox")
			return
		}
		if !processThreads(resp.Mailbox.ThreadsByFolder, false) {
			return
		}
		batchCount++
	}
	if !since.IsZero() {
		log.Info().Int("total_batch_count", batchCount).Msg("Completed resyncing chats after resnapshot")
		return
	}
	log.Info().Int("total_batch_count", batchCount).Msg("Completed chat backfill successfully")
	ic.LoginMeta.BackfillCompleted = true
	ic.LoginMeta.ThreadBackfillCursor = ""
	err := ic.UserLogin.Save(ctx)
	if err != nil {
		log.Err(err).Msg("Failed to save user login after chat backfill")
	}
}

func (ic *IGClient) doMessageRequestBackfill(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			zerolog.Ctx(ctx).Err(exerrors.RecoverToError(v)).
				Bytes(zerolog.ErrorStackFieldName, debug.Stack()).
				Msg("Panic in message request backfill")
		}
	}()
	if ctx.Err() != nil {
		return
	}
	viewerFBID := metaid.ParseUserLoginID(ic.UserLogin.ID)
	if viewerFBID == 0 {
		return
	}
	ic.chatBackfillLock.Lock()
	defer ic.chatBackfillLock.Unlock()
	if ctx.Err() != nil || !ic.LoginMeta.RequestsBackfillPending {
		return
	}
	cli := ic.Client
	if cli == nil {
		return
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ic.stopChatBackfill.Store(&cancel)
	defer ic.stopChatBackfill.Store(nil)

	log := zerolog.Ctx(ctx).With().Str("action", "message request backfill").Logger()
	ctx = log.WithContext(ctx)

	if !ic.newLogin {
		release, err := ic.Main.waitForChatBackfillSlot(ctx)
		if err != nil {
			return
		}
		defer release()
	}

	count, err := ic.backfillMessageRequests(ctx, cli, viewerFBID)
	if err != nil {
		log.Err(err).Int("request_count", count).Msg("Failed to backfill message requests")
		return
	}
	log.Info().Int("request_count", count).Msg("Completed message request backfill")
	ic.LoginMeta.RequestsBackfillPending = false
	if err = ic.UserLogin.Save(ctx); err != nil {
		log.Err(err).Msg("Failed to save user login after message request backfill")
	}
}

func (ic *IGClient) backfillMessageRequests(ctx context.Context, cli *instameow.Client, viewerFBID int64) (count int, err error) {
	if cli.HasNativeSession() {
		threads, err := cli.FetchNativeRequests(ctx)
		if err != nil {
			return 0, fmt.Errorf("failed to fetch message requests: %w", err)
		}
		for _, thread := range threads {
			if ctx.Err() != nil {
				return count, ctx.Err()
			} else if thread == nil || thread.Spam {
				continue
			}
			key, err := ic.queueNativeThread(ctx, thread, "backfill")
			if err != nil {
				return count, fmt.Errorf("failed to queue message request %s: %w", thread.ThreadID, err)
			}
			if !key.IsEmpty() {
				count++
			}
		}
		return count, nil
	}
	newerThan := time.Now().Add(-messageRequestMaxAge).UnixMilli()
	resp, err := cli.GetMessageRequests(ctx, newerThan)
	if err != nil && resp != nil && resp.Mailbox != nil && resp.Mailbox.ID != "" {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Message request response contained errors, ignoring")
		err = nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to fetch message requests: %w", err)
	} else if resp == nil || resp.Mailbox == nil {
		return 0, errors.New("message request response didn't contain a mailbox")
	}
	threads := resp.Mailbox.ThreadsByFolder
	maxBatches := ic.Main.Config.ThreadBackfill.BatchCount
	var prevCursor string
	for batchCount := 1; ; batchCount++ {
		for _, edge := range threads.Edges {
			if ctx.Err() != nil {
				return count, ctx.Err()
			}
			thread := edge.Node.AsIGDirectThread
			if thread == nil || thread.Viewer == nil || thread.Users == nil || slices.Contains(thread.Users, nil) {
				zerolog.Ctx(ctx).Warn().Str("thread_igid", edge.Node.ID).Msg("Skipping invalid thread in message requests")
				continue
			}
			if thread.SystemFolder == "SPAM" {
				continue
			}
			if err = ic.saveThreadMappings(ctx, thread); err != nil {
				return count, fmt.Errorf("failed to save thread mappings for message request %s: %w", thread.ID, err)
			}
			if res := ic.UserLogin.QueueRemoteEvent(ic.wrapChatResync(thread, false, "backfill")); !res.Success {
				return count, fmt.Errorf("failed to queue message request %s: %w", thread.ID, cmp.Or(res.Error, errors.New("failed to queue remote event")))
			}
			count++
		}
		cursor := threads.PageInfo.EndCursor
		if !threads.PageInfo.HasNextPage || cursor == "" || cursor == prevCursor || (maxBatches >= 0 && batchCount >= maxBatches) {
			return count, nil
		}
		prevCursor = cursor
		select {
		case <-time.After(ic.Main.Config.ThreadBackfill.BatchDelay):
		case <-ctx.Done():
			return count, ctx.Err()
		}
		page, err := cli.PaginateMailbox(ctx, slidetypes.MakePaginateMailboxRequest(viewerFBID, cursor, "PENDING", &newerThan))
		if err != nil && page != nil && page.Mailbox != nil && page.Mailbox.ID != "" {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Message request page contained errors, ignoring")
			err = nil
		}
		if err != nil {
			return count, fmt.Errorf("failed to fetch more message requests: %w", err)
		} else if page == nil || page.Mailbox == nil {
			return count, errors.New("message request page didn't contain a mailbox")
		}
		threads = page.Mailbox.ThreadsByFolder
	}
}
