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

	"github.com/rs/zerolog"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

const (
	nativeMailboxURL           = "https://gateway.facebook.com/lightspeed"
	nativeMailboxLSVersion     = "29333564316281648"
	nativeMailboxStepTimeout   = 30 * time.Second
	nativeMailboxMaxBackoff    = 5 * time.Minute
	nativeMailboxStableAfter   = 5 * time.Minute
	nativeMailboxPushWindow    = 3 * time.Second
	nativeMailboxTrackedPushes = 256
)

type nativeMailboxIdentity struct {
	AppID        string
	AppVersion   string
	UserAgent    string
	BloksVersion string
}

var (
	nativeMailboxAndroid = nativeMailboxIdentity{
		AppID:        useragent.MessengerLiteAndroidAppID,
		AppVersion:   useragent.MessengerLiteAndroidAppVersion,
		UserAgent:    useragent.MessengerLiteAndroidUserAgent,
		BloksVersion: bloks.BloksVersionAndroid,
	}
	nativeMailboxIOS = nativeMailboxIdentity{
		AppID:        useragent.MessengerLiteIOSAppID,
		AppVersion:   useragent.MessengerLiteIOSAppVersion,
		UserAgent:    useragent.MessengerLiteIOSUserAgent,
		BloksVersion: bloks.BloksVersionIOS,
	}
)

type nativeMailboxState struct {
	runLock    sync.Mutex
	activeLock sync.Mutex
	activeCtx  context.Context
	cursorLock sync.Mutex
	cursor     string
	sentinel   string
	held       bool
	holdGen    uint64
	requestID  atomic.Uint32
	pushLock   sync.Mutex
	pushes     map[int64]bool
}

func (s *nativeMailboxState) claim(ctx context.Context) bool {
	s.activeLock.Lock()
	defer s.activeLock.Unlock()
	if s.activeCtx != nil && s.activeCtx.Err() == nil {
		return false
	}
	s.activeCtx = ctx
	return true
}

func (s *nativeMailboxState) release(ctx context.Context) {
	s.activeLock.Lock()
	defer s.activeLock.Unlock()
	if s.activeCtx == ctx {
		s.activeCtx = nil
	}
}

func (s *nativeMailboxState) active() bool {
	s.activeLock.Lock()
	defer s.activeLock.Unlock()
	return s.activeCtx != nil && s.activeCtx.Err() == nil
}

func (s *nativeMailboxState) notePush(push *nativeMailboxPush) {
	s.pushLock.Lock()
	defer s.pushLock.Unlock()
	if s.pushes == nil {
		s.pushes = make(map[int64]bool)
	}
	for _, seq := range push.SequenceIDs {
		s.pushes[seq] = push.covered
		for old := range s.pushes {
			if old <= seq-nativeMailboxTrackedPushes {
				delete(s.pushes, old)
			}
		}
	}
}

func (s *nativeMailboxState) pushCovered(seq int64) (received, covered bool) {
	s.pushLock.Lock()
	defer s.pushLock.Unlock()
	nearest := int64(-1)
	for pushSeq, pushCovered := range s.pushes {
		if pushSeq >= seq && (nearest == -1 || pushSeq < nearest) {
			nearest, covered = pushSeq, pushCovered
		}
	}
	return nearest != -1, covered
}

func (s *nativeMailboxState) getCursor() (cursor, sentinel string) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	return s.cursor, s.sentinel
}

func (s *nativeMailboxState) setCursor(cursor, sentinel string) (*NativeMailboxCursorEvent, bool) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	changed := s.cursor != cursor || (sentinel != "" && s.sentinel != sentinel)
	s.cursor = cursor
	if sentinel != "" {
		s.sentinel = sentinel
	}
	return &NativeMailboxCursorEvent{Cursor: s.cursor, Sentinel: s.sentinel}, changed && !s.held
}

func (s *nativeMailboxState) holdCursor() {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	s.held = true
	s.holdGen++
}

func (s *nativeMailboxState) holdGeneration() uint64 {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	return s.holdGen
}

func (s *nativeMailboxState) cursorHeld() bool {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	return s.held
}

func (s *nativeMailboxState) releaseCursor(gen uint64) (*NativeMailboxCursorEvent, bool) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	if !s.held || s.holdGen != gen {
		return nil, false
	}
	s.held = false
	return &NativeMailboxCursorEvent{Cursor: s.cursor, Sentinel: s.sentinel}, true
}

type NativeMailboxCursorEvent struct {
	Cursor   string
	Sentinel string
}

func (c *Client) SetNativeMailboxCursor(cursor, sentinel string) {
	c.nativeMailbox.setCursor(cursor, sentinel)
}

func (conn *nativeMailboxConn) setCursor(ctx context.Context, cursor, sentinel string) {
	if evt, changed := conn.c.nativeMailbox.setCursor(cursor, sentinel); changed {
		conn.c.HandleEvent(ctx, evt)
	}
}

