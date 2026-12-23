package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/exerrors"
	"go.mau.fi/util/exsync"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

type MetaClient struct {
	Main      *MetaConnector
	Client    *messagix.Client
	LoginMeta *metaid.UserLoginMetadata
	UserLogin *bridgev2.UserLogin
	Ghost     *bridgev2.Ghost

	stopHandlingTables   atomic.Pointer[context.CancelFunc]
	initialTable         atomic.Pointer[table.LSTable]
	initialTableHandled  atomic.Bool
	unhandledTables      atomic.Int32
	parsedTables         []*parsedTable
	parsedTablesLock     sync.Mutex
	parsedTablesWake     chan struct{}
	tableLoopLock        sync.Mutex
	backfillCollectors   map[int64]*BackfillCollector
	historyReadStates    *exsync.Map[int64, historyReadState]
	communitySync        map[int64]communitySyncState
	communitySyncLock    sync.Mutex
	communityStaleLock   exsync.KeyedMutex[int64]
	backfillLock         sync.Mutex
	mediaRefreshLock     exsync.KeyedMutex[int64]
	connectLock          sync.Mutex
	pushRegistrationLock sync.Mutex
	stopConnectAttempt   atomic.Pointer[context.CancelFunc]
	permanentErrored     atomic.Bool
	reconnecting         atomic.Bool

	editChannels *exsync.Map[string, chan *FBEditEvent]

	stickerLock          sync.Mutex
	stickerTray          []messagix.StickerPack
	stickerTrayErr       error
	stickerTrayFetchedAt time.Time
	stickerPacks         *exsync.Map[string, cachedStickerPack]
	stickerPackLock      exsync.KeyedMutex[string]

	connectBackgroundEvt           chan connectBackgroundEvent
	connectBackgroundWAOfflineSync *exsync.Event
	connectBackgroundWAEventCount  atomic.Uint32

	stopPeriodicReconnect atomic.Pointer[context.CancelFunc]
	lastFullReconnect     time.Time
	lastError24Reconnect  time.Time
	connectWaiter         *exsync.Event
	e2eeConnectWaiter     *exsync.Event
	firstE2EEConnectDone  bool

	lastStateSave     time.Time
	lastStateSaveLock sync.Mutex

	nativeMailboxCursor      atomic.Pointer[messagix.NativeMailboxCursorEvent]
	lastNativeCursorSave     time.Time
	lastNativeCursorSaveLock sync.Mutex

	// cookieLock orders saving updated cookies against clearing them
	cookieLock sync.Mutex

	E2EEClient            *whatsmeow.Client
	WADevice              *store.Device
	e2eeConnectLock       sync.Mutex
	stopE2EEReconnect     atomic.Pointer[context.CancelFunc]
	e2eeReconnectAttempts atomic.Int32
	e2eeLogoutRetried     atomic.Bool
	restoringHistory      atomic.Bool

	metaState status.BridgeState
	waState   status.BridgeState

	waLastPresence waTypes.Presence

	pollSendLock sync.Mutex
	pendingPoll  atomic.Pointer[pendingPollSend]

	pollQueries sync.Map

	requestedThreads    *exsync.Set[int64]
	requestedHybridKeys *exsync.Set[int64]

	historyUploads historyUploadQueue
}

func (m *MetaConnector) getMessagixConfig() *messagix.Config {
	return &messagix.Config{
		ClientSettings:            m.Bridge.GetHTTPClientSettings(),
		LogRedactedLoginResponses: m.Config.LogRedactedLoginResponses,
		NativeMailbox:             m.Config.NativeMailbox,
	}
}

func (m *MetaConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	loginMetadata := login.Metadata.(*metaid.UserLoginMetadata)
	if err := validateNativeSession(loginMetadata.NativeSession); err != nil {
		return err
	}
	if login.Client != nil {
		login.Client.Disconnect()
	}
	c := &MetaClient{
		Main:      m,
		LoginMeta: loginMetadata,
		UserLogin: login,

		parsedTablesWake:    make(chan struct{}, 1),
		backfillCollectors:  make(map[int64]*BackfillCollector),
		historyReadStates:   exsync.NewMap[int64, historyReadState](),
		communitySync:       make(map[int64]communitySyncState),
		requestedThreads:    exsync.NewSet[int64](),
		requestedHybridKeys: exsync.NewSet[int64](),
		stickerPacks:        exsync.NewMap[string, cachedStickerPack](),

		connectBackgroundWAOfflineSync: exsync.NewEvent(),

		connectWaiter:     exsync.NewEvent(),
		e2eeConnectWaiter: exsync.NewEvent(),
	}
	c.editChannels = exsync.NewMap[string, chan *FBEditEvent]()
	login.Client = c
	return nil
}

var (
	_ bridgev2.NetworkAPI      = (*MetaClient)(nil)
	_ status.BridgeStateFiller = (*MetaClient)(nil)
)

