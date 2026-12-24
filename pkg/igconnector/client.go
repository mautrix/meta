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

package igconnector

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exsync"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

type IGClient struct {
	Main      *IGConnector
	Client    *instameow.Client
	LoginMeta *metaid.UserLoginMetadata
	UserLogin *bridgev2.UserLogin
	Ghost     *bridgev2.Ghost

	caughtUp     *exsync.Event
	catchingUpTo int64

	pendingGroupCreations  *exsync.Set[string]
	recentNativeItems      *exsync.RingBuffer[string, string]
	recentNativePolls      *exsync.RingBuffer[int64, networkid.MessageID]
	missingThreads         *exsync.Set[string]
	nativeUsersWithoutFBID *exsync.Map[int64, *directtypes.User]

	stopConnectAttempt           atomic.Pointer[context.CancelFunc]
	vettedDeviceNonceLock        sync.Mutex
	nextVettedDeviceNonceRefresh time.Time
	stopChatBackfill             atomic.Pointer[context.CancelFunc]
	chatBackfillLock             sync.Mutex
	newLogin                     bool
	resyncChatsSince             atomic.Pointer[time.Time]
	pushRegistrationLock         sync.Mutex
	resetReconnecting            atomic.Bool
	waitMailboxProcessed         atomic.Pointer[chan struct{}]
	permanentErrored             atomic.Bool
	rejectedResnapshot           atomic.Bool
	webPushStaleReported         atomic.Bool
	webPushChecking              atomic.Bool
	webPushCandidates            *exsync.Set[networkid.PortalID]
	stopPeriodicReconnect        atomic.Pointer[context.CancelFunc]
	accountStateRechecks         atomic.Int32
	lastFullReconnect            time.Time

	stickerLock          sync.Mutex
	stickerTray          []*slidetypes.StickerTraySection
	stickerTrayErr       error
	stickerTrayFetchedAt time.Time
	stickerPacks         *exsync.Map[string, cachedStickerPack]
	stickerPackLock      exsync.KeyedMutex[string]
}

func (ic *IGConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	loginMetadata := login.Metadata.(*metaid.UserLoginMetadata)
	if login.Client != nil {
		login.Client.Disconnect()
	}
	c := &IGClient{
		Main:      ic,
		LoginMeta: loginMetadata,
		UserLogin: login,
		caughtUp:  exsync.NewEvent(),

		pendingGroupCreations: exsync.NewSet[string](),
		recentNativeItems:     exsync.NewRingBuffer[string, string](128),
		recentNativePolls:     exsync.NewRingBuffer[int64, networkid.MessageID](128),
		missingThreads:        exsync.NewSet[string](),
		webPushCandidates:     exsync.NewSet[networkid.PortalID](),
		stickerPacks:          exsync.NewMap[string, cachedStickerPack](),

		nativeUsersWithoutFBID: exsync.NewMap[int64, *directtypes.User](),
	}
	login.Client = c
	return nil
}

var _ bridgev2.NetworkAPI = (*IGClient)(nil)

func (ic *IGClient) saveNativeSession(ctx context.Context, session *types.InstagramNativeSession) error {
	ic.LoginMeta.InstagramNativeSession = session
	return ic.UserLogin.Save(ctx)
}

func (ic *IGClient) ensureIGClient() {
	if ic.LoginMeta.Cookies != nil && ic.Client == nil && ic.LoginMeta.Platform == types.Instagram {
		ic.LoginMeta.Cookies.Platform = ic.LoginMeta.Platform
		ic.Client = instameow.NewClient(instameow.ClientParams{
			Cookies:           ic.LoginMeta.Cookies,
			Log:               ic.UserLogin.Log.With().Str("component", "instameow").Logger(),
			Settings:          ic.Main.Bridge.GetHTTPClientSettings(),
			EventHandler:      ic.handleIGEvent,
			DisableTyping:     ic.Main.Config.DisableTyping,
			NativeSession:     ic.LoginMeta.InstagramNativeSession,
			OwnFBID:           metaid.ParseUserLoginID(ic.UserLogin.ID),
			SaveNativeSession: ic.saveNativeSession,

			LogRedactedLoginResponses: ic.Main.Config.LogRedactedLoginResponses,
		})
		if ic.Main.Config.ProxyOther && ic.Main.Bridge.Config.Proxy.IsConfigured() {
			ic.Client.GetHTTP().GetNewProxy = ic.Main.Bridge.GetProxy
		}
	}
}

