package messagix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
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
	nativeMailboxSyncGroup     = 1
)

type nativeMailboxIdentity struct {
	AppID        string
	AppVersion   string
	OSVersion    string
	UserAgent    string
	BloksVersion string
}

var (
	nativeMailboxAndroid = nativeMailboxIdentity{
		AppID:        useragent.MessengerLiteAndroidAppID,
		AppVersion:   useragent.MessengerLiteAndroidAppVersion,
		OSVersion:    useragent.MessengerLiteAndroidOSVersion,
		UserAgent:    useragent.MessengerLiteAndroidUserAgent,
		BloksVersion: bloks.BloksVersionAndroid,
	}
	nativeMailboxIOS = nativeMailboxIdentity{
		AppID:        useragent.MessengerLiteIOSAppID,
		AppVersion:   useragent.MessengerLiteIOSAppVersion,
		UserAgent:    useragent.MessengerLiteIOSUserAgent,
		BloksVersion: bloks.BloksVersionIOS,
	}
	nativeMailboxExtraSyncGroups = []int64{2, 95, 104}
)

type nativeTaskConn struct {
	socket *dgw.Socket
	userID int64
}

type nativeMailboxState struct {
	runLock        sync.Mutex
	activeLock     sync.Mutex
	activeCtx      context.Context
	taskConn       atomic.Pointer[nativeTaskConn]
	cursorLock     sync.Mutex
	cursorEmitLock sync.Mutex
	cursors        map[int64]string
	sentinel       string
	regionHint     string
	regionDirty    bool
	requestID      atomic.Uint32
	pushLock       sync.Mutex
	pushes         map[int64]bool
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

func (s *nativeMailboxState) getGroupCursor(db int64) (cursor, sentinel string) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	if db == nativeMailboxSyncGroup {
		sentinel = s.sentinel
	}
	return s.cursors[db], sentinel
}

func (s *nativeMailboxState) cursorEventLocked() *NativeMailboxCursorEvent {
	return &NativeMailboxCursorEvent{
		Cursor:     s.cursors[nativeMailboxSyncGroup],
		Sentinel:   s.sentinel,
		Cursors:    maps.Clone(s.cursors),
		RegionHint: s.regionHint,
	}
}

func (s *nativeMailboxState) setGroupCursor(db int64, cursor, sentinel string) (*NativeMailboxCursorEvent, bool) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	if s.cursors == nil {
		s.cursors = make(map[int64]string)
	}
	prev := s.cursors[db]
	changed := prev != cursor || s.regionDirty
	if cursor == "" {
		delete(s.cursors, db)
	} else {
		s.cursors[db] = cursor
	}
	if db == nativeMailboxSyncGroup {
		if s.sentinel != sentinel {
			changed = true
		}
		s.sentinel = sentinel
	}
	if !changed {
		return nil, false
	}
	s.regionDirty = false
	return s.cursorEventLocked(), true
}

func (s *nativeMailboxState) getRegionHint() string {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	return s.regionHint
}

func (s *nativeMailboxState) setRegionHint(regionHint string) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	if regionHint == "" || regionHint == "NONE" || s.regionHint == regionHint {
		return
	}
	s.regionHint = regionHint
	s.regionDirty = true
}

func (s *nativeMailboxState) setState(cursors map[int64]string, cursor, sentinel, regionHint string) {
	s.cursorLock.Lock()
	defer s.cursorLock.Unlock()
	s.cursors = maps.Clone(cursors)
	if s.cursors == nil {
		s.cursors = make(map[int64]string)
	}
	if cursor != "" && s.cursors[nativeMailboxSyncGroup] == "" {
		s.cursors[nativeMailboxSyncGroup] = cursor
	}
	s.sentinel = sentinel
	if regionHint != "" && regionHint != "NONE" {
		s.regionHint = regionHint
	}
	s.regionDirty = false
}

type NativeMailboxCursorEvent struct {
	Cursor     string
	Sentinel   string
	Cursors    map[int64]string
	RegionHint string
}

func (c *Client) SetNativeMailboxState(cursors map[int64]string, cursor, sentinel, regionHint string) {
	c.nativeMailbox.setState(cursors, cursor, sentinel, regionHint)
}