func (m *MetaClient) hasNativeCredentials() bool {
	return m.Main.Config.NativeMailbox &&
		m.LoginMeta.Platform == types.MessengerLiteAndroid &&
		m.LoginMeta.NativeSession != nil &&
		m.LoginMeta.NativeSession.AccessToken != ""
}

func (m *MetaClient) hasCredentials() bool {
	return m.LoginMeta.Cookies != nil || m.hasNativeCredentials()
}

func (m *MetaClient) ensureMessagixClient() {
	if m.hasCredentials() && m.Client == nil {
		c := m.LoginMeta.Cookies
		if c == nil {
			c = &cookies.Cookies{Platform: m.LoginMeta.Platform}
		} else {
			c.Platform = m.LoginMeta.Platform
		}
		m.Client = messagix.NewClient(
			c,
			m.UserLogin.Log.With().Str("component", "messagix").Logger(),
			m.Main.getMessagixConfig(),
		)
		m.Client.SetEventHandler(m.handleMetaEvent)
		m.Client.MessengerLite.SetNativeSession(m.LoginMeta.NativeSession)
		m.Client.SetNativeMailboxState(
			m.LoginMeta.NativeMailboxCursors,
			m.LoginMeta.NativeMailboxCursor,
			m.LoginMeta.NativeMailboxSentinel,
			m.LoginMeta.NativeMailboxRegion,
		)
		if m.Main.Config.ProxyOther && m.Main.Bridge.Config.Proxy.IsConfigured() {
			m.Client.GetHTTP().GetNewProxy = m.Main.Bridge.GetProxy
		}
	}
}

func (m *MetaClient) Connect(ctx context.Context) {
	if !m.connectLock.TryLock() {
		zerolog.Ctx(ctx).Error().Msg("Connect called multiple times in parallel")
		return
	}
	defer m.connectLock.Unlock()
	m.connect(ctx)
}

func (m *MetaClient) connect(ctx context.Context) {
	if m.metaState.StateEvent == "" && m.waState.StateEvent == "" {
		// Ensure both states start at CONNECTING now
		m.metaState.StateEvent = status.StateConnecting
		m.waState.StateEvent = status.StateConnecting
		m.UserLogin.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnecting})
	}
	retryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if oldCancel := m.stopConnectAttempt.Swap(&cancel); oldCancel != nil {
		(*oldCancel)()
	}
	m.connectWithRetry(retryCtx, ctx, 0)
}

const (
	MaxConnectRetries          = 10
	MaxInboxServerErrorRetries = 16
	MaxRateLimitConnectRetries = 16
	MaxConnectRetryDelay       = time.Hour
)

func inspectGraphQLErrors(err error) (primary *types.GraphQLError, retryable bool) {
	var sawTransient, sawNonTransientCritical bool
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		if gqlErr, ok := e.(*types.GraphQLError); ok && gqlErr != nil {
			if primary == nil || (primary.IsNotCritical && !gqlErr.IsNotCritical) {
				primary = gqlErr
			}
			if gqlErr.RequiresReauth {
				sawNonTransientCritical = true
			} else if gqlErr.IsTransient {
				sawTransient = true
			} else if !gqlErr.IsNotCritical {
				sawNonTransientCritical = true
			}
			return
		}
		switch unwrapped := e.(type) {
		case interface{ Unwrap() error }:
			walk(unwrapped.Unwrap())
		case interface{ Unwrap() []error }:
			for _, sub := range unwrapped.Unwrap() {
				walk(sub)
			}
		}
	}
	walk(err)
	return primary, sawTransient && !sawNonTransientCritical
}

