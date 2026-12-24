// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package instameow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/thrift"
	"go.mau.fi/mautrix-meta/pkg/instameow/thrift/requeststream"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
)

func (c *Client) connectStreamController(ctx context.Context) {
	defer c.streamControllerStopped.Set()
	sequentialFailures := 0
	sock := c.streamControllerSocket.Load()
	if sock == nil {
		return
	}
	ctx = sock.Log.WithContext(ctx)
	for {
		err := sock.Connect(ctx)
		wasConnected := c.streamControllerConnected.Swap(false)
		if err == nil {
			sock.Log.Debug().Msg("Socket closed cleanly")
			return
		} else if ctx.Err() != nil {
			sock.Log.Debug().Err(err).Msg("Context canceled, stopping socket reconnect attempts")
			return
		} else if dgw.IsUnauthorized(err) || errors.Is(err, ErrNativeSessionMissing) {
			sock.Log.Err(err).Msg("Unauthorized error, not reconnecting")
			return
		}
		if !wasConnected {
			sequentialFailures++
			sock.Log.Warn().Err(err).
				Int("sequential_failures", sequentialFailures).
				Msg("Connection failed, reconnecting...")
			if !c.HasNativeSession() && c.cookies.IsLoggedIn() && !c.IsAuthenticated() {
				if _, reloadErr := c.ReloadIndex(ctx); reloadErr != nil {
					sock.Log.Err(reloadErr).Msg("Failed to reload index for typing stream without logged-in viewer")
				}
			}
			select {
			case <-ctx.Done():
				sock.Log.Debug().Msg("Context canceled, stopping socket reconnect attempts")
				return
			case <-time.After(min(time.Duration(1<<min(sequentialFailures, 10))*time.Second, MaxConnectionRetryInterval)):
				continue
			}
		} else {
			sock.Log.Debug().Err(err).Msg("Socket disconnected, reconnecting immediately")
			sequentialFailures = 0
		}
	}
}

type typingSubscribeParameters struct {
	Method      string `json:"x-dgw-app-XRSS-method"`
	DocID       string `json:"x-dgw-app-XRSS-doc_id"`
	RoutingHint string `json:"x-dgw-app-XRSS-routing_hint"`
	Body        string `json:"x-dgw-app-xrs-body"`
	AcceptAck   string `json:"x-dgw-app-XRS-Accept-Ack"`
	HTTPReferer string `json:"x-dgw-app-XRSS-http_referer"`
}

type nativeTypingSubscribeParameters struct {
	StreamTraceID                   string `json:"x-dgw-streamtraceid"`
	ClientDocID                     string `json:"x-dgw-app-XRSS-client_doc_id"`
	SRAckTimeout                    string `json:"x-dgw-app-XRS-SRAck-Timeout"`
	EnableCanonicalNamingAmbiguous  string `json:"x-dgw-app-XRSB-enable_canonical_naming_ambiguous_type_prefixing"`
	Body                            string `json:"x-dgw-app-xrs-body"`
	AcceptAck                       string `json:"x-dgw-app-XRS-Accept-Ack"`
	EnableCanonicalNaming           string `json:"x-dgw-app-XRSB-enable_canonical_naming"`
	Method                          string `json:"x-dgw-app-XRSS-method"`
	ShouldBatchStream               string `json:"x-dgw-app-XRSB-should_batch_stream"`
	EnableCanonicalVariableOverride string `json:"x-dgw-app-XRSB-enable_canonical_variable_overrides"`
	MetadataTags                    string `json:"x-dgw-app-x-dgw-metadatatags"`
}

type typingSubscribePayload struct {
	InputData struct {
		UserID string `json:"user_id"`
	} `json:"input_data"`
	Options struct {
		UseOSSResponseFormat        bool `json:"useOSSResponseFormat"`
		ClientHasODSUsecaseCounters bool `json:"client_has_ods_usecase_counters"`
	} `json:"%options"`
}

