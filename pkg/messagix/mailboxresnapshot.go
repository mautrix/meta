package messagix

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

const (
	mailboxResnapshotDelay       = 3 * time.Second
	mailboxResnapshotMinInterval = 30 * time.Second
	mailboxResubscribeEchoWindow = 5 * time.Second
	mailboxResnapshotMaxBackoff  = 15 * time.Minute
)

type mailboxResnapshotState struct {
	sync.Mutex
	pending      bool
	running      bool
	last         time.Time
	backoff      time.Duration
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

func (c *Client) handleMailboxSequenceBump(ctx context.Context, tbl *table.LSTable) {
	if c.mailboxResnapshot.isEcho(tbl) {
		zerolog.Ctx(ctx).Debug().Msg("Ignoring mailbox sequence bump caused by resubscribing")
	} else if c.nativeMailbox.active() {
		seq := tbl.LSUpsertSequenceId[0].LastAppliedMailboxSequenceId
		time.AfterFunc(nativeMailboxPushWindow, func() {
			if received, covered := c.nativeMailbox.pushCovered(seq); !covered {
				zerolog.Ctx(ctx).Debug().
					Int64("sequence_id", seq).
					Bool("received", received).
					Msg("Native mailbox didn't cover sequence bump")
				c.scheduleMailboxResnapshot(ctx)
			}
		})
	} else if c.configs.MessengerOpenWrite {
		c.scheduleMailboxResnapshot(ctx)
	}
}

func (c *Client) scheduleMailboxResnapshot(ctx context.Context) {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if c.mailboxResnapshot.pending {
		return
	}
	c.mailboxResnapshot.pending = true
	if !c.mailboxResnapshot.running {
		c.armMailboxResnapshot(ctx)
	}
}

func (c *Client) armMailboxResnapshot(ctx context.Context) {
	delay := max(mailboxResnapshotDelay, mailboxResnapshotMinInterval+c.mailboxResnapshot.backoff-time.Since(c.mailboxResnapshot.last))
	time.AfterFunc(delay, func() {
		c.resnapshotMailbox(ctx)
	})
}

func (c *Client) resnapshotMailbox(ctx context.Context) {
	c.mailboxResnapshot.Lock()
	c.mailboxResnapshot.pending = false
	if ctx.Err() != nil {
		c.mailboxResnapshot.Unlock()
		return
	}
	c.mailboxResnapshot.running = true
	c.mailboxResnapshot.last = time.Now()
	c.mailboxResnapshot.Unlock()
	err := c.syncManager.ResyncDatabase(ctx, 1, socket.MailBox, func(tbl *table.LSTable, cursor string) {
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
		} else {
			c.mailboxResnapshot.expectEcho(cursor)
		}
	})
	c.mailboxResnapshot.Lock()
	if errors.Is(err, httpclient.ErrRateLimited) {
		c.mailboxResnapshot.backoff = min(max(c.mailboxResnapshot.backoff*2, mailboxResnapshotMinInterval), mailboxResnapshotMaxBackoff)
	} else if err == nil {
		c.mailboxResnapshot.backoff = 0
	}
	backoff := c.mailboxResnapshot.backoff
	c.mailboxResnapshot.running = false
	if c.mailboxResnapshot.pending {
		c.armMailboxResnapshot(ctx)
	}
	c.mailboxResnapshot.Unlock()
	if err != nil && ctx.Err() == nil {
		zerolog.Ctx(ctx).Err(err).Dur("backoff", backoff).Msg("Failed to resync mailbox")
	}
}