func (m *MetaClient) connectWithRetry(retryCtx, ctx context.Context, attempts int) {
	if m.LoginMeta.Platform == types.Instagram {
		m.permanentErrored.Store(true)
		m.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      IGNotSupported,
		})
		return
	}
	if m.LoginMeta.Cookies != nil && m.LoginMeta.Platform.IsMessengerLite() && m.LoginMeta.NativeSession == nil {
		m.permanentErrored.Store(true)
		m.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      MetaNoNativeSession,
		})
		return
	}
	if retryCtx.Err() != nil {
		return
	}
	m.ensureMessagixClient()
	cli := m.Client
	if cli == nil {
		m.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      MetaNotLoggedIn,
		})
		return
	}
	if attempts > 0 {
		retryIn := min(time.Duration(1<<attempts)*time.Second, MaxConnectRetryDelay)
		zerolog.Ctx(ctx).Debug().Stringer("retry_in", retryIn).Msg("Sleeping before retrying connection")
		select {
		case <-time.After(retryIn):
		case <-retryCtx.Done():
			zerolog.Ctx(ctx).Err(ctx.Err()).Msg("Connection cancelled during sleep")
			return
		}
	} else if !cli.UseNativeTransport() {
		if state, lastUsed, err := m.Main.DB.GetReconnectionState(ctx, m.UserLogin.ID); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to get reconnection state")
		} else if state != nil {
			if !m.Main.Config.CacheConnectionState {
				zerolog.Ctx(ctx).Debug().Msg("Not using saved reconnection state as it's disabled in the config")
			} else if err = cli.LoadState(state); errors.Is(err, messagix.ErrCachedStateWithoutOpenWrite) {
				zerolog.Ctx(ctx).Debug().
					Time("last_used", lastUsed).
					Msg("Not using saved reconnection state as it has open write disabled")
			} else if err != nil {
				zerolog.Ctx(ctx).Err(err).
					Time("last_used", lastUsed).
					Msg("Failed to load reconnection state")
			} else {
				zerolog.Ctx(ctx).Debug().
					Time("last_used", lastUsed).
					Msg("Reconnecting with cached state")
				m.connectWithCache(ctx)
				return
			}
		} else {
			zerolog.Ctx(ctx).Debug().Msg("No saved reconnection state")
		}
	}
	if !cli.GetHTTP().UpdateProxy(retryCtx, "connect") {
		if retryCtx.Err() != nil {
			return
		}
		m.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      MetaProxyUpdateFail,
		})
		return
	}
	m.initialTableHandled.Store(false)
	m.permanentErrored.Store(false)
	currentUser, initialTable, err := cli.LoadMessagesPage(retryCtx)
	if err != nil {
		if retryCtx.Err() != nil {
			zerolog.Ctx(ctx).Err(retryCtx.Err()).Msg("Connection cancelled during load")
			return
		}
		zerolog.Ctx(ctx).Err(err).Msg("Failed to load messages page")
		if stopPeriodicReconnect := m.stopPeriodicReconnect.Swap(nil); stopPeriodicReconnect != nil {
			(*stopPeriodicReconnect)()
		}
		if errors.Is(err, httpclient.ErrTokenInvalidated) || errors.Is(err, httpclient.ErrUserIDIsZero) {
			state := status.BridgeState{
				StateEvent: status.StateBadCredentials,
				Error:      MetaCookieRemoved,
			}
			if errors.Is(err, httpclient.ErrTokenInvalidatedRedirect) {
				state.Error = MetaRedirectedToLoginPage
			} else if errors.Is(err, httpclient.ErrUserIDIsZero) {
				state.Error = MetaUserIDIsZero
			}
			m.UserLogin.BridgeState.Send(state)
			m.cookieLock.Lock()
			m.Client = nil
			m.LoginMeta.Cookies = nil
			m.LoginMeta.NativeSession = nil
			err = m.UserLogin.Save(ctx)
			m.cookieLock.Unlock()
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Msg("Failed to save user login after clearing cookies")
			}
		} else if state, ok := metaAccountErrorState(err); ok {
			m.permanentErrored.Store(true)
			m.UserLogin.BridgeState.Send(state)
		} else if errors.Is(err, httpclient.ErrRateLimited) && !errors.Is(err, &types.ErrorResponse{ErrorCode: 1357053}) {
			stateEvt := status.StateUnknownError
			if attempts < MaxRateLimitConnectRetries {
				stateEvt = status.StateTransientDisconnect
			}
			m.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: stateEvt,
				Error:      MetaConnectError,
				Info: map[string]any{
					"go_error": err.Error(),
				},
			})
			if stateEvt == status.StateTransientDisconnect {
				m.connectWithRetry(retryCtx, ctx, attempts+1)
			}
		} else if lsErr := (&types.ErrorResponse{}); errors.As(err, &lsErr) {
			stateEvt := status.StateUnknownError
			if lsErr.ErrorCode == 1357053 {
				stateEvt = status.StateBadCredentials
				m.permanentErrored.Store(true)
			} else if attempts < MaxConnectRetries {
				stateEvt = status.StateTransientDisconnect
			}
			m.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: stateEvt,
				Error:      status.BridgeStateErrorCode(fmt.Sprintf("meta-lserror-%d", lsErr.ErrorCode)),
				Message:    "Facebook returned an error while connecting",
				Info:       map[string]any{"go_error": lsErr.Error()},
			})
			if stateEvt == status.StateTransientDisconnect {
				m.connectWithRetry(retryCtx, ctx, attempts+1)
			}
		} else if gqlErr, retryable := inspectGraphQLErrors(err); gqlErr != nil {
			stateEvt := status.StateUnknownError
			if retryable && attempts < MaxConnectRetries {
				stateEvt = status.StateTransientDisconnect
			}
			m.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: stateEvt,
				Error:      MetaGraphQLError,
				Message:    gqlErr.Message,
			})
			if stateEvt == status.StateTransientDisconnect {
				m.connectWithRetry(retryCtx, ctx, attempts+1)
			}
		} else if m.LoginMeta.Platform.IsMessengerLite() && errors.Is(err, httpclient.ErrPageInternalServerError) && attempts < MaxInboxServerErrorRetries {
			m.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: status.StateTransientDisconnect,
				Error:      MetaConnectError,
			})
			m.connectWithRetry(retryCtx, ctx, attempts+1)
		} else if attempts < MaxConnectRetries && !errors.Is(err, httpclient.ErrVersionIDNotFound) {
			m.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: status.StateTransientDisconnect,
				Error:      MetaConnectError,
			})
			m.connectWithRetry(retryCtx, ctx, attempts+1)
		} else if m.LoginMeta.Platform.IsMessengerLite() && errors.Is(err, httpclient.ErrPageInternalServerError) {
			m.permanentErrored.Store(true)
			m.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: status.StateBadCredentials,
				Error:      MetaInboxLoadFailed,
				Info: map[string]any{
					"go_error": err.Error(),
				},
			})
		} else {
			m.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: status.StateUnknownError,
				Error:      MetaConnectError,
				Info: map[string]any{
					"go_error": err.Error(),
				},
			})
		}
		return
	}
	if retryCtx.Err() != nil {
		zerolog.Ctx(ctx).Err(ctx.Err()).Msg("Connection cancelled")
		return
	}
	m.connectWithTable(ctx, initialTable, currentUser)
}

