package messagix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	flatbuffers "github.com/google/flatbuffers/go"
	"github.com/rs/zerolog"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

const (
	nativeMailboxURL          = "https://gateway.facebook.com/lightspeed"
	nativeMailboxLSVersion    = "29333564316281648"
	nativeMailboxStepTimeout  = 30 * time.Second
	nativeMailboxMaxBackoff   = 5 * time.Minute
	nativeMailboxStableAfter  = 5 * time.Minute
	nativeMailboxPushWindow   = 3 * time.Second
	nativeMailboxResnapParams = `{"bloks_version":"b8294ead91549c7c4c09ca35bbe02e6743aa5dc1c4a039cfac8c262df0f9f1d0","full_height":2560,"full_width":1600,"gif_mime_type":"image/gif","graphql_doc_id":"26090498395391582247978222509","graphql_variables":"{\"enable_tpq_dff_payloads\":true,\"enable_new_message_payloads\":false,\"enable_new_group_thread_payloads\":false,\"enable_unphased_deltas\":false,\"enable_folder_thread_lists\":false}","is_delta_message_delivery_processing_enabled":false,"is_total_message_visibility_enabled":true,"is_unified_message_query":true,"locale":"en_US","mdcore_features":{"mdcore_variant":"THREAD_SETTINGS_UI","only_send_subscription_callback":false,"resnapshot_immediately":false,"should_suppress_mps_handled_deltas":true},"mi_sot_group_feature_admin_messages_enabled":false,"preview_height":960,"preview_width":720,"scale":1.75,"snapshot_graphql_client_doc_id":null,"snapshot_graphql_variables":null,"sticker_height":768,"sticker_width":480,"xma_blob_rollout_status":0}`
)

type nativeMailboxIdentity struct {
	AppID      string
	AppVersion string
	UserAgent  string
}

var (
	nativeMailboxAndroid = nativeMailboxIdentity{
		AppID:      useragent.MessengerLiteAndroidAppID,
		AppVersion: useragent.MessengerLiteAndroidMajorVersion + ".0.0.54.96",
		UserAgent:  useragent.MessengerLiteAndroidUserAgent,
	}
	nativeMailboxIOS = nativeMailboxIdentity{
		AppID:      useragent.MessengerLiteIOSAppID,
		AppVersion: "586.0.0.32.108",
		UserAgent:  useragent.MessengerLiteIOSUserAgent,
	}
)

type nativeMailboxState struct {
	runLock    sync.Mutex
	cursorLock sync.Mutex
	cursor     string
	sentinel   string
	live       atomic.Bool
	requestID  atomic.Uint32
	bumpSeen   atomic.Bool
	bump       chan struct{}
	lastPush   atomic.Int64
	lastGap    atomic.Int64
}

func (s *nativeMailboxState) noteSequenceBump() {
	s.bumpSeen.Store(true)
	select {
	case s.bump <- struct{}{}:
	default:
	}
}

func (s *nativeMailboxState) notePush(covered bool) {
	now := time.Now().UnixNano()
	s.lastPush.Store(now)
	if !covered {
		s.lastGap.Store(now)
	}
}

func (s *nativeMailboxState) gapSince(since time.Time) string {
	if s.lastPush.Load() < since.UnixNano() {
		return "no native mailbox push"
	} else if s.lastGap.Load() >= since.UnixNano() {
		return "native mailbox push not covered"
	}
	return ""
}

func (s *nativeMailboxState) getCursor() (cursor, sentinel string) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	return s.cursor, s.sentinel
}

func (s *nativeMailboxState) setCursor(cursor, sentinel string) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	s.cursor = cursor
	if sentinel != "" {
		s.sentinel = sentinel
	}
}

type nativeMailboxQuery struct {
	Database                 string  `json:"database"`
	EpochID                  int64   `json:"epoch_id"`
	Format                   string  `json:"format"`
	LastAppliedCursor        string  `json:"last_applied_cursor"`
	NetworkEpochFailureCount string  `json:"network_epoch_failure_count"`
	SyncParams               *string `json:"sync_params,omitempty"`
	Version                  string  `json:"version"`
}

