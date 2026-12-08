package messagix

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

// Capture experiment for PLAT-41551 (not for merge): when database 1 gets a
// transaction that only bumps the sequence ID, try three ways of getting the
// missing content and log what each one returns.

const (
	captureRefreshDelay       = 3 * time.Second
	captureRefreshMinInterval = 30 * time.Second
)

var captureRefreshVariants = []string{
	"graphql_db1_snapshot",
	"graphql_db1_from_pre_bump_cursor",
	"socket_db1_resnapshot",
}

type captureRefreshState struct {
	lock      sync.Mutex
	pending   bool
	last      time.Time
	attempt   int
	preCursor string
	bumps     int
}

func isBareSequenceBump(tbl *table.LSTable) (*table.LSExecuteFirstBlockForSyncTransactionV4, bool) {
	blocks := tbl.GetLSExecuteFirstBlockForSyncTransactionV4()
	if len(blocks) != 1 || blocks[0].DatabaseID != 1 || len(tbl.LSUpsertSequenceId) == 0 {
		return nil, false
	}
	for _, field := range tbl.NonNilFields() {
		switch field {
		case "LSExecuteFirstBlockForSyncTransactionV4", "LSExecuteFinallyBlockForSyncTransaction",
			"LSUpsertSequenceId", "LSDisableSyncForSyncGroup":
		default:
			return nil, false
		}
	}
	return blocks[0], true
}

func captureTableSummary(tbl *table.LSTable) *zerolog.Event {
	upserts := map[int64]int64{}
	for _, msg := range tbl.LSUpsertMessage {
		upserts[msg.ThreadKey] = max(upserts[msg.ThreadKey], msg.TimestampMs)
	}
	inserts := map[int64]int64{}
	for _, msg := range tbl.LSInsertMessage {
		inserts[msg.ThreadKey] = max(inserts[msg.ThreadKey], msg.TimestampMs)
	}
	threads := map[int64]int64{}
	for _, thread := range tbl.LSDeleteThenInsertThread {
		threads[thread.ThreadKey] = thread.LastActivityTimestampMs
	}
	dict := zerolog.Dict().
		Int("upsert_message_count", len(tbl.LSUpsertMessage)).
		Int("insert_message_count", len(tbl.LSInsertMessage)).
		Int("thread_count", len(tbl.LSDeleteThenInsertThread)).
		Interface("upsert_max_ts_by_thread", upserts).
		Interface("insert_max_ts_by_thread", inserts).
		Interface("thread_last_activity", threads)
	for _, block := range tbl.GetLSExecuteFirstBlockForSyncTransactionV4() {
		dict = dict.Int64("database_id", block.DatabaseID).
			Int64("current_seq_id", block.CurrentSeqID).
			Str("current_cursor", block.CurrentCursor).
			Str("next_cursor", block.NextCursor)
		break
	}
	return dict
}

func (c *Client) captureLiveTable(ctx context.Context, prd *PublishResponseData, tbl *table.LSTable) {
	if !c.Platform.IsMessenger() {
		return
	}
	blocks := tbl.GetLSExecuteFirstBlockForSyncTransactionV4()
	if len(blocks) > 0 && blocks[0].DatabaseID == 1 {
		zerolog.Ctx(ctx).Debug().
			Int64("request_id", prd.RequestID).
			Strs("sp", prd.Sp).
			Dict("summary", captureTableSummary(tbl)).
			Msg("Capture: database 1 live table")
	}
	block, ok := isBareSequenceBump(tbl)
	if !ok {
		return
	}
	st := &c.captureRefresh
	st.lock.Lock()
	defer st.lock.Unlock()
	st.bumps++
	if st.preCursor == "" {
		st.preCursor = block.CurrentCursor
	}
	if st.pending {
		return
	}
	st.pending = true
	delay := captureRefreshDelay
	if since := time.Since(st.last); since < captureRefreshMinInterval {
		delay = max(delay, captureRefreshMinInterval-since)
	}
	time.AfterFunc(delay, func() {
		c.runCaptureRefresh(ctx)
	})
}