func (ic *IGClient) Connect(ctx context.Context) {
	if ic.LoginMeta.Platform != types.Instagram {
		ic.permanentErrored.Store(true)
		ic.UserLogin.BridgeState.Send(status.BridgeState{StateEvent: status.StateBadCredentials, Error: MetaNotInstagram})
		return
	}
	ic.UserLogin.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnecting})
	mailboxCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ic.stopConnectAttempt.Store(&cancel)
	ic.ensureIGClient()
	seqID, seqTS, err := ic.Main.DB.GetIGSeqID(ctx, ic.UserLogin.ID)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get seq ID")
	} else if seqID != 0 {
		if ic.Client != nil && ic.Main.Config.CacheConnectionState {
			zerolog.Ctx(ctx).Debug().
				Int64("seq_id", seqID).
				Time("seq_ts", seqTS).
				Msg("Using saved seq ID")
			ic.Client.SetSeqID(seqID, seqTS)
		}
	} else {
		zerolog.Ctx(ctx).Debug().Msg("No saved seq ID")
	}
	ic.connectWithRetry(mailboxCtx, ctx, 0)
	if ic.IsLoggedIn() {
		go ic.refreshVettedDeviceNonces(ctx, false)
	}
}

const MaxConnectRetries = 10

func (ic *IGClient) errorToBridgeState(ctx context.Context, err error) (state *status.BridgeState) {
	if errors.Is(err, httpclient.ErrTokenInvalidated) {
		state = &status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      MetaCookieRemoved,
		}
		if errors.Is(err, httpclient.ErrTokenInvalidatedRedirect) {
			state.Error = MetaRedirectedToLoginPage
		} else if errors.Is(err, httpclient.ErrUserIDIsZero) {
			state.Error = MetaUserIDIsZero
		}
		if ic.LoginMeta.InstagramNativeSession == nil {
			ic.Main.saveInstagramWebDevice(ctx, ic.UserLogin.User, ic.LoginMeta.Cookies)
		}
		ic.LoginMeta.Cookies = nil
		err = ic.UserLogin.Save(ctx)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save user login after clearing cookies")
		}
	} else if errors.Is(err, httpclient.ErrChallengeRequired) {
		state = &status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      IGChallengeRequired,
			UserAction: status.UserActionRestart,
			Info:       map[string]any{"open_url": httpclient.GetErrorRedirectURL(err)},
		}
	} else if errors.Is(err, httpclient.ErrAccountSuspended) {
		state = &status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      IGAccountSuspended,
			UserAction: status.UserActionRestart,
			Info:       map[string]any{"open_url": httpclient.GetErrorRedirectURL(err)},
		}
	} else if errors.Is(err, httpclient.ErrCheckpointRequired) {
		state = &status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      FBCheckpointRequired,
			UserAction: status.UserActionRestart,
			Info:       map[string]any{"open_url": httpclient.GetErrorRedirectURL(err)},
		}
	} else if errors.Is(err, httpclient.ErrConsentRequired) {
		state = &status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      IGConsentRequired,
			UserAction: status.UserActionRestart,
			Info:       map[string]any{"open_url": httpclient.GetErrorRedirectURL(err)},
		}
	} else if errors.Is(err, types.ErrContentUnavailable) {
		state = &status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      IGAccountRestricted,
			UserAction: status.UserActionRestart,
			Info:       map[string]any{"open_url": "https://www.instagram.com/"},
		}
	}
	if state != nil && !ic.permanentErrored.Load() {
		ic.Disconnect()
		ic.permanentErrored.Store(true)
		if state.UserAction == status.UserActionRestart {
			ic.scheduleAccountStateRecheck()
		}
	}
	return
}

