package messagix

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/encoding/protowire"

	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
)

const (
	openIgnitionDatabaseID = 237
	openUQPPDeltasDocID    = "29442516652055950"
)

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
	s := dgw.NewSocket(dgw.SocketOptions{
		GetCookies: func() string {
			return c.GetCookies().String()
		},
		OnConnect: c.onOpenIgnitionConnect,
		Origin:    c.GetEndpoint("base_url"),
		WSURL:     c.GetEndpoint("dgw_lightspeed"),
		DialOpts:  *c.http.GetWebsocketDialer(),
		Log:       log,
		Facebook:  true,
		LoggingID: true,
		AppID:     c.socket.AppID,
		UserID:    c.socket.UserID,
		DeviceID:  c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID,
	})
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
	cursor, err := json.Marshal(map[string]any{"seq_id": seqID})
	if err != nil {
		return nil, err
	}
	syncParams, err := json.Marshal(map[string]any{
		"user_agent":                  "WMI Web",
		"snapshot_at_ms":              time.Now().UnixMilli(),
		"prevalidated_graphql_doc_id": openUQPPDeltasDocID,
	})
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"database":            openIgnitionDatabaseID,
		"epoch_id":            0,
		"failure_count":       c.openIgnitionFailures.Load(),
		"last_applied_cursor": string(cursor),
		"sync_params":         string(syncParams),
		"version":             -3,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"app_id":     c.configs.BrowserConfigTable.ServerAppID.AppID,
		"device_id":  c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID,
		"payload":    string(payload),
		"request_id": time.Now().UnixMilli(),
		"type":       2,
	})
}

type openIgnitionOperation struct {
	Type          protowire.Number
	SubscribedSeq int64
	LatestSeq     int64
	DeltaSeq      int64
	Delta         []byte
	Message       string
}

const (
	openOpSubscribe  protowire.Number = 1
	openOpResnapshot protowire.Number = 2
	openOpDelta      protowire.Number = 3
	openOpNoop       protowire.Number = 4
	openOpFailure    protowire.Number = 5
)

func (c *Client) handleOpenIgnitionFrame(ctx context.Context, frame []byte) error {
	log := zerolog.Ctx(ctx)
	var resp struct {
		ErrorCode    int    `json:"error_code"`
		ErrorMessage string `json:"error_message"`
		Payload      string `json:"payload"`
	}
	if err := json.Unmarshal(frame, &resp); err != nil {
		return fmt.Errorf("failed to parse open ignition frame: %w", err)
	} else if resp.ErrorCode != 0 {
		return fmt.Errorf("open ignition error %d: %s", resp.ErrorCode, resp.ErrorMessage)
	} else if resp.Payload == "" {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(resp.Payload)
	if err != nil {
		return fmt.Errorf("failed to decode open ignition payload: %w", err)
	}
	ops, err := parseOpenIgnitionResponse(raw)
	if err != nil {
		return err
	}
	for _, op := range ops {
		switch op.Type {
		case openOpSubscribe:
			log.Info().
				Int64("subscribed_seq_id", op.SubscribedSeq).
				Int64("latest_seq_id", op.LatestSeq).
				Msg("Subscribed to open ignition")
			c.openIgnitionFailures.Store(0)
			c.openIgnitionSubscribed.Store(true)
		case openOpDelta:
			seqID, tbl, err := parseOpenIgnitionDelta(ctx, op.Delta)
			if err != nil {
				log.Warn().Err(err).Int64("seq_id", op.DeltaSeq).Msg("Failed to parse open ignition delta")
			} else {
				log.Debug().
					Int64("seq_id", max(seqID, op.DeltaSeq)).
					Strs("table_fields", tbl.NonNilFields()).
					Msg("Received open ignition delta")
				if len(tbl.NonNilFields()) > 0 {
					c.HandleEvent(ctx, tbl)
				}
			}
			if seqID = max(seqID, op.DeltaSeq); seqID > c.openIgnitionSeqID.Load() {
				c.openIgnitionSeqID.Store(seqID)
			}
		case openOpResnapshot:
			log.Warn().Str("message", op.Message).Msg("Open ignition requested resnapshot")
			c.openIgnitionSeqID.Store(0)
			return errOpenIgnitionResnapshot
		case openOpFailure:
			return fmt.Errorf("open ignition subscription failed: %s", op.Message)
		case openOpNoop:
		default:
			log.Debug().Int("op_type", int(op.Type)).Msg("Unknown open ignition operation")
		}
	}
	return nil
}

func parseOpenIgnitionResponse(b []byte) ([]openIgnitionOperation, error) {
	var ops []openIgnitionOperation
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, fmt.Errorf("invalid open ignition response: %w", protowire.ParseError(n))
		}
		b = b[n:]
		if num == 2 && typ == protowire.BytesType {
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return nil, fmt.Errorf("invalid open ignition operation: %w", protowire.ParseError(n))
			}
			op, err := parseOpenIgnitionOperation(v)
			if err != nil {
				return nil, err
			}
			ops = append(ops, op)
			b = b[n:]
			continue
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return nil, fmt.Errorf("invalid open ignition response field: %w", protowire.ParseError(n))
		}
		b = b[n:]
	}
	return ops, nil
}

func parseOpenIgnitionOperation(b []byte) (op openIgnitionOperation, err error) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 || typ != protowire.BytesType {
			return op, fmt.Errorf("invalid open ignition operation field %d", num)
		}
		b = b[n:]
		v, n := protowire.ConsumeBytes(b)
		if n < 0 {
			return op, fmt.Errorf("invalid open ignition operation body: %w", protowire.ParseError(n))
		}
		b = b[n:]
		op.Type = num
		err = forEachProtoField(v, func(field protowire.Number, varint uint64, bytes []byte) {
			switch {
			case num == openOpSubscribe && field == 2:
				op.SubscribedSeq = int64(varint)
			case num == openOpSubscribe && field == 3:
				op.LatestSeq = int64(varint)
			case num == openOpDelta && field == 2:
				op.Delta = bytes
			case num == openOpDelta && field == 3:
				op.DeltaSeq = int64(varint)
			case (num == openOpResnapshot || num == openOpFailure) && field == 2:
				op.Message = string(bytes)
			}
		})
		if err != nil {
			return op, err
		}
	}
	return op, nil
}

func forEachProtoField(b []byte, fn func(field protowire.Number, varint uint64, bytes []byte)) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		switch typ {
		case protowire.VarintType:
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			fn(num, v, nil)
			b = b[n:]
		case protowire.BytesType:
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			fn(num, 0, v)
			b = b[n:]
		default:
			n = protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
		}
	}
	return nil
}
