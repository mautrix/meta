package messagix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"
	"google.golang.org/protobuf/proto"

	"go.mau.fi/mautrix-meta/pkg/instameow/mdCoreSync"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
)

const openIgnitionDatabaseID = 237

var (
	errOpenIgnitionStreamClosed = errors.New("open ignition stream closed")
	errOpenIgnitionResnapshot   = errors.New("open ignition requested resnapshot")
)

func (c *Client) IsOpenIgnitionEnabled() bool {
	return c != nil && c.configs != nil &&
		c.Platform.IsMessenger() &&
		c.configs.MessengerOpenGroupWrite &&
		c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID != "" &&
		c.configs.BrowserConfigTable.ServerAppID.AppID != ""
}

func (c *Client) IsOpenIgnitionSubscribed() bool {
	return c != nil && c.openIgnitionSubscribed.Load()
}

func (c *Client) runOpenIgnition(ctx context.Context) {
	log := c.Logger.With().Str("socket", "open_ignition").Logger()
	ctx = log.WithContext(ctx)
	s := c.newDGWSocket("open_ignition", c.onOpenIgnitionConnect)
	s.AppID = c.socket.AppID
	s.UserID = c.socket.UserID
	s.DeviceID = c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID
	c.openIgnitionSocket.Store(s)
	log.Info().Str("device_id", s.DeviceID).Msg("Starting open ignition subscription")
	var reconnectIn time.Duration
	for {
		connectStart := time.Now()
		err := s.Connect(ctx)
		c.openIgnitionSubscribed.Store(false)
		if ctx.Err() != nil {
			return
		} else if dgw.IsUnauthorized(err) {
			log.Err(err).Msg("Open ignition socket was rejected as unauthorized, not reconnecting")
			return
		}
		if time.Since(connectStart) > 2*time.Minute {
			reconnectIn = 0
		} else {
			reconnectIn = min(max(reconnectIn*2, time.Second), MaxConnectBackoff)
			c.openIgnitionFailures.Add(1)
		}
		log.Warn().Err(err).Dur("reconnect_in", reconnectIn).Msg("Open ignition socket disconnected, reconnecting")
		select {
		case <-time.After(reconnectIn):
		case <-ctx.Done():
			return
		}
	}
}

func (c *Client) onOpenIgnitionConnect(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
	seqID := c.openIgnitionSeqID.Load()
	if seqID == 0 {
		var err error
		seqID, err = c.fetchOpenMailboxSeqID(ctx)
		if err != nil {
			return err
		}
		c.openIgnitionSeqID.Store(seqID)
	}
	req, err := c.buildOpenIgnitionRequest(seqID)
	if err != nil {
		return err
	}
	_, err = s.EstablishStream(ctx, dgw.StreamInit{
		InitPayload: req,
		LogName:     "open ignition",
		FrameHandler: func(ctx context.Context, frame []byte) error {
			return c.handleOpenIgnitionFrame(ctx, frame)
		},
		OnClose: func() {
			fatalError(errOpenIgnitionStreamClosed)
		},
	})
	if err != nil {
		return err
	}
	zerolog.Ctx(ctx).Debug().Int64("seq_id", seqID).Msg("Open ignition stream established")
	return nil
}

func (c *Client) fetchOpenMailboxSeqID(ctx context.Context) (int64, error) {
	_, data, err := c.http.MakeGraphQLRequest(ctx, "FBMessengerOpenMailboxQuery", map[string]any{
		"device_id_for_iris_subscription": c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to fetch open mailbox: %w", err)
	}
	var resp struct {
		Data struct {
			Mailbox struct {
				SeqID json.Number `json:"iris_inactive_subscription_uq_seq_id"`
			} `json:"get_fb_mailbox_for_iris_subscription"`
		} `json:"data"`
	}
	if err = json.Unmarshal(data, &resp); err != nil {
		return 0, fmt.Errorf("failed to parse open mailbox response: %w", err)
	}
	seqID, err := resp.Data.Mailbox.SeqID.Int64()
	if err != nil || seqID <= 0 {
		return 0, fmt.Errorf("open mailbox response has no seq ID: %q", resp.Data.Mailbox.SeqID)
	}
	return seqID, nil
}

func (c *Client) buildOpenIgnitionRequest(seqID int64) ([]byte, error) {
	cursor, err := json.Marshal(socket.IrisCursor{SeqID: seqID})
	if err != nil {
		return nil, err
	}
	syncParams, err := json.Marshal(&socket.IrisSyncParams{
		UserAgent:                "WMI Web",
		SnapshotAtMS:             jsontime.UnixMilliNow(),
		PrevalidatedGraphQLDocID: graphql.FBMessengerOpenUQPPDeltasQuery,
	})
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(&socket.DatabaseQuery{
		Database:          openIgnitionDatabaseID,
		LastAppliedCursor: ptr.Ptr(string(cursor)),
		SyncParams:        ptr.Ptr(string(syncParams)),
		EpochID:           0,
		Version:           "-3",
		FailureCount:      c.openIgnitionFailures.Load(),
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(&socket.IrisConnectPayload{
		AppID:     c.configs.BrowserConfigTable.ServerAppID.AppID,
		DeviceID:  c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID,
		Payload:   string(payload),
		RequestID: int(time.Now().UnixMilli()),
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
		return fmt.Errorf("open ignition error %d: %s", resp.ErrorCode, resp.ErrorMessage)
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
		c.openIgnitionFailures.Store(0)
		c.openIgnitionSubscribed.Store(true)
	case *mdCoreSync.Operation_Delta:
		seqID, tbl, err := parseOpenIgnitionDelta(ctx, []byte(op.Delta.GetDelta()))
		if err != nil {
			log.Warn().Err(err).Msg("Failed to parse open ignition delta")
			return nil
		}
		log.Debug().
			Int64("seq_id", seqID).
			Strs("table_fields", tbl.NonNilFields()).
			Msg("Received open ignition delta")
		if len(tbl.NonNilFields()) > 0 {
			c.HandleEvent(ctx, tbl)
		}
		if seqID > c.openIgnitionSeqID.Load() {
			c.openIgnitionSeqID.Store(seqID)
		}
	case *mdCoreSync.Operation_Resnapshot:
		log.Warn().
			Int32("error_type", op.Resnapshot.GetErrorType()).
			Str("error_message", op.Resnapshot.GetErrorMessage()).
			Msg("Open ignition requested resnapshot")
		c.openIgnitionSeqID.Store(0)
		return errOpenIgnitionResnapshot
	case *mdCoreSync.Operation_Failure:
		return fmt.Errorf("open ignition subscription failed: %s", op.Failure.GetErrorMessage())
	case *mdCoreSync.Operation_Noop:
	default:
		log.Debug().Type("op_type", op).Msg("Unknown open ignition operation")
	}
	return nil
}