func (ic *IGClient) connectWithRetry(retryCtx, ctx context.Context, attempts int) {
	if retryCtx.Err() != nil {
		return
	}
	ic.ensureIGClient()
	cli := ic.Client
	if cli == nil {
		ic.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateBadCredentials,
			Error:      MetaNotLoggedIn,
		})
		return
	}
	if !cli.GetHTTP().UpdateProxy(ctx, "connect") {
		ic.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      MetaProxyUpdateFail,
		})
		return
	}
	ic.permanentErrored.Store(false)
	if attempts > 0 {
		retryIn := time.Duration(1<<attempts) * time.Second
		zerolog.Ctx(ctx).Debug().Stringer("retry_in", retryIn).Msg("Sleeping before retrying connection")
		select {
		case <-time.After(retryIn):
		case <-retryCtx.Done():
			zerolog.Ctx(ctx).Err(ctx.Err()).Msg("Connection cancelled during sleep")
			return
		}
	} else if state, lastUsed, err := ic.Main.DB.GetReconnectionState(ctx, ic.UserLogin.ID); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get reconnection state")
	} else if state == nil {
		zerolog.Ctx(ctx).Debug().Msg("No saved reconnection state")
	} else if !ic.Main.Config.CacheConnectionState {
		zerolog.Ctx(ctx).Debug().Msg("Not using saved reconnection state as it's disabled in the config")
	} else if err = cli.LoadState(state); err != nil {
		zerolog.Ctx(ctx).Debug().Err(err).
			Time("last_used", lastUsed).
			Msg("Failed to load reconnection state")
	} else if cli.HasSeqID() {
		ic.schedulePeriodicReconnect(ctx)
		zerolog.Ctx(ctx).Debug().
			Time("last_used", lastUsed).
			Msg("Reconnecting with cached state")
		go cli.Connect(ctx)
		return
	}
	var currentUser *types.PolarisViewer
	var mailbox *slidetypes.Mailbox
	var err error
	if cli.HasSeqID() {
		zerolog.Ctx(ctx).Debug().Msg("Seq ID already stored, only reloading index")
		_, err = cli.ReloadIndex(ctx)
	} else {
		currentUser, mailbox, err = cli.LoadIndex(ctx)
	}
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to load index")
		if state := ic.errorToBridgeState(ctx, err); state != nil {
			ic.UserLogin.BridgeState.Send(*state)
		} else if lsErr := (&types.ErrorResponse{}); errors.As(err, &lsErr) {
			if errors.Is(err, types.ErrPleaseReloadPage) {
				err = ic.Main.DB.DeleteReconnectionState(ctx, ic.UserLogin.ID)
				if err != nil {
					zerolog.Ctx(ctx).Err(err).Msg("Failed to delete reconnection state after please reload page error")
				} else {
					zerolog.Ctx(ctx).Debug().Msg("Deleted reconnection state after please reload page error")
				}
			}
			stateEvt := status.StateUnknownError
			if lsErr.ErrorCode == 1357053 {
				stateEvt = status.StateBadCredentials
				ic.permanentErrored.Store(true)
			} else if attempts < MaxConnectRetries {
				stateEvt = status.StateTransientDisconnect
			}
			ic.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: stateEvt,
				Error:      status.BridgeStateErrorCode(fmt.Sprintf("meta-lserror-%d", lsErr.ErrorCode)),
				Message:    "Instagram returned an error while connecting",
				Info:       map[string]any{"go_error": lsErr.Error()},
			})
			if stateEvt == status.StateTransientDisconnect {
				ic.connectWithRetry(retryCtx, ctx, attempts+1)
			}
		} else if gqlErr := (&types.GraphQLError{}); errors.As(err, &gqlErr) {
			// TODO determine if this should retry
			ic.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: status.StateUnknownError,
				Error:      MetaGraphQLError,
				Message:    gqlErr.Message,
			})
		} else if attempts < MaxConnectRetries && (errors.Is(err, instameow.ErrInboxMissingViewer) || (cli.HasNativeSession() && (isInstagramTimeout(err) ||
			errors.Is(err, httpclient.ErrRequestFailed) ||
			errors.Is(err, httpclient.ErrResponseReadFailed)))) {
			ic.UserLogin.BridgeState.Send(status.BridgeState{
				StateEvent: status.StateTransientDisconnect,
				Error:      MetaConnectError,
			})
			ic.connectWithRetry(retryCtx, ctx, attempts+1)
		} else {
			ic.UserLogin.BridgeState.Send(status.BridgeState{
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

	if mailbox != nil {
		ic.connectWithMailbox(ctx, retryCtx, currentUser, mailbox)
	}
	if retryCtx.Err() != nil {
		zerolog.Ctx(ctx).Err(ctx.Err()).Msg("Connection cancelled")
		return
	}
	ic.schedulePeriodicReconnect(ctx)
	zerolog.Ctx(ctx).Debug().Msg("Processed index, connecting to DGW")
	go ic.Client.Connect(ctx)
}

func (ic *IGClient) connectWithMailbox(ctx, retryCtx context.Context, currentUser *types.PolarisViewer, mailbox *slidetypes.Mailbox) {
	var err error
	ic.Ghost, err = ic.Main.Bridge.GetGhostByID(ctx, networkid.UserID(ic.UserLogin.ID))
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get own ghost")
		ic.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      MetaConnectError,
		})
		return
	}

	ic.UserLogin.RemoteProfile.Name = currentUser.GetName()
	ic.UserLogin.RemoteProfile.Username = currentUser.GetUsername()
	ic.UserLogin.RemoteName = cmp.Or(ic.UserLogin.RemoteProfile.Name, ic.UserLogin.RemoteProfile.Username)
	// TODO update ghost avatar first?
	ic.UserLogin.RemoteProfile.Avatar = ic.Ghost.AvatarMXC
	meta := ic.UserLogin.Metadata.(*metaid.UserLoginMetadata)
	if meta.IGID == "" {
		meta.IGID = currentUser.ID
		err = ic.UserLogin.Save(ctx)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save user login after updating IGID")
		}
	}

	zerolog.Ctx(ctx).Debug().Msg("Processing inbox")
	ic.processMailbox(ctx, retryCtx, mailbox)
}

