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
	session       uint64
	sessionCtx    context.Context
	pending       bool
	pendingForced bool
	pendingSeq    int64
	running       bool
	timer         *time.Timer
	timerGen      uint64
	cancelRun     context.CancelFunc
	last          time.Time
	backoff       time.Duration
	lastActivity  map[int64]int64
	echoCursor    string
	echoUntil     time.Time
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
	st.pending = false
	st.pendingForced = false
	st.pendingSeq = 0
}

func (st *mailboxResnapshotState) stopLocked() {
	st.session++
	st.sessionCtx = nil
	st.clearLocked()
}

func (c *Client) startMailboxResnapshotSession(owner *context.CancelFunc, ctx context.Context) uint64 {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if ctx == nil || ctx.Err() != nil || c.stopCurrentConnections.Load() != owner {
		return 0
	}
	c.mailboxResnapshot.session++
	c.mailboxResnapshot.sessionCtx = ctx
	c.mailboxResnapshot.clearLocked()
	return c.mailboxResnapshot.session
}

func (c *Client) stopMailboxResnapshotIfCurrent(owner *context.CancelFunc) {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if c.stopCurrentConnections.Load() != owner {
		return
	}
	c.mailboxResnapshot.stopLocked()
}

func (st *mailboxResnapshotState) stopSession(session uint64) {
	if session == 0 {
		return
	}
	st.Lock()
	defer st.Unlock()
	if st.session != session {
		return
	}
	st.stopLocked()
}

func (st *mailboxResnapshotState) stop() {
	st.Lock()
	defer st.Unlock()
	st.stopLocked()
}

func (st *mailboxResnapshotState) currentSession() uint64 {
	st.Lock()
	defer st.Unlock()
	return st.session
}

func (st *mailboxResnapshotState) updateActivity(threads []*table.LSDeleteThenInsertThread) {
	st.Lock()
	defer st.Unlock()
	if st.lastActivity == nil {
		st.lastActivity = make(map[int64]int64, len(threads))
	}
	for _, thread := range threads {
		if thread.LastActivityTimestampMs > st.lastActivity[thread.ThreadKey] {
			st.lastActivity[thread.ThreadKey] = thread.LastActivityTimestampMs
		}
	}
}

func (st *mailboxResnapshotState) updateActivityFromTable(tbl *table.LSTable) {
	if tbl == nil || (len(tbl.LSDeleteThenInsertThread) == 0 && len(tbl.LSInsertMessage) == 0 && len(tbl.LSUpsertMessage) == 0) {
		return
	}
	st.Lock()
	defer st.Unlock()
	if st.lastActivity == nil {
		st.lastActivity = make(map[int64]int64, len(tbl.LSDeleteThenInsertThread)+len(tbl.LSInsertMessage)+len(tbl.LSUpsertMessage))
	}
	for _, thread := range tbl.LSDeleteThenInsertThread {
		if thread != nil && thread.ThreadKey != 0 && thread.LastActivityTimestampMs > st.lastActivity[thread.ThreadKey] {
			st.lastActivity[thread.ThreadKey] = thread.LastActivityTimestampMs
		}
	}
	for _, msg := range tbl.LSInsertMessage {
		if msg != nil && msg.ThreadKey != 0 && msg.TimestampMs > st.lastActivity[msg.ThreadKey] {
			st.lastActivity[msg.ThreadKey] = msg.TimestampMs
		}
	}
	for _, msg := range tbl.LSUpsertMessage {
		if msg != nil && msg.ThreadKey != 0 && msg.TimestampMs > st.lastActivity[msg.ThreadKey] {
			st.lastActivity[msg.ThreadKey] = msg.TimestampMs
		}
	}
}

func (st *mailboxResnapshotState) changedActivity(threads []*table.LSDeleteThenInsertThread) map[int64]int64 {
	st.Lock()
	defer st.Unlock()
	changed := make(map[int64]int64)
	for _, thread := range threads {
		prev := st.lastActivity[thread.ThreadKey]
		if cur, ok := changed[thread.ThreadKey]; ok && cur > prev {
			prev = cur
		}
		if thread.LastActivityTimestampMs > prev {
			changed[thread.ThreadKey] = thread.LastActivityTimestampMs
		}
	}
	return changed
}

func (st *mailboxResnapshotState) commitActivity(changed map[int64]int64) {
	if len(changed) == 0 {
		return
	}
	st.Lock()
	defer st.Unlock()
	if st.lastActivity == nil {
		st.lastActivity = make(map[int64]int64, len(changed))
	}
	for threadKey, ts := range changed {
		if ts > st.lastActivity[threadKey] {
			st.lastActivity[threadKey] = ts
		}
	}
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

func filterTableThreads(tbl *table.LSTable, threads map[int64]int64) {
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
	} else if c.openIgnitionHandlesMailbox() {
		seq := tbl.LSUpsertSequenceId[0].LastAppliedMailboxSequenceId
		session := c.mailboxResnapshot.currentSession()
		time.AfterFunc(nativeMailboxPushWindow, func() {
			if ctx.Err() != nil {
				return
			}
			if !c.openIgnitionHandlesMailbox() {
				c.scheduleMailboxResnapshotSession(ctx, session)
			} else if current := c.openIgnition.seqID.Load(); current < seq {
				zerolog.Ctx(ctx).Debug().
					Int64("sequence_id", seq).
					Int64("open_ignition_seq_id", current).
					Msg("Open ignition didn't cover sequence bump")
				c.scheduleMailboxResnapshotForSeq(ctx, session, seq)
			}
		})
	} else if c.configs.MessengerOpenWrite {
		c.scheduleMailboxResnapshot(ctx)
	}
}