func (conn *nativeMailboxConn) setGroupCursor(ctx context.Context, db int64, cursor, sentinel string) {
	conn.c.nativeMailbox.cursorEmitLock.Lock()
	defer conn.c.nativeMailbox.cursorEmitLock.Unlock()
	if evt, changed := conn.c.nativeMailbox.setGroupCursor(db, cursor, sentinel); changed {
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

type nativeContactSyncParams struct {
	ProfileLargeWidth int `json:"profile_large_width"`
	ProfileWidth      int `json:"profile_width"`
}

type nativeE2EESyncParams struct {
	GraphQLDocID                            string                      `json:"graphql_doc_id"`
	GraphQLVariables                        string                      `json:"graphql_variables"`
	IsDeltaMessageDeliveryProcessingEnabled bool                        `json:"is_delta_message_delivery_processing_enabled"`
	IsTotalMessageVisibilityEnabled         bool                        `json:"is_total_message_visibility_enabled"`
	IsUnifiedMessageQuery                   bool                        `json:"is_unified_message_query"`
	MDCoreFeatures                          nativeMailboxMDCoreFeatures `json:"mdcore_features"`
	MISOTGroupFeatureAdminMessagesEnabled   bool                        `json:"mi_sot_group_feature_admin_messages_enabled"`
	SnapshotGraphQLClientDocID              *string                     `json:"snapshot_graphql_client_doc_id"`
	SnapshotGraphQLVariables                *string                     `json:"snapshot_graphql_variables"`
	SyncEnabled                             bool                        `json:"sync_enabled"`
}

type nativeCommunitySyncParams struct {
	FullHeight                 int                         `json:"full_height"`
	FullWidth                  int                         `json:"full_width"`
	GIFMimeType                string                      `json:"gif_mime_type"`
	GraphQLDocID               string                      `json:"graphql_doc_id"`
	GraphQLVariables           string                      `json:"graphql_variables"`
	Locale                     string                      `json:"locale"`
	MDCoreFeatures             nativeMailboxMDCoreFeatures `json:"mdcore_features"`
	PreviewHeight              int                         `json:"preview_height"`
	PreviewWidth               int                         `json:"preview_width"`
	Scale                      float64                     `json:"scale"`
	SnapshotGraphQLClientDocID *string                     `json:"snapshot_graphql_client_doc_id"`
	SnapshotGraphQLVariables   *string                     `json:"snapshot_graphql_variables"`
	StickerHeight              int                         `json:"sticker_height"`
	StickerWidth               int                         `json:"sticker_width"`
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

const nativeMailboxGraphQLDocID = "26090498395391582247978222509"

func (id nativeMailboxIdentity) syncParams(db int64) (string, error) {
	if db == 2 {
		params, err := json.Marshal(nativeContactSyncParams{
			ProfileLargeWidth: 160,
			ProfileWidth:      100,
		})
		return string(params), err
	}
	variables, err := json.Marshal(nativeMailboxGraphQLVariables{EnableTPQDFFPayloads: true})
	if err != nil {
		return "", err
	}
	mdcore := nativeMailboxMDCoreFeatures{
		MDCoreVariant:                  "THREAD_SETTINGS_UI",
		ShouldSuppressMPSHandledDeltas: true,
	}
	var raw any
	switch db {
	case 1:
		raw = nativeMailboxSyncParams{
			BloksVersion:                    id.BloksVersion,
			FullHeight:                      2560,
			FullWidth:                       1600,
			GIFMimeType:                     "image/gif",
			GraphQLDocID:                    nativeMailboxGraphQLDocID,
			GraphQLVariables:                string(variables),
			IsTotalMessageVisibilityEnabled: true,
			IsUnifiedMessageQuery:           true,
			Locale:                          "en_US",
			MDCoreFeatures:                  mdcore,
			PreviewHeight:                   960,
			PreviewWidth:                    720,
			Scale:                           1.75,
			StickerHeight:                   768,
			StickerWidth:                    480,
		}
	case 95:
		raw = nativeE2EESyncParams{
			GraphQLDocID:                    nativeMailboxGraphQLDocID,
			GraphQLVariables:                string(variables),
			IsTotalMessageVisibilityEnabled: true,
			IsUnifiedMessageQuery:           true,
			MDCoreFeatures:                  mdcore,
			SyncEnabled:                     true,
		}
	case 104:
		raw = nativeCommunitySyncParams{
			FullHeight:       2560,
			FullWidth:        1600,
			GIFMimeType:      "image/gif",
			GraphQLDocID:     nativeMailboxGraphQLDocID,
			GraphQLVariables: string(variables),
			Locale:           "en_US",
			MDCoreFeatures:   mdcore,
			PreviewHeight:    960,
			PreviewWidth:     720,
			Scale:            1.75,
			StickerHeight:    768,
			StickerWidth:     480,
		}
	default:
		return "", fmt.Errorf("unsupported native sync group %d", db)
	}
	params, err := json.Marshal(raw)
	return string(params), err
}

type nativeMailboxQuery struct {
	Database                 string  `json:"database"`
	EpochID                  int64   `json:"epoch_id"`
	Format                   string  `json:"format"`
	LastAppliedCursor        *string `json:"last_applied_cursor,omitempty"`
	NetworkEpochFailureCount string  `json:"network_epoch_failure_count"`
	SyncParams               *string `json:"sync_params,omitempty"`
	Version                  string  `json:"version"`
}

type nativeMailboxConn struct {
	c        *Client
	session  *types.NativeSession
	identity nativeMailboxIdentity
	userID   int64
	traceID  string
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
	var userID int64
	if c.socket != nil {
		userID, _ = strconv.ParseInt(c.socket.UserID, 10, 64)
	}
	if userID == 0 && c.cookies != nil {
		userID = c.cookies.GetUserID()
	}
	if userID == 0 {
		return nil
	}
	if c.nativeMailbox.getRegionHint() == "" && c.configs != nil {
		c.nativeMailbox.setRegionHint(c.configs.BrowserConfigTable.MessengerWebRegion.Region)
	}
	return &nativeMailboxConn{
		c:        c,
		session:  session,
		identity: identity,
		userID:   userID,
		traceID:  dgw.NewStreamGroupTraceID(),
	}
}

func (c *Client) newNativeMailboxSocket(log zerolog.Logger, conn *nativeMailboxConn, getClient func() *http.Client, onSub func(subCtx context.Context, s *dgw.Socket, failConn func(error)) error) (*dgw.Socket, func()) {
	var subCancelLock sync.Mutex
	var cancelSub context.CancelFunc
	cancelPrevSub := func() {
		subCancelLock.Lock()
		if cancelSub != nil {
			cancelSub()
			cancelSub = nil
		}
		subCancelLock.Unlock()
	}
	s := dgw.NewSocket(dgw.SocketOptions{
		Log:      log,
		Facebook: true,
		HTTPStream: &dgw.HTTPStreamOptions{
			GetClient: getClient,
			URL:       nativeMailboxURL,
			GetHeaders: func() (http.Header, error) {
				return conn.headers(), nil
			},
		},
		OnConnect: func(connCtx context.Context, s *dgw.Socket, fatalError func(error)) error {
			cancelPrevSub()
			subCtx, subCancel := context.WithCancel(connCtx)
			subCancelLock.Lock()
			cancelSub = subCancel
			subCancelLock.Unlock()
			tc := &nativeTaskConn{socket: s, userID: conn.userID}
			c.nativeMailbox.taskConn.Store(tc)
			failConn := func(err error) {
				c.nativeMailbox.taskConn.CompareAndSwap(tc, nil)
				subCancel()
				fatalError(err)
			}
			if err := onSub(subCtx, s, failConn); err != nil {
				c.nativeMailbox.taskConn.CompareAndSwap(tc, nil)
				subCancel()
				return err
			}
			return nil
		},
	})
	return s, cancelPrevSub
}

func (c *Client) connectNative(ctx context.Context) error {
	conn := c.nativeMailboxConn()
	if conn == nil {
		return fmt.Errorf("messagix-client: native session not configured")
	}
	ctx, cancel := context.WithCancel(ctx)
	if oldCancel := c.stopCurrentConnections.Swap(&cancel); oldCancel != nil {
		(*oldCancel)()
	}
	c.stopMailboxResnapshotIfCurrent(&cancel)
	c.connectionLoopStopped.Clear()
	go func() {
		defer func() {
			cancel()
			if c.stopCurrentConnections.Load() == &cancel {
				c.connectionLoopStopped.Set()
			}
		}()
		if !c.nativeMailbox.claim(ctx) {
			return
		}
		defer c.nativeMailbox.release(ctx)
		c.nativeMailbox.runLock.Lock()
		defer c.nativeMailbox.runLock.Unlock()
		if ctx.Err() != nil {
			return
		}
		log := c.Logger.With().Str("socket", "native_mailbox").Logger()
		runCtx := log.WithContext(ctx)
		s, cancelPrevSub := c.newNativeMailboxSocket(log, conn, c.http.GetNativeHTTPClient, func(subCtx context.Context, s *dgw.Socket, failConn func(error)) error {
			if _, err := conn.subscribe(subCtx, s, failConn); err != nil {
				return err
			}
			c.canSendMessages.Set()
			if c.socketWasSynced.Swap(true) {
				c.HandleEvent(runCtx, &ReconnectedEvent{})
			} else {
				c.HandleEvent(runCtx, &ConnectedEvent{})
			}
			c.socketWasConnected.Store(true)
			return nil
		})
		defer cancelPrevSub()
		defer c.nativeMailbox.taskConn.Store(nil)
		c.nativeSocket.Store(s)
		defer c.nativeSocket.CompareAndSwap(s, nil)
		log.Info().Str("app_id", conn.identity.AppID).Msg("Starting native mailbox connection")
		connectionAttempts := 1
		var reconnectIn time.Duration
		for {
			if runCtx.Err() != nil {
				return
			}
			c.canSendMessages.Clear()
			connectStart := time.Now()
			err := s.Connect(runCtx)
			c.nativeMailbox.taskConn.Store(nil)
			c.canSendMessages.Clear()
			cancelPrevSub()
			if runCtx.Err() != nil {
				return
			}
			if dgw.IsUnauthorized(err) {
				log.Err(err).Msg("Native mailbox stream unauthorized, exiting")
				c.HandleEvent(runCtx, &PermanentErrorEvent{Err: err})
				return
			}
			c.HandleEvent(runCtx, &TransientDisconnectEvent{Err: err, ConnectionAttempts: connectionAttempts})
			if time.Since(connectStart) > 2*time.Minute && c.socketWasConnected.Load() && !errors.Is(err, dgw.ErrDrainFrame) {
				reconnectIn = 0
				connectionAttempts = 0
			} else {
				if reconnectIn == 0 {
					reconnectIn = 5 * time.Second
				} else {
					reconnectIn *= 2
				}
				connectionAttempts++
				if reconnectIn > MaxConnectBackoff {
					reconnectIn = MaxConnectBackoff
				}
			}
			if err != nil {
				logLevel := zerolog.ErrorLevel
				if reconnectIn == 0 || errors.Is(err, dgw.ErrDrainFrame) {
					logLevel = zerolog.WarnLevel
				}
				log.WithLevel(logLevel).Err(err).Dur("reconnect_in", reconnectIn).Msg("Native mailbox stream disconnected, reconnecting")
			} else {
				log.Warn().Dur("reconnect_in", reconnectIn).Msg("Native mailbox stream closed without error, reconnecting")
			}
			select {
			case <-time.After(reconnectIn):
			case <-runCtx.Done():
				return
			}
			c.http.UpdateProxy(runCtx, "reconnect")
		}
	}()
	return nil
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
	s, cancelPrevSub := c.newNativeMailboxSocket(log, conn, c.http.GetHTTPClient, func(subCtx context.Context, s *dgw.Socket, failConn func(error)) error {
		go func() {
			covered, err := conn.subscribe(subCtx, s, failConn)
			if err != nil && subCtx.Err() == nil {
				failConn(err)
			} else if err == nil && !covered {
				c.scheduleMailboxResnapshot(ctx)
			}
		}()
		return nil
	})
	defer cancelPrevSub()
	defer c.nativeMailbox.taskConn.Store(nil)
	stopDisconnect := context.AfterFunc(ctx, s.Disconnect)
	defer stopDisconnect()
	log.Info().Str("app_id", conn.identity.AppID).Msg("Starting native mailbox stream")
	var backoff time.Duration
	for {
		start := time.Now()
		err := s.Connect(ctx)
		c.nativeMailbox.taskConn.Store(nil)
		cancelPrevSub()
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
	name      string
	stream    *dgw.PersistentStream
	first     chan []byte
	ready     chan struct{}
	closed    chan struct{}
	once      sync.Once
	closeOnce sync.Once
	onClose   func()
}

func newNativeMailboxStep(name string) *nativeMailboxStep {
	return &nativeMailboxStep{
		name:   name,
		first:  make(chan []byte, 1),
		ready:  make(chan struct{}),
		closed: make(chan struct{}),
	}
}

func (step *nativeMailboxStep) markClosed() {
	step.closeOnce.Do(func() { close(step.closed) })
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
	if step.stream == nil {
		return
	}
	if err := step.stream.EndData(ctx); err != nil && !errors.Is(err, dgw.ErrAlreadyClosed) {
		zerolog.Ctx(ctx).Debug().Err(err).Str("step", step.name).Msg("Failed to end native mailbox stream")
	}
}

func (conn *nativeMailboxConn) buildRequest(requestType uint16, db int64, cursor, syncParams *string) ([]byte, error) {
	payload, err := json.Marshal(&nativeMailboxQuery{
		Database:                 strconv.FormatInt(db, 10),
		EpochID:                  methods.GenerateEpochID(),
		Format:                   "flatbuffer",
		LastAppliedCursor:        cursor,
		NetworkEpochFailureCount: "1",
		SyncParams:               syncParams,
		Version:                  nativeMailboxLSVersion,
	})
	if err != nil {
		return nil, err
	}
	requestID := uint16(conn.c.nativeMailbox.requestID.Add(1)%65535 + 1)
	return dgw.MarshalLightspeedRequest(requestID, requestType, conn.userID, "", payload), nil
}

func (conn *nativeMailboxConn) open(ctx context.Context, s *dgw.Socket, step *nativeMailboxStep, requestType uint16, db int64, cursor, syncParams *string, handler dgw.FrameHandler) error {
	initPayload, err := conn.buildRequest(requestType, db, cursor, syncParams)
	if err != nil {
		step.markClosed()
		return err
	}
	params, err := json.Marshal(map[string]string{
		"x-dgw-streamtraceid": strconv.FormatUint(uint64(rand.Uint32()), 10) + "_" + strconv.FormatInt(time.Now().UnixMilli(), 10),
	})
	if err != nil {
		step.markClosed()
		return err
	}
	if handler == nil {
		handler = func(ctx context.Context, frame []byte) error {
			if payload, ok := parseNativeMailboxPayload(frame); ok {
				step.once.Do(func() { step.first <- payload })
			}
			return nil
		}
	}
	stream, err := s.EstablishStream(ctx, dgw.StreamInit{
		Parameters:   params,
		InitPayload:  initPayload,
		LogName:      "native mailbox " + step.name,
		FrameHandler: handler,
		OnClose: func(dgw.EndOfDataReason) {
			step.markClosed()
			if step.onClose != nil {
				step.onClose()
			}
		},
	})
	if err != nil {
		step.markClosed()
		return err
	}
	step.stream = stream
	close(step.ready)
	return nil
}

func (conn *nativeMailboxConn) sendDelta(ctx context.Context, step *nativeMailboxStep, db int64, cursor string) error {
	select {
	case <-step.ready:
	case <-step.closed:
		return dgw.ErrAlreadyClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	req, err := conn.buildRequest(dgw.LightspeedRequestTypeSyncDelta, db, &cursor, nil)
	if err != nil {
		return err
	}
	return step.stream.SendData(ctx, req)
}

func (conn *nativeMailboxConn) bootstrapGroup(ctx context.Context, s *dgw.Socket, db int64) (cursor string, covered, hasThreadRange bool, err error) {
	syncParams, err := conn.identity.syncParams(db)
	if err != nil {
		return "", false, false, fmt.Errorf("failed to build native sync params for db %d: %w", db, err)
	}
	step := newNativeMailboxStep(fmt.Sprintf("bootstrap-%d", db))
	if err = conn.open(ctx, s, step, dgw.LightspeedRequestTypeSyncSnapshot, db, nil, &syncParams, nil); err != nil {
		return "", false, false, fmt.Errorf("failed to open native bootstrap stream for db %d: %w", db, err)
	}
	defer step.end(ctx)
	payload, err := step.wait(ctx)
	if err != nil {
		return "", false, false, err
	}
	push, err := conn.c.handleNativeMailboxPayload(ctx, db, payload)
	if err != nil {
		return "", false, false, fmt.Errorf("native bootstrap response for db %d: %w", db, err)
	} else if push.syncFailed {
		return "", false, false, fmt.Errorf("native bootstrap for db %d failed", db)
	} else if push.NextCursor == "" {
		return "", false, false, fmt.Errorf("native bootstrap for db %d didn't return a cursor", db)
	}
	return push.NextCursor, push.covered, push.hasThreadRange, nil
}

func (conn *nativeMailboxConn) subscribeGroup(ctx context.Context, s *dgw.Socket, db int64, fatalError func(error)) (step *nativeMailboxStep, covered bool, err error) {
	state := &conn.c.nativeMailbox
	cursor, sentinel := state.getGroupCursor(db)
	covered = true
	if cursor == "" {
		var hasThreadRange bool
		cursor, covered, hasThreadRange, err = conn.bootstrapGroup(ctx, s, db)
		if err != nil {
			return nil, false, err
		}
		sentinel = ""
		if conn.c.UseNativeTransport() && conn.c.syncManager != nil && (db == nativeMailboxSyncGroup || db == 95) && !hasThreadRange {
			conn.c.syncManager.markThreadRangeUpdated(db)
		}
		conn.setGroupCursor(ctx, db, cursor, "")
	}
	var frames int64
	var caughtUp bool
	lastSentCursor := cursor
	liveStep := newNativeMailboxStep(fmt.Sprintf("live-%d", db))
	runCtx := ctx
	liveStep.onClose = func() {
		if frames == 0 && runCtx.Err() == nil {
			conn.setGroupCursor(runCtx, db, "", "")
		}
		if db == nativeMailboxSyncGroup && fatalError != nil {
			fatalError(errors.New("native mailbox live stream closed"))
		}
	}
	err = conn.open(ctx, s, liveStep, dgw.LightspeedRequestTypeSyncDelta, db, &cursor, nil, func(ctx context.Context, frame []byte) error {
		push, err := conn.c.handleNativeMailboxFrame(ctx, db, frame)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Int64("database_id", db).Msg("Failed to handle native mailbox frame")
			if db == nativeMailboxSyncGroup && !conn.c.UseNativeTransport() {
				conn.c.scheduleMailboxResnapshot(runCtx)
			}
			return nil
		}
		if push.NextCursor == "" && !push.syncFailed {
			if db == nativeMailboxSyncGroup && !conn.c.UseNativeTransport() && push.dropped() && len(push.SequenceIDs) == 0 {
				conn.c.scheduleMailboxResnapshot(runCtx)
			}
			return nil
		}
		frames++
		if push.syncFailed {
			if frames == 1 {
				conn.setGroupCursor(runCtx, db, "", "")
				if db == nativeMailboxSyncGroup && fatalError != nil {
					fatalError(errors.New("native mailbox cursor was rejected"))
				} else {
					go func() {
						select {
						case <-liveStep.ready:
							liveStep.end(runCtx)
						case <-liveStep.closed:
						case <-runCtx.Done():
						}
					}()
				}
			}
			return nil
		}
		if db == nativeMailboxSyncGroup && !conn.c.UseNativeTransport() && push.dropped() && len(push.SequenceIDs) == 0 {
			conn.c.scheduleMailboxResnapshot(runCtx)
		}
		if frames == 1 && db == nativeMailboxSyncGroup && sentinel != "" && push.NextCursor == sentinel {
			conn.setGroupCursor(runCtx, nativeMailboxSyncGroup, "", "")
			if fatalError != nil {
				fatalError(errors.New("native mailbox cursor was rejected"))
			}
			return nil
		}
		conn.setGroupCursor(runCtx, db, push.NextCursor, "")
		if !caughtUp {
			if push.NextCursor == push.CurrentCursor || push.NextCursor == lastSentCursor || push.NextCursor == "dummy_cursor" {
				caughtUp = true
			} else {
				lastSentCursor = push.NextCursor
				nextPage := push.NextCursor
				go func() {
					if err := conn.sendDelta(runCtx, liveStep, db, nextPage); err != nil && runCtx.Err() == nil && !errors.Is(err, dgw.ErrAlreadyClosed) {
						zerolog.Ctx(runCtx).Warn().Err(err).Int64("database_id", db).Msg("Failed to continue native sync group catch-up")
					}
				}()
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("failed to open native live stream for db %d: %w", db, err)
	}
	zerolog.Ctx(ctx).Info().Int64("database_id", db).Msg("Native mailbox live stream opened")
	return liveStep, covered, nil
}

func (conn *nativeMailboxConn) runExtraGroup(ctx context.Context, s *dgw.Socket, db int64) {
	var backoff time.Duration
	for ctx.Err() == nil {
		start := time.Now()
		step, _, err := conn.subscribeGroup(ctx, s, db, nil)
		if err == nil {
			select {
			case <-step.closed:
			case <-ctx.Done():
				return
			}
			if ctx.Err() != nil {
				return
			}
			if time.Since(start) > nativeMailboxStableAfter {
				backoff = 0
			}
			if cursor, _ := conn.c.nativeMailbox.getGroupCursor(db); cursor == "" && backoff == 0 {
				backoff = 5 * time.Second
				continue
			}
			backoff = min(max(backoff*2, 5*time.Second), nativeMailboxMaxBackoff)
			zerolog.Ctx(ctx).Warn().Int64("database_id", db).Dur("reconnect_in", backoff).Msg("Native sync group live stream closed")
		} else if ctx.Err() != nil {
			return
		} else {
			backoff = min(max(backoff*2, 5*time.Second), nativeMailboxMaxBackoff)
			zerolog.Ctx(ctx).Warn().Err(err).Int64("database_id", db).Dur("reconnect_in", backoff).Msg("Failed to subscribe native sync group")
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
	}
}

func (conn *nativeMailboxConn) subscribe(ctx context.Context, s *dgw.Socket, fatalError func(error)) (covered bool, err error) {
	_, covered, err = conn.subscribeGroup(ctx, s, nativeMailboxSyncGroup, fatalError)
	if err != nil {
		return false, err
	}
	if conn.c.Platform != types.MessengerLiteAndroid {
		return covered, nil
	}
	for _, db := range nativeMailboxExtraSyncGroups {
		go conn.runExtraGroup(ctx, s, db)
	}
	return covered, nil
}

func (conn *nativeMailboxConn) headers() http.Header {
	headers := (&dgw.NativeHeaders{
		Authorization:  "OAuth " + conn.session.AccessToken,
		AuthType:       "1:0",
		UserID:         strconv.FormatInt(conn.userID, 10),
		AppID:          conn.identity.AppID,
		AppVersion:     conn.identity.AppVersion,
		OSVersion:      conn.identity.OSVersion,
		UserAgent:      conn.identity.UserAgent,
		DeviceID:       conn.session.DeviceID.String(),
		FamilyDeviceID: conn.session.FamilyDeviceID.String(),
		MachineID:      conn.session.MachineID,
		StreamGroup:    "lightspeed",
		TraceID:        conn.traceID,
		RegionHint:     conn.c.nativeMailbox.getRegionHint(),
	}).Build()
	headers.Set("Content-Type", "application/dgw-stream")
	return headers
}

func (c *Client) nativeTaskConn() *nativeTaskConn {
	if c == nil || c.Platform != types.MessengerLiteAndroid || !c.nativeMailboxEnabled {
		return nil
	}
	return c.nativeMailbox.taskConn.Load()
}

func (c *Client) ExecuteNativeRawTask(ctx context.Context, label, queue, payloadJSON string) ([]byte, error) {
	tc := c.nativeTaskConn()
	if tc == nil {
		return nil, dgw.ErrSocketNotOpen
	}
	var zero int64
	var taskLabels []int64
	if labelID, err := strconv.ParseInt(label, 10, 64); err == nil {
		taskLabels = []int64{labelID}
	}
	payload, err := json.Marshal(&socket.TaskPayload{
		EpochId: methods.GenerateEpochID(),
		Format:  "flatbuffer",
		Tasks: []socket.TaskData{{
			FailureCount: &zero,
			Label:        label,
			Payload:      payloadJSON,
			QueueName:    queue,
			TaskID:       c.getTaskID(),
		}},
		VersionId: nativeMailboxLSVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal native task %s payload: %w", label, err)
	}
	requestID := uint16(c.nativeMailbox.requestID.Add(1)%65535 + 1)
	frame, err := tc.socket.DoOneOffStream(ctx, dgw.MarshalLightspeedTaskRequest(requestID, dgw.LightspeedRequestTypeTask, tc.userID, "", taskLabels, payload), false)
	if err != nil {
		return nil, err
	}
	respPayload, ok := parseNativeMailboxPayload(frame)
	if !ok {
		return nil, errors.New("invalid native task response")
	}
	return respPayload, nil
}

func (c *Client) executeNativeTasks(ctx context.Context, tc *nativeTaskConn, tasks ...socket.Task) (*table.LSTable, error) {
	taskData := make([]socket.TaskData, 0, len(tasks))
	taskLabels := make([]int64, 0, len(tasks))
	var zero int64
	for _, task := range tasks {
		innerPayload, queueName := task.Create()
		label := task.GetLabel()
		if queueName == "" {
			c.Logger.Error().Str("label", label).Msg("no queue name provided for task")
			continue
		}
		marshalled, err := json.Marshal(innerPayload)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal task %s payload: %w", label, err)
		}
		if labelID, err := strconv.ParseInt(label, 10, 64); err == nil {
			taskLabels = append(taskLabels, labelID)
		}
		taskData = append(taskData, socket.TaskData{
			FailureCount: &zero,
			Label:        label,
			Payload:      string(marshalled),
			QueueName:    queueName,
			TaskID:       c.getTaskID(),
		})
	}
	if len(taskData) == 0 {
		return &table.LSTable{}, nil
	}
	payload, err := json.Marshal(&socket.TaskPayload{
		EpochId:   methods.GenerateEpochID(),
		Format:    "flatbuffer",
		Tasks:     taskData,
		VersionId: nativeMailboxLSVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal native task payload: %w", err)
	}
	requestID := uint16(c.nativeMailbox.requestID.Add(1)%65535 + 1)
	frame, err := tc.socket.DoOneOffStream(ctx, dgw.MarshalLightspeedTaskRequest(requestID, dgw.LightspeedRequestTypeTask, tc.userID, "", taskLabels, payload), false)
	if err != nil {
		return nil, err
	}
	respPayload, ok := parseNativeMailboxPayload(frame)
	if !ok {
		return nil, errors.New("invalid native task response")
	}
	if len(respPayload) == 0 {
		return &table.LSTable{}, nil
	}
	program, err := datascript.Parse(respPayload)
	if err != nil {
		return nil, fmt.Errorf("failed to parse native task response: %w", err)
	}
	tbl, rows := program.Table()
	if len(program.Unknown) > 0 || len(program.Unresolved) > 0 {
		zerolog.Ctx(ctx).Warn().
			Ints64("task_labels", taskLabels).
			Ints64("procedures", program.Procedures).
			Ints64("unknown", program.Unknown).
			Ints64("unresolved", program.Unresolved).
			Int("rows", rows).
			Msg("Native task response had unmapped or unresolved procedures")
	}
	return tbl, nil
}

func (c *Client) executeNativeStatelessTask(ctx context.Context, tc *nativeTaskConn, task socket.Task) error {
	innerPayload, queueName := task.Create()
	label := task.GetLabel()
	if queueName != "" {
		return fmt.Errorf("tried to execute stateful task %s as stateless", label)
	}
	innerPayloadMarshalled, err := json.Marshal(innerPayload)
	if err != nil {
		return fmt.Errorf("failed to marshal inner task %s payload: %w", label, err)
	}
	outerPayloadMarshalled, err := json.Marshal(socket.StatelessTaskData{
		Label:   label,
		Payload: string(innerPayloadMarshalled),
		Version: nativeMailboxLSVersion,
	})
	if err != nil {
		return fmt.Errorf("failed to marshal outer task %s payload: %w", label, err)
	}
	var taskLabels []int64
	if labelID, err := strconv.ParseInt(label, 10, 64); err == nil {
		taskLabels = []int64{labelID}
	}
	requestID := uint16(c.nativeMailbox.requestID.Add(1)%65535 + 1)
	_, err = tc.socket.DoOneOffStream(ctx, dgw.MarshalLightspeedTaskRequest(requestID, dgw.LightspeedRequestTypeStateless, tc.userID, "", taskLabels, outerPayloadMarshalled), true)
	return err
}

func parseNativeMailboxPayload(frame []byte) (payload []byte, ok bool) {
	defer func() {
		if recover() != nil {
			payload, ok = nil, false
		}
	}()
	if len(frame) < 8 {
		return nil, false
	}
	return lightspeed.GetRootAsResponse(frame, 0).PayloadBytes(), true
}