type nativeMailboxConn struct {
	c          *Client
	session    *types.NativeSession
	identity   nativeMailboxIdentity
	userID     int64
	regionHint string
	traceID    string
}

func (c *Client) nativeMailboxConn() *nativeMailboxConn {
	if !c.nativeMailboxEnabled || c.MessengerLite == nil {
		return nil
	}
	var identity nativeMailboxIdentity
	switch c.Platform {
	case types.MessengerLiteAndroid:
		identity = nativeMailboxAndroid
	case types.MessengerLiteIOS:
		identity = nativeMailboxIOS
	default:
		return nil
	}
	session := c.MessengerLite.GetNativeSession()
	if session == nil || session.AccessToken == "" {
		return nil
	}
	userID, err := strconv.ParseInt(c.socket.UserID, 10, 64)
	if err != nil || userID == 0 {
		return nil
	}
	return &nativeMailboxConn{
		c:          c,
		session:    session,
		identity:   identity,
		userID:     userID,
		regionHint: c.configs.BrowserConfigTable.MessengerWebRegion.Region,
		traceID:    fmt.Sprintf("%d%d%d", rand.Uint32(), rand.Uint32(), rand.Uint32()),
	}
}

func (c *Client) nativeMailboxLive() bool {
	return c.nativeMailbox.live.Load()
}

func (c *Client) runNativeMailbox(ctx context.Context) {
	conn := c.nativeMailboxConn()
	if conn == nil {
		return
	} else if !c.configs.MessengerOpenWrite && !c.nativeMailbox.bumpSeen.Load() {
		select {
		case <-c.nativeMailbox.bump:
		case <-ctx.Done():
			return
		}
	}
	c.nativeMailbox.runLock.Lock()
	defer c.nativeMailbox.runLock.Unlock()
	if ctx.Err() != nil {
		return
	}
	log := c.Logger.With().Str("socket", "native_mailbox").Logger()
	ctx = log.WithContext(ctx)
	s := dgw.NewSocket(dgw.SocketOptions{
		Log:      log,
		Facebook: true,
		HTTPStream: &dgw.HTTPStreamOptions{
			GetClient: c.http.GetHTTPClient,
			URL:       nativeMailboxURL,
			GetHeaders: func() (http.Header, error) {
				return conn.headers(), nil
			},
		},
		OnConnect: func(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
			go func() {
				if err := conn.subscribe(ctx, s, fatalError); err != nil && ctx.Err() == nil {
					fatalError(err)
				}
			}()
			return nil
		},
	})
	stopDisconnect := context.AfterFunc(ctx, s.Disconnect)
	defer stopDisconnect()
	log.Info().Str("app_id", conn.identity.AppID).Msg("Starting native mailbox stream")
	var backoff time.Duration
	for {
		start := time.Now()
		err := s.Connect(ctx)
		c.nativeMailbox.live.Store(false)
		if ctx.Err() != nil {
			return
		} else if dgw.IsUnauthorized(err) {
			log.Warn().Err(err).Msg("Native mailbox stream unauthorized, falling back to mailbox resnapshots")
			return
		}
		if time.Since(start) > nativeMailboxStableAfter {
			backoff = 0
		} else {
			backoff = min(max(backoff*2, 5*time.Second), nativeMailboxMaxBackoff)
		}
		log.Warn().Err(err).Dur("reconnect_in", backoff).Msg("Native mailbox stream disconnected")
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
	}
}

type nativeMailboxStep struct {
	name   string
	stream *dgw.PersistentStream
	first  chan []byte
	closed chan struct{}
	once   sync.Once
}

func newNativeMailboxStep(name string) *nativeMailboxStep {
	return &nativeMailboxStep{name: name, first: make(chan []byte, 1), closed: make(chan struct{})}
}

