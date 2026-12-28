package messagix

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"google.golang.org/protobuf/proto"

	"go.mau.fi/mautrix-meta/pkg/instameow/mdCoreSync"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
)

const (
	openIgnitionDatabaseID       = 237
	openIgnitionMinRestartDelay  = 10 * time.Second
	openIgnitionStaleAfter       = 12 * time.Hour
	openIgnitionRealignTimeout   = 30 * time.Second
	openIgnitionDefaultMaxStarts = 3
)

var (
	errOpenIgnitionStreamClosed = errors.New("open ignition stream closed")
	errOpenIgnitionResnapshot   = errors.New("open ignition requested resnapshot")
	errOpenIgnitionStale        = errors.New("open ignition stream went stale")
	errOpenIgnitionRealign      = errors.New("open ignition realigned to the mailbox")
)

type openIgnitionState struct {
	lock       sync.Mutex
	claimedCtx context.Context
	activeCtx  context.Context
	fatalError func(error)
	realign    chan int64
	subscribed bool
	fallback   bool
	requests   int64
	snapshotAt time.Time
	staleTimer *time.Timer
	staleGen   uint64
	seqID      atomic.Int64
}

func (st *openIgnitionState) claim(ctx context.Context) chan int64 {
	st.lock.Lock()
	defer st.lock.Unlock()
	if st.claimedCtx == ctx || (st.activeCtx != nil && st.activeCtx.Err() == nil) {
		return nil
	}
	st.claimedCtx = ctx
	st.activeCtx = ctx
	st.fatalError = nil
	st.subscribed = false
	st.fallback = false
	st.stopStaleTimerLocked()
	st.requests = 0
	st.realign = make(chan int64, 1)
	return st.realign
}

func (st *openIgnitionState) release(ctx context.Context) {
	st.lock.Lock()
	defer st.lock.Unlock()
	if st.activeCtx == ctx {
		st.activeCtx = nil
		st.fatalError = nil
		st.subscribed = false
		st.stopStaleTimerLocked()
		if ctx.Err() != nil {
			st.fallback = false
		}
	}
}

func (st *openIgnitionState) inFallback() bool {
	st.lock.Lock()
	defer st.lock.Unlock()
	return st.fallback
}

func (st *openIgnitionState) markFallback(ctx context.Context) {
	st.lock.Lock()
	defer st.lock.Unlock()
	if st.activeCtx == ctx {
		st.fallback = true
	}
}

func (st *openIgnitionState) armStaleTimerLocked() {
	st.stopStaleTimerLocked()
	if st.fatalError == nil {
		return
	}
	delay := max(openIgnitionStaleAfter-time.Since(st.snapshotAt), openIgnitionMinRestartDelay)
	gen := st.staleGen
	fatalError := st.fatalError
	st.staleTimer = time.AfterFunc(delay, func() {
		st.lock.Lock()
		if st.staleGen != gen || st.fatalError == nil {
			st.lock.Unlock()
			return
		}
		if time.Since(st.snapshotAt) < openIgnitionStaleAfter {
			st.armStaleTimerLocked()
			st.lock.Unlock()
			return
		}
		st.lock.Unlock()
		fatalError(errOpenIgnitionStale)
	})
}

func (st *openIgnitionState) stopStaleTimerLocked() {
	if st.staleTimer != nil {
		st.staleTimer.Stop()
		st.staleTimer = nil
	}
	st.staleGen++
}

func (st *openIgnitionState) live() bool {
	st.lock.Lock()
	defer st.lock.Unlock()
	return st.activeCtx != nil && st.activeCtx.Err() == nil && st.subscribed
}

func (st *openIgnitionState) reset(seqID int64) {
	st.lock.Lock()
	defer st.lock.Unlock()
	st.seqID.Store(seqID)
	st.snapshotAt = time.Now()
}

func (st *openIgnitionState) advanceSeqID(seqID int64) {
	if seqID <= 0 {
		return
	}
	for {
		current := st.seqID.Load()
		if seqID <= current {
			return
		}
		if st.seqID.CompareAndSwap(current, seqID) {
			return
		}
	}
}

func (c *Client) openIgnitionEnabled() bool {
	if c.configs == nil || !c.Platform.IsMessengerWeb() {
		return false
	}
	bct := c.configs.BrowserConfigTable
	return c.configs.MessengerOpenWrite && c.configs.MessengerOpenIgnitionStart && c.configs.MessengerOpenIgnition &&
		bct.WmiIgnitionDeviceID.OpenDeviceID != "" && bct.ServerAppID.AppID != ""
}