func (m *MetaClient) connectWithTable(ctx context.Context, initialTable *table.LSTable, currentUser types.UserInfo) {
	zerolog.Ctx(ctx).Debug().Msg("Loaded messages page, connecting to MQTT with initial table")
	go m.handleTableLoop(ctx)
	m.permanentErrored.Store(false)

	var err error
	m.Ghost, err = m.Main.Bridge.GetGhostByID(ctx, networkid.UserID(m.UserLogin.ID))
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get own ghost")
		m.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      MetaConnectError,
		})
		return
	}
	m.UserLogin.RemoteName = currentUser.GetName()
	m.UserLogin.RemoteProfile.Name = currentUser.GetName()
	m.UserLogin.RemoteProfile.Avatar = m.Ghost.AvatarMXC

	m.initialTable.Store(initialTable)
	if initialTable == nil && m.Client.UseNativeTransport() {
		m.initialTableHandled.Store(true)
	}

	cli := m.Client
	if cli == nil {
		zerolog.Ctx(ctx).Warn().Msg("Client was disconnected before connecting with initial table")
		return
	}
	err = cli.Connect(ctx)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to connect")
		m.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      MetaConnectError,
		})
		return
	}
	if m.Client != cli {
		zerolog.Ctx(ctx).Warn().Msg("Client was disconnected while connecting with initial table")
		cli.Disconnect()
		return
	}

	go m.periodicReconnect()
}

func (m *MetaClient) connectWithCache(ctx context.Context) {
	go m.handleTableLoop(ctx)

	m.initialTableHandled.Store(true)
	err := m.Client.Connect(ctx)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to connect")
		m.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      MetaConnectError,
		})
		return
	}

	go m.periodicReconnect()
}

func (m *MetaClient) periodicReconnect() {
	if m.Main.Config.ForceRefreshIntervalSeconds <= 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if oldCancel := m.stopPeriodicReconnect.Swap(&cancel); oldCancel != nil {
		(*oldCancel)()
	}
	interval := time.Duration(m.Main.Config.ForceRefreshIntervalSeconds) * time.Second
	interval -= rand.N(interval / 10)
	timer := time.NewTimer(interval)
	defer timer.Stop()
	m.UserLogin.Log.Info().Stringer("interval", interval).Msg("Starting periodic reconnect loop")
	for {
		select {
		case <-timer.C:
			m.UserLogin.Log.Info().Msg("Doing periodic reconnect")
			m.FullReconnect()
		case <-ctx.Done():
			return
		}
	}
}

func (m *MetaClient) tryConnectE2EE(fromConnectFailure bool) {
	defer func() {
		if v := recover(); v != nil {
			m.UserLogin.Log.Err(exerrors.RecoverToError(v)).
				Bytes(zerolog.ErrorStackFieldName, debug.Stack()).
				Msg("Panic in e2ee connector")
			m.waState = status.BridgeState{
				StateEvent: status.StateUnknownError,
				Error:      WAConnectError,
				Info: map[string]any{
					"go_error": fmt.Sprintf("panic: %v", v),
				},
			}
			m.sendBridgeState(m.waState)
			m.scheduleE2EEReconnect()
		}
	}()
	err := m.connectE2EE()
	if err != nil {
		if m.waState.StateEvent != status.StateBadCredentials && m.waState.StateEvent != status.StateUnknownError {
			m.waState = status.BridgeState{
				StateEvent: status.StateUnknownError,
				Error:      WAConnectError,
				Info: map[string]any{
					"go_error": err.Error(),
				},
			}
			m.sendBridgeState(m.waState)
		}
		if fromConnectFailure {
			m.UserLogin.Log.Err(err).Msg("Failed to connect to e2ee after 415 error")
		} else {
			m.UserLogin.Log.Err(err).Msg("Failed to connect to e2ee")
		}
		if errors.Is(err, messagix.ErrICDCUnauthorized) {
			if !m.permanentErrored.Load() && m.canReconnect() {
				m.UserLogin.Log.Debug().Msg("Doing full reconnect after e2ee device registration was unauthorized")
				go m.FullReconnect()
			}
			return
		} else if (errors.Is(err, messagix.ErrICDCInvalidCAT) || errors.Is(err, httpclient.ErrTokenInvalidated)) && !m.permanentErrored.Load() && m.canReconnect() {
			m.UserLogin.Log.Debug().Msg("Doing full reconnect after e2ee CAT error")
			go m.FullReconnect()
			return
		}
		m.scheduleE2EEReconnect()
	}
}

