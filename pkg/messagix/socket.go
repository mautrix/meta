package messagix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/lightspeed"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

type TransientDisconnectEvent struct {
	Err                error
	ConnectionAttempts int
}

type PermanentErrorEvent struct {
	Err error
}

type ReconnectedEvent struct{}
type ConnectedEvent struct{}

// CookiesUpdatedEvent is emitted when Meta changes the session cookies with Set-Cookie.
// The new values should be persisted so that the next start uses the same cookies.
type CookiesUpdatedEvent struct{}

var (
	minimalFBSync = []int64{1, 2, 95, 104}

	shouldRecurseDatabase = map[int64]bool{
		1:   true,
		2:   true,
		95:  true,
		104: true,
	}
)

type SocketLSRequestPayload struct {
	AppID     string `json:"app_id"`
	Payload   string `json:"payload"`
	RequestID int    `json:"request_id"`
	Type      int    `json:"type"`
}

var ErrFatalSocketSyncError = errors.New("failed to ensure db 1 is synced")

func (c *Client) onSocketConnect(ctx context.Context, s *dgw.Socket, _ func(error)) error {
	c.canSendMessages.Set()

	reconnect := c.socketWasSynced.Load()
	if !reconnect {
		err := c.sendInitialThreadFetch(ctx)
		if err != nil {
			return err
		}
	}

	err := c.syncManager.ensureSyncedSocket(ctx, minimalFBSync, s)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFatalSocketSyncError, err)
	}

	if reconnect {
		c.HandleEvent(ctx, &ReconnectedEvent{})
		if c.configs.MessengerOpenWrite {
			c.scheduleMailboxResnapshot(ctx)
		}
	} else {
		c.HandleEvent(ctx, &ConnectedEvent{})
	}
	c.socketWasSynced.Store(true)
	c.socketWasConnected.Store(true)
	go c.runNativeMailbox(ctx)

	return nil
}

func (c *Client) buildInitialThreadFetchTasks(ctx context.Context) []*socket.FetchThreadsTask {
	ptks := slices.Clone(c.configs.ParentThreadKeys)
	if len(ptks) == 0 {
		zerolog.Ctx(ctx).Warn().Msg("Parent thread keys are not known")
		ptks = []int64{0, -1}
	} else {
		if !slices.Contains(ptks, 0) {
			zerolog.Ctx(ctx).Warn().Ints64("ptks", ptks).Msg("Parent thread keys don't contain 0")
			ptks = append(ptks, 0)
		}
		if !slices.Contains(ptks, -1) {
			zerolog.Ctx(ctx).Warn().Ints64("ptks", ptks).Msg("Parent thread keys don't contain -1")
			ptks = append(ptks, -1)
		}
	}

	tasks := make([]*socket.FetchThreadsTask, 0, len(ptks)*2+2)
	for _, tk := range ptks {
		tasks = append(tasks, &socket.FetchThreadsTask{
			IsAfter:                    0,
			ParentThreadKey:            tk,
			ReferenceThreadKey:         0,
			ReferenceActivityTimestamp: 9999999999999,
			AdditionalPagesToFetch:     0,
			Cursor:                     c.syncManager.GetCursor(1),
			SyncGroup:                  1,
		})
		tasks = append(tasks, &socket.FetchThreadsTask{
			IsAfter:                    0,
			ParentThreadKey:            tk,
			ReferenceThreadKey:         0,
			ReferenceActivityTimestamp: 9999999999999,
			AdditionalPagesToFetch:     0,
			SyncGroup:                  95,
		})
	}

	syncGroupKeyStore1 := c.syncManager.getSyncGroupKeyStore(1)
	if syncGroupKeyStore1 != nil && (syncGroupKeyStore1.ParentThreadKey != -1 || syncGroupKeyStore1.MinThreadKey != 0 || syncGroupKeyStore1.MinLastActivityTimestampMs != 9999999999999) {
		zerolog.Ctx(ctx).Debug().Msg("Adding fetch threads task from sync group 1 key store")
		tasks = append(tasks, &socket.FetchThreadsTask{
			IsAfter:                    0,
			ParentThreadKey:            syncGroupKeyStore1.ParentThreadKey,
			ReferenceThreadKey:         syncGroupKeyStore1.MinThreadKey,
			ReferenceActivityTimestamp: syncGroupKeyStore1.MinLastActivityTimestampMs,
			AdditionalPagesToFetch:     0,
			Cursor:                     c.syncManager.GetCursor(1),
			SyncGroup:                  1,
		})
	}

	syncGroupKeyStore95 := c.syncManager.getSyncGroupKeyStore(95)
	if syncGroupKeyStore95 != nil && (syncGroupKeyStore95.ParentThreadKey != -1 || syncGroupKeyStore95.MinThreadKey != 0 || syncGroupKeyStore95.MinLastActivityTimestampMs != 9999999999999) {
		zerolog.Ctx(ctx).Debug().Msg("Adding fetch threads task from sync group 95 key store")
		tasks = append(tasks, &socket.FetchThreadsTask{
			IsAfter:                    0,
			ParentThreadKey:            syncGroupKeyStore95.ParentThreadKey,
			ReferenceThreadKey:         syncGroupKeyStore95.MinThreadKey,
			ReferenceActivityTimestamp: syncGroupKeyStore95.MinLastActivityTimestampMs,
			AdditionalPagesToFetch:     0,
			SyncGroup:                  95,
		})
	}

	return tasks
}

