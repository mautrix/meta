package messagix

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	flatbuffers "github.com/google/flatbuffers/go"
	"github.com/rs/zerolog"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
	igthrift "go.mau.fi/mautrix-meta/pkg/instameow/thrift"
	"go.mau.fi/mautrix-meta/pkg/instameow/thrift/mqttbypass"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

// EXPERIMENT (not for merge): listen-only native db 1 subscription that logs frame sizes, to see
// whether the native Messenger Android protocol delivers open write content that web db 1 only bumps.

const (
	nativeProbeURL       = "https://gateway.facebook.com/lightspeed"
	nativeProbeBypassURL = "https://gateway.facebook.com/mqttbypass"
	nativeProbeLSVersion = "29333564316281648"
)

type nativeProbeIdentity struct {
	AppID      string
	AppVersion string
	UserAgent  string
}

var (
	nativeProbeAndroid = nativeProbeIdentity{
		AppID:      useragent.MessengerLiteAndroidAppID,
		AppVersion: useragent.MessengerLiteAndroidMajorVersion + ".0.0.54.96",
		UserAgent:  useragent.MessengerLiteAndroidUserAgent,
	}
	nativeProbeIOS = nativeProbeIdentity{
		AppID:      useragent.MessengerLiteIOSAppID,
		AppVersion: "586.0.0.32.108",
		UserAgent:  useragent.MessengerLiteIOSUserAgent,
	}
)

var nativeProbeDone sync.Map

var nativeProbeCursorRegex = regexp.MustCompile(`HCx[A-Za-z0-9_-]{30,}`)

const nativeProbeMaxFollowUps = 30

var nativeProbeTopics = []string{
	"/t_rtc", "/mercury", "/t_rtc_log", "/webrtc_response", "/delete_messages_notification", "/pp", "/webrtc",
	"/quick_promotion_refresh", "/t_omnistore_sync_low_pri", "/get_media_resp", "/t_dr_response",
	"/disable_presence_reporting", "/t_push", "/rs_resp", "/t_region_hint", "/video_rt_pipe_res",
	"/orca_message_notifications", "/t_trace", "/sr_res", "/ls_resp", "/t_rtc_multi",
}

type nativeProbeQuery struct {
	Database                 string  `json:"database"`
	EpochID                  int64   `json:"epoch_id"`
	Format                   string  `json:"format"`
	LastAppliedCursor        *string `json:"last_applied_cursor"`
	NetworkEpochFailureCount string  `json:"network_epoch_failure_count"`
	SyncParams               *string `json:"sync_params,omitempty"`
	Version                  string  `json:"version"`
}

func (c *Client) startNativeProbe(ctx context.Context) {
	var identity nativeProbeIdentity
	switch c.Platform {
	case types.MessengerLiteAndroid:
		identity = nativeProbeAndroid
	case types.MessengerLiteIOS:
		identity = nativeProbeIOS
	default:
		return
	}
	if c.MessengerLite == nil {
		return
	}
	session := c.MessengerLite.GetNativeSession()
	if session == nil || session.AccessToken == "" {
		return
	}
	userID, err := strconv.ParseInt(c.socket.UserID, 10, 64)
	if err != nil || userID == 0 {
		return
	}
	if _, already := nativeProbeDone.LoadOrStore(userID, true); already {
		return
	}
	go c.runNativeProbe(ctx, session, identity, userID)
}