func (m *MetaClient) scheduleE2EEReconnect() {
	attempts := m.e2eeReconnectAttempts.Add(1)
	backoff := min(time.Duration(1<<min(attempts, 10))*time.Second, messagix.MaxConnectBackoff)
	backoff = backoff/2 + rand.N(backoff/2)
	ctx, cancel := context.WithCancel(context.Background())
	if oldCancel := m.stopE2EEReconnect.Swap(&cancel); oldCancel != nil {
		(*oldCancel)()
	}
	m.UserLogin.Log.Debug().Stringer("reconnect_in", backoff).Msg("Scheduling e2ee reconnect")
	go func() {
		defer cancel()
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		if m.stopE2EEReconnect.CompareAndSwap(&cancel, nil) && m.Client != nil && m.waState.StateEvent == status.StateUnknownError {
			m.reconnectE2EE()
		}
	}()
}

func (m *MetaClient) reconnectE2EE() {
	m.UserLogin.Log.Debug().Msg("Reconnecting e2ee client after error")
	m.e2eeConnectWaiter.Clear()
	m.e2eeConnectLock.Lock()
	if cli := m.E2EEClient; cli != nil {
		cli.Disconnect()
		m.E2EEClient = nil
	}
	// The store may have deleted the device, so load it again by ID
	m.WADevice = nil
	m.e2eeConnectLock.Unlock()
	m.tryConnectE2EE(false)
}

func (m *MetaClient) connectE2EE() error {
	m.e2eeConnectLock.Lock()
	defer m.e2eeConnectLock.Unlock()
	if m.E2EEClient != nil {
		return fmt.Errorf("already connected to e2ee")
	}
	log := m.UserLogin.Log.With().Str("component", "e2ee").Logger()
	ctx := log.WithContext(m.Main.Bridge.BackgroundCtx)
	var err error
	if m.WADevice == nil && m.LoginMeta.WADeviceID != 0 {
		m.WADevice, err = m.Main.DeviceStore.GetDevice(ctx, waTypes.JID{User: string(m.UserLogin.ID), Device: m.LoginMeta.WADeviceID, Server: waTypes.MessengerServer})
		if err != nil {
			return fmt.Errorf("failed to get whatsmeow device: %w", err)
		} else if m.WADevice == nil {
			log.Warn().Uint16("device_id", m.LoginMeta.WADeviceID).Msg("Existing device not found in store")
		}
	}
	isNew := false
	if m.WADevice == nil {
		isNew = true
		m.WADevice = m.Main.DeviceStore.NewDevice()
		if session := m.LoginMeta.NativeSession; session != nil {
			m.WADevice.FacebookUUID = session.DeviceID
		} else if suggested := m.Client.MessengerLite.GetSuggestedDeviceID(); suggested != uuid.Nil {
			m.WADevice.FacebookUUID = suggested
		}
	}
	m.Client.SetDevice(m.WADevice)

	if isNew {
		fbid := metaid.ParseUserLoginID(m.UserLogin.ID)
		log.Info().Msg("Registering new e2ee device")
		err = m.Client.RegisterE2EE(ctx, fbid)
		if err != nil {
			return fmt.Errorf("failed to register e2ee device: %w", err)
		}
		m.LoginMeta.WADeviceID = m.WADevice.ID.Device
		staleDevice, err := m.Main.DeviceStore.GetDevice(ctx, *m.WADevice.ID)
		if err != nil {
			return fmt.Errorf("failed to check for existing whatsmeow device: %w", err)
		} else if staleDevice != nil {
			log.Warn().
				Stringer("jid", m.WADevice.ID).
				Msg("Meta reissued an existing device ID, deleting old device keys from store")
			err = m.Main.DeviceStore.DeleteDevice(ctx, staleDevice)
			if err != nil {
				return fmt.Errorf("failed to delete old whatsmeow device: %w", err)
			}
		}
		err = m.WADevice.Save(ctx)
		if err != nil {
			return fmt.Errorf("failed to save whatsmeow device store: %w", err)
		}
		err = m.UserLogin.Save(ctx)
		if err != nil {
			return fmt.Errorf("failed to save device ID to user login: %w", err)
		}
	} else if err = m.Client.EnsureCAT(ctx); err != nil {
		return fmt.Errorf("failed to fetch crypto auth token: %w", err)
	}
	m.E2EEClient, err = m.Client.PrepareE2EEClient()
	if err != nil {
		return fmt.Errorf("failed to prepare e2ee client: %w", err)
	}
	if m.Main.Config.ProxyE2EE && m.Main.Bridge.Config.Proxy.URL != "" {
		m.E2EEClient.SetProxyAddress(m.Main.Bridge.Config.Proxy.URL)
	}
	if m.Main.Bridge.Config.PortalEventBuffer == 0 {
		m.E2EEClient.SynchronousAck = true
		m.E2EEClient.EnableDecryptedEventBuffer = true
	}
	m.E2EEClient.AddEventHandlerWithSuccessStatus(m.e2eeEventHandler)
	err = m.E2EEClient.Connect()
	if err != nil {
		return fmt.Errorf("failed to connect to e2ee socket: %w", err)
	}
	return nil
}

