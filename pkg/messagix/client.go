package messagix

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/exhttp"
	"go.mau.fi/util/exsync"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/endpoints"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

var ErrClientIsNil = whatsmeow.ErrClientIsNil

type EventHandler func(ctx context.Context, evt any)

type Config struct {
	ClientSettings            exhttp.ClientSettings
	LogRedactedLoginResponses bool
	NativeMailbox             bool
}

type Client struct {
	http *httpclient.HTTPClient

	Facebook      *FacebookMethods
	MessengerLite *MessengerLiteMethods
	Logger        zerolog.Logger
	Platform      types.Platform

	socket             *dgw.Socket
	socketWasSynced    atomic.Bool
	socketWasConnected atomic.Bool
	packetsSent        atomic.Uint32
	socketSyncWaiters  *exsync.Map[int64, chan *PublishResponseData]

	eventHandler EventHandler
	configs      *httpclient.Configs
	syncManager  *SyncManager
	lastReload   time.Time

	cookies *cookies.Cookies

	device *store.Device

	endpoints  map[string]string
	nextTaskID atomic.Int64

	catLock                sync.RWMutex
	nativeCAT              types.CryptoAuthToken
	catRefreshLock         sync.Mutex
	lastCATRefresh         time.Time
	unnecessaryCATRequests int

	receiverFetch        receiverFetchState
	mailboxResnapshot    mailboxResnapshotState
	nativeMailbox        nativeMailboxState
	nativeMailboxEnabled bool
	nativeSocket         atomic.Pointer[dgw.Socket]

	stopCurrentConnections atomic.Pointer[context.CancelFunc]
	connectionLoopStopped  *exsync.Event
	canSendMessages        *exsync.Event
}

var MaxConnectBackoff = 5 * time.Minute

func NewClient(cookies *cookies.Cookies, logger zerolog.Logger, cfg *Config) *Client {
	if cookies.Platform == types.Unset {
		panic("messagix: platform must be set in cookies")
	}
	cli := &Client{
		cookies:               cookies,
		Logger:                logger,
		Platform:              cookies.Platform,
		connectionLoopStopped: exsync.NewEvent(),
		canSendMessages:       exsync.NewEvent(),
		socketSyncWaiters:     exsync.NewMap[int64, chan *PublishResponseData](),
		nativeMailboxEnabled:  cfg.NativeMailbox,
	}
	cli.configs = httpclient.NewConfigs(cli)
	cli.http = httpclient.NewHTTPClient(cli, cli.configs, cfg.ClientSettings)
	cli.http.LogRedactedLoginResponses = cfg.LogRedactedLoginResponses
	cli.http.OnCookiesUpdated = func(ctx context.Context) {
		cli.HandleEvent(ctx, &CookiesUpdatedEvent{})
	}
	cli.nextTaskID.Store(-1) // start from 0
	cli.connectionLoopStopped.Set()

	cli.configurePlatformClient()
	cli.socket = dgw.NewSocket(dgw.SocketOptions{
		GetCookies: func() string {
			return cli.GetCookies().String()
		},
		OnConnect: cli.onSocketConnect,
		Origin:    cli.GetEndpoint("base_url"),
		WSURL:     cli.GetEndpoint("dgw_lightspeed"),
		DialOpts:  *cli.http.GetWebsocketDialer(),
		Log:       logger.With().Str("socket", "main").Logger(),
		Facebook:  true,
		LoggingID: true,
	})

	return cli
}

func (c *Client) GetCookies() *cookies.Cookies {
	if c == nil {
		return nil
	}
	return c.cookies
}

func (c *Client) GetUserID() int64 {
	if c == nil {
		return 0
	}
	if uid := c.cookies.GetUserID(); uid > 0 {
		return uid
	}
	if c.configs != nil && c.configs.BrowserConfigTable != nil {
		if uid := c.configs.BrowserConfigTable.CurrentUserInitialData.GetFBID(); uid > 0 {
			return uid
		}
	}
	if c.socket != nil && c.socket.UserID != "" {
		if uid, err := strconv.ParseInt(c.socket.UserID, 10, 64); err == nil && uid > 0 {
			return uid
		}
	}
	return 0
}