func (c *Client) runNativeProbe(ctx context.Context, session *types.NativeSession, identity nativeProbeIdentity, userID int64) {
	log := c.Logger.With().Str("socket", "native_probe").Logger()
	ctx = log.WithContext(ctx)
	cursor := c.syncManager.GetCursor(1)
	if cursor == "" {
		log.Warn().Msg("Native probe: no db 1 cursor, not starting")
		return
	}
	traceID := fmt.Sprintf("%d%d%d", rand.Uint32(), rand.Uint32(), rand.Uint32())
	regionHint := c.configs.BrowserConfigTable.MessengerWebRegion.Region
	var frames, followUps atomic.Int64
	var stream atomic.Pointer[dgw.PersistentStream]
	var lastCursor atomic.Pointer[string]
	lastCursor.Store(&cursor)
	startedAt := time.Now()
	makeRequest := func(requestID uint16, cursor string, failureCount string) ([]byte, string, error) {
		var cursorPtr *string
		switch os.Getenv("NATIVE_PROBE_CURSOR_MODE") {
		case "null":
		case "empty":
			empty := ""
			cursorPtr = &empty
		case "env":
			envCursor := os.Getenv("NATIVE_PROBE_CURSOR")
			cursorPtr = &envCursor
		default:
			cursorPtr = &cursor
		}
		payload, err := json.Marshal(&nativeProbeQuery{
			Database:                 "1",
			EpochID:                  methods.GenerateEpochID(),
			Format:                   "flatbuffer",
			LastAppliedCursor:        cursorPtr,
			NetworkEpochFailureCount: failureCount,
			SyncParams:               nativeProbeSyncParams(),
			Version:                  nativeProbeLSVersion,
		})
		if err != nil {
			return nil, "", err
		}
		dataTraceID := strconv.FormatUint(uint64(rand.Uint32()), 10)
		return marshalNativeProbeRequest(requestID, userID, dataTraceID, payload), dataTraceID, nil
	}
	s := dgw.NewSocket(dgw.SocketOptions{
		Log:      log,
		Facebook: true,
		HTTPStream: &dgw.HTTPStreamOptions{
			GetClient: c.http.GetHTTPClient,
			URL:       nativeProbeURL,
			GetHeaders: func() (http.Header, error) {
				return nativeProbeHeaders(session, identity, userID, traceID, regionHint), nil
			},
		},
		OnConnect: func(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
			initReq, dataTraceID, err := makeRequest(1, cursor, "0")
			if err != nil {
				return err
			}
			params, err := json.Marshal(map[string]string{
				"x-dgw-streamtraceid": dataTraceID + "_" + strconv.FormatInt(time.Now().UnixMilli(), 10),
			})
			if err != nil {
				return err
			}
			st, err := s.EstablishStream(ctx, dgw.StreamInit{
				Parameters:  params,
				InitPayload: initReq,
				LogName:     "native db 1 probe",
				FrameHandler: func(ctx context.Context, frame []byte) error {
					n := frames.Add(1)
					evt := log.Info().Int64("frame", n).Int("frame_bytes", len(frame))
					if resp, ok := parseNativeProbeResponse(frame); ok {
						p := resp.PayloadBytes()
						evt = evt.Uint16("request_id", resp.RequestId()).Int("payload_bytes", len(p)).
							Str("payload_head", hex.EncodeToString(p[:min(len(p), 8)]))
					}
					evt.Msg("Native probe frame")
					if dir := os.Getenv("NATIVE_PROBE_DUMP_DIR"); dir != "" {
						_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("frame-%d-%03d.bin", startedAt.Unix(), n)), frame, 0o600)
					}
					next := nativeProbeCursorRegex.Find(frame)
					if next == nil || string(next) == *lastCursor.Load() || followUps.Load() >= nativeProbeMaxFollowUps || os.Getenv("NATIVE_PROBE_NO_FOLLOWUP") == "1" {
						return nil
					}
					nextCursor := string(next)
					lastCursor.Store(&nextCursor)
					num := followUps.Add(1)
					go func() {
						req, _, err := makeRequest(uint16(num+1), nextCursor, "0")
						if err == nil {
							var st *dgw.PersistentStream
							for i := 0; i < 20 && st == nil; i++ {
								if st = stream.Load(); st == nil {
									time.Sleep(100 * time.Millisecond)
								}
							}
							if st != nil {
								err = st.SendData(ctx, req)
							} else {
								err = fmt.Errorf("stream not stored yet")
							}
						}
						log.Info().Err(err).Int64("follow_up", num).Str("cursor", nextCursor).Msg("Native probe follow-up request")
					}()
					return nil
				},
				OnClose: func(reason dgw.EndOfDataReason) {
					log.Warn().Int("reason", int(reason)).Int64("frames", frames.Load()).Msg("Native probe stream closed")
					fatalError(fmt.Errorf("native probe stream closed (reason %d)", reason))
				},
			})
			if err != nil {
				return err
			}
			stream.Store(st)
			log.Info().Str("cursor", cursor).Str("region_hint", regionHint).Msg("Native probe stream established")
			return nil
		},
	})
	log.Info().Str("app_id", identity.AppID).Msg("Starting native db 1 probe")
	go c.runNativeProbeBypass(ctx, session, identity, userID, regionHint)
	go func() {
		<-ctx.Done()
		s.Disconnect()
	}()
	err := s.Connect(ctx)
	if ctx.Err() != nil {
		return
	}
	log.Warn().Err(err).
		Bool("unauthorized", dgw.IsUnauthorized(err)).
		Int64("frames", frames.Load()).
		Dur("lifetime", time.Since(startedAt)).
		Msg("Native probe ended, not reconnecting")
}