func (c *Client) openIgnitionHandlesMailbox() bool {
	return c.openIgnitionEnabled() && !c.openIgnition.inFallback()
}

func (c *Client) runOpenIgnition(sessionCtx context.Context) {
	if !c.openIgnitionEnabled() {
		return
	}
	realign := c.openIgnition.claim(sessionCtx)
	if realign == nil {
		return
	}
	defer c.openIgnition.release(sessionCtx)
	log := c.Logger.With().Str("socket", "open_ignition").Logger()
	ctx := log.WithContext(sessionCtx)
	bct := c.configs.BrowserConfigTable
	s := dgw.NewSocket(dgw.SocketOptions{
		GetCookies: func() string {
			return c.GetCookies().String()
		},
		OnConnect:  c.onOpenIgnitionConnect,
		Origin:     c.GetEndpoint("base_url"),
		WSURL:      c.GetEndpoint("dgw_lightspeed"),
		DialOpts:   *c.http.GetWebsocketDialer(),
		Log:        log,
		Facebook:   true,
		AppID:      c.socket.AppID,
		UserID:     c.socket.UserID,
		DeviceID:   bct.WmiIgnitionDeviceID.OpenDeviceID,
		RegionHint: bct.WmiMessagingRegion.Region,
		WebParity:  true,
	})
	stopDisconnect := context.AfterFunc(ctx, s.Disconnect)
	defer stopDisconnect()
	maxStarts := cmp.Or(c.configs.MessengerOpenIgnitionMaxStarts, openIgnitionDefaultMaxStarts)

	mailboxSeqID := c.syncManager.currentSeqID(1)
	seqID := c.configs.MessengerOpenMailboxSeqID
	c.configs.MessengerOpenMailboxSeqID = 0
	if seqID <= 0 {
		seqID = mailboxSeqID
	}
	if seqID <= 0 {
		var err error
		seqID, err = c.fetchOpenMailboxSeqID(ctx)
		if err != nil {
			log.Err(err).Msg("Failed to fetch open mailbox sequence ID, not starting open ignition")
			c.openIgnition.markFallback(sessionCtx)
			c.scheduleMailboxResnapshot(ctx)
			return
		}
	}
	if mailboxSeqID > 0 && mailboxSeqID < seqID {
		seqID = mailboxSeqID
	}
	log.Info().
		Str("device_id", s.DeviceID).
		Str("region_hint", s.RegionHint).
		Int64("seq_id", seqID).
		Int64("mailbox_seq_id", mailboxSeqID).
		Int64("max_starts", maxStarts).
		Msg("Starting open ignition")
	c.openIgnition.reset(seqID)

	var failures int64
	for {
		err := s.Connect(ctx)
		if ctx.Err() != nil {
			return
		} else if dgw.IsUnauthorized(err) || errors.Is(err, dgw.ErrDeauthFrame) {
			log.Warn().Err(err).Msg("Open ignition socket was deauthorized, not reconnecting")
			c.openIgnition.markFallback(sessionCtx)
			return
		}
		c.openIgnition.lock.Lock()
		subscribed := c.openIgnition.subscribed
		c.openIgnition.subscribed = false
		c.openIgnition.fatalError = nil
		c.openIgnition.stopStaleTimerLocked()
		c.openIgnition.lock.Unlock()
		if errors.Is(err, errOpenIgnitionStreamClosed) || errors.Is(err, dgw.ErrDial) {
			c.openIgnition.lock.Lock()
			c.openIgnition.requests = 0
			c.openIgnition.lock.Unlock()
		}
		if subscribed {
			failures = 0
		} else if failures++; failures >= maxStarts && !errors.Is(err, errOpenIgnitionRealign) {
			log.Warn().Err(err).Int64("failures", failures).Msg("Open ignition failed to start, falling back to mailbox resnapshots")
			c.openIgnition.markFallback(sessionCtx)
			c.scheduleMailboxResnapshot(ctx)
			return
		}
		delay := max(openIgnitionMinRestartDelay, webExponentialBackoff(failures))
		if errors.Is(err, errOpenIgnitionRealign) || (subscribed && errors.Is(err, dgw.ErrDrainFrame)) {
			delay = 0
		} else if (errors.Is(err, errOpenIgnitionResnapshot) || errors.Is(err, errOpenIgnitionStale) || c.openIgnitionStale()) && c.resnapshotOpenIgnition(ctx, realign) {
			delay = 0
		}
		log.Warn().Err(err).Dur("reconnect_in", delay).Msg("Open ignition socket disconnected")
		select {
		case seqID = <-realign:
			c.openIgnition.reset(seqID)
			continue
		default:
		}
		select {
		case seqID = <-realign:
			c.openIgnition.reset(seqID)
		case <-time.After(delay):
		case <-ctx.Done():
			return
		}
	}
}