func (m *MetaClient) saveConnectionState(ctx context.Context, state json.RawMessage) {
	if !m.Main.Config.CacheConnectionState {
		return
	}
	m.lastStateSaveLock.Lock()
	ratelimited := time.Since(m.lastStateSave) < time.Minute
	if !ratelimited {
		m.lastStateSave = time.Now()
	}
	m.lastStateSaveLock.Unlock()
	if state == nil {
		if ratelimited {
			return
		}
		state, _ = m.Client.DumpState()
		if state == nil {
			return
		}
	}
	err := m.Main.DB.PutReconnectionState(ctx, m.UserLogin.ID, state)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save reconnection state")
	} else {
		zerolog.Ctx(ctx).Debug().Msg("Saved reconnection state")
	}
}

func (m *MetaClient) saveCookies(ctx context.Context) {
	m.cookieLock.Lock()
	defer m.cookieLock.Unlock()
	if cli := m.Client; cli == nil || m.LoginMeta.Cookies == nil || cli.GetCookies() != m.LoginMeta.Cookies {
		zerolog.Ctx(ctx).Debug().Msg("Not saving updated cookies of a client that is no longer active")
		return
	}
	if err := m.UserLogin.Save(ctx); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save updated cookies")
	} else {
		zerolog.Ctx(ctx).Debug().Msg("Saved updated cookies")
	}
}

func (m *MetaClient) hasClearedNativeMailboxCursor(evt *messagix.NativeMailboxCursorEvent) bool {
	m.lastNativeCursorSaveLock.Lock()
	defer m.lastNativeCursorSaveLock.Unlock()
	if evt.Cursor == "" && (m.LoginMeta.NativeMailboxCursor != "" || m.LoginMeta.NativeMailboxSentinel != "") {
		return true
	}
	for db, cur := range m.LoginMeta.NativeMailboxCursors {
		if cur != "" && evt.Cursors[db] == "" {
			return true
		}
	}
	return false
}

func (m *MetaClient) saveNativeMailboxCursor(ctx context.Context, force bool) {
	evt := m.nativeMailboxCursor.Load()
	if evt == nil {
		return
	}
	unhandled := m.unhandledTables.Load() > 0
	m.lastNativeCursorSaveLock.Lock()
	defer m.lastNativeCursorSaveLock.Unlock()
	if unhandled {
		var cleared bool
		if evt.Cursor == "" && (m.LoginMeta.NativeMailboxCursor != "" || m.LoginMeta.NativeMailboxSentinel != "") {
			m.LoginMeta.NativeMailboxCursor = ""
			m.LoginMeta.NativeMailboxSentinel = ""
			cleared = true
		}
		var next map[int64]string
		for db, cur := range m.LoginMeta.NativeMailboxCursors {
			if cur != "" && evt.Cursors[db] == "" {
				if next == nil {
					next = maps.Clone(m.LoginMeta.NativeMailboxCursors)
				}
				delete(next, db)
				cleared = true
			}
		}
		if next != nil {
			m.LoginMeta.NativeMailboxCursors = next
		}
		if cleared {
			if err := m.UserLogin.Save(ctx); err != nil {
				zerolog.Ctx(ctx).Err(err).Msg("Failed to clear native mailbox cursor")
			}
		}
		return
	}
	if (evt.Cursor == m.LoginMeta.NativeMailboxCursor &&
		evt.Sentinel == m.LoginMeta.NativeMailboxSentinel &&
		evt.RegionHint == m.LoginMeta.NativeMailboxRegion &&
		maps.Equal(evt.Cursors, m.LoginMeta.NativeMailboxCursors)) ||
		(!force && time.Since(m.lastNativeCursorSave) < time.Minute) {
		return
	}
	m.lastNativeCursorSave = time.Now()
	m.LoginMeta.NativeMailboxCursor = evt.Cursor
	m.LoginMeta.NativeMailboxSentinel = evt.Sentinel
	m.LoginMeta.NativeMailboxCursors = maps.Clone(evt.Cursors)
	m.LoginMeta.NativeMailboxRegion = evt.RegionHint
	if err := m.UserLogin.Save(ctx); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save native mailbox cursor")
	}
}