func parseNativeProbeResponse(frame []byte) (resp *lightspeed.Response, ok bool) {
	defer func() {
		if recover() != nil {
			resp, ok = nil, false
		}
	}()
	if len(frame) < 8 {
		return nil, false
	}
	return lightspeed.GetRootAsResponse(frame, 0), true
}

func nativeProbeHeaders(session *types.NativeSession, identity nativeProbeIdentity, userID int64, traceID, regionHint string) http.Header {
	headers := http.Header{
		"Authorization":               {"OAuth " + session.AccessToken},
		"User-Agent":                  {identity.UserAgent},
		"Content-Type":                {"application/dgw-stream"},
		"X-Dgw-Authtype":              {"1:0"},
		"X-Dgw-Uuid":                  {strconv.FormatInt(userID, 10)},
		"X-Dgw-Appid":                 {identity.AppID},
		"X-Dgw-Appversion":            {identity.AppVersion},
		"X-Dgw-Deviceid":              {session.DeviceID.String()},
		"X-Dgw-Fdid":                  {session.FamilyDeviceID.String()},
		"X-Dgw-Version":               {"9"},
		"X-Dgw-Streamgrouptraceid":    {traceID},
		"X-Dgw-Loggingid":             {traceID},
		"X-Dgw-App-Stream-Group":      {"lightspeed"},
		"X-Fb-Friendly-Name":          {"StreamGroup:establishStream"},
		"X-Fb-Http-Engine":            {"Tigon/MNS/TCP"},
		"X-Fb-Request-Analytics-Tags": {`{"network_tags":{"product":"` + identity.AppID + `","purpose":"none","retry_attempt":"0"},"application_tags":"distribgw"}`},
		"X-Fb-Client-Ip":              {"True"},
		"X-Fb-Server-Cluster":         {"True"},
	}
	if regionHint != "" {
		headers.Set("X-Dgw-Regionhint", regionHint)
	}
	return headers
}

func marshalNativeProbeRequest(requestID uint16, userID int64, dataTraceID string, payload []byte) []byte {
	b := flatbuffers.NewBuilder(len(payload) + 64)
	body := b.CreateByteString(payload)
	traceID := b.CreateString(dataTraceID)
	lightspeed.RequestStart(b)
	lightspeed.RequestAddRequestId(b, requestID)
	lightspeed.RequestAddRequestType(b, 2)
	lightspeed.RequestAddPayload(b, body)
	lightspeed.RequestAddUserId(b, userID)
	lightspeed.RequestAddTransport(b, 3)
	lightspeed.RequestAddDataTraceId(b, traceID)
	b.Finish(lightspeed.RequestEnd(b))
	return b.FinishedBytes()
}

func logMailboxBump(ctx context.Context, echo bool) {
	zerolog.Ctx(ctx).Debug().Bool("echo", echo).Msg("Received mailbox sequence bump")
}