func webExponentialBackoff(attempt int64) time.Duration {
	ms := float64(int64(1)<<min(attempt, 6))*(1000+rand.Float64()*100) - 2000
	return time.Duration(max(ms, 0) * float64(time.Millisecond))
}

func (c *Client) openIgnitionStale() bool {
	c.openIgnition.lock.Lock()
	defer c.openIgnition.lock.Unlock()
	return time.Since(c.openIgnition.snapshotAt) > openIgnitionStaleAfter
}

func (c *Client) resnapshotOpenIgnition(ctx context.Context, realign chan int64) bool {
	c.scheduleMailboxResnapshot(ctx)
	seqID, err := c.fetchOpenMailboxSeqID(ctx)
	select {
	case realignSeqID := <-realign:
		c.openIgnition.reset(realignSeqID)
		zerolog.Ctx(ctx).Info().Int64("seq_id", realignSeqID).Msg("Realigned open ignition to the mailbox after resnapshot")
		return true
	case <-time.After(openIgnitionRealignTimeout):
	case <-ctx.Done():
		return false
	}
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to fetch open mailbox sequence ID after resnapshot")
		return false
	}
	c.openIgnition.reset(seqID)
	zerolog.Ctx(ctx).Info().Int64("seq_id", seqID).Msg("Resnapshotted open ignition from the open mailbox")
	return true
}

func (c *Client) realignOpenIgnition(seqID int64) {
	st := &c.openIgnition
	st.lock.Lock()
	defer st.lock.Unlock()
	if seqID <= 0 || st.activeCtx == nil || st.activeCtx.Err() != nil {
		return
	}
	select {
	case <-st.realign:
	default:
	}
	st.realign <- seqID
	if st.fatalError != nil {
		st.fatalError(errOpenIgnitionRealign)
	}
}

func (c *Client) onOpenIgnitionConnect(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
	c.openIgnition.lock.Lock()
	c.openIgnition.fatalError = fatalError
	c.openIgnition.subscribed = false
	failureCount := c.openIgnition.requests
	c.openIgnition.requests++
	snapshotAt := c.openIgnition.snapshotAt
	c.openIgnition.lock.Unlock()
	seqID := c.openIgnition.seqID.Load()
	req, err := c.buildOpenIgnitionRequest(seqID, failureCount, snapshotAt)
	if err != nil {
		return err
	}
	_, err = s.EstablishStream(ctx, dgw.StreamInit{
		Parameters:   json.RawMessage("{}"),
		InitPayload:  req,
		LogName:      "open ignition",
		FrameHandler: c.handleOpenIgnitionFrame,
		OnClose: func(reason dgw.EndOfDataReason) {
			fatalError(fmt.Errorf("%w (reason %d)", errOpenIgnitionStreamClosed, reason))
		},
	})
	if err != nil {
		return err
	}
	c.openIgnition.lock.Lock()
	c.openIgnition.armStaleTimerLocked()
	c.openIgnition.lock.Unlock()
	zerolog.Ctx(ctx).Debug().
		Int64("seq_id", seqID).
		Int64("failure_count", failureCount).
		Time("snapshot_at", snapshotAt).
		RawJSON("request", req).
		Msg("Open ignition stream established")
	return nil
}

