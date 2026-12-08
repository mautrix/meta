package messagix

import (
	"context"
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
)

type mailboxResnapshotState struct {
	sync.Mutex
	pending      bool
	last         time.Time
	lastActivity map[int64]int64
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
	changed := c.mailboxResnapshot.updateActivity(tbl.LSDeleteThenInsertThread)
	changedKeys := make([]int64, 0, len(changed))
	for key := range changed {
		changedKeys = append(changedKeys, key)
	}
	zerolog.Ctx(ctx).Debug().
		Int("thread_count", len(tbl.LSDeleteThenInsertThread)).
		Ints64("changed_threads", changedKeys).
		Msg("Resnapshotted mailbox")
	if len(changed) == 0 {
		return
	}
	filterTableThreads(tbl, changed)
	tbl.LSExecuteFirstBlockForSyncTransactionV4 = nil
	tbl.LSExecuteFirstBlockForSyncTransaction = nil
	tbl.LSExecuteFinallyBlockForSyncTransaction = nil
	tbl.LSUpsertSyncGroupThreadsRange = nil
	c.HandleEvent(ctx, tbl)
}