func (c *Client) runCaptureRefresh(ctx context.Context) {
	st := &c.captureRefresh
	st.lock.Lock()
	st.pending = false
	st.last = time.Now()
	variant := captureRefreshVariants[st.attempt%len(captureRefreshVariants)]
	st.attempt++
	preCursor := st.preCursor
	bumps := st.bumps
	st.preCursor = ""
	st.bumps = 0
	st.lock.Unlock()
	if ctx.Err() != nil {
		zerolog.Ctx(ctx).Debug().Str("variant", variant).Msg("Capture: connection closed before refresh")
		return
	}

	currentCursor := c.syncManager.GetCursor(1)
	log := zerolog.Ctx(ctx).With().
		Str("variant", variant).
		Int("bumps", bumps).
		Str("pre_bump_cursor", preCursor).
		Str("current_cursor", currentCursor).
		Logger()
	log.Debug().Msg("Capture: refreshing after bare sequence bump")

	fetchThreads := func(cursor any) {
		resp, err := c.ExecuteTasks(ctx, &socket.FetchThreadsTask{
			ParentThreadKey:            -1,
			ReferenceActivityTimestamp: 9999999999999,
			Cursor:                     cursor,
			SyncGroup:                  1,
		})
		if err != nil {
			log.Err(err).Msg("Capture: refresh request failed")
			return
		}
		log.Debug().
			Strs("response_table_fields", resp.NonNilFields()).
			Dict("summary", captureTableSummary(resp)).
			Msg("Capture: refresh request answered")
	}
	switch variant {
	case "fetch_threads_no_cursor":
		fetchThreads(nil)
	case "fetch_threads_pre_bump_cursor":
		fetchThreads(preCursor)
	case "fetch_threads_current_cursor":
		fetchThreads(currentCursor)
	case "graphql_db1_snapshot", "graphql_db1_from_pre_bump_cursor":
		var cursor any
		if variant == "graphql_db1_from_pre_bump_cursor" && preCursor != "" {
			cursor = preCursor
		}
		tbl, err := c.http.MakeLSRequest(ctx, &graphql.LSPlatformGraphQLLightspeedVariables{
			Database:          1,
			LastAppliedCursor: cursor,
			SyncParams:        c.syncManager.getSyncParams(1, socket.MailBox),
			Version:           c.configs.VersionID,
		}, 1)
		if err != nil {
			log.Err(err).Msg("Capture: refresh request failed")
			return
		}
		log.Debug().
			Strs("response_table_fields", tbl.NonNilFields()).
			Dict("summary", captureTableSummary(tbl)).
			Msg("Capture: refresh request answered")
		captureStripSyncBookkeeping(tbl)
		c.HandleEvent(ctx, tbl)
	case "socket_db1_resnapshot":
		tbl, err := c.captureSocketResnapshot(ctx)
		if err != nil {
			log.Err(err).Msg("Capture: refresh request failed")
			return
		}
		log.Debug().
			Strs("response_table_fields", tbl.NonNilFields()).
			Dict("summary", captureTableSummary(tbl)).
			Msg("Capture: refresh request answered")
		captureStripSyncBookkeeping(tbl)
		c.HandleEvent(ctx, tbl)
	case "resync_db1_from_pre_bump_cursor":
		stream, ok := c.syncManager.streams.Get(1)
		if !ok || preCursor == "" {
			log.Warn().Msg("Capture: no database 1 stream or cursor for resync")
			return
		}
		cursor := preCursor
		err := c.syncManager.recursivelySyncSocketData(ctx, 1, &socket.QueryMetadata{
			LastAppliedCursor: &cursor,
			SyncChannel:       socket.MailBox,
		}, stream, c.socket)
		if err != nil {
			log.Err(err).Msg("Capture: database 1 resync failed")
		} else {
			log.Debug().Msg("Capture: database 1 resync finished")
		}
	}
}

func (c *Client) captureSocketResnapshot(ctx context.Context) (*table.LSTable, error) {
	stream, ok := c.syncManager.streams.Get(1)
	if !ok {
		return nil, fmt.Errorf("no database 1 stream")
	}
	payload, err := json.Marshal(&socket.DatabaseQuery{
		Database:   1,
		Version:    json.Number(strconv.FormatInt(c.configs.VersionID, 10)),
		EpochID:    methods.GenerateEpochID(),
		SyncParams: c.syncManager.getSyncParams(1, socket.MailBox),
	})
	if err != nil {
		return nil, err
	}
	req, packetID, err := c.encodeLSRequest(payload, 1)
	if err != nil {
		return nil, err
	}
	ch := make(chan *PublishResponseData)
	if oldCh, swapped := c.socketSyncWaiters.Swap(packetID, ch); swapped {
		close(oldCh)
	}
	if err = stream.SendData(ctx, req); err != nil {
		c.socketSyncWaiters.Delete(packetID)
		return nil, err
	}
	select {
	case resp := <-ch:
		if resp == nil {
			return nil, fmt.Errorf("no response")
		}
		return resp.Parse(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(SyncResponseTimeout):
		c.socketSyncWaiters.Delete(packetID)
		return nil, fmt.Errorf("timeout")
	}
}

func captureStripSyncBookkeeping(tbl *table.LSTable) {
	tbl.LSExecuteFirstBlockForSyncTransactionV4 = nil
	tbl.LSExecuteFirstBlockForSyncTransaction = nil
	tbl.LSExecuteFinallyBlockForSyncTransaction = nil
	tbl.LSUpsertSyncGroupThreadsRange = nil
}