func (c *Client) sendInitialThreadFetch(ctx context.Context) error {
	tskm := c.newTaskManager()
	for _, task := range c.buildInitialThreadFetchTasks(ctx) {
		tskm.AddNewTask(task)
	}

	payload, err := tskm.FinalizePayload()
	if err != nil {
		return fmt.Errorf("failed to finalize sync tasks: %w", err)
	}

	c.Logger.Trace().Any("data", string(payload)).Msg("Sync groups tasks")
	c.syncManager.markInitialThreadFetch(1, 95)
	_, err = c.makeLSRequest(ctx, payload, 3)
	if err != nil {
		return fmt.Errorf("failed to send sync tasks: %w", err)
	}
	return nil
}

func (c *Client) handleFrame(ctx context.Context, frame []byte) error {
	var prd PublishResponseData
	err := json.Unmarshal(frame, &prd)
	if err != nil {
		return fmt.Errorf("failed to unmarshal publish response data: %w", err)
	}
	ch, ok := c.socketSyncWaiters.Pop(prd.RequestID)
	if ok {
		go func() {
			ch <- &prd
		}()
	} else if tbl, err := prd.Parse(ctx); err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to parse table")
	} else {
		c.HandleEvent(ctx, tbl)
		c.syncManager.handleLiveSyncResets(ctx, tbl)
		if isSequenceOnlyMailboxTransaction(tbl) {
			c.handleMailboxSequenceBump(ctx, tbl)
		}
	}
	return nil
}

func (c *Client) PostHandlePublishResponse(tbl *table.LSTable) {
	if c == nil {
		return
	}
	syncGroupsNeedUpdate := methods.NeedUpdateSyncGroups(tbl)
	if syncGroupsNeedUpdate {
		c.Logger.Debug().
			Any("LSExecuteFirstBlockForSyncTransaction", tbl.GetLSExecuteFirstBlockForSyncTransactionV4()).
			Any("LSUpsertSyncGroupThreadsRange", tbl.LSUpsertSyncGroupThreadsRange).
			Any("LSExecuteFinallyBlockForSyncTransaction", tbl.LSExecuteFinallyBlockForSyncTransaction).
			Msg("Updating sync groups")
		err := c.syncManager.updateSyncGroupCursors(tbl)
		if err != nil {
			c.Logger.Err(err).Msg("Failed to sync transactions from publish response event")
		}
	}
}

type PublishResponseData struct {
	RequestID int64    `json:"request_id,omitempty"`
	Payload   string   `json:"payload,omitempty"`
	Sp        []string `json:"sp,omitempty"` // dependencies
	Target    int      `json:"target,omitempty"`
}

func (pb *PublishResponseData) Parse(ctx context.Context) (*table.LSTable, error) {
	var lsData *lightspeed.LightSpeedData
	err := json.Unmarshal([]byte(pb.Payload), &lsData)
	if err != nil {
		return nil, err
	}

	tbl := &table.LSTable{}
	dependencies := table.SPToDepMap(pb.Sp)
	decoder := lightspeed.NewLightSpeedDecoder(dependencies, tbl)
	decoder.Decode(lsData.Steps)
	return tbl, nil
}

func (c *Client) encodeLSRequest(payload []byte, t int) (json.RawMessage, int64, error) {
	packetID := uint16(c.packetsSent.Add(1))
	if packetID == 0 {
		packetID = uint16(c.packetsSent.Add(1))
	}
	lsPayload := &SocketLSRequestPayload{
		AppID:     c.configs.BrowserConfigTable.CurrentUserInitialData.AppID,
		Payload:   string(payload),
		RequestID: int(packetID),
		Type:      t,
	}

	jsonPayload, err := json.Marshal(lsPayload)
	return jsonPayload, int64(packetID), err
}

func (c *Client) makeLSRequest(ctx context.Context, payload []byte, t int) (*PublishResponseData, error) {
	jsonPayload, _, err := c.encodeLSRequest(payload, t)
	if err != nil {
		return nil, err
	}

	resp, err := c.socket.DoOneOffStream(ctx, jsonPayload, t == 4)
	if err != nil {
		return nil, err
	} else if t == 4 {
		return nil, nil
	}
	var prd PublishResponseData
	err = json.Unmarshal(resp, &prd)
	if err != nil {
		return nil, fmt.Errorf("failed to parse response payload: %w", err)
	}
	return &prd, nil
}
