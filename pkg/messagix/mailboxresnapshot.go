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
	mailboxResnapshotDelay          = 3 * time.Second
	mailboxResnapshotMinInterval    = 30 * time.Second
	mailboxResnapshotInitialBackoff = time.Minute
	mailboxResnapshotMaxBackoff     = 15 * time.Minute
	mailboxResubscribeEchoWindow    = 5 * time.Second
)

type mailboxResnapshotState struct {
	sync.Mutex
	session      uint64
	active       bool
	running      bool
	pendingCtx   context.Context
	timer        *time.Timer
	timerGen     uint64
	cancelRun    context.CancelFunc
	last         time.Time
	backoff      time.Duration
	lastActivity map[int64]int64
	echoCursor   string
	echoUntil    time.Time
}

func (st *mailboxResnapshotState) clearLocked() {
	st.timerGen++
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	if st.cancelRun != nil {
		st.cancelRun()
		st.cancelRun = nil
	}
	st.pendingCtx = nil
}

func (st *mailboxResnapshotState) startSession() uint64 {
	st.Lock()
	defer st.Unlock()
	st.session++
	st.active = true
	st.clearLocked()
	return st.session
}

func (st *mailboxResnapshotState) stopSession(session uint64) {
	st.Lock()
	defer st.Unlock()
	if st.session != session {
		return
	}
	st.session++
	st.active = false
	st.clearLocked()
}

func (st *mailboxResnapshotState) stop() {
	st.Lock()
	defer st.Unlock()
	st.session++
	st.active = false
	st.clearLocked()
}

func (st *mailboxResnapshotState) currentSession() uint64 {
	st.Lock()
	defer st.Unlock()
	return st.session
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
		session := c.mailboxResnapshot.currentSession()
		time.AfterFunc(nativeMailboxPushWindow, func() {
			if ctx.Err() != nil {
				return
			}
			if received, covered := c.nativeMailbox.pushCovered(seq); !covered {
				zerolog.Ctx(ctx).Debug().
					Int64("sequence_id", seq).
					Bool("received", received).
					Msg("Native mailbox didn't cover sequence bump")
				c.scheduleMailboxResnapshotSession(ctx, session)
			}
		})
	} else if c.configs.MessengerOpenWrite {
		c.scheduleMailboxResnapshot(ctx)
	}
}

func (c *Client) scheduleMailboxResnapshot(ctx context.Context) {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	c.scheduleMailboxResnapshotLocked(ctx)
}

func (c *Client) scheduleMailboxResnapshotSession(ctx context.Context, session uint64) {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if c.mailboxResnapshot.session != session {
		return
	}
	c.scheduleMailboxResnapshotLocked(ctx)
}

func (c *Client) scheduleMailboxResnapshotLocked(ctx context.Context) {
	if !c.mailboxResnapshot.active || ctx.Err() != nil {
		return
	}
	wasPending := c.mailboxResnapshot.pendingCtx != nil
	c.mailboxResnapshot.pendingCtx = ctx
	if !wasPending && !c.mailboxResnapshot.running {
		c.armMailboxResnapshotLocked()
	}
}

func (c *Client) armMailboxResnapshotLocked() {
	ctx := c.mailboxResnapshot.pendingCtx
	if !c.mailboxResnapshot.active || ctx == nil || ctx.Err() != nil {
		c.mailboxResnapshot.pendingCtx = nil
		return
	}
	interval := max(mailboxResnapshotMinInterval, c.mailboxResnapshot.backoff)
	delay := max(mailboxResnapshotDelay, interval-time.Since(c.mailboxResnapshot.last))
	c.mailboxResnapshot.timerGen++
	gen := c.mailboxResnapshot.timerGen
	c.mailboxResnapshot.timer = time.AfterFunc(delay, func() {
		c.resnapshotMailbox(gen)
	})
}

func (c *Client) resnapshotMailbox(gen uint64) {
	c.mailboxResnapshot.Lock()
	if c.mailboxResnapshot.timerGen != gen || !c.mailboxResnapshot.active {
		c.mailboxResnapshot.Unlock()
		return
	}
	ctx := c.mailboxResnapshot.pendingCtx
	c.mailboxResnapshot.timer = nil
	c.mailboxResnapshot.pendingCtx = nil
	if ctx == nil || ctx.Err() != nil {
		c.mailboxResnapshot.Unlock()
		return
	}
	session := c.mailboxResnapshot.session
	runCtx, cancelRun := context.WithCancel(ctx)
	c.mailboxResnapshot.running = true
	c.mailboxResnapshot.cancelRun = cancelRun
	c.mailboxResnapshot.Unlock()

	var snapshotOK bool
	err := c.syncManager.ResyncDatabase(runCtx, 1, socket.MailBox, func(tbl *table.LSTable, cursor string) {
		snapshotOK = true
		changed := c.mailboxResnapshot.updateActivity(tbl.LSDeleteThenInsertThread)
		changedKeys := make([]int64, 0, len(changed))
		for key := range changed {
			changedKeys = append(changedKeys, key)
		}
		zerolog.Ctx(runCtx).Debug().
			Int("thread_count", len(tbl.LSDeleteThenInsertThread)).
			Ints64("changed_threads", changedKeys).
			Msg("Resnapshotted mailbox")
		if len(changed) > 0 {
			filterTableThreads(tbl, changed)
			tbl.LSExecuteFirstBlockForSyncTransactionV4 = nil
			tbl.LSExecuteFirstBlockForSyncTransaction = nil
			tbl.LSExecuteFinallyBlockForSyncTransaction = nil
			tbl.LSUpsertSyncGroupThreadsRange = nil
			c.HandleEvent(runCtx, tbl)
		} else {
			c.mailboxResnapshot.expectEcho(cursor)
		}
	})

	c.mailboxResnapshot.Lock()
	sameSession := c.mailboxResnapshot.session == session && runCtx.Err() == nil
	cancelRun()
	c.mailboxResnapshot.running = false
	if c.mailboxResnapshot.session == session {
		c.mailboxResnapshot.cancelRun = nil
	}
	if snapshotOK {
		c.mailboxResnapshot.backoff = 0
	}
	if sameSession {
		c.mailboxResnapshot.last = time.Now()
		if !snapshotOK && errors.Is(err, httpclient.ErrRateLimited) {
			c.mailboxResnapshot.backoff = min(max(c.mailboxResnapshot.backoff*2, mailboxResnapshotInitialBackoff), mailboxResnapshotMaxBackoff)
			if c.mailboxResnapshot.pendingCtx == nil {
				c.mailboxResnapshot.pendingCtx = ctx
			}
		}
	}
	backoff := c.mailboxResnapshot.backoff
	if c.mailboxResnapshot.active && c.mailboxResnapshot.pendingCtx != nil {
		c.armMailboxResnapshotLocked()
	}
	c.mailboxResnapshot.Unlock()

	if err != nil && sameSession {
		logEvt := zerolog.Ctx(ctx).Err(err)
		if backoff > 0 {
			logEvt = logEvt.Dur("backoff", backoff)
		}
		logEvt.Msg("Failed to resync mailbox")
	}
}