func (ic *IGClient) Disconnect() {
	ic.cancelPeriodicReconnect()
	ic.permanentErrored.Store(false)
	if stopConnectAttempt := ic.stopConnectAttempt.Swap(nil); stopConnectAttempt != nil {
		(*stopConnectAttempt)()
	}
	if stopChatBackfill := ic.stopChatBackfill.Swap(nil); stopChatBackfill != nil {
		(*stopChatBackfill)()
	}
	if cli := ic.Client; cli != nil {
		cli.Disconnect()
		ic.Client = nil
	}
}

func (ic *IGClient) IsLoggedIn() bool {
	return ic.LoginMeta.Cookies != nil && !ic.permanentErrored.Load()
}

func (ic *IGClient) IsThisUser(ctx context.Context, userID networkid.UserID) bool {
	return networkid.UserLoginID(userID) == ic.UserLogin.ID
}

func (ic *IGClient) LogoutRemote(ctx context.Context) {
	cli := ic.Client
	if cli == nil {
		ic.ensureIGClient()
		if cli = ic.Client; cli != nil && !cli.GetHTTP().UpdateProxy(ctx, "logout") {
			cli = nil
		}
	}
	if cli != nil {
		if err := cli.Logout(ctx); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to log out of Instagram")
		}
	}
	ic.Disconnect()
	ic.LoginMeta.Cookies = nil
}

func (ic *IGClient) refreshVettedDeviceNonces(ctx context.Context, force bool) {
	ic.vettedDeviceNonceLock.Lock()
	defer ic.vettedDeviceNonceLock.Unlock()
	if !force && time.Now().Before(ic.nextVettedDeviceNonceRefresh) {
		return
	}
	cli := ic.Client
	session := ic.LoginMeta.InstagramNativeSession
	if cli == nil || session == nil || session.UserID == "" {
		return
	}
	log := zerolog.Ctx(ctx)
	stored, err := ic.Main.DB.GetInstagramVettedDeviceNonces(ctx, ic.UserLogin.UserMXID)
	if err != nil {
		log.Err(err).Msg("Failed to load Instagram vetted device nonces")
		return
	}
	var current *types.InstagramVettedDeviceNonces
	if nonces, ok := stored[session.UserID]; ok {
		if !force && time.Since(time.Unix(nonces.Timestamp, 0)) < vettedDeviceNonceRefreshInterval {
			return
		}
		current = &nonces
	}
	fetchCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	nonces, err := cli.FetchInstagramVettedDeviceNonces(fetchCtx, current)
	if err != nil {
		if ctx.Err() == nil {
			ic.nextVettedDeviceNonceRefresh = time.Now().Add(vettedDeviceNonceRetryInterval)
		}
		log.Warn().Err(err).Msg("Failed to fetch Instagram vetted device nonces")
		return
	} else if nonces == nil {
		ic.nextVettedDeviceNonceRefresh = time.Now().Add(vettedDeviceNonceRefreshInterval)
		log.Debug().Msg("Instagram returned no vetted device nonces")
		return
	}
	ic.nextVettedDeviceNonceRefresh = time.Now().Add(vettedDeviceNonceRefreshInterval)
	if err = ic.Main.DB.PutInstagramVettedDeviceNonces(ctx, ic.UserLogin.UserMXID, session.UserID, *nonces); err != nil {
		log.Err(err).Msg("Failed to save Instagram vetted device nonces")
	}
}

func (ic *IGClient) cancelPeriodicReconnect() {
	if oldCancel := ic.stopPeriodicReconnect.Swap(nil); oldCancel != nil {
		(*oldCancel)()
	}
}

