package messagix

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/encoding/protowire"

	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
)

const captureOpenUQPPDocID = "29442516652055950"

func (c *Client) captureOpenIgnition(ctx context.Context, s *dgw.Socket) {
	log := c.Logger.With().Str("capture", "open_ignition").Logger()
	ctx = log.WithContext(ctx)
	openDeviceID := fmt.Sprint(c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID)
	appID := fmt.Sprint(c.configs.BrowserConfigTable.ServerAppID.AppID)
	log.Debug().Str("open_device_id", openDeviceID).Str("server_app_id", appID).Msg("Capture: starting open ignition")
	if c.configs.BrowserConfigTable.WmiIgnitionDeviceID.OpenDeviceID == nil {
		return
	}
	_, data, err := c.http.MakeGraphQLRequest(ctx, "FBMessengerOpenMailboxQuery", map[string]any{
		"device_id_for_iris_subscription": openDeviceID,
	})
	if err != nil {
		log.Err(err).Msg("Capture: mailbox query failed")
		return
	}
	var resp struct {
		Data struct {
			Mailbox struct {
				SeqID  json.Number `json:"iris_inactive_subscription_uq_seq_id"`
				Domain string      `json:"iris_inactive_subscription_domain"`
			} `json:"get_fb_mailbox_for_iris_subscription"`
		} `json:"data"`
		Errors json.RawMessage `json:"errors"`
	}
	if err = json.Unmarshal(data, &resp); err != nil {
		log.Err(err).Int("len", len(data)).Msg("Capture: failed to parse mailbox query")
		return
	}
	log.Debug().Str("seq_id", resp.Data.Mailbox.SeqID.String()).Str("domain", resp.Data.Mailbox.Domain).RawJSON("errors", nonEmptyJSON(resp.Errors)).Msg("Capture: mailbox query response")
	seqID, _ := strconv.ParseInt(resp.Data.Mailbox.SeqID.String(), 10, 64)
	cursor, _ := json.Marshal(map[string]any{"seq_id": seqID})
	syncParams, _ := json.Marshal(map[string]any{
		"user_agent":                  "WMI Web",
		"snapshot_at_ms":              time.Now().UnixMilli(),
		"prevalidated_graphql_doc_id": captureOpenUQPPDocID,
	})
	payload, _ := json.Marshal(map[string]any{
		"database":            237,
		"epoch_id":            0,
		"failure_count":       0,
		"last_applied_cursor": string(cursor),
		"sync_params":         string(syncParams),
		"version":             -3,
	})
	requestID := time.Now().UnixMilli()
	req, _ := json.Marshal(map[string]any{
		"app_id":     appID,
		"device_id":  openDeviceID,
		"payload":    string(payload),
		"request_id": requestID,
		"type":       2,
	})
	_, err = s.EstablishStream(ctx, dgw.StreamInit{
		InitPayload:  req,
		LogName:      "open ignition",
		FrameHandler: captureOpenFrame,
		OnClose: func() {
			log.Debug().Msg("Capture: open ignition stream closed")
		},
	})
	if err != nil {
		log.Err(err).Msg("Capture: failed to establish open ignition stream")
		return
	}
	log.Debug().Int64("request_id", requestID).Int64("seq_id", seqID).Msg("Capture: open ignition stream established")
}

func nonEmptyJSON(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}

func captureOpenFrame(ctx context.Context, frame []byte) error {
	log := zerolog.Ctx(ctx)
	var resp struct {
		RequestID    json.Number `json:"request_id"`
		ErrorCode    int         `json:"error_code"`
		ErrorMessage string      `json:"error_message"`
		Payload      string      `json:"payload"`
	}
	if err := json.Unmarshal(frame, &resp); err != nil {
		log.Debug().Int("len", len(frame)).Str("prefix", string(frame[:min(len(frame), 80)])).Msg("Capture: open frame not json")
		return nil
	}
	evt := log.Debug().Str("request_id", resp.RequestID.String()).Int("error_code", resp.ErrorCode).Str("error_message", resp.ErrorMessage).Int("payload_len", len(resp.Payload))
	if resp.Payload != "" {
		raw, err := base64.StdEncoding.DecodeString(resp.Payload)
		if err != nil {
			evt.Err(err)
		} else {
			evt.Any("operations", captureDecodeLSResponse(raw))
		}
	}
	evt.Msg("Capture: open ignition frame")
	return nil
}

func captureDecodeLSResponse(b []byte) []map[string]any {
	var ops []map[string]any
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return append(ops, map[string]any{"decode_error": "tag"})
		}
		b = b[n:]
		if num == 2 && typ == protowire.BytesType {
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return append(ops, map[string]any{"decode_error": "op"})
			}
			ops = append(ops, captureDecodeOperation(v))
			b = b[n:]
			continue
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return append(ops, map[string]any{"decode_error": "skip"})
		}
		b = b[n:]
	}
	return ops
}

var captureOpNames = map[protowire.Number]string{1: "subscribe", 2: "resnapshot", 3: "delta", 4: "noop", 5: "failure"}

func captureDecodeOperation(b []byte) map[string]any {
	out := map[string]any{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			out["decode_error"] = true
			return out
		}
		b = b[n:]
		if typ != protowire.BytesType {
			n = protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return out
			}
			b = b[n:]
			continue
		}
		v, n := protowire.ConsumeBytes(b)
		if n < 0 {
			return out
		}
		b = b[n:]
		name := captureOpNames[num]
		fields := map[string]any{"op": name}
		for len(v) > 0 {
			fnum, ftyp, fn := protowire.ConsumeTag(v)
			if fn < 0 {
				break
			}
			v = v[fn:]
			switch ftyp {
			case protowire.VarintType:
				x, xn := protowire.ConsumeVarint(v)
				if xn < 0 {
					break
				}
				fields[strconv.Itoa(int(fnum))] = x
				v = v[xn:]
			case protowire.BytesType:
				x, xn := protowire.ConsumeBytes(v)
				if xn < 0 {
					break
				}
				if name == "delta" && fnum == 2 {
					fields["delta_len"] = len(x)
					fields["delta_shape"] = captureDeltaShape(x)
				} else {
					fields[strconv.Itoa(int(fnum))] = string(x[:min(len(x), 200)])
				}
				v = v[xn:]
			default:
				xn := protowire.ConsumeFieldValue(fnum, ftyp, v)
				if xn < 0 {
					break
				}
				v = v[xn:]
			}
		}
		out[name] = fields
	}
	return out
}

func captureDeltaShape(x []byte) any {
	var parsed any
	if err := json.Unmarshal(x, &parsed); err != nil {
		return map[string]any{"not_json": string(x[:min(len(x), 60)])}
	}
	return captureShape(parsed, 0)
}

func captureShape(v any, depth int) any {
	if depth > 6 {
		return "…"
	}
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range t {
			switch k {
			case "__typename", "thread_key", "message_id", "offline_threading_id", "timestamp_ms", "uq_seq_id":
				out[k] = val
			case "text":
				if s, ok := val.(string); ok {
					out[k] = fmt.Sprintf("<%d chars>", len(s))
				}
			default:
				out[k] = captureShape(val, depth+1)
			}
		}
		return out
	case []any:
		if len(t) == 0 {
			return []any{}
		}
		return []any{captureShape(t[0], depth+1), fmt.Sprintf("len=%d", len(t))}
	case string:
		return fmt.Sprintf("<str %d>", len(t))
	default:
		return fmt.Sprintf("<%T>", t)
	}
}
