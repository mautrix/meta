package messagix

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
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
	mailboxOpenWriteProbeDelay      = 10 * time.Second
	mailboxOpenWriteProbeInterval   = 15 * time.Minute
	mailboxOpenWriteSignalWindow    = time.Minute
	mailboxResnapshotInitialBackoff = time.Minute
	mailboxResnapshotMaxBackoff     = 15 * time.Minute
	mailboxResubscribeEchoWindow    = 5 * time.Second
)

type mailboxResnapshotState struct {
	sync.Mutex
	session          uint64
	sessionCtx       context.Context
	pending          bool
	running          bool
	resubscribeRetry bool
	inFlightSends    int
	timer            *time.Timer
	timerGen         uint64
	cancelRun        context.CancelFunc
	last             time.Time
	backoff          time.Duration
	lastActivity     map[int64]int64
	minActivity      int64
	lastProbeSignal  time.Time
	lastMessageRow   time.Time
	echoCursor       string
	echoUntil        time.Time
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
}

func (st *mailboxResnapshotState) stopLocked() {
	st.session++
	st.sessionCtx = nil
	st.resubscribeRetry = false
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

func (st *mailboxResnapshotState) resetForPageLoad(tbl *table.LSTable, loadedAt time.Time) {
	st.Lock()
	defer st.Unlock()
	st.lastActivity = nil
	st.minActivity = 0
	st.backoff = 0
	st.resubscribeRetry = false
	st.lastProbeSignal = time.Time{}
	st.lastMessageRow = time.Time{}
	st.echoCursor = ""
	st.last = time.Time{}
	var minInbox, minAny int64
	if tbl != nil {
		for _, thread := range tbl.LSDeleteThenInsertThread {
			if thread.LastActivityTimestampMs <= 0 || thread.ThreadType.IsWhatsApp() {
				continue
			}
			if thread.FolderName == "inbox" && (minInbox == 0 || thread.LastActivityTimestampMs < minInbox) {
				minInbox = thread.LastActivityTimestampMs
			}
			if minAny == 0 || thread.LastActivityTimestampMs < minAny {
				minAny = thread.LastActivityTimestampMs
			}
		}
	}
	if minInbox > 0 {
		st.minActivity = minInbox
	} else if minAny > 0 {
		st.minActivity = minAny
	} else if !loadedAt.IsZero() {
		st.minActivity = loadedAt.UnixMilli()
	}
	if tbl != nil {
		st.observeTableLocked(tbl)
	}
}

func (st *mailboxResnapshotState) loadState(openWrite bool, activity map[int64]int64, minActivity int64, loadedAt time.Time) {
	st.Lock()
	defer st.Unlock()
	now := time.Now()
	st.backoff = 0
	st.resubscribeRetry = false
	st.lastProbeSignal = time.Time{}
	st.lastMessageRow = time.Time{}
	st.echoCursor = ""
	st.last = time.Time{}
	if !openWrite && minActivity <= 0 {
		st.lastActivity = nil
		st.minActivity = now.UnixMilli()
		return
	}
	st.lastActivity = maps.Clone(activity)
	if minActivity > 0 {
		st.minActivity = minActivity
	} else if len(activity) > 0 {
		var minTS int64
		for _, ts := range activity {
			if ts > 0 && (minTS == 0 || ts < minTS) {
				minTS = ts
			}
		}
		st.minActivity = minTS
	} else if !loadedAt.IsZero() {
		st.minActivity = loadedAt.UnixMilli()
	} else {
		st.minActivity = 0
	}
}

func (st *mailboxResnapshotState) beginSend() {
	st.Lock()
	defer st.Unlock()
	st.inFlightSends++
}

func (st *mailboxResnapshotState) endSend() {
	st.Lock()
	defer st.Unlock()
	st.inFlightSends--
}

func hasActivityFields(tbl *table.LSTable) bool {
	return len(tbl.LSDeleteThenInsertThread) > 0 ||
		len(tbl.LSUpdateOrInsertThread) > 0 ||
		len(tbl.LSApplyNewGroupThread) > 0 ||
		len(tbl.LSInsertMessage) > 0 ||
		len(tbl.LSUpsertMessage) > 0 ||
		len(tbl.LSDeleteThenInsertMessage) > 0 ||
		len(tbl.LSInsertNewMessageRange) > 0
}

func (c *Client) observeMailboxTable(tbl *table.LSTable) {
	if tbl == nil {
		return
	}
	hasActivity := hasActivityFields(tbl)
	hasMsgRows := len(tbl.LSInsertMessage) > 0 || len(tbl.LSDeleteThenInsertMessage) > 0
	hasTyping := slices.ContainsFunc(tbl.LSUpdateTypingIndicator, func(typing *table.LSUpdateTypingIndicator) bool {
		return typing.IsTyping
	})
	if !hasActivity && !hasTyping {
		return
	}
	now := time.Now()
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if hasActivity {
		c.mailboxResnapshot.observeTableLocked(tbl)
	}
	if hasTyping && now.After(c.mailboxResnapshot.lastProbeSignal) {
		c.mailboxResnapshot.lastProbeSignal = now
	}
	if hasMsgRows {
		c.mailboxResnapshot.lastMessageRow = now
		if !c.isMessengerOpenWriteLocked() && !c.mailboxResnapshot.resubscribeRetry && c.mailboxResnapshot.pending && !c.mailboxResnapshot.running {
			c.mailboxResnapshot.clearLocked()
		}
	}
}

func (c *Client) observeTaskTable(tbl *table.LSTable, sendStarted time.Time) {
	if tbl == nil {
		return
	}
	hasActivity := hasActivityFields(tbl)
	hasOwnSend := !sendStarted.IsZero() && len(tbl.LSReplaceOptimsiticMessage) > 0
	if !hasActivity && !hasOwnSend {
		return
	}
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if hasActivity {
		c.mailboxResnapshot.observeTableLocked(tbl)
	}
	if hasOwnSend && sendStarted.After(c.mailboxResnapshot.lastProbeSignal) {
		c.mailboxResnapshot.lastProbeSignal = sendStarted
	}
}

func (st *mailboxResnapshotState) recordThreadActivityLocked(threadKey, ts int64) {
	if ts <= 0 {
		return
	}
	if st.lastActivity == nil {
		st.lastActivity = make(map[int64]int64)
	}
	if ts > st.lastActivity[threadKey] {
		st.lastActivity[threadKey] = ts
	}
}

func (st *mailboxResnapshotState) recordMessageActivityLocked(threadKey, ts int64) {
	if ts <= 0 {
		return
	}
	prev, known := st.lastActivity[threadKey]
	if !known {
		prev = st.minActivity
	}
	if ts > prev {
		if st.lastActivity == nil {
			st.lastActivity = make(map[int64]int64)
		}
		st.lastActivity[threadKey] = ts
	}
}

func (st *mailboxResnapshotState) observeTableLocked(tbl *table.LSTable) {
	for _, thread := range tbl.LSDeleteThenInsertThread {
		st.recordThreadActivityLocked(thread.ThreadKey, thread.LastActivityTimestampMs)
	}
	for _, thread := range tbl.LSUpdateOrInsertThread {
		st.recordThreadActivityLocked(thread.ThreadKey, thread.LastActivityTimestampMs)
	}
	for _, thread := range tbl.LSApplyNewGroupThread {
		st.recordThreadActivityLocked(thread.ThreadKey, thread.LastActivityTimestampMs)
	}
	for _, msg := range tbl.LSInsertMessage {
		st.recordMessageActivityLocked(msg.ThreadKey, msg.TimestampMs)
	}
	for _, msg := range tbl.LSUpsertMessage {
		st.recordMessageActivityLocked(msg.ThreadKey, msg.TimestampMs)
	}
	for _, msg := range tbl.LSDeleteThenInsertMessage {
		st.recordMessageActivityLocked(msg.ThreadKey, msg.TimestampMs)
	}
	for _, rng := range tbl.LSInsertNewMessageRange {
		st.recordMessageActivityLocked(rng.ThreadKey, rng.MaxTimestampMs)
	}
}

func isOpenWriteThread(thread *table.LSDeleteThenInsertThread) bool {
	if thread.FolderName != "inbox" {
		return false
	}
	switch thread.ThreadType {
	case table.ONE_TO_ONE, table.GROUP_THREAD:
		return true
	default:
		return false
	}
}

func (st *mailboxResnapshotState) changedActivity(threads []*table.LSDeleteThenInsertThread) (map[int64]int64, bool) {
	st.Lock()
	defer st.Unlock()
	changed := make(map[int64]int64)
	var hasOpenWriteChange bool
	for _, thread := range threads {
		if thread.ThreadType.IsWhatsApp() {
			continue
		}
		prev, known := st.lastActivity[thread.ThreadKey]
		if !known {
			if thread.FolderName != "inbox" {
				continue
			}
			prev = st.minActivity
		}
		if cur, ok := changed[thread.ThreadKey]; ok && cur > prev {
			prev = cur
		}
		if thread.LastActivityTimestampMs > prev {
			changed[thread.ThreadKey] = thread.LastActivityTimestampMs
			if isOpenWriteThread(thread) {
				hasOpenWriteChange = true
			}
		}
	}
	return changed, hasOpenWriteChange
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

func (c *Client) isMessengerOpenWriteLocked() bool {
	return c.configs != nil && c.configs.MessengerOpenWrite
}

func (c *Client) isMessengerOpenWrite() bool {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	return c.isMessengerOpenWriteLocked()
}

func (c *Client) promoteMessengerOpenWrite() bool {
	c.mailboxResnapshot.Lock()
	defer c.mailboxResnapshot.Unlock()
	if c.configs == nil || c.configs.MessengerOpenWrite {
		return false
	}
	c.configs.MessengerOpenWrite = true
	return true
}

func (st *mailboxResnapshotState) expectEcho(cursor string) {
	st.Lock()
	defer st.Unlock()
	st.echoCursor = cursor
	st.echoUntil = time.Now().Add(mailboxResubscribeEchoWindow)
}

func (st *mailboxResnapshotState) advanceEchoCursor(fromCursor, toCursor string) {
	if fromCursor == "" || toCursor == "" {
		return
	}
	st.Lock()
	defer st.Unlock()
	if st.echoCursor == fromCursor {
		st.echoCursor = toCursor
		st.echoUntil = time.Now().Add(mailboxResubscribeEchoWindow)
	}
}

func (st *mailboxResnapshotState) isEcho(tbl *table.LSTable) bool {
	st.Lock()
	defer st.Unlock()
	if st.echoCursor == "" {
		return false
	}
	if !time.Now().Before(st.echoUntil) {
		st.echoCursor = ""
		return false
	}
	if tbl.GetLSExecuteFirstBlockForSyncTransactionV4()[0].CurrentCursor == st.echoCursor {
		st.echoCursor = ""
		return true
	}
	return false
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

func (st *mailboxResnapshotState) hasPendingProbeSignalLocked() bool {
	return !st.lastProbeSignal.IsZero() && st.lastProbeSignal.After(st.lastMessageRow)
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
	} else {
		c.mailboxResnapshot.Lock()
		defer c.mailboxResnapshot.Unlock()
		if c.isMessengerOpenWriteLocked() || c.mailboxResnapshot.inFlightSends > 0 || (c.mailboxResnapshot.hasPendingProbeSignalLocked() && time.Since(c.mailboxResnapshot.lastProbeSignal) < mailboxOpenWriteSignalWindow) {
			c.scheduleMailboxResnapshotLocked(ctx)
		}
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
	if session == 0 || c.mailboxResnapshot.session != session {
		return
	}
	c.scheduleMailboxResnapshotLocked(ctx)
}

func (c *Client) scheduleMailboxResnapshotLocked(ctx context.Context) {
	if c.mailboxResnapshot.sessionCtx == nil || c.mailboxResnapshot.sessionCtx.Err() != nil || ctx.Err() != nil {
		return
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
	minInterval := mailboxResnapshotMinInterval
	baseDelay := mailboxResnapshotDelay
	if !c.isMessengerOpenWriteLocked() && !c.mailboxResnapshot.resubscribeRetry {
		minInterval = mailboxOpenWriteProbeInterval
		baseDelay = mailboxOpenWriteProbeDelay
	}
	interval := max(minInterval, c.mailboxResnapshot.backoff)
	delay := max(baseDelay, interval-time.Since(c.mailboxResnapshot.last))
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
	if ctx == nil || ctx.Err() != nil {
		c.mailboxResnapshot.Unlock()
		return
	}
	if !c.isMessengerOpenWriteLocked() && !c.mailboxResnapshot.resubscribeRetry && !c.mailboxResnapshot.hasPendingProbeSignalLocked() {
		c.mailboxResnapshot.Unlock()
		return
	}
	probeSignal := c.mailboxResnapshot.lastProbeSignal
	session := c.mailboxResnapshot.session
	runCtx, cancelRun := context.WithCancel(ctx)
	c.mailboxResnapshot.running = true
	c.mailboxResnapshot.cancelRun = cancelRun
	c.mailboxResnapshot.Unlock()

	var snapshotOK bool
	err := c.syncManager.ResyncDatabase(runCtx, ctx, 1, socket.MailBox, func(tbl *table.LSTable, cursor string) error {
		changed, hasOpenWriteChange := c.mailboxResnapshot.changedActivity(tbl.LSDeleteThenInsertThread)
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
			if hasOpenWriteChange && c.promoteMessengerOpenWrite() {
				zerolog.Ctx(ctx).Info().
					Ints64("changed_threads", changedKeys).
					Msg("Detected Messenger open write from mailbox resnapshot")
			}
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
		if runCtx.Err() == nil {
			c.mailboxResnapshot.expectEcho(cursor)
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
	if err != nil {
		if sameSession {
			c.mailboxResnapshot.echoCursor = ""
		}
	} else if c.mailboxResnapshot.echoCursor != "" {
		c.mailboxResnapshot.echoUntil = time.Now().Add(mailboxResubscribeEchoWindow)
	}
	if snapshotOK && !probeSignal.IsZero() && c.mailboxResnapshot.lastProbeSignal.Equal(probeSignal) {
		c.mailboxResnapshot.lastProbeSignal = time.Time{}
	}
	c.mailboxResnapshot.last = time.Now()
	if err == nil {
		c.mailboxResnapshot.backoff = 0
		c.mailboxResnapshot.resubscribeRetry = false
	} else if rateLimited || snapshotOK {
		c.mailboxResnapshot.backoff = min(max(c.mailboxResnapshot.backoff*2, mailboxResnapshotInitialBackoff), mailboxResnapshotMaxBackoff)
		c.mailboxResnapshot.resubscribeRetry = snapshotOK
		if sameSession {
			c.mailboxResnapshot.pending = true
		}
	}
	backoff := c.mailboxResnapshot.backoff
	if c.mailboxResnapshot.sessionCtx != nil && c.mailboxResnapshot.pending {
		c.armMailboxResnapshotLocked()
	}
	c.mailboxResnapshot.Unlock()

	if err != nil && (sameSession || (rateLimited && ctx.Err() == nil)) {
		logEvt := zerolog.Ctx(ctx).Err(err)
		if backoff > 0 {
			logEvt = logEvt.Dur("backoff", backoff)
		}
		logEvt.Msg("Failed to resync mailbox")
	}
}