func (c *Client) GetHTTP() *httpclient.HTTPClient {
	if c == nil {
		return nil
	}
	return c.http
}

func (c *Client) UseNativeTransport() bool {
	return c.useNativeE2EE() && c.nativeMailboxEnabled
}

func (c *Client) GetMessengerNativeSession() *types.NativeSession {
	if !c.UseNativeTransport() {
		return nil
	}
	return c.MessengerLite.GetNativeSession()
}

func (c *Client) GetSecureHistoryClient() *securehistory.Client {
	cli := &securehistory.Client{
		HTTP:           c.http,
		RegistrationID: c.configs.BrowserConfigTable.MessengerWebInitData.SessionID,
		AppID:          c.configs.BrowserConfigTable.CurrentUserInitialData.AppID,
		Native:         c.UseNativeTransport(),
	}
	if cli.Native {
		cli.NativeTasks = c
	}
	if session := c.GetMessengerNativeSession(); session != nil {
		if session.FamilyDeviceID != uuid.Nil {
			cli.FamilyDeviceID = session.FamilyDeviceID.String()
		}
		if cli.RegistrationID == "" && session.DeviceID != uuid.Nil {
			cli.RegistrationID = session.DeviceID.String()
		}
		if cli.AppID == "" {
			cli.AppID = cmp.Or(session.AppID, useragent.MessengerLiteAndroidAppID)
		}
	}
	return cli
}

type dumpedState struct {
	Configs     *httpclient.Configs
	SyncStore   map[int64]*socket.QueryMetadata
	PacketsSent uint16
	SessionID   int64
	Timestamp   time.Time

	MailboxActivity map[int64]int64 `json:",omitempty"`
}

func (c *Client) DumpState() (json.RawMessage, error) {
	if c == nil || c.UseNativeTransport() || c.configs == nil || c.syncManager == nil || c.socket == nil || !c.socketWasSynced.Load() {
		return nil, nil
	}
	return json.Marshal(&dumpedState{
		Configs:     c.configs,
		SyncStore:   c.syncManager.store,
		PacketsSent: uint16(c.packetsSent.Load()),
		Timestamp:   c.lastReload,

		MailboxActivity: c.mailboxResnapshot.dumpActivity(),
	})
}

const MaxCachedStateAge = 24 * time.Hour
const MaxCachedStateAgeWithoutOpenWrite = 2 * time.Hour

var ErrCachedStateTooOld = errors.New("cached state is too old")
var ErrCachedStateWithoutOpenWrite = errors.New("cached state has messenger open write disabled")

func (c *Client) LoadState(state json.RawMessage) error {
	if c == nil {
		return ErrClientIsNil
	}
	var dumped dumpedState
	if err := json.Unmarshal(state, &dumped); err != nil {
		return err
	} else if time.Since(dumped.Timestamp) > MaxCachedStateAge {
		return fmt.Errorf("%w (created at %s)", ErrCachedStateTooOld, dumped.Timestamp)
	} else if c.Platform.IsMessenger() && dumped.Configs != nil && !dumped.Configs.MessengerOpenWrite &&
		time.Since(dumped.Timestamp) > MaxCachedStateAgeWithoutOpenWrite {
		return fmt.Errorf("%w (created at %s)", ErrCachedStateWithoutOpenWrite, dumped.Timestamp)
	}

	c.configs = dumped.Configs
	c.configs.SetClient(c)
	c.http.SetConfigs(c.configs)
	c.lastReload = dumped.Timestamp
	c.syncManager = c.newSyncManager()
	c.syncManager.store = dumped.SyncStore
	c.syncManager.syncParams = &c.configs.BrowserConfigTable.LSPlatformMessengerSyncParams
	c.mailboxResnapshot.lastActivity = dumped.MailboxActivity
	c.updateSocketIDs()
	c.packetsSent.Store(uint32(dumped.PacketsSent))
	c.socketWasSynced.Store(true)
	c.Logger.Info().Msg("Loaded state")
	return nil
}