func (m *MetaClient) Disconnect() {
	state := m.disconnect(true)
	if !m.initialTableHandled.Load() {
		if state != nil {
			m.UserLogin.Log.Warn().Msg("Initial table wasn't handled before disconnect, not saving reconnection state")
		}
	} else if m.unhandledTables.Load() > 0 {
		if state != nil {
			m.UserLogin.Log.Warn().Msg("Some tables weren't handled before disconnect, not saving reconnection state")
		}
	} else {
		saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		saveCtx = m.UserLogin.Log.WithContext(saveCtx)
		if state != nil {
			m.saveConnectionState(saveCtx, state)
		}
		m.saveNativeMailboxCursor(saveCtx, true)
	}
	m.metaState = status.BridgeState{}
	m.waState = status.BridgeState{}
}

func (m *MetaClient) disconnect(dumpState bool) (state json.RawMessage) {
	m.permanentErrored.Store(false)
	m.connectWaiter.Clear()
	m.e2eeConnectWaiter.Clear()
	if stopConnectAttempt := m.stopConnectAttempt.Swap(nil); stopConnectAttempt != nil {
		(*stopConnectAttempt)()
	}
	if cli := m.Client; cli != nil {
		cli.SetEventHandler(nil)
		cli.Disconnect()
		if dumpState && m.Main.Config.CacheConnectionState {
			var err error
			state, err = cli.DumpState()
			if err != nil {
				m.UserLogin.Log.Err(err).Msg("Failed to dump state")
			}
		}
		m.Client = nil
	}
	if ecli := m.E2EEClient; ecli != nil {
		ecli.Disconnect()
		m.E2EEClient = nil
	}
	if stopTableLoop := m.stopHandlingTables.Swap(nil); stopTableLoop != nil {
		(*stopTableLoop)()
	}
	if stopPeriodicReconnect := m.stopPeriodicReconnect.Swap(nil); stopPeriodicReconnect != nil {
		(*stopPeriodicReconnect)()
	}
	if stopE2EEReconnect := m.stopE2EEReconnect.Swap(nil); stopE2EEReconnect != nil {
		(*stopE2EEReconnect)()
	}
	m.historyUploads.Stop()
	m.e2eeReconnectAttempts.Store(0)
	m.e2eeLogoutRetried.Store(false)
	return
}

func (m *MetaClient) IsLoggedIn() bool {
	return m.hasCredentials() && !m.permanentErrored.Load()
}

func (m *MetaClient) IsThisUser(ctx context.Context, userID networkid.UserID) bool {
	return networkid.UserLoginID(userID) == m.UserLogin.ID
}

func (m *MetaClient) LogoutRemote(ctx context.Context) {
	cli := m.Client
	if cli == nil && m.LoginMeta.Platform != types.Instagram {
		m.ensureMessagixClient()
		if cli = m.Client; !cli.GetHTTP().UpdateProxy(ctx, "logout") {
			cli = nil
		}
	}
	if ecli := m.E2EEClient; ecli != nil && ecli.IsConnected() {
		ecli.RemoveEventHandlers()
		if err := ecli.Logout(ctx); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to remove encrypted chat device")
		}
	}
	m.disconnect(false)
	if cli != nil {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		switch {
		case m.LoginMeta.NativeSession != nil:
			if token := m.LoginMeta.NativePushToken; token != "" {
				if err := cli.Facebook.UnregisterNativePushNotifications(ctx, m.LoginMeta.NativeSession, token); err != nil {
					zerolog.Ctx(ctx).Err(err).Msg("Failed to unregister native push")
				}
			}
			if err := cli.MessengerLite.Logout(ctx); err != nil {
				zerolog.Ctx(ctx).Err(err).Msg("Failed to log out of Messenger app session")
			}
		case m.LoginMeta.Platform == types.Messenger:
			if err := cli.Facebook.Logout(ctx); err != nil {
				zerolog.Ctx(ctx).Err(err).Msg("Failed to log out of Messenger web session")
			}
		}
	}
	if dev := m.WADevice; dev != nil {
		err := dev.Delete(ctx)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to delete device from store")
		}
	}
	m.resetWADevice()
	m.metaState = status.BridgeState{}
	m.waState = status.BridgeState{}
	m.cookieLock.Lock()
	m.LoginMeta.Cookies = nil
	m.LoginMeta.NativeSession = nil
	m.cookieLock.Unlock()
	m.lastFullReconnect = time.Time{}
}