// nativeMailboxSyncParams are the database 1 sync params the native app sends to resnapshot its
// mailbox, captured from Messenger Android.
type nativeMailboxSyncParams struct {
	BloksVersion                            string                      `json:"bloks_version"`
	FullHeight                              int                         `json:"full_height"`
	FullWidth                               int                         `json:"full_width"`
	GIFMimeType                             string                      `json:"gif_mime_type"`
	GraphQLDocID                            string                      `json:"graphql_doc_id"`
	GraphQLVariables                        string                      `json:"graphql_variables"`
	IsDeltaMessageDeliveryProcessingEnabled bool                        `json:"is_delta_message_delivery_processing_enabled"`
	IsTotalMessageVisibilityEnabled         bool                        `json:"is_total_message_visibility_enabled"`
	IsUnifiedMessageQuery                   bool                        `json:"is_unified_message_query"`
	Locale                                  string                      `json:"locale"`
	MDCoreFeatures                          nativeMailboxMDCoreFeatures `json:"mdcore_features"`
	MISOTGroupFeatureAdminMessagesEnabled   bool                        `json:"mi_sot_group_feature_admin_messages_enabled"`
	PreviewHeight                           int                         `json:"preview_height"`
	PreviewWidth                            int                         `json:"preview_width"`
	Scale                                   float64                     `json:"scale"`
	SnapshotGraphQLClientDocID              *string                     `json:"snapshot_graphql_client_doc_id"`
	SnapshotGraphQLVariables                *string                     `json:"snapshot_graphql_variables"`
	StickerHeight                           int                         `json:"sticker_height"`
	StickerWidth                            int                         `json:"sticker_width"`
	XMABlobRolloutStatus                    int                         `json:"xma_blob_rollout_status"`
}

type nativeMailboxMDCoreFeatures struct {
	MDCoreVariant                  string `json:"mdcore_variant"`
	OnlySendSubscriptionCallback   bool   `json:"only_send_subscription_callback"`
	ResnapshotImmediately          bool   `json:"resnapshot_immediately"`
	ShouldSuppressMPSHandledDeltas bool   `json:"should_suppress_mps_handled_deltas"`
}

type nativeMailboxGraphQLVariables struct {
	EnableTPQDFFPayloads         bool `json:"enable_tpq_dff_payloads"`
	EnableNewMessagePayloads     bool `json:"enable_new_message_payloads"`
	EnableNewGroupThreadPayloads bool `json:"enable_new_group_thread_payloads"`
	EnableUnphasedDeltas         bool `json:"enable_unphased_deltas"`
	EnableFolderThreadLists      bool `json:"enable_folder_thread_lists"`
}

func (id nativeMailboxIdentity) resnapshotSyncParams() (string, error) {
	variables, err := json.Marshal(nativeMailboxGraphQLVariables{EnableTPQDFFPayloads: true})
	if err != nil {
		return "", err
	}
	params, err := json.Marshal(nativeMailboxSyncParams{
		BloksVersion:                    id.BloksVersion,
		FullHeight:                      2560,
		FullWidth:                       1600,
		GIFMimeType:                     "image/gif",
		GraphQLDocID:                    "26090498395391582247978222509",
		GraphQLVariables:                string(variables),
		IsTotalMessageVisibilityEnabled: true,
		IsUnifiedMessageQuery:           true,
		Locale:                          "en_US",
		MDCoreFeatures: nativeMailboxMDCoreFeatures{
			MDCoreVariant:                  "THREAD_SETTINGS_UI",
			ShouldSuppressMPSHandledDeltas: true,
		},
		PreviewHeight: 960,
		PreviewWidth:  720,
		Scale:         1.75,
		StickerHeight: 768,
		StickerWidth:  480,
	})
	return string(params), err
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
		traceID:    dgw.NewStreamGroupTraceID(),
	}
}