type nativeTypingSubscribePayload struct {
	Input struct {
		ClientSubscriptionID string `json:"client_subscription_id"`
		UserID               string `json:"user_id"`
	} `json:"input"`
	Options struct {
		UseOSSResponseFormat bool `json:"useOSSResponseFormat"`
	} `json:"%options"`
}

func (c *Client) getStreamControllerSocketOptions() dgw.SocketOptions {
	options := dgw.SocketOptions{
		GetCookies:     c.cookies.String,
		Origin:         c.GetEndpoint("base_url"),
		WSURL:          c.GetEndpoint("dgw_streamcontroller"),
		DialOpts:       *c.http.GetWebsocketDialer(),
		Log:            c.log.With().Str("socket", "streamcontroller").Logger(),
		AppStreamGroup: "group1",
		AppID:          c.configs.BrowserConfigTable.DGWWebConfig.AppID,
		UserID:         c.configs.BrowserConfigTable.PolarisViewer.ID,
		DeviceID:       c.configs.BrowserConfigTable.IGDMqttWebDeviceID.ClientID,
		OnConnect: func(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
			session := c.mobileSession.Load()
			var rawParams any
			if session != nil {
				rawParams = &nativeTypingSubscribeParameters{
					StreamTraceID:                   dgw.NewStreamGroupTraceID(),
					ClientDocID:                     graphql.IGDirectTypingIndicatorSubscribe,
					SRAckTimeout:                    "10",
					EnableCanonicalNamingAmbiguous:  "1",
					Body:                            "true",
					AcceptAck:                       "RSAck",
					EnableCanonicalNaming:           "1",
					Method:                          "FBGQLS:DIRECT_TYPING_INDICATOR_SUBSCRIBE",
					ShouldBatchStream:               "0",
					EnableCanonicalVariableOverride: "1",
					MetadataTags:                    "FBGQLS:DIRECT_TYPING_INDICATOR_SUBSCRIBE",
				}
			} else {
				// Note: the official web app subscribes to multiple streams like presence and other realtime events,
				// but we only support typing for now
				rawParams = &typingSubscribeParameters{
					Method:      "FBGQLS:XDT_DIRECT_REALTIME_EVENT",
					DocID:       graphql.IGDTypingIndicatorClientSubscription,
					RoutingHint: "IGDTypingIndicatorClientSubscription",
					Body:        "true",
					AcceptAck:   "RSAck",
					HTTPReferer: "https://www.instagram.com/direct/",
				}
			}
			params, err := json.Marshal(rawParams)
			if err != nil {
				return fmt.Errorf("failed to marshal typing subscribe parameters: %w", err)
			}
			if expectedSocket := c.streamControllerSocket.Load(); s != expectedSocket {
				return fmt.Errorf("socket changed during stream init, expected %p, got %p", expectedSocket, s)
			}
			stream, err := s.EstablishStream(ctx, dgw.StreamInit{
				Parameters:   params,
				FrameHandler: c.handleStreamControllerFrame,
				OnClose: func(dgw.EndOfDataReason) {
					fatalError(errors.New("typing stream closed"))
				},
			})
			if err != nil {
				c.log.Err(err).Msg("Failed to establish typing stream")
				return err
			}
			var rawPayload any
			if session != nil {
				var tsp nativeTypingSubscribePayload
				tsp.Input.ClientSubscriptionID = uuid.NewString()
				tsp.Input.UserID = session.UserID
				tsp.Options.UseOSSResponseFormat = true
				rawPayload = &tsp
			} else {
				var tsp typingSubscribePayload
				tsp.InputData.UserID = c.configs.BrowserConfigTable.PolarisViewer.ID
				tsp.Options.UseOSSResponseFormat = true
				tsp.Options.ClientHasODSUsecaseCounters = true
				rawPayload = &tsp
			}
			tspMarshaled, err := json.Marshal(rawPayload)
			if err != nil {
				return fmt.Errorf("failed to marshal typing subscribe payload: %w", err)
			}
			postEstablishPayload, err := thrift.Marshal(&requeststream.Payload{
				RequestBody: &requeststream.RequestStreamBody{
					Body: tspMarshaled,
				},
			})
			if err != nil {
				return fmt.Errorf("failed to marshal post-establish payload: %w", err)
			}
			return stream.SendData(ctx, postEstablishPayload)
		},
	}
	if c.mobileSession.Load() != nil {
		options.HTTPStream = &dgw.HTTPStreamOptions{
			GetClient: c.http.GetHTTPClient, URL: c.GetEndpoint("dgw_streamcontroller_native"), GetHeaders: c.streamControllerNativeHeaders,
		}
	}
	return options
}

