package messagix

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

const (
	mailboxResnapshotDelay       = 3 * time.Second
	mailboxResnapshotMinInterval = 30 * time.Second
	mailboxResubscribeEchoWindow = 5 * time.Second
)

type mailboxResnapshotState struct {
	sync.Mutex
	pending      bool
	last         time.Time
	lastActivity map[int64]int64
	echoCursor   string
	echoUntil    time.Time
}

func (st *mailboxResnapshotState) updateActivity(threads []*table.LSDeleteThenInsertThread) map[int64]struct{} {
	st.Lock()
	defer st.Unlock()
	if st.lastActivity == nil {
		st.lastActivity = make(map[int64]int64, len(threads))
	}
	changed := make(map[int64]struct{})
	for _, thread := range threads {
		if thread.LastActivityTimestampMs > st.lastActivity[thread.ThreadKey] {
			st.lastActivity[thread.ThreadKey] = thread.LastActivityTimestampMs
			changed[thread.ThreadKey] = struct{}{}
		}
	}
	return changed
}

func (st *mailboxResnapshotState) dumpActivity() map[int64]int64 {
	st.Lock()
	defer st.Unlock()
	return maps.Clone(st.lastActivity)
}

func (st *mailboxResnapshotState) expectEcho(cursor string) {
	st.Lock()
	defer st.Unlock()
	st.echoCursor = cursor
	st.echoUntil = time.Now().Add(mailboxResubscribeEchoWindow)
}

func (st *mailboxResnapshotState) isEcho(tbl *table.LSTable) bool {
	st.Lock()
	defer st.Unlock()
	isEcho := st.echoCursor != "" && tbl.GetLSExecuteFirstBlockForSyncTransactionV4()[0].CurrentCursor == st.echoCursor && time.Now().Before(st.echoUntil)
	st.echoCursor = ""
	return isEcho
}

func isSequenceOnlyMailboxTransaction(tbl *table.LSTable) bool {
	blocks := tbl.GetLSExecuteFirstBlockForSyncTransactionV4()
	if len(blocks) != 1 || blocks[0].DatabaseID != 1 || len(tbl.LSUpsertSequenceId) == 0 {
		return false
	}
	for _, field := range tbl.NonNilFields() {
		switch field {
		case "LSExecuteFirstBlockForSyncTransaction", "LSExecuteFirstBlockForSyncTransactionV4",
			"LSExecuteFinallyBlockForSyncTransaction", "LSUpsertSequenceId", "LSDisableSyncForSyncGroup":
		default:
			return false
		}
	}
	return true
}

func filterTableThreads(tbl *table.LSTable, threads map[int64]struct{}) {
	val := reflect.ValueOf(tbl).Elem()
	for i := range val.NumField() {
		field := val.Field(i)
		if field.Kind() != reflect.Slice || field.Len() == 0 || field.Type().Elem().Kind() != reflect.Pointer {
			continue
		}
		threadKey, ok := field.Type().Elem().Elem().FieldByName("ThreadKey")
		if !ok || threadKey.Type.Kind() != reflect.Int64 {
			continue
		}
		kept := reflect.MakeSlice(field.Type(), 0, field.Len())
		for j := range field.Len() {
			if _, ok = threads[field.Index(j).Elem().FieldByIndex(threadKey.Index).Int()]; ok {
				kept = reflect.Append(kept, field.Index(j))
			}
		}
		if kept.Len() == 0 {
			kept = reflect.Zero(field.Type())
		}
		field.Set(kept)
	}
}

func (c *Client) scheduleMailboxResnapshot(ctx context.Context) {
	if !c.configs.MessengerOpenWrite {
		return
	}
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if c.mailboxResnapshot.pending {
		return
	}
	c.mailboxResnapshot.pending = true
	delay := max(mailboxResnapshotDelay, mailboxResnapshotMinInterval-time.Since(c.mailboxResnapshot.last))
	time.AfterFunc(delay, func() {
		c.resnapshotMailbox(ctx)
	})
}

func (c *Client) resnapshotMailbox(ctx context.Context) {
	c.mailboxResnapshot.Lock()
	c.mailboxResnapshot.pending = false
	c.mailboxResnapshot.last = time.Now()
	c.mailboxResnapshot.Unlock()
	if ctx.Err() != nil {
		return
	}
	tbl, err := c.http.MakeLSRequest(ctx, &graphql.LSPlatformGraphQLLightspeedVariables{
		Database:   1,
		SyncParams: c.syncManager.getSyncParams(1, socket.MailBox),
		Version:    c.configs.VersionID,
	}, 1)
	if ctx.Err() != nil {
		return
	} else if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to resnapshot mailbox")
		return
	}
	block := mailboxSyncBlock(tbl)
	changed := c.mailboxResnapshot.updateActivity(tbl.LSDeleteThenInsertThread)
	changedKeys := make([]int64, 0, len(changed))
	for key := range changed {
		changedKeys = append(changedKeys, key)
	}
	zerolog.Ctx(ctx).Debug().
		Int("thread_count", len(tbl.LSDeleteThenInsertThread)).
		Ints64("changed_threads", changedKeys).
		Msg("Resnapshotted mailbox")
	if len(changed) > 0 {
		filterTableThreads(tbl, changed)
		tbl.LSExecuteFirstBlockForSyncTransactionV4 = nil
		tbl.LSExecuteFirstBlockForSyncTransaction = nil
		tbl.LSExecuteFinallyBlockForSyncTransaction = nil
		tbl.LSUpsertSyncGroupThreadsRange = nil
		c.HandleEvent(ctx, tbl)
	} else if block != nil && block.NextCursor != "" {
		c.mailboxResnapshot.expectEcho(block.NextCursor)
	} else {
		c.mailboxResnapshot.expectEcho(c.syncManager.GetCursor(1))
	}
	err = c.resubscribeMailbox(ctx, block)
	if err != nil && ctx.Err() == nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to resubscribe to mailbox after resnapshot")
	}
}

func mailboxSyncBlock(tbl *table.LSTable) *table.LSExecuteFirstBlockForSyncTransactionV4 {
	for _, block := range tbl.GetLSExecuteFirstBlockForSyncTransactionV4() {
		if block.DatabaseID == 1 {
			return block
		}
	}
	return nil
}

func (c *Client) resubscribeMailbox(ctx context.Context, block *table.LSExecuteFirstBlockForSyncTransactionV4) error {
	stream, ok := c.syncManager.streams.Get(1)
	if !ok {
		return fmt.Errorf("mailbox stream isn't open")
	}
	if block != nil && block.NextCursor != "" {
		err := c.syncManager.SyncTransactions([]*table.LSExecuteFirstBlockForSyncTransactionV4{block})
		if err != nil {
			return err
		}
	} else {
		zerolog.Ctx(ctx).Warn().Msg("Mailbox snapshot didn't include a cursor, resubscribing from the last known one")
	}
	mailbox := *c.syncManager.store[1]
	if mailbox.LastAppliedCursor == nil || *mailbox.LastAppliedCursor == "" {
		return fmt.Errorf("no mailbox cursor to resubscribe from")
	}
	zerolog.Ctx(ctx).Debug().Str("cursor", *mailbox.LastAppliedCursor).Msg("Resubscribing to mailbox after resnapshot")
	return c.syncManager.recursivelySyncSocketData(ctx, 1, &mailbox, stream, c.socket)
}