func (c *Client) runNativeMailbox(ctx context.Context) {
	conn := c.nativeMailboxConn()
	if conn == nil || !c.configs.MessengerOpenWrite || !c.nativeMailbox.claim(ctx) {
		return
	}
	defer c.nativeMailbox.release(ctx)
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
		OnConnect: func(connCtx context.Context, s *dgw.Socket, fatalError func(error)) error {
			go func() {
				covered, err := conn.subscribe(connCtx, s, fatalError)
				if err != nil && connCtx.Err() == nil {
					fatalError(err)
				} else if err == nil && !covered {
					c.scheduleMailboxResnapshot(ctx)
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
		if ctx.Err() != nil {
			return
		} else if dgw.IsUnauthorized(err) {
			log.Warn().Err(err).Msg("Native mailbox stream unauthorized, falling back to mailbox resnapshots")
			return
		}
		stable := time.Since(start) > nativeMailboxStableAfter
		if stable {
			backoff = 0
		}
		if !stable || errors.Is(err, dgw.ErrDrainFrame) {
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
	name    string
	stream  *dgw.PersistentStream
	first   chan []byte
	closed  chan struct{}
	once    sync.Once
	onClose func()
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
		InitPayload:  dgw.MarshalLightspeedRequest(requestID, conn.userID, "", payload),
		LogName:      "native mailbox " + step.name,
		FrameHandler: handler,
		OnClose: func(dgw.EndOfDataReason) {
			close(step.closed)
			if step.onClose != nil {
				step.onClose()
			}
		},
	})
	return err
}

func (conn *nativeMailboxConn) bootstrap(ctx context.Context, s *dgw.Socket) (cursor, sentinel string, covered bool, err error) {
	webCursor := conn.c.syncManager.GetCursor(1)
	if webCursor == "" {
		return "", "", false, errors.New("no mailbox cursor to bootstrap the native mailbox from")
	}
	sentinelStep := newNativeMailboxStep("sentinel")
	if err = conn.open(ctx, s, sentinelStep, webCursor, nil, nil); err != nil {
		return "", "", false, fmt.Errorf("failed to open native mailbox sentinel stream: %w", err)
	}
	payload, err := sentinelStep.wait(ctx)
	if err != nil {
		return "", "", false, err
	}
	sentinelStep.end(ctx)
	if sentinel, err = nativeMailboxNextCursor(payload); err != nil {
		return "", "", false, fmt.Errorf("native mailbox sentinel response: %w", err)
	}
	syncParams, err := conn.identity.resnapshotSyncParams()
	if err != nil {
		return "", "", false, fmt.Errorf("failed to build native mailbox sync params: %w", err)
	}
	resnapStep := newNativeMailboxStep("resnapshot")
	if err = conn.open(ctx, s, resnapStep, sentinel, &syncParams, nil); err != nil {
		return "", "", false, fmt.Errorf("failed to open native mailbox resnapshot stream: %w", err)
	}
	payload, err = resnapStep.wait(ctx)
	if err != nil {
		return "", "", false, err
	}
	resnapStep.end(ctx)
	push, err := conn.c.handleNativeMailboxPayload(ctx, payload)
	if err != nil {
		return "", "", false, fmt.Errorf("native mailbox resnapshot response: %w", err)
	} else if push.NextCursor == "" || push.NextCursor == sentinel {
		return "", "", false, errors.New("native mailbox resnapshot didn't return a new cursor")
	}
	return push.NextCursor, sentinel, push.covered, nil
}

func (conn *nativeMailboxConn) subscribe(ctx context.Context, s *dgw.Socket, fatalError func(error)) (covered bool, err error) {
	state := &conn.c.nativeMailbox
	cursor, sentinel := state.getCursor()
	covered = true
	if cursor == "" {
		cursor, sentinel, covered, err = conn.bootstrap(ctx, s)
		if err != nil {
			return false, err
		}
		conn.setCursor(ctx, cursor, sentinel)
	}
	var frames atomic.Int64
	liveStep := newNativeMailboxStep("live")
	liveStep.onClose = func() {
		if frames.Load() == 0 {
			conn.setCursor(ctx, "", "")
		}
		fatalError(errors.New("native mailbox live stream closed"))
	}
	runCtx := ctx
	err = conn.open(ctx, s, liveStep, cursor, nil, func(ctx context.Context, frame []byte) error {
		n := frames.Add(1)
		push, err := conn.c.handleNativeMailboxFrame(ctx, frame)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Int64("frame", n).Msg("Failed to handle native mailbox frame")
			conn.c.scheduleMailboxResnapshot(runCtx)
			return nil
		} else if push.dropped() && len(push.SequenceIDs) == 0 {
			conn.c.scheduleMailboxResnapshot(runCtx)
		}
		if push.NextCursor == "" {
			return nil
		} else if n == 1 && push.NextCursor == sentinel {
			conn.setCursor(ctx, "", "")
			fatalError(errors.New("native mailbox cursor was rejected"))
			return nil
		}
		conn.setCursor(ctx, push.NextCursor, "")
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("failed to open native mailbox live stream: %w", err)
	}
	zerolog.Ctx(ctx).Info().Msg("Native mailbox live stream opened")
	return covered, nil
}

func (conn *nativeMailboxConn) headers() http.Header {
	headers := (&dgw.NativeHeaders{
		Authorization:  "OAuth " + conn.session.AccessToken,
		AuthType:       "1:0",
		UserID:         strconv.FormatInt(conn.userID, 10),
		AppID:          conn.identity.AppID,
		AppVersion:     conn.identity.AppVersion,
		UserAgent:      conn.identity.UserAgent,
		DeviceID:       conn.session.DeviceID.String(),
		FamilyDeviceID: conn.session.FamilyDeviceID.String(),
		StreamGroup:    "lightspeed",
		TraceID:        conn.traceID,
		RegionHint:     conn.regionHint,
	}).Build()
	headers.Set("Content-Type", "application/dgw-stream")
	return headers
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