func (c *Client) loadNativeAccount(ctx context.Context) (types.UserInfo, *table.LSTable, error) {
	session := c.GetMessengerNativeSession()
	if session == nil {
		return nil, nil, httpclient.ErrTokenInvalidated
	}
	_, body, err := c.http.MakeGraphQLRequest(ctx, "GetLoggedInUserQuery", map[string]any{
		"profile_pic_small_size": 105,
		"fetch_story_holdout":    false,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load native account: %w", err)
	}
	var envelope graphql.Response[*struct {
		Viewer *struct {
			Actor *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"actor"`
		} `json:"viewer"`
	}]
	if err = json.Unmarshal(body, &envelope); err != nil {
		return nil, nil, fmt.Errorf("failed to parse native account response: %w", err)
	}
	var actorID, actorName string
	if envelope.Data != nil && envelope.Data.Viewer != nil && envelope.Data.Viewer.Actor != nil {
		actorID = envelope.Data.Viewer.Actor.ID
		actorName = envelope.Data.Viewer.Actor.Name
	}
	if actorID == "" || actorID == "0" {
		if err = envelope.AsError(); err != nil {
			return nil, nil, fmt.Errorf("failed to load native account: %w", err)
		}
		return nil, nil, httpclient.ErrUserIDIsZero
	}
	cfg := c.configs.BrowserConfigTable
	cfg.CurrentUserInitialData.AccountID = actorID
	cfg.CurrentUserInitialData.UserID = actorID
	cfg.CurrentUserInitialData.Name = actorName
	cfg.CurrentUserInitialData.AppID = cmp.Or(session.AppID, useragent.MessengerLiteAndroidAppID)
	if cfg.MessengerWebInitData.SessionID == "" && session.DeviceID != uuid.Nil {
		cfg.MessengerWebInitData.SessionID = session.DeviceID.String()
	}
	c.socket.UserID = actorID
	c.syncManager = c.newSyncManager()
	c.lastReload = time.Now()
	return &cfg.CurrentUserInitialData, nil, nil
}

func (c *Client) LoadMessagesPage(ctx context.Context) (types.UserInfo, *table.LSTable, error) {
	if c == nil {
		return nil, nil, ErrClientIsNil
	} else if c.UseNativeTransport() {
		return c.loadNativeAccount(ctx)
	} else if !c.cookies.IsLoggedIn() {
		return nil, nil, httpclient.ErrTokenInvalidated
	}

	moduleLoader := httpclient.NewModuleParser(c, c.http, c.configs)
	err := moduleLoader.Load(ctx, c.GetEndpoint("messages"))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load inbox: %w", err)
	}

	c.syncManager = c.newSyncManager()
	ls, err := c.setupConfigs(ctx, moduleLoader.LS)
	if err != nil {
		return nil, nil, err
	}
	c.lastReload = time.Now()
	if ls != nil {
		c.mailboxResnapshot.updateActivity(ls.LSDeleteThenInsertThread)
	}
	currentUser := &c.configs.BrowserConfigTable.CurrentUserInitialData
	return currentUser, ls, nil
}

func (c *Client) GetPlatform() types.Platform {
	if c == nil {
		return types.Unset
	}
	return c.Platform
}

func (c *Client) configurePlatformClient() {
	var selectedEndpoints map[string]string
	switch c.Platform {
	case types.Facebook:
		selectedEndpoints = endpoints.FacebookEndpoints
		c.Facebook = &FacebookMethods{client: c}
	case types.FacebookTor:
		selectedEndpoints = endpoints.FacebookTorEndpoints
		c.Facebook = &FacebookMethods{client: c}
	case types.Messenger:
		selectedEndpoints = endpoints.MessengerEndpoints
		c.Facebook = &FacebookMethods{client: c}
	case types.MessengerLiteIOS:
		selectedEndpoints = endpoints.MessengerLiteIOSEndpoints
		c.Facebook = &FacebookMethods{client: c}
		c.MessengerLite = &MessengerLiteMethods{client: c}
	case types.MessengerLiteAndroid:
		selectedEndpoints = endpoints.MessengerLiteAndroidEndpoints
		c.Facebook = &FacebookMethods{client: c}
		c.MessengerLite = &MessengerLiteMethods{client: c}
	}

	c.endpoints = selectedEndpoints
}

func (c *Client) SetEventHandler(handler EventHandler) {
	if c == nil {
		return
	}
	c.eventHandler = handler
}

func (c *Client) HandleEvent(ctx context.Context, evt any) {
	if c.eventHandler != nil {
		c.eventHandler(ctx, evt)
	}
}

func (c *Client) Connect(ctx context.Context) error {
	if c == nil {
		return ErrClientIsNil
	} else if !c.IsAuthenticated() {
		return fmt.Errorf("messagix-client: not yet authenticated, cannot connect")
	} else if c.socket.UserID == "0" || c.socket.UserID == "" {
		return fmt.Errorf("messagix-client: socket not configured with user ID")
	}
	if c.UseNativeTransport() {
		return c.connectNative(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	oldCancel := c.stopCurrentConnections.Swap(&cancel)
	if oldCancel != nil {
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
		connectionAttempts := 1
		var reconnectIn time.Duration
		for {
			if ctx.Err() != nil {
				return
			}
			resnapshotSession := c.startMailboxResnapshotSession(&cancel, ctx)
			if resnapshotSession == 0 {
				return
			}
			c.canSendMessages.Clear() // In case we're reconnecting from a normal network error
			connectStart := time.Now()
			err := c.socket.Connect(ctx)
			c.mailboxResnapshot.stopSession(resnapshotSession)
			c.clearSocketSyncWaiters()
			c.canSendMessages.Clear()
			if ctx.Err() != nil {
				zerolog.Ctx(ctx).Warn().
					Err(ctx.Err()).
					AnErr("connect_err", err).
					Msg("Context canceled, stopping connection loop")
				return
			}
			closeCode := websocket.CloseStatus(err)
			// TODO determine if this is the correct thing to fail on
			if closeCode == dgw.CloseStatusUnauthorized {
				c.Logger.Err(err).Msg("Error in connection, exiting")
				c.HandleEvent(ctx, &PermanentErrorEvent{Err: err})
				return
			}
			c.HandleEvent(ctx, &TransientDisconnectEvent{Err: err, ConnectionAttempts: connectionAttempts})
			if time.Since(connectStart) > 2*time.Minute && c.socketWasConnected.Load() {
				// Reconnect immediately after a long successful connection
				reconnectIn = 0
				connectionAttempts = 0
			} else {
				if reconnectIn == 0 {
					reconnectIn = 1 * time.Second
				}
				connectionAttempts += 1
				reconnectIn *= 2
				if reconnectIn > MaxConnectBackoff {
					reconnectIn = MaxConnectBackoff
				}
			}
			if err != nil {
				logLevel := zerolog.ErrorLevel
				if reconnectIn == 0 {
					// Meta closes long-lived connections routinely
					logLevel = zerolog.WarnLevel
				}
				c.Logger.WithLevel(logLevel).Err(err).Dur("reconnect_in", reconnectIn).Msg("Error in connection, reconnecting")
			} else {
				c.Logger.Warn().Dur("reconnect_in", reconnectIn).Msg("Connection closed without error, reconnecting")
			}
			select {
			case <-time.After(reconnectIn):
			case <-ctx.Done():
				return
			}
			c.http.UpdateProxy(ctx, "reconnect")
		}
	}()
	return nil
}

func (c *Client) Disconnect() {
	if c == nil {
		return
	}
	if fn := c.stopCurrentConnections.Load(); fn != nil {
		(*fn)()
	}
	c.mailboxResnapshot.stop()
	if ns := c.nativeSocket.Load(); ns != nil {
		ns.Disconnect()
	}
	c.socket.Disconnect()
	if !c.connectionLoopStopped.WaitTimeout(5 * time.Second) {
		c.Logger.Warn().Msg("Connection loop didn't stop in time")
	}
}

func (c *Client) IsConnected() bool {
	if c == nil {
		return false
	}
	if c.UseNativeTransport() {
		ns := c.nativeSocket.Load()
		return ns != nil && ns.IsConnected()
	}
	return c.socket.IsConnected()
}

func (c *Client) GetEndpoint(name string) string {
	if endpoint, ok := c.endpoints[name]; ok {
		return endpoint
	}
	panic(fmt.Sprintf("messagix-client: endpoint %s not found", name))
}

func (c *Client) IsAuthenticated() bool {
	if c == nil {
		return false
	}
	return c.configs.BrowserConfigTable.CurrentUserInitialData.AccountID != "0"
}

func (c *Client) IsAuthenticatedAndLoaded() bool {
	return c.IsAuthenticated() && c.syncManager != nil
}

func (c *Client) GetCurrentAccount() (types.UserInfo, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if !c.IsAuthenticated() {
		return nil, fmt.Errorf("messagix-client: not yet authenticated")
	}

	return &c.configs.BrowserConfigTable.CurrentUserInitialData, nil
}

func (c *Client) getTaskID() int64 {
	return c.nextTaskID.Add(1)
}

func (c *Client) WaitUntilCanSendMessages(ctx context.Context, timeout time.Duration) error {
	if c == nil {
		return ErrClientIsNil
	}
	select {
	case <-time.After(timeout):
		return fmt.Errorf("timeout waiting for canSendMessages")
	case <-ctx.Done():
		return ctx.Err()
	case <-c.canSendMessages.GetChan():
		return nil
	}
}

func (c *Client) GetLogger() *zerolog.Logger {
	return &c.Logger
}

func (c *Client) ForceReconnect() {
	if c == nil {
		return
	}
	if ns := c.nativeSocket.Load(); ns != nil {
		ns.ForceReconnect()
		return
	}
	c.socket.ForceReconnect()
}

func (c *Client) FetchInitialThreads(ctx context.Context, syncGroup int64) (*table.LSTable, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	tbl, err := c.ExecuteTasks(ctx, &socket.FetchThreadsTask{
		IsAfter:                    0,
		ParentThreadKey:            0,
		ReferenceThreadKey:         0,
		ReferenceActivityTimestamp: 9999999999999,
		AdditionalPagesToFetch:     0,
		Cursor:                     c.GetCursor(syncGroup),
		SyncGroup:                  int(syncGroup),
	})
	if err != nil {
		return nil, err
	}
	c.PostHandlePublishResponse(tbl)
	if c.UseNativeTransport() && tbl != nil {
		tbl.LSUpsertSyncGroupThreadsRange = nil
	}
	return tbl, nil
}

func (c *Client) FetchMoreThreads(ctx context.Context, syncGroup int64) (*socket.KeyStoreData, *table.LSTable, error) {
	if c == nil {
		return nil, nil, ErrClientIsNil
	} else if c.syncManager == nil {
		return nil, nil, nil
	}
	keyStore := c.syncManager.getSyncGroupKeyStore(syncGroup)
	zerolog.Ctx(ctx).Debug().Any("key_store", keyStore).Msg("Current key store for thread sync")
	if keyStore == nil || !keyStore.HasMoreBefore {
		return nil, nil, nil // No more threads
	}

	tbl, err := c.ExecuteTasks(ctx, &socket.FetchThreadsTask{
		IsAfter:                    0,
		ParentThreadKey:            keyStore.ParentThreadKey,
		ReferenceThreadKey:         keyStore.MinThreadKey,
		ReferenceActivityTimestamp: keyStore.MinLastActivityTimestampMs,
		AdditionalPagesToFetch:     0,
		Cursor:                     c.GetCursor(syncGroup),
		SyncGroup:                  int(syncGroup),
	})
	if err != nil {
		return nil, nil, err
	}
	c.PostHandlePublishResponse(tbl)
	if c.UseNativeTransport() && tbl != nil {
		tbl.LSUpsertSyncGroupThreadsRange = nil
	}

	return c.syncManager.getSyncGroupKeyStore(syncGroup), tbl, nil
}