func (step *nativeMailboxStep) wait(ctx context.Context) ([]byte, error) {
	select {
	case payload := <-step.first:
		return payload, nil
	case <-step.closed:
		return nil, fmt.Errorf("native mailbox %s stream closed before responding", step.name)
	case <-time.After(nativeMailboxStepTimeout):
		return nil, fmt.Errorf("native mailbox %s stream didn't respond in time", step.name)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (step *nativeMailboxStep) end(ctx context.Context) {
	if err := step.stream.EndData(ctx); err != nil && !errors.Is(err, dgw.ErrAlreadyClosed) {
		zerolog.Ctx(ctx).Debug().Err(err).Str("step", step.name).Msg("Failed to end native mailbox stream")
	}
}

func (conn *nativeMailboxConn) open(ctx context.Context, s *dgw.Socket, step *nativeMailboxStep, cursor string, syncParams *string, handler dgw.FrameHandler) error {
	payload, err := json.Marshal(&nativeMailboxQuery{
		Database:                 "1",
		EpochID:                  methods.GenerateEpochID(),
		Format:                   "flatbuffer",
		LastAppliedCursor:        cursor,
		NetworkEpochFailureCount: "1",
		SyncParams:               syncParams,
		Version:                  nativeMailboxLSVersion,
	})
	if err != nil {
		return err
	}
	params, err := json.Marshal(map[string]string{
		"x-dgw-streamtraceid": strconv.FormatUint(uint64(rand.Uint32()), 10) + "_" + strconv.FormatInt(time.Now().UnixMilli(), 10),
	})
	if err != nil {
		return err
	}
	if handler == nil {
		handler = func(ctx context.Context, frame []byte) error {
			if resp, ok := parseNativeMailboxResponse(frame); ok {
				step.once.Do(func() { step.first <- resp.PayloadBytes() })
			}
			return nil
		}
	}
	requestID := uint16(conn.c.nativeMailbox.requestID.Add(1)%65535 + 1)
	step.stream, err = s.EstablishStream(ctx, dgw.StreamInit{
		Parameters:   params,
		InitPayload:  marshalNativeMailboxRequest(requestID, conn.userID, payload),
		LogName:      "native mailbox " + step.name,
		FrameHandler: handler,
		OnClose: func(dgw.EndOfDataReason) {
			close(step.closed)
		},
	})
	return err
}

func (conn *nativeMailboxConn) bootstrap(ctx context.Context, s *dgw.Socket) (cursor, sentinel string, err error) {
	webCursor := conn.c.syncManager.GetCursor(1)
	if webCursor == "" {
		return "", "", errors.New("no mailbox cursor to bootstrap the native mailbox from")
	}
	sentinelStep := newNativeMailboxStep("sentinel")
	if err = conn.open(ctx, s, sentinelStep, webCursor, nil, nil); err != nil {
		return "", "", fmt.Errorf("failed to open native mailbox sentinel stream: %w", err)
	}
	payload, err := sentinelStep.wait(ctx)
	if err != nil {
		return "", "", err
	}
	sentinelStep.end(ctx)
	if sentinel, err = nativeMailboxNextCursor(payload); err != nil {
		return "", "", fmt.Errorf("native mailbox sentinel response: %w", err)
	}
	syncParams := nativeMailboxResnapParams
	resnapStep := newNativeMailboxStep("resnapshot")
	if err = conn.open(ctx, s, resnapStep, sentinel, &syncParams, nil); err != nil {
		return "", "", fmt.Errorf("failed to open native mailbox resnapshot stream: %w", err)
	}
	payload, err = resnapStep.wait(ctx)
	if err != nil {
		return "", "", err
	}
	resnapStep.end(ctx)
	var covered bool
	if cursor, covered, err = conn.c.handleNativeMailboxPayload(ctx, payload); err != nil {
		return "", "", fmt.Errorf("native mailbox resnapshot response: %w", err)
	} else if cursor == "" || cursor == sentinel {
		return "", "", errors.New("native mailbox resnapshot didn't return a new cursor")
	} else if !covered {
		conn.c.scheduleMailboxResnapshot(ctx)
	}
	return cursor, sentinel, nil
}

func (conn *nativeMailboxConn) subscribe(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
	state := &conn.c.nativeMailbox
	cursor, sentinel := state.getCursor()
	if cursor == "" {
		var err error
		cursor, sentinel, err = conn.bootstrap(ctx, s)
		if err != nil {
			return err
		}
		state.setCursor(cursor, sentinel)
	}
	var frames atomic.Int64
	liveStep := newNativeMailboxStep("live")
	err := conn.open(ctx, s, liveStep, cursor, nil, func(ctx context.Context, frame []byte) error {
		n := frames.Add(1)
		next, covered, err := conn.c.handleNativeMailboxFrame(ctx, frame)
		if err != nil {
			state.notePush(false)
			zerolog.Ctx(ctx).Warn().Err(err).Int64("frame", n).Msg("Failed to handle native mailbox frame")
			return nil
		}
		if next == "" {
			return nil
		}
		state.notePush(covered)
		if n == 1 && next == sentinel {
			state.setCursor("", "")
			fatalError(errors.New("native mailbox cursor was rejected"))
			return nil
		}
		state.setCursor(next, "")
		state.live.Store(true)
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to open native mailbox live stream: %w", err)
	}
	zerolog.Ctx(ctx).Info().Msg("Native mailbox live stream opened")
	return nil
}

func (conn *nativeMailboxConn) headers() http.Header {
	headers := http.Header{
		"Authorization":               {"OAuth " + conn.session.AccessToken},
		"User-Agent":                  {conn.identity.UserAgent},
		"Content-Type":                {"application/dgw-stream"},
		"X-Dgw-Authtype":              {"1:0"},
		"X-Dgw-Uuid":                  {strconv.FormatInt(conn.userID, 10)},
		"X-Dgw-Appid":                 {conn.identity.AppID},
		"X-Dgw-Appversion":            {conn.identity.AppVersion},
		"X-Dgw-Deviceid":              {conn.session.DeviceID.String()},
		"X-Dgw-Fdid":                  {conn.session.FamilyDeviceID.String()},
		"X-Dgw-Version":               {"9"},
		"X-Dgw-Streamgrouptraceid":    {conn.traceID},
		"X-Dgw-Loggingid":             {conn.traceID},
		"X-Dgw-App-Stream-Group":      {"lightspeed"},
		"X-Fb-Friendly-Name":          {"StreamGroup:establishStream"},
		"X-Fb-Http-Engine":            {"Tigon/MNS/TCP"},
		"X-Fb-Request-Analytics-Tags": {`{"network_tags":{"product":"` + conn.identity.AppID + `","purpose":"none","retry_attempt":"0"},"application_tags":"distribgw"}`},
		"X-Fb-Client-Ip":              {"True"},
		"X-Fb-Server-Cluster":         {"True"},
	}
	if conn.regionHint != "" {
		headers.Set("X-Dgw-Regionhint", conn.regionHint)
	}
	return headers
}

func marshalNativeMailboxRequest(requestID uint16, userID int64, payload []byte) []byte {
	b := flatbuffers.NewBuilder(len(payload) + 64)
	body := b.CreateByteString(payload)
	lightspeed.RequestStart(b)
	lightspeed.RequestAddRequestId(b, requestID)
	lightspeed.RequestAddRequestType(b, 2)
	lightspeed.RequestAddPayload(b, body)
	lightspeed.RequestAddUserId(b, userID)
	lightspeed.RequestAddTransport(b, 3)
	b.Finish(lightspeed.RequestEnd(b))
	return b.FinishedBytes()
}

func parseNativeMailboxResponse(frame []byte) (resp *lightspeed.Response, ok bool) {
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