func (ic *IGClient) schedulePeriodicReconnect(ctx context.Context) {
	cli := ic.Client
	if cli == nil {
		return
	}
	if cli.HasNativeSession() {
		ctx, cancel := context.WithCancel(ctx)
		if oldCancel := ic.stopPeriodicReconnect.Swap(&cancel); oldCancel != nil {
			(*oldCancel)()
		}
		go func() {
			defer cancel()
			ticker := time.NewTicker(vettedDeviceNonceCheckInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					ic.refreshVettedDeviceNonces(ctx, false)
				case <-ctx.Done():
					return
				}
			}
		}()
		return
	}
	if ic.Main.Config.ForceRefreshIntervalSeconds <= 0 {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	if oldCancel := ic.stopPeriodicReconnect.Swap(&cancel); oldCancel != nil {
		(*oldCancel)()
	}
	interval := time.Duration(ic.Main.Config.ForceRefreshIntervalSeconds) * time.Second
	interval -= rand.N(interval / 10)
	ic.UserLogin.Log.Info().Stringer("interval", interval).Msg("Periodic reconnect scheduled")
	go func() {
		defer cancel()
		select {
		case <-time.After(interval):
			ic.UserLogin.Log.Info().Msg("Doing periodic reconnect")
			ic.FullReconnect(false, true)
		case <-ctx.Done():
		}
	}()
}

const accountStateRecheckBaseDelay = 5 * time.Minute
const (
	vettedDeviceNonceRefreshInterval = 24 * time.Hour
	vettedDeviceNonceRetryInterval   = 6 * time.Hour
	vettedDeviceNonceCheckInterval   = time.Hour
)

func (ic *IGClient) scheduleAccountStateRecheck() {
	attempt := ic.accountStateRechecks.Add(1) - 1
	delay := accountStateRecheckBaseDelay << min(attempt, 8)
	if maxDelay := time.Duration(ic.Main.Config.ForceRefreshIntervalSeconds) * time.Second; maxDelay > 0 && delay > maxDelay {
		delay = maxDelay
	}
	ctx, cancel := context.WithCancel(ic.Main.Bridge.BackgroundCtx)
	if oldCancel := ic.stopPeriodicReconnect.Swap(&cancel); oldCancel != nil {
		(*oldCancel)()
	}
	ic.UserLogin.Log.Info().Stringer("delay", delay).Msg("Scheduled reconnect to check if the account state was resolved")
	go func() {
		defer cancel()
		select {
		case <-time.After(delay):
			ic.UserLogin.Log.Info().Msg("Reconnecting to check if the account state was resolved")
			ic.FullReconnect(false, true)
		case <-ctx.Done():
		}
	}()
}

func (ic *IGClient) reconnectAfterNetworkReset() {
	if !ic.resetReconnecting.CompareAndSwap(false, true) {
		return
	}
	defer ic.resetReconnecting.Store(false)
	ic.UserLogin.BridgeState.StopUnknownErrorReconnect()
	ic.Disconnect()
	ic.Connect(ic.UserLogin.Log.WithContext(ic.Main.Bridge.BackgroundCtx))
}

func (ic *IGClient) FullReconnect(seqIDOnly, reconnectionStateOnly bool) {
	if ic.LoginMeta.Cookies == nil {
		return
	}
	ctx := ic.UserLogin.Log.WithContext(ic.Main.Bridge.BackgroundCtx)
	ic.Disconnect()
	var err error
	if seqIDOnly {
		if _, seqTS, err := ic.Main.DB.GetIGSeqID(ctx, ic.UserLogin.ID); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to get seq ID before deleting it")
		} else if !seqTS.IsZero() {
			ic.resyncChatsSince.Store(&seqTS)
		}
		err = ic.Main.DB.DeleteIGSeqID(ctx, ic.UserLogin.ID)
	} else if reconnectionStateOnly {
		err = ic.Main.DB.DeleteReconnectionStateOnly(ctx, ic.UserLogin.ID)
	} else {
		err = ic.Main.DB.DeleteReconnectionState(ctx, ic.UserLogin.ID)
	}
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to delete reconnection state")
	}
	ic.Connect(ctx)
	ic.lastFullReconnect = time.Now()
}

func (ic *IGClient) canReconnect() bool {
	return time.Since(ic.lastFullReconnect) > time.Duration(ic.Main.Config.MinFullReconnectIntervalSeconds)*time.Second && ic.LoginMeta.Cookies != nil
}
