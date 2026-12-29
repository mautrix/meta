package messagix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exsync"

	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

const SyncResponseTimeout = 30 * time.Second

type SyncManager struct {
	client *Client
	// for syncing / cursors
	storeLock sync.RWMutex
	store     map[int64]*socket.QueryMetadata
	// for thread/message fetching
	keyStore   map[int64]*socket.KeyStoreData
	syncParams *types.LSPlatformMessengerSyncParams
	streams    *exsync.Map[int64, *dgw.PersistentStream]

	threadRangeLock       sync.Mutex
	threadRangeGen        map[int64]uint64
	threadRangeChanged    chan struct{}
	initialThreadFetchGen map[int64]uint64
}

func (c *Client) newSyncManager() *SyncManager {
	return &SyncManager{
		client: c,
		store: map[int64]*socket.QueryMetadata{
			1: {SendSyncParams: false, SyncChannel: socket.MailBox},
			2: {SendSyncParams: true, SyncChannel: socket.Contact}, // FB/IG sync params (previously null?): {"locale": "en_US"}
			//2:   {SendSyncParams: false, SyncChannel: socket.Contact},
			5:   {SendSyncParams: true}, // FB sync params: {"locale": "en_US"} TODO may be removed
			6:   {SendSyncParams: true}, // IG sync params: {"locale": "en_US"}
			7:   {SendSyncParams: true}, // IG sync params: {"mnet_rank_types": [44]}
			16:  {SendSyncParams: true}, // FB/IG sync params: {"locale": "en_US"}
			26:  {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			28:  {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			89:  {SendSyncParams: true}, // FB/IG sync params: {"locale": "en_US"}
			95:  {SendSyncParams: false, SyncChannel: socket.Contact},
			104: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			120: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			140: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			141: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			142: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			143: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			145: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			196: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
			197: {SendSyncParams: true}, // FB/IG sync params: {"locale": "en_US"}
			198: {SendSyncParams: true}, // FB/IG sync params: {"locale": "en_US"}
			202: {SendSyncParams: true}, // FB sync params: {"locale": "en_US"}
		},
		keyStore: map[int64]*socket.KeyStoreData{
			1:  {MinThreadKey: 0, ParentThreadKey: -1, MinLastActivityTimestampMs: 9999999999999, HasMoreBefore: false},
			95: {MinThreadKey: 0, ParentThreadKey: -1, MinLastActivityTimestampMs: 9999999999999, HasMoreBefore: false},
		},
		syncParams: &types.LSPlatformMessengerSyncParams{},
		streams:    exsync.NewMap[int64, *dgw.PersistentStream](),

		threadRangeGen:        make(map[int64]uint64),
		threadRangeChanged:    make(chan struct{}),
		initialThreadFetchGen: make(map[int64]uint64),
	}
}

func (sm *SyncManager) ensureSyncedSocket(ctx context.Context, databases []int64, s *dgw.Socket) (err error) {
	var wg sync.WaitGroup
	wg.Add(len(databases))
	for _, db := range databases {
		go sm.syncSocketData(ctx, db, wg.Done, &err, s)
	}
	wg.Wait()

	return
}

func (sm *SyncManager) syncSocketData(ctx context.Context, db int64, cb func(), outErr *error, s *dgw.Socket) {
	defer cb()
	database, ok := sm.getStoreCopy(db)
	if !ok {
		sm.client.Logger.Error().Int64("database_id", db).Msg("Could not find sync store for database")
		return
	}

	err := sm.recursivelySyncSocketData(ctx, ctx, db, database, nil, s, nil)
	if err != nil {
		sm.client.Logger.Err(err).
			Int64("database_id", db).
			Any("database", database).
			Msg("Failed to sync database through socket")
		if db == 1 {
			*outErr = err
		}
	} else {
		sm.client.Logger.Debug().
			Any("database_id", db).
			Any("database", database).
			Msg("Synced database")
	}
}

type socketSyncWaiter struct {
	ch         chan *PublishResponseData
	onResponse func()
}

func (c *Client) clearSocketSyncWaiters() {
	for _, waiter := range c.socketSyncWaiters.SwapData(nil) {
		close(waiter.ch)
	}
}

func (sm *SyncManager) recursivelySyncSocketData(
	ctx, sessionCtx context.Context, databaseID int64, db *socket.QueryMetadata, stream *dgw.PersistentStream, s *dgw.Socket, onResubscribed func(),
) error {
	var t int
	payload := &socket.DatabaseQuery{
		Database: databaseID,
		Version:  json.Number(strconv.FormatInt(sm.client.configs.VersionID, 10)),
		EpochID:  methods.GenerateEpochID(),
	}

	var prevCursor string
	if db.LastAppliedCursor != nil {
		prevCursor = *db.LastAppliedCursor
	}
	if db.SendSyncParams {
		t = 1
		payload.SyncParams = sm.getSyncParams(databaseID, db.SyncChannel)
	} else {
		t = 2
		payload.LastAppliedCursor = db.LastAppliedCursor
	}

	jsonPayload, err := json.Marshal(&payload)
	if err != nil {
		return fmt.Errorf("failed to marshal database query: %w", err)
	}
	req, packetID, err := sm.client.encodeLSRequest(jsonPayload, t)
	if err != nil {
		return fmt.Errorf("failed to encode lightspeed request: %w", err)
	}
	ch := make(chan *PublishResponseData, 1)
	if oldWaiter, swapped := sm.client.socketSyncWaiters.Swap(packetID, socketSyncWaiter{ch: ch, onResponse: onResubscribed}); swapped {
		close(oldWaiter.ch)
	}

	sm.client.Logger.Trace().
		RawJSON("payload", jsonPayload).
		Int64("database_id", databaseID).
		Msg("Syncing database via socket")
	if stream == nil {
		if s != sm.client.socket {
			sm.client.socketSyncWaiters.Delete(packetID)
			return fmt.Errorf("socket changed during sync, expected %p, got %p", sm.client.socket, s)
		}
		stream, err = s.EstablishStream(ctx, dgw.StreamInit{
			InitPayload:  req,
			LogName:      fmt.Sprintf("db %d", databaseID),
			FrameHandler: sm.client.handleFrame,
		})
		if err != nil {
			sm.client.socketSyncWaiters.Delete(packetID)
			return fmt.Errorf("failed to establish stream: %w", err)
		}
		sm.streams.Set(databaseID, stream)
	} else {
		err = stream.SendData(ctx, req)
		if err != nil {
			sm.client.socketSyncWaiters.Delete(packetID)
			return fmt.Errorf("failed to send recursive query: %w", err)
		}
	}
	var resp *PublishResponseData
	select {
	case resp = <-ch:
		if resp == nil {
			return fmt.Errorf("publish response data not received")
		}
	case <-ctx.Done():
		sm.client.socketSyncWaiters.Delete(packetID)
		return ctx.Err()
	case <-time.After(SyncResponseTimeout):
		sm.client.socketSyncWaiters.Delete(packetID)
		return fmt.Errorf("timeout waiting for database sync response")
	}

	tbl, err := resp.Parse(ctx)
	if err != nil {
		return fmt.Errorf("failed to parse table for syncing socket data: %w", err)
	}

	if len(tbl.LSHandleSyncFailure) > 0 {
		// TODO handle these somehow?
		sm.client.Logger.Warn().
			Any("sync_failures", tbl.LSHandleSyncFailure).
			Msg("Sync failures found")
	}
	firstBlocks := tbl.GetLSExecuteFirstBlockForSyncTransactionV4()
	if len(firstBlocks) == 0 {
		sm.client.Logger.Warn().
			Any("database_id", databaseID).
			Any("payload", string(jsonPayload)).
			Any("response", resp).
			Any("table", tbl).
			Msg("No transactions found")
		return nil
	}
	block := firstBlocks[0]
	nextCursor, currentCursor := block.NextCursor, block.CurrentCursor
	sm.client.Logger.Debug().
		Any("full_block", block).
		Any("block_response", block).
		Any("database_id", payload.Database).
		Any("payload", string(jsonPayload)).
		Strs("response_table_fields", tbl.NonNilFields()).
		Msg("Synced database")
	// TODO remove this after confirming there's nothing useful
	sm.client.HandleEvent(ctx, tbl)
	if nextCursor == currentCursor || nextCursor == prevCursor || nextCursor == "dummy_cursor" || nextCursor == "" || !shouldRecurseDatabase[databaseID] {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	} else if sessionCtx.Err() != nil {
		return sessionCtx.Err()
	}

	// Update the last applied cursor to the next cursor and recursively fetch again
	db.LastAppliedCursor = &nextCursor
	db.SendSyncParams = block.SendSyncParams
	db.SyncChannel = socket.SyncChannel(block.SyncChannel)
	err = sm.updateSyncGroupCursors(tbl) // Also sync the transaction with the store map because the db param is just a copy of the map entry
	if err != nil {
		return err
	}

	return sm.recursivelySyncSocketData(ctx, sessionCtx, databaseID, db, stream, s, nil)
}

func (sm *SyncManager) handleLiveSyncResets(ctx context.Context, tbl *table.LSTable) {
	for _, block := range tbl.GetLSExecuteFirstBlockForSyncTransactionV4() {
		if block.SyncStatus != table.SyncStatusResync || !shouldRecurseDatabase[block.DatabaseID] {
			continue
		}
		sm.client.Logger.Debug().
			Int64("database_id", block.DatabaseID).
			Msg("Got sync reset on live connection, resyncing database")
		stream, _ := sm.streams.Get(block.DatabaseID)
		db := &socket.QueryMetadata{
			LastAppliedCursor: &block.NextCursor,
			SendSyncParams:    block.SendSyncParams,
			SyncChannel:       socket.SyncChannel(block.SyncChannel),
		}
		go func() {
			err := sm.recursivelySyncSocketData(ctx, ctx, block.DatabaseID, db, stream, sm.client.socket, nil)
			if err != nil {
				sm.client.Logger.Err(err).
					Int64("database_id", block.DatabaseID).
					Msg("Failed to resync database after live sync reset")
			}
		}()
	}
}

func (sm *SyncManager) SyncDataGraphQL(ctx context.Context, dbs []int64) (*table.LSTable, error) {
	var tableData *table.LSTable
	var cutoverLinks []*table.LSCreateOpenToE2EEThreadLink
	for _, db := range dbs {
		database, ok := sm.getStoreCopy(db)
		if !ok {
			return nil, fmt.Errorf("could not find sync store for database: %d", db)
		}

		lsTable, err := sm.client.http.MakeLSRequest(ctx, sm.graphQLSyncVariables(db, database), 1)
		if err != nil {
			return nil, err
		}

		if db == 1 {
			tableData = lsTable
		} else if db == 95 {
			cutoverLinks = append(cutoverLinks, lsTable.LSCreateOpenToE2EEThreadLink...)
		}
		err = sm.updateSyncGroupCursors(lsTable)
		if err != nil {
			return nil, err
		}
	}

	if tableData != nil {
		tableData.LSCreateOpenToE2EEThreadLink = append(tableData.LSCreateOpenToE2EEThreadLink, cutoverLinks...)
	}
	return tableData, nil
}

func (sm *SyncManager) graphQLSyncVariables(dbID int64, db *socket.QueryMetadata) *graphql.LSPlatformGraphQLLightspeedVariables {
	variables := &graphql.LSPlatformGraphQLLightspeedVariables{
		Database:          int(dbID),
		LastAppliedCursor: db.LastAppliedCursor,
		Version:           sm.client.configs.VersionID,
		EpochID:           0,
	}
	if db.SendSyncParams {
		variables.SyncParams = sm.getSyncParams(dbID, db.SyncChannel)
	}
	return variables
}

// Taking a GraphQL snapshot mid-session makes Meta stop pushing the database on the socket until it's resubscribed.
func (sm *SyncManager) ResyncDatabase(
	fetchCtx, eventCtx context.Context, dbID int64, syncChannel socket.SyncChannel, beforeResubscribe func(snapshot *table.LSTable, cursor string) (func(), error),
) error {
	initialStream, hadInitialStream := sm.streams.Get(dbID)
	snapshot, err := sm.client.http.MakeLSRequest(fetchCtx, sm.graphQLSyncVariables(dbID, &socket.QueryMetadata{
		SendSyncParams: true,
		SyncChannel:    syncChannel,
	}), 1)
	if err != nil {
		return fmt.Errorf("failed to fetch snapshot: %w", err)
	} else if eventCtx.Err() != nil {
		return eventCtx.Err()
	}
	var block *table.LSExecuteFirstBlockForSyncTransactionV4
	for _, txn := range snapshot.GetLSExecuteFirstBlockForSyncTransactionV4() {
		if txn.DatabaseID == dbID {
			block = txn
			break
		}
	}
	hasCursor := block != nil && block.NextCursor != ""
	var cursor string
	if hasCursor {
		cursor = block.NextCursor
	} else if fetchCtx.Err() == nil {
		cursor = sm.GetCursor(dbID)
	}
	afterResubscribe, err := beforeResubscribe(snapshot, cursor)
	if err != nil {
		return err
	}
	if fetchCtx.Err() != nil {
		return fetchCtx.Err()
	}

	stream, ok := sm.streams.Get(dbID)
	if !ok {
		return fmt.Errorf("stream for database %d isn't open", dbID)
	} else if hadInitialStream && stream != initialStream {
		return fmt.Errorf("stream for database %d changed during resync", dbID)
	} else if fetchCtx.Err() != nil {
		return fetchCtx.Err()
	}
	dbCopy, ok := sm.getStoreCopy(dbID)
	if !ok {
		return fmt.Errorf("could not find sync store for database: %d", dbID)
	}
	var preResyncCursor string
	if dbCopy.LastAppliedCursor != nil {
		preResyncCursor = *dbCopy.LastAppliedCursor
	}
	if hasCursor {
		nextCursor := block.NextCursor
		dbCopy.LastAppliedCursor = &nextCursor
		dbCopy.SendSyncParams = block.SendSyncParams
		dbCopy.SyncChannel = socket.SyncChannel(block.SyncChannel)
		dbCopy.CurrentSeqID = block.CurrentSeqID
	} else {
		zerolog.Ctx(eventCtx).Warn().
			Int64("database_id", dbID).
			Msg("Database snapshot didn't include a cursor, resubscribing from the last known one")
	}
	if dbCopy.LastAppliedCursor == nil || *dbCopy.LastAppliedCursor == "" {
		return fmt.Errorf("no cursor to resubscribe database %d from", dbID)
	}
	zerolog.Ctx(eventCtx).Debug().
		Int64("database_id", dbID).
		Str("cursor", *dbCopy.LastAppliedCursor).
		Msg("Resubscribing to database after snapshot")
	return sm.recursivelySyncSocketData(eventCtx, fetchCtx, dbID, dbCopy, stream, sm.client.socket, func() {
		if hasCursor {
			if err := sm.syncSnapshotTransaction(block, preResyncCursor); err != nil {
				zerolog.Ctx(eventCtx).Err(err).Int64("database_id", dbID).Msg("Failed to update database cursor after resubscribe")
			}
		}
		if afterResubscribe != nil {
			afterResubscribe()
		}
	})
}

func (sm *SyncManager) getStoreCopy(db int64) (*socket.QueryMetadata, bool) {
	sm.storeLock.RLock()
	defer sm.storeLock.RUnlock()
	database, ok := sm.store[db]
	if !ok {
		return nil, false
	}
	dbCopy := *database
	return &dbCopy, true
}

func (sm *SyncManager) dumpStore() map[int64]*socket.QueryMetadata {
	sm.storeLock.RLock()
	defer sm.storeLock.RUnlock()
	out := make(map[int64]*socket.QueryMetadata, len(sm.store))
	for id, db := range sm.store {
		if db != nil {
			dbCopy := *db
			out[id] = &dbCopy
		}
	}
	return out
}

func (sm *SyncManager) syncSnapshotTransaction(transaction *table.LSExecuteFirstBlockForSyncTransactionV4, expectedPrevCursor string) error {
	sm.storeLock.Lock()
	defer sm.storeLock.Unlock()
	database, ok := sm.store[transaction.DatabaseID]
	if !ok {
		return fmt.Errorf("failed to update database %d by block transaction", transaction.DatabaseID)
	}
	var currentCursor string
	if database.LastAppliedCursor != nil {
		currentCursor = *database.LastAppliedCursor
	}
	if transaction.CurrentSeqID > 0 && transaction.SyncStatus != table.SyncStatusResync {
		if database.CurrentSeqID > transaction.CurrentSeqID {
			return nil
		}
	} else if transaction.CurrentSeqID == 0 && currentCursor != expectedPrevCursor {
		return nil
	}
	nextCursor := transaction.NextCursor
	database.LastAppliedCursor = &nextCursor
	database.SendSyncParams = transaction.SendSyncParams
	database.SyncChannel = socket.SyncChannel(transaction.SyncChannel)
	database.CurrentSeqID = transaction.CurrentSeqID
	sm.client.Logger.Debug().
		Str("prev_cursor", currentCursor).
		Str("new_cursor", nextCursor).
		Str("txn_prev_cursor", transaction.CurrentCursor).
		Str("txn_next_cursor", transaction.NextCursor).
		Any("sync_channel", database.SyncChannel).
		Any("send_sync_params", database.SendSyncParams).
		Int64("current_seq_id", database.CurrentSeqID).
		Int64("database_id", transaction.DatabaseID).
		Msg("Updated database by transaction")
	return nil
}

func (sm *SyncManager) SyncTransactions(transactions []*table.LSExecuteFirstBlockForSyncTransactionV4) error {
	sm.storeLock.Lock()
	defer sm.storeLock.Unlock()
	for _, transaction := range transactions {
		database, ok := sm.store[transaction.DatabaseID]
		if !ok {
			return fmt.Errorf("failed to update database %d by block transaction", transaction.DatabaseID)
		}
		if transaction.CurrentSeqID > 0 && transaction.SyncStatus != table.SyncStatusResync {
			if database.CurrentSeqID > transaction.CurrentSeqID {
				continue
			}
			if database.CurrentSeqID == transaction.CurrentSeqID &&
				database.LastAppliedCursor != nil && *database.LastAppliedCursor != "" &&
				transaction.CurrentCursor != "" && *database.LastAppliedCursor != transaction.CurrentCursor {
				continue
			}
		}

		prevCursor := database.LastAppliedCursor
		nextCursor := transaction.NextCursor
		database.LastAppliedCursor = &nextCursor
		database.SendSyncParams = transaction.SendSyncParams
		database.SyncChannel = socket.SyncChannel(transaction.SyncChannel)
		database.CurrentSeqID = transaction.CurrentSeqID
		sm.client.Logger.Debug().
			Any("prev_cursor", prevCursor).
			Any("new_cursor", database.LastAppliedCursor).
			Str("txn_prev_cursor", transaction.CurrentCursor).
			Str("txn_next_cursor", transaction.NextCursor).
			Any("sync_channel", database.SyncChannel).
			Any("send_sync_params", database.SendSyncParams).
			Int64("current_seq_id", database.CurrentSeqID).
			Any("database_id", transaction.DatabaseID).
			Msg("Updated database by transaction")
	}

	return nil
}

func (sm *SyncManager) UpdateDatabaseSyncParams(dbs []*socket.QueryMetadata) error {
	sm.storeLock.Lock()
	defer sm.storeLock.Unlock()
	for _, db := range dbs {
		database, ok := sm.store[db.DatabaseID]
		if !ok {
			return fmt.Errorf("failed to update sync params for database: %d", db.DatabaseID)
		}
		database.LastAppliedCursor = db.LastAppliedCursor
		database.SendSyncParams = db.SendSyncParams
		database.SyncChannel = db.SyncChannel
	}
	return nil
}

var dbID7Params = `{"mnet_rank_types":[44]}`

func (sm *SyncManager) getSyncParams(dbID int64, ch socket.SyncChannel) *string {
	if dbID == 7 {
		return &dbID7Params
	}
	switch ch {
	case socket.MailBox:
		return &sm.syncParams.Mailbox
	case socket.Contact:
		return &sm.syncParams.Contact
	default:
		return &sm.syncParams.E2Ee
	}
}

func (sm *SyncManager) GetCursor(db int64) string {
	sm.storeLock.RLock()
	defer sm.storeLock.RUnlock()
	database, ok := sm.store[db]
	if !ok || database.LastAppliedCursor == nil {
		return ""
	}
	return *database.LastAppliedCursor
}

func (c *Client) GetCursor(db int64) string {
	if c == nil || c.syncManager == nil {
		return ""
	}
	return c.syncManager.GetCursor(db)
}

func (sm *SyncManager) updateThreadRanges(ranges []*table.LSUpsertSyncGroupThreadsRange) error {
	var err error
	for _, syncGroupData := range ranges {
		syncGroup := syncGroupData.SyncGroup
		if !syncGroupData.HasMoreBefore {
			if keyStore, ok := sm.keyStore[syncGroup]; ok && syncGroupData.ParentThreadKey == 0 {
				keyStore.HasMoreBefore = false
				sm.markThreadRangeUpdated(syncGroup)
			}
			continue
		}
		keyStore, ok := sm.keyStore[syncGroup]
		if !ok {
			err = fmt.Errorf("could not find keyStore by database ID %d", syncGroup)
			sm.client.Logger.Error().
				Any("sync_group_data", syncGroupData).
				Int64("database_id", syncGroup).
				Msg("Could not find key store by database ID")
			continue
		}
		keyStore.HasMoreBefore = syncGroupData.HasMoreBefore
		keyStore.MinLastActivityTimestampMs = syncGroupData.MinLastActivityTimestampMS
		keyStore.MinThreadKey = syncGroupData.MinThreadKey
		keyStore.ParentThreadKey = syncGroupData.ParentThreadKey

		sm.client.Logger.Debug().
			Any("key_store", keyStore).
			Any("database_id", syncGroup).
			Msg("Updated thread ranges")
		sm.markThreadRangeUpdated(syncGroup)
	}
	return err
}

func (sm *SyncManager) markThreadRangeUpdated(syncGroup int64) {
	sm.threadRangeLock.Lock()
	sm.threadRangeGen[syncGroup]++
	close(sm.threadRangeChanged)
	sm.threadRangeChanged = make(chan struct{})
	sm.threadRangeLock.Unlock()
}

func (sm *SyncManager) markInitialThreadFetch(syncGroups ...int64) {
	sm.threadRangeLock.Lock()
	for _, syncGroup := range syncGroups {
		sm.initialThreadFetchGen[syncGroup] = sm.threadRangeGen[syncGroup]
	}
	sm.threadRangeLock.Unlock()
}

func (c *Client) WaitForInitialThreadRange(ctx context.Context, syncGroup int64) error {
	c.syncManager.threadRangeLock.Lock()
	gen := c.syncManager.initialThreadFetchGen[syncGroup]
	c.syncManager.threadRangeLock.Unlock()
	return c.WaitForThreadRange(ctx, syncGroup, gen)
}

func (c *Client) ThreadRangeGeneration(syncGroup int64) uint64 {
	c.syncManager.threadRangeLock.Lock()
	defer c.syncManager.threadRangeLock.Unlock()
	return c.syncManager.threadRangeGen[syncGroup]
}

func (c *Client) WaitForThreadRange(ctx context.Context, syncGroup int64, generation uint64) error {
	for {
		c.syncManager.threadRangeLock.Lock()
		gen, changed := c.syncManager.threadRangeGen[syncGroup], c.syncManager.threadRangeChanged
		c.syncManager.threadRangeLock.Unlock()
		if gen > generation {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (sm *SyncManager) getSyncGroupKeyStore(db int64) *socket.KeyStoreData {
	keyStore, ok := sm.keyStore[db]
	if !ok {
		sm.client.Logger.Warn().Any("databaseId", db).Msg("could not get sync group keystore by databaseId")
	}

	return keyStore
}

func (c *Client) GetSyncGroupKeyStore(syncGroup int64) *socket.KeyStoreData {
	if c == nil || c.syncManager == nil {
		return nil
	}
	return c.syncManager.getSyncGroupKeyStore(syncGroup)
}

/*
these 3 return the same stuff
updateThreadsRangesV2, upsertInboxThreadsRange, upsertSyncGroupThreadsRange
*/
func (sm *SyncManager) updateSyncGroupCursors(table *table.LSTable) error {
	return errors.Join(
		sm.updateThreadRanges(table.LSUpsertSyncGroupThreadsRange),
		sm.SyncTransactions(table.GetLSExecuteFirstBlockForSyncTransactionV4()),
	)
}