func (c *Client) fetchOpenMailboxSeqID(ctx context.Context) (int64, error) {
	_, data, err := c.http.MakeGraphQLRequest(ctx, "FBMessengerOpenMailboxQuery", map[string]any{
		"device_id_for_iris_subscription": c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to fetch open mailbox: %w", err)
	}
	var resp graphql.Response[*slidetypes.MailboxResponse]
	if err = json.Unmarshal(data, &resp); err != nil {
		return 0, fmt.Errorf("failed to parse open mailbox response: %w", err)
	} else if err = resp.AsError(); err != nil {
		return 0, fmt.Errorf("open mailbox query failed: %w", err)
	}
	mailbox := resp.Data.GetMailbox()
	if mailbox == nil || mailbox.UQSeqID <= 0 {
		return 0, fmt.Errorf("open mailbox response has no sequence ID")
	}
	return mailbox.UQSeqID, nil
}

func (c *Client) buildOpenIgnitionRequest(seqID, failureCount int64, snapshotAt time.Time) ([]byte, error) {
	cursor, err := json.Marshal(socket.IrisCursor{SeqID: seqID})
	if err != nil {
		return nil, err
	}
	syncParams, err := json.Marshal(&socket.IrisSyncParams{
		UserAgent:                "WMI Web",
		SnapshotAtMS:             jsontime.UM(snapshotAt),
		PrevalidatedGraphQLDocID: graphql.FBMessengerOpenUQPPDeltasQuery,
	})
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(&socket.IrisDatabaseQuery{
		Database:          openIgnitionDatabaseID,
		FailureCount:      failureCount,
		LastAppliedCursor: string(cursor),
		SyncParams:        string(syncParams),
		Version:           -3,
	})
	if err != nil {
		return nil, err
	}
	requestID := uint16(c.packetsSent.Add(1))
	if requestID == 0 {
		requestID = uint16(c.packetsSent.Add(1))
	}
	return json.Marshal(&socket.IrisConnectPayload{
		AppID:     c.configs.BrowserConfigTable.ServerAppID.AppID,
		DeviceID:  c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID,
		Payload:   string(payload),
		RequestID: int(requestID),
		Type:      2,
	})
}

func (c *Client) handleOpenIgnitionFrame(ctx context.Context, frame []byte) error {
	var resp struct {
		ErrorCode    int    `json:"error_code"`
		ErrorMessage string `json:"error_message"`
		Payload      []byte `json:"payload"`
	}
	if err := json.Unmarshal(frame, &resp); err != nil {
		return fmt.Errorf("failed to parse open ignition frame: %w", err)
	} else if resp.ErrorCode != 0 {
		return fmt.Errorf("open ignition request failed with error %d: %s", resp.ErrorCode, resp.ErrorMessage)
	}
	c.openIgnition.lock.Lock()
	c.openIgnition.snapshotAt = time.Now()
	c.openIgnition.lock.Unlock()
	if len(resp.Payload) == 0 {
		return nil
	}
	var lsResponse mdCoreSync.LSResponse
	if err := proto.Unmarshal(resp.Payload, &lsResponse); err != nil {
		return fmt.Errorf("failed to unmarshal open ignition protobuf layer: %w", err)
	}
	for _, op := range lsResponse.Operations {
		if err := c.handleOpenIgnitionOperation(ctx, op); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) handleOpenIgnitionOperation(ctx context.Context, rawOp *mdCoreSync.Operation) error {
	log := zerolog.Ctx(ctx)
	switch op := rawOp.Operation.(type) {
	case *mdCoreSync.Operation_Subscribe:
		log.Info().
			Int64("subscribed_seq_id", op.Subscribe.GetSubscribedSeqID()).
			Int64("latest_seq_id", op.Subscribe.GetLatestSeqID()).
			Msg("Subscribed to open ignition")
		c.openIgnition.lock.Lock()
		c.openIgnition.subscribed = true
		c.openIgnition.lock.Unlock()
	case *mdCoreSync.Operation_Delta:
		seqID, tbl, err := parseOpenIgnitionDelta(ctx, []byte(op.Delta.GetDelta()))
		if err != nil {
			log.Warn().Err(err).Msg("Failed to parse open ignition delta")
			return nil
		} else if current := c.openIgnition.seqID.Load(); seqID < current {
			log.Debug().Int64("seq_id", seqID).Int64("current_seq_id", current).Msg("Skipping open ignition delta behind the current sequence ID")
			return nil
		}
		log.Debug().
			Int64("seq_id", seqID).
			Strs("table_fields", tbl.NonNilFields()).
			Msg("Received open ignition delta")
		if len(tbl.NonNilFields()) > 0 {
			c.HandleEvent(ctx, tbl)
			if ctx.Err() == nil {
				c.mailboxResnapshot.updateActivityFromTable(tbl)
			}
		}
		c.openIgnition.advanceSeqID(seqID)
	case *mdCoreSync.Operation_Resnapshot:
		log.Warn().
			Int32("error_type", op.Resnapshot.GetErrorType()).
			Str("error_message", op.Resnapshot.GetErrorMessage()).
			Msg("Open ignition requested resnapshot")
		return errOpenIgnitionResnapshot
	case *mdCoreSync.Operation_Failure:
		return fmt.Errorf("open ignition subscription failed: %s", op.Failure.GetErrorMessage())
	case *mdCoreSync.Operation_Noop:
	default:
		log.Debug().Type("op_type", op).Msg("Unknown open ignition operation")
	}
	return nil
}