func (c *Client) scheduleMailboxResnapshot(ctx context.Context) {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	c.scheduleMailboxResnapshotLocked(ctx, true, 0)
}

func (c *Client) scheduleMailboxResnapshotSession(ctx context.Context, session uint64) {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if session == 0 || c.mailboxResnapshot.session != session {
		return
	}
	c.scheduleMailboxResnapshotLocked(ctx, true, 0)
}

func (c *Client) scheduleMailboxResnapshotForSeq(ctx context.Context, session uint64, seq int64) {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if session == 0 || c.mailboxResnapshot.session != session {
		return
	}
	c.scheduleMailboxResnapshotLocked(ctx, false, seq)
}

func (c *Client) scheduleMailboxResnapshotLocked(ctx context.Context, forced bool, seq int64) {
	if c.mailboxResnapshot.sessionCtx == nil || c.mailboxResnapshot.sessionCtx.Err() != nil || ctx.Err() != nil {
		return
	}
	if forced {
		c.mailboxResnapshot.pendingForced = true
	} else if seq > c.mailboxResnapshot.pendingSeq {
		c.mailboxResnapshot.pendingSeq = seq
	}
	if c.mailboxResnapshot.pending {
		return
	}
	c.mailboxResnapshot.pending = true
	if !c.mailboxResnapshot.running {
		c.armMailboxResnapshotLocked()
	}
}

func (c *Client) armMailboxResnapshotLocked() {
	if c.mailboxResnapshot.sessionCtx == nil || c.mailboxResnapshot.sessionCtx.Err() != nil {
		c.mailboxResnapshot.pending = false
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
	if c.mailboxResnapshot.timerGen != gen {
		c.mailboxResnapshot.Unlock()
		return
	}
	ctx := c.mailboxResnapshot.sessionCtx
	c.mailboxResnapshot.timer = nil
	c.mailboxResnapshot.pending = false
	c.mailboxResnapshot.pendingForced = false
	c.mailboxResnapshot.pendingSeq = 0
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
	var snapshotSeqID int64
	err := c.syncManager.ResyncDatabase(runCtx, ctx, 1, socket.MailBox, func(tbl *table.LSTable, cursor string) error {
		for _, block := range tbl.GetLSExecuteFirstBlockForSyncTransactionV4() {
			if block.DatabaseID == 1 {
				snapshotSeqID = block.CurrentSeqID
				break
			}
		}
		changed := c.mailboxResnapshot.changedActivity(tbl.LSDeleteThenInsertThread)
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
			if ctx.Err() != nil {
				return ctx.Err()
			}
			c.mailboxResnapshot.commitActivity(changed)
		} else {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if runCtx.Err() == nil {
				c.mailboxResnapshot.expectEcho(cursor)
			}
		}
		snapshotOK = true
		return nil
	})

	rateLimited := !snapshotOK && errors.Is(err, httpclient.ErrRateLimited)

	c.mailboxResnapshot.Lock()
	sameSession := c.mailboxResnapshot.session == session && runCtx.Err() == nil
	cancelRun()
	c.mailboxResnapshot.running = false
	if c.mailboxResnapshot.session == session {
		c.mailboxResnapshot.cancelRun = nil
	}
	c.mailboxResnapshot.last = time.Now()
	if snapshotOK {
		c.mailboxResnapshot.backoff = 0
		if sameSession && !c.mailboxResnapshot.pendingForced && c.mailboxResnapshot.pending && c.mailboxResnapshot.pendingSeq > 0 && snapshotSeqID >= c.mailboxResnapshot.pendingSeq {
			c.mailboxResnapshot.pending = false
			c.mailboxResnapshot.pendingSeq = 0
		}
	} else if rateLimited {
		c.mailboxResnapshot.backoff = min(max(c.mailboxResnapshot.backoff*2, mailboxResnapshotInitialBackoff), mailboxResnapshotMaxBackoff)
		if sameSession {
			c.mailboxResnapshot.pending = true
			c.mailboxResnapshot.pendingForced = true
		}
	}
	backoff := c.mailboxResnapshot.backoff
	if c.mailboxResnapshot.sessionCtx != nil && c.mailboxResnapshot.pending {
		c.armMailboxResnapshotLocked()
	}
	c.mailboxResnapshot.Unlock()

	if snapshotOK && sameSession && c.openIgnitionHandlesMailbox() && !c.openIgnition.live() {
		realignSeqID := snapshotSeqID
		if realignSeqID <= 0 {
			realignSeqID = c.syncManager.currentSeqID(1)
		}
		c.realignOpenIgnition(realignSeqID)
	}
	if err != nil && (sameSession || (rateLimited && ctx.Err() == nil)) {
		logEvt := zerolog.Ctx(ctx).Err(err)
		if backoff > 0 {
			logEvt = logEvt.Dur("backoff", backoff)
		}
		logEvt.Msg("Failed to resync mailbox")
	}
}