func (c *Client) streamControllerNativeHeaders() (http.Header, error) {
	session := c.mobileSession.Load()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	return nativeStreamHeaders(session, session.Authorization, session.UserID, "all_sc", dgw.NewStreamGroupTraceID(), ""), nil
}

func (c *Client) handleStreamControllerFrame(ctx context.Context, frame []byte) error {
	var payload requeststream.Payload
	err := thrift.Unmarshal(frame, &payload)
	if err != nil {
		return fmt.Errorf("failed to unmarshal streamcontroller frame: %w", err)
	}
	zerolog.Ctx(ctx).Trace().Any("payload", &payload).Msg("Received streamcontroller frame")
	if payload.Response == nil {
		return nil
	}
	var terminated bool
	for _, delta := range payload.Response.Delta {
		if delta.GetFlowStatus() == requeststream.FlowStatus_Started {
			zerolog.Ctx(ctx).Debug().Msg("Successfully connected to stream controller for typing notifications")
			c.streamControllerConnected.Store(true)
		}
		if term := delta.GetTermination(); term != nil {
			terminated = true
			evt := zerolog.Ctx(ctx).Warn().
				Stringer("termination_reason", term.GetReason()).
				Int64("termination_reason_code", int64(term.GetReason())).
				Str("termination_message", term.GetMessage()).
				Bool("was_connected", c.streamControllerConnected.Load())
			if term.IsSetRetryDelayMs() {
				evt = evt.Int64("retry_delay_ms", term.GetRetryDelayMs())
			}
			evt.Msg("Stream controller flow terminated")
		} else if delta.GetFlowStatus() == requeststream.FlowStatus_Stopped && !terminated {
			zerolog.Ctx(ctx).Warn().
				Bool("was_connected", c.streamControllerConnected.Load()).
				Msg("Stream controller flow stopped")
		}
		if delta.Data == nil {
			continue
		}
		unexpectedData := false
		var evt slidetypes.StreamControllerPayload
		var realtimeEvent slidetypes.StreamControllerEvent
		var ok bool
		if err = json.Unmarshal(delta.Data.Bytes, &evt); err == nil {
			realtimeEvent, ok, err = evt.RealtimeEvent()
		}
		if err != nil {
			zerolog.Ctx(ctx).Err(err).
				Bytes("data", delta.Data.Bytes).
				Msg("Failed to unmarshal stream controller payload")
		} else if !ok || realtimeEvent.Event != "patch" {
			unexpectedData = true
		} else {
			for _, p := range realtimeEvent.Data {
				var realEvt slidetypes.TypingNotification
				if p.Op != "add" {
					unexpectedData = true
				} else if target := directtypes.ParsePatchPath(p.Path); target.Kind != directtypes.PatchTargetTyping {
					unexpectedData = true
				} else if err = json.Unmarshal(p.Value, &realEvt); err != nil {
					zerolog.Ctx(ctx).Err(err).
						Str("path", p.Path).
						RawJSON("value", p.Value).
						Msg("Failed to unmarshal typing notification event")
				} else {
					realEvt.ThreadID = target.ThreadID
					err = c.eventHandler(ctx, &realEvt)
					if err != nil {
						return fmt.Errorf("failed to handle typing notification event: %w", err)
					}
				}
			}
		}
		if unexpectedData {
			zerolog.Ctx(ctx).Err(err).
				RawJSON("data", delta.Data.Bytes).
				Msg("Unexpected data in stream controller payload")
		}
	}
	return nil
}
