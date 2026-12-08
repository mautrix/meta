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
	"fmt"
	"runtime/debug"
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

func (ic *IGClient) processInbox(ctx, retryCtx context.Context, inbox *instameow.InitialInbox) {
	if snapshot := inbox.NativeSnapshot; snapshot != nil {
		entries, pageInfo := ic.wrapNativeChatList(ctx, snapshot.Threads, snapshot.Viewer, snapshot.OlderCursor, "mailbox")
		ic.processMailbox(ctx, retryCtx, entries, pageInfo, snapshot.SeqID)
	} else {
		threads := inbox.Mailbox.ThreadsByFolder
		ic.processMailbox(ctx, retryCtx, wrapChatList(threads), threads.PageInfo, inbox.Mailbox.UQSeqID)
	}
}

func (ic *IGClient) processMailbox(
	ctx, retryCtx context.Context, entries []chatListEntry, pageInfo slidetypes.PageInfo, uqSeqID int64,
) {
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

	events := make([]bridgev2.RemoteEvent, 0, len(entries))
	for _, entry := range entries {
		if retryCtx.Err() != nil {
			done()
			return
		}
		err := ic.saveThreadMappings(ctx, entry.Thread)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save thread mappings")
		}
		events = append(events, ic.chatListResync(entry, "mailbox"))
	}
	if retryCtx.Err() != nil {
		done()
		return
	}
	resyncSince := ic.resyncChatsSince.Swap(nil)
	go func() {
		defer done()

		backfilling := ic.updateChatBackfillState(ctx, pageInfo, resyncSince != nil)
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
		if resyncSince != nil && !backfilling && !ic.Main.Bridge.Background &&
			pageInfo.HasNextPage && len(entries) > 0 &&
			!entries[len(entries)-1].Thread.LastActivityTimestampMS.Before(*resyncSince) {
			zerolog.Ctx(ctx).Info().
				Time("since", *resyncSince).
				Msg("First inbox page doesn't cover time since last seq ID, resyncing more chats")
			go ic.doChatBackfill(ctx, pageInfo.EndCursor, *resyncSince)
		}
		err := ic.Main.DB.PutIGSeqID(ctx, ic.UserLogin.ID, uqSeqID, startTS)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save reconnection state after mailbox processing")
		}
	}()
}

func (ic *IGClient) updateChatBackfillState(ctx context.Context, pageInfo slidetypes.PageInfo, resnapshot bool) (backfilling bool) {
	ic.chatBackfillLock.Lock()
	defer ic.chatBackfillLock.Unlock()
	oldCursor, oldCompleted := ic.LoginMeta.ThreadBackfillCursor, ic.LoginMeta.BackfillCompleted
	if resnapshot {
		ic.LoginMeta.ThreadBackfillCursor = ""
	}
	if !ic.LoginMeta.BackfillCompleted && !ic.Main.Bridge.Background {
		if !pageInfo.HasNextPage {
			zerolog.Ctx(ctx).Info().Msg("Only one page in inbox, marking backfill as completed")
			ic.LoginMeta.BackfillCompleted = true
		} else if ic.Main.Config.ThreadBackfill.Enabled() {
			backfilling = true
			if ic.LoginMeta.ThreadBackfillCursor == "" {
				ic.LoginMeta.ThreadBackfillCursor = pageInfo.EndCursor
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

	source := "backfill"
	if !since.IsZero() {
		source = "resnapshot"
	}
	processThread := func(entry chatListEntry) error {
		err := ic.saveThreadMappings(ctx, entry.Thread)
		if err != nil {
			return fmt.Errorf("failed to save thread mappings: %w", err)
		}
		res := ic.UserLogin.QueueRemoteEvent(ic.chatListResync(entry, source))
		if !res.Success {
			return res.Error
		}
		return nil
	}
	hasMore := true
	processThreads := func(entries []chatListEntry, pageInfo slidetypes.PageInfo) bool {
		cursor = pageInfo.EndCursor
		hasMore = pageInfo.HasNextPage
		for _, entry := range entries {
			if entry.Thread == nil {
				log.Warn().Str("thread_igid", entry.ID).Msg("Skipping null thread in chat list")
				continue
			}
			if entry.Thread.Users == nil {
				log.Warn().Str("thread_igid", entry.Thread.ID).Msg("Skipping thread without users in chat list")
				continue
			}
			if !since.IsZero() && entry.Thread.LastActivityTimestampMS.Before(since) {
				hasMore = false
				return true
			}
			if err := processThread(entry); err != nil {
				log.Err(err).Str("thread_igid", entry.Thread.ID).Msg("Failed to process thread")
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

	batchCount := 0
	if cursor == "" {
		log.Info().Msg("No start cursor, loading from scratch")
		entries, pageInfo, _, err := ic.fetchChatListPage(ctx, "", source)
		if err != nil {
			log.Err(err).Msg("Failed to fetch initial inbox")
			return
		}
		if !processThreads(entries, pageInfo) {
			return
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
		entries, pageInfo, restarted, err := ic.fetchChatListPage(ctx, cursor, source)
		if err != nil {
			log.Err(err).Msg("Failed to fetch more chats")
			return
		}
		if !processThreads(entries, pageInfo) {
			return
		}
		if restarted {
			batchCount = 0
		} else {
			batchCount++
		}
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