func (m *MetaClient) canReconnect() bool {
	return time.Since(m.lastFullReconnect) > time.Duration(m.Main.Config.MinFullReconnectIntervalSeconds)*time.Second && m.hasCredentials()
}

//lint:ignore U1000 pending re-reversing of disconnect codes
func (m *MetaClient) canReconnectError24() bool {
	if !m.canReconnect() && time.Since(m.lastError24Reconnect) < 10*time.Minute {
		return false
	}
	m.lastError24Reconnect = time.Now()
	return true
}

func (m *MetaClient) reconnectAfterNetworkReset() {
	if !m.reconnecting.CompareAndSwap(false, true) {
		return
	}
	defer m.reconnecting.Store(false)
	m.UserLogin.BridgeState.StopUnknownErrorReconnect()
	m.Disconnect()
	m.Connect(m.UserLogin.Log.WithContext(m.Main.Bridge.BackgroundCtx))
}

func (m *MetaClient) FullReconnect() {
	if !m.hasCredentials() || m.Client == nil {
		return
	} else if !m.reconnecting.CompareAndSwap(false, true) {
		m.UserLogin.Log.Debug().Msg("Not doing full reconnect as another reconnect is in progress")
		return
	}
	defer m.reconnecting.Store(false)
	ctx := m.UserLogin.Log.WithContext(m.Main.Bridge.BackgroundCtx)
	m.disconnect(false)
	m.metaState = status.BridgeState{StateEvent: status.StateConnecting}
	m.waState = status.BridgeState{StateEvent: status.StateConnecting}
	m.sendBridgeState(m.metaState)
	err := m.Main.DB.DeleteReconnectionState(ctx, m.UserLogin.ID)
	if err != nil {
		m.UserLogin.Log.Err(err).Msg("Failed to delete cached reconnection state for full reconnect")
	}
	m.connectLock.Lock()
	defer m.connectLock.Unlock()
	m.connect(ctx)
	m.lastFullReconnect = time.Now()
}

func (m *MetaClient) resetWADevice() {
	m.WADevice = nil
	m.LoginMeta.WADeviceID = 0
}

func (m *MetaClient) FillBridgeState(state status.BridgeState) status.BridgeState {
	// The Meta bridge internally has two states - one for connection to meta and one for whatsapp;
	// as such we need to merge the two states when sending updates and pick the "worst case".
	// A whatsapp failure only affects encrypted chats, so it's reported on top of a connected meta state
	// instead of making the whole login look broken.
	waState := m.waState
	waFailed := waState.StateEvent == status.StateUnknownError
	if waFailed {
		waState.StateEvent = status.StateConnected
		if state.StateEvent == status.StateUnknownError && state.Error == waState.Error {
			state.StateEvent = status.StateConnected
		}
	}
	copyFrom := m.pickWorstCaseBridgeState(state, &waState)
	if copyFrom != nil {
		state.StateEvent = copyFrom.StateEvent
		state.Error = copyFrom.Error
		state.Message = copyFrom.Message
		state.UserAction = copyFrom.UserAction
		state.Info = maps.Clone(copyFrom.Info)
	}
	if waFailed && state.StateEvent == status.StateConnected {
		state.Error = waState.Error
		state.Message = waState.Message
		state.Info = maps.Clone(waState.Info)
	}

	if state.Info == nil {
		state.Info = make(map[string]any)
	}
	state.Info["mode"] = m.LoginMeta.Platform.String()
	if history := m.encryptedHistoryState(); history != "" {
		state.Info["encrypted_history"] = history
	}
	if m.LoginMeta.LoginUA != "" {
		state.Info["login_user_agent"] = m.LoginMeta.LoginUA
	}
	return state
}

func (m *MetaClient) sendBridgeState(state status.BridgeState) {
	state.Info = maps.Clone(state.Info)
	m.UserLogin.BridgeState.Send(state)
}

func (m *MetaClient) pickWorstCaseBridgeState(state status.BridgeState, waState *status.BridgeState) *status.BridgeState {
	if state.StateEvent == waState.StateEvent && state.StateEvent == m.metaState.StateEvent {
		// If both states are the same as the input, we can use as-is
		return nil
	}

	// Now find the worst case state in order (BAD_CREDENTIALS being worst), prefer the input state
	// if matches or fallback to either metaState or waState.
	for _, status := range []status.BridgeStateEvent{
		status.StateBadCredentials,
		status.StateUnknownError,
		status.StateTransientDisconnect,
		status.StateConnecting,
	} {
		if state.StateEvent == status {
			return nil
		} else if waState.StateEvent == status {
			return waState
		} else if m.metaState.StateEvent == status {
			return &m.metaState
		}
	}

	return nil
}

func (m *MetaClient) updateWAPresence(ctx context.Context, presence waTypes.Presence) error {
	err := m.E2EEClient.SendPresence(ctx, presence)
	if err == nil {
		m.waLastPresence = presence
	}
	return err
}