func (c *Client) runNativeProbeBypass(ctx context.Context, session *types.NativeSession, identity nativeProbeIdentity, userID int64, regionHint string) {
	log := c.Logger.With().Str("socket", "native_probe_bypass").Logger()
	ctx = log.WithContext(ctx)
	traceID := fmt.Sprintf("%d%d%d", rand.Uint32(), rand.Uint32(), rand.Uint32())
	var frames atomic.Int64
	startedAt := time.Now()
	s := dgw.NewSocket(dgw.SocketOptions{
		Log:      log,
		Facebook: true,
		HTTPStream: &dgw.HTTPStreamOptions{
			GetClient: c.http.GetHTTPClient,
			URL:       nativeProbeBypassURL,
			GetHeaders: func() (http.Header, error) {
				h := nativeProbeHeaders(session, identity, userID, traceID, regionHint)
				h.Set("X-Dgw-App-Stream-Group", "MqttBypass")
				return h, nil
			},
		},
		OnConnect: func(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
			sessionID := int64(rand.Uint32())
			appInfo, err := json.Marshal(map[string]any{
				"a":   identity.UserAgent,
				"aid": identity.AppID,
				"app_specific_info": map[string]string{
					"ls_fdid": session.FamilyDeviceID.String(),
					"ls_sv":   nativeProbeLSVersion,
				},
				"chat_on":    1,
				"cp":         33303,
				"ct":         "",
				"d":          session.DeviceID.String(),
				"dc":         regionHint,
				"ecp":        90,
				"fg":         1,
				"mqtt_sid":   sessionID,
				"no_auto_fg": 1,
				"pf":         "jz",
				"st":         nativeProbeTopics,
				"u":          userID,
			})
			if err != nil {
				return err
			}
			appInfoString := string(appInfo)
			payload, err := igthrift.Marshal(&mqttbypass.RequestPayload{
				ConnectRequest: &mqttbypass.ConnectRequest{
					SessionId:          sessionID,
					ClientCapabilities: 33303,
					UserAgent:          identity.UserAgent,
					DeviceId:           session.DeviceID.String(),
					FamilyDeviceId:     session.FamilyDeviceID.String(),
					Subscription:       &mqttbypass.SubscribeRequest{Topics: nativeProbeTopics},
					AppSpecificInfo:    &appInfoString,
				},
			})
			if err != nil {
				return err
			}
			params, err := json.Marshal(map[string]string{
				"x-dgw-loggingid":           traceID,
				"x-dgw-streamtraceid":       fmt.Sprintf("%d%d", rand.Uint32(), rand.Uint32()),
				"x-dgw-issampledfortracing": "0",
			})
			if err != nil {
				return err
			}
			_, err = s.EstablishStream(ctx, dgw.StreamInit{
				Parameters:  params,
				InitPayload: payload,
				LogName:     "native mqttbypass probe",
				FrameHandler: func(ctx context.Context, frame []byte) error {
					n := frames.Add(1)
					evt := log.Info().Int64("frame", n).Int("frame_bytes", len(frame))
					var resp mqttbypass.ResponsePayload
					if err := igthrift.Unmarshal(frame, &resp); err == nil {
						if pub := resp.GetPublishResponse(); pub != nil {
							evt = evt.Str("topic", pub.GetMqttTopic()).Int("payload_bytes", len(pub.GetPayload()))
						} else if e := resp.GetErrorResponse(); e != nil {
							evt = evt.Str("error_code", e.GetCode().String()).Str("error_message", e.GetMessage())
						}
					}
					evt.Msg("Native bypass probe frame")
					if dir := os.Getenv("NATIVE_PROBE_DUMP_DIR"); dir != "" {
						_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("bypass-%d-%03d.bin", startedAt.Unix(), n)), frame, 0o600)
					}
					return nil
				},
				OnClose: func(reason dgw.EndOfDataReason) {
					log.Warn().Int("reason", int(reason)).Int64("frames", frames.Load()).Msg("Native bypass probe stream closed")
					fatalError(fmt.Errorf("native bypass probe stream closed (reason %d)", reason))
				},
			})
			if err != nil {
				return err
			}
			log.Info().Msg("Native bypass probe stream established")
			return nil
		},
	})
	go func() {
		<-ctx.Done()
		s.Disconnect()
	}()
	err := s.Connect(ctx)
	if ctx.Err() != nil {
		return
	}
	log.Warn().Err(err).
		Bool("unauthorized", dgw.IsUnauthorized(err)).
		Int64("frames", frames.Load()).
		Dur("lifetime", time.Since(startedAt)).
		Msg("Native bypass probe ended, not reconnecting")
}

func nativeProbeSyncParams() *string {
	path := os.Getenv("NATIVE_PROBE_SYNC_PARAMS_FILE")
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	str := string(data)
	return &str
}
