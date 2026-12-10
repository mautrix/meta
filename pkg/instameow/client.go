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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/exhttp"
	"go.mau.fi/util/exsync"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/endpoints"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type Client struct {
	http    *httpclient.HTTPClient
	configs *httpclient.Configs
	cookies *cookies.Cookies
	log     *zerolog.Logger

	mobileLogin           *mobileLoginState
	caaLogin              *instagramCAALoginState
	webTwoFactor          *instagramWebTwoFactorState
	webAuthPlatform       *instagramAuthPlatformState
	webAccountManager     *instagramWebAccountManagerState
	webCookieConsent      *instagramWebCookieConsentState
	mobileLoginDevice     *types.InstagramLoginDevice
	mobileSession         atomic.Pointer[instagramMobileSession]
	regionHintFetched     atomic.Bool
	nativeSessionLock     sync.Mutex
	saveMobileLoginDevice func(context.Context, types.InstagramLoginDevice) error
	saveNativeSession     func(context.Context, *types.InstagramNativeSession) error
	pigeonSessionID       string

	vettedDeviceNonces       map[string]types.InstagramVettedDeviceNonces
	saveVettedDeviceNonces   func(context.Context, string, types.InstagramVettedDeviceNonces) error
	deleteVettedDeviceNonces func(context.Context, string) error

	socket        atomic.Pointer[dgw.Socket]
	cancelSocket  atomic.Pointer[context.CancelFunc]
	connectionCtx atomic.Pointer[context.Context]
	socketStopped *exsync.Event
	connected     *exsync.Event
	socketRetries int

	mqttBypassSocket      atomic.Pointer[dgw.Socket]
	mqttBypassConnectLock sync.Mutex
	mqttBypassStream      atomic.Pointer[dgw.PersistentStream]
	mqttBypassConnected   *exsync.Event

	streamControllerSocket    atomic.Pointer[dgw.Socket]
	streamControllerStopped   *exsync.Event
	streamControllerConnected atomic.Bool

	ownFBID atomic.Int64

	loadIndexLock        sync.Mutex
	lastReload           time.Time
	lastViewerlessReload time.Time
	viewerlessBackoff    time.Duration

	threadPageLock sync.Mutex
	lastThreadPage time.Time

	noticeCheckLock sync.Mutex
	lastNoticeCheck time.Time

	enableTyping bool

	logRedactedLoginResponses bool

	eventHandler EventHandler

	seqID   atomic.Int64
	seqIDTS time.Time

	failedDeltaSeqID int64
	failedDeltaCount int
}

type EventHandler func(context.Context, slidetypes.ClientEvent) error

var _ httpclient.Client = (*Client)(nil)

type ClientParams struct {
	Cookies       *cookies.Cookies
	Log           zerolog.Logger
	Settings      exhttp.ClientSettings
	SeqID         int64
	SeqIDTS       time.Time
	EventHandler  EventHandler
	DisableTyping bool
	NativeSession *types.InstagramNativeSession
	OwnFBID       int64

	LogRedactedLoginResponses bool

	// MobileLoginDevice and SaveMobileLoginDevice retain one Android installation
	// identity across login processes for the same bridge user.
	MobileLoginDevice     *types.InstagramLoginDevice
	SaveMobileLoginDevice func(context.Context, types.InstagramLoginDevice) error
	SaveNativeSession     func(context.Context, *types.InstagramNativeSession) error

	VettedDeviceNonces       map[string]types.InstagramVettedDeviceNonces
	SaveVettedDeviceNonces   func(context.Context, string, types.InstagramVettedDeviceNonces) error
	DeleteVettedDeviceNonces func(context.Context, string) error
}

func NewClient(params ClientParams) *Client {
	c := &Client{
		cookies:       params.Cookies,
		log:           &params.Log,
		seqIDTS:       params.SeqIDTS,
		socketStopped: exsync.NewEvent(),
		connected:     exsync.NewEvent(),

		mqttBypassConnected:     exsync.NewEvent(),
		streamControllerStopped: exsync.NewEvent(),

		enableTyping: !params.DisableTyping,

		logRedactedLoginResponses: params.LogRedactedLoginResponses,

		saveMobileLoginDevice: params.SaveMobileLoginDevice,
		saveNativeSession:     params.SaveNativeSession,
		pigeonSessionID:       "UFS-" + uuid.NewString() + "-1",

		vettedDeviceNonces:       maps.Clone(params.VettedDeviceNonces),
		saveVettedDeviceNonces:   params.SaveVettedDeviceNonces,
		deleteVettedDeviceNonces: params.DeleteVettedDeviceNonces,
	}
	if params.MobileLoginDevice != nil {
		device := *params.MobileLoginDevice
		c.mobileLoginDevice = &device
	}
	c.seqID.Store(params.SeqID)
	c.ownFBID.Store(params.OwnFBID)
	c.SetInstagramNativeSession(params.NativeSession)
	c.SetEventHandler(params.EventHandler)
	c.configs = httpclient.NewConfigs(c)
	c.http = httpclient.NewHTTPClient(c, c.configs, params.Settings)
	c.http.SetInstagramNativeMode(c.mobileSession.Load() != nil)
	c.socketStopped.Set()
	c.streamControllerStopped.Set()
	return c
}

func (c *Client) SetSaveNativeSession(fn func(context.Context, *types.InstagramNativeSession) error) {
	c.saveNativeSession = fn
}

func (c *Client) SetEventHandler(handler func(context.Context, slidetypes.ClientEvent) error) {
	if handler == nil {
		handler = func(_ context.Context, evt slidetypes.ClientEvent) error {
			if _, ok := evt.(*slidetypes.ReconnectionStateUpdate); ok {
				return nil
			}
			return fmt.Errorf("event handler disabled")
		}
	}
	c.eventHandler = handler
}

func (c *Client) loadIndex(ctx context.Context) error {
	prevConfigs := c.configs
	c.configs = httpclient.NewConfigs(c)
	c.http.SetConfigs(c.configs)
	moduleLoader := httpclient.NewModuleParser(c, c.http, c.configs)
	moduleLoader.LS = nil
	err := moduleLoader.Load(ctx, c.GetEndpoint("messages"))
	if err == nil && c.cookies.IsLoggedIn() && !c.IsAuthenticated() {
		c.lastViewerlessReload = time.Now()
		c.viewerlessBackoff = min(max(c.viewerlessBackoff*2, time.Minute), 15*time.Minute)
		err = ErrInboxMissingViewer
	}
	if err != nil {
		if prevConfigs != nil {
			c.configs = prevConfigs
			c.http.SetConfigs(prevConfigs)
		}
		return fmt.Errorf("failed to load inbox: %w", err)
	}
	authenticated := c.IsAuthenticated()
	c.configs.Setup(authenticated)
	c.lastReload = time.Now()
	c.viewerlessBackoff = 0

	state, err := c.DumpState()
	if err != nil {
		return fmt.Errorf("failed to dump state: %w", err)
	}
	err = c.eventHandler(ctx, &slidetypes.ReconnectionStateUpdate{State: state})
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to send reconnection state update")
	}
	return nil
}

func (c *Client) ReloadIndex(ctx context.Context) (bool, error) {
	if c == nil {
		return false, ErrClientIsNil
	}
	c.loadIndexLock.Lock()
	defer c.loadIndexLock.Unlock()
	if c.HasNativeSession() {
		if _, _, err := c.fetchNativeMailbox(ctx); err != nil {
			return false, err
		} else if c.socket.Load() == nil {
			c.makeNewSocket()
		}
		c.saveNativeReload(ctx)
		return true, nil
	} else if time.Since(c.lastReload) < 15*time.Minute {
		zerolog.Ctx(ctx).Debug().
			Time("last_reload", c.lastReload).
			Msg("Not reloading again as last reload was recent")
		return false, nil
	} else if time.Since(c.lastViewerlessReload) < c.viewerlessBackoff {
		return false, ErrInboxMissingViewer
	}
	err := c.loadIndex(ctx)
	if err != nil {
		return false, err
	}
	if s := c.socket.Load(); s != nil {
		s.DeviceID = c.configs.BrowserConfigTable.IGDMqttWebDeviceID.ClientID
		s.UserID = c.configs.BrowserConfigTable.PolarisViewer.Data.Fbid
		if scs := c.streamControllerSocket.Load(); scs != nil {
			scs.DeviceID = c.configs.BrowserConfigTable.IGDMqttWebDeviceID.ClientID
			scs.UserID = c.configs.BrowserConfigTable.PolarisViewer.ID
		}
		c.mqttBypassConnectLock.Lock()
		if mbs := c.mqttBypassSocket.Load(); mbs != nil {
			mbs.DeviceID = c.configs.BrowserConfigTable.IGDMqttWebDeviceID.ClientID
		}
		c.mqttBypassConnectLock.Unlock()
	} else {
		c.makeNewSocket()
	}
	return true, nil
}

func (c *Client) LoadIndex(ctx context.Context) (*types.PolarisViewer, *slidetypes.Mailbox, error) {
	if c == nil {
		return nil, nil, ErrClientIsNil
	}
	c.loadIndexLock.Lock()
	defer c.loadIndexLock.Unlock()
	if !c.cookies.IsLoggedIn() {
		return nil, nil, httpclient.ErrTokenInvalidated
	} else if c.HasNativeSession() {
		return c.loadNativeInbox(ctx)
	}
	if time.Since(c.lastReload) < 5*time.Minute {
		zerolog.Ctx(ctx).Debug().
			Time("last_reload", c.lastReload).
			Msg("Not reloading again as last reload was recent")
	} else {
		err := c.loadIndex(ctx)
		if err != nil {
			return nil, nil, err
		}
	}
	c.makeNewSocket()
	mailbox, err := c.GetMailbox(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get mailbox: %w", err)
	} else if mailbox.GetMailbox() == nil {
		return nil, nil, ErrMailboxMissing
	}
	c.seqID.Store(mailbox.Mailbox.UQSeqID)
	c.seqIDTS = time.Now()
	return &c.configs.BrowserConfigTable.PolarisViewer, mailbox.Mailbox, nil
}

func (c *Client) loadNativeInbox(ctx context.Context) (*types.PolarisViewer, *slidetypes.Mailbox, error) {
	c.makeNewSocket()
	mailbox, snapshotAt, err := c.fetchNativeMailbox(ctx)
	if err != nil {
		return nil, nil, err
	}
	c.seqID.Store(mailbox.UQSeqID)
	c.seqIDTS = cmp.Or(snapshotAt, time.Now())
	c.saveNativeReload(ctx)
	return &c.configs.BrowserConfigTable.PolarisViewer, mailbox, nil
}

func (c *Client) setNativeViewer(viewer *directtypes.User) {
	pk := strconv.FormatInt(viewer.PK, 10)
	cfg := c.configs.BrowserConfigTable
	cfg.CurrentUserInitialData.IGUserEIMU = strconv.FormatInt(viewer.InteropMessagingUserFBID, 10)
	cfg.CurrentUserInitialData.NonFacebookUserID = string(viewer.FBIDV2)
	cfg.PolarisViewer = types.PolarisViewer{
		ID: pk,
		Data: types.ViewerData{
			ID:            pk,
			Fbid:          string(viewer.FBIDV2),
			FullName:      viewer.FullName,
			Username:      viewer.Username,
			ProfilePicURL: viewer.ProfilePicURL,
		},
	}
}

func (c *Client) saveNativeReload(ctx context.Context) {
	c.lastReload = time.Now()
	state, err := c.DumpState()
	if err == nil {
		err = c.eventHandler(ctx, &slidetypes.ReconnectionStateUpdate{State: state})
	}
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to send reconnection state update")
	}
}

func (c *Client) GetOwnFBID() int64 {
	if c != nil && c.HasNativeSession() {
		if fbid := c.ownFBID.Load(); fbid != 0 {
			return fbid
		}
	}
	if c == nil || c.configs == nil ||
		c.configs.BrowserConfigTable.CurrentUserInitialData.IGUserEIMU == "" ||
		c.configs.BrowserConfigTable.PolarisViewer.Data.Fbid != c.configs.BrowserConfigTable.CurrentUserInitialData.NonFacebookUserID {
		return 0
	}
	fbid, _ := strconv.ParseInt(c.configs.BrowserConfigTable.CurrentUserInitialData.IGUserEIMU, 10, 64)
	return fbid
}

func (c *Client) GetCookies() *cookies.Cookies {
	if c == nil {
		return nil
	}
	return c.cookies
}

func (c *Client) GetEndpoint(name string) string {
	return endpoints.InstagramEndpoints[name]
}

func (c *Client) GetPlatform() types.Platform {
	return types.Instagram
}

func (c *Client) IsAuthenticated() bool {
	return c != nil && c.cookies.IsLoggedIn() && c.configs.BrowserConfigTable.PolarisViewer.ID != ""
}

func (c *Client) GetLogger() *zerolog.Logger {
	return c.log
}

func (c *Client) SetLogger(logger zerolog.Logger) {
	c.log = &logger
}

func (c *Client) GetHTTP() *httpclient.HTTPClient {
	if c == nil {
		return nil
	}
	return c.http
}

type dumpedState struct {
	Configs   *httpclient.Configs
	Timestamp time.Time
}

const MaxCachedStateAge = 24 * time.Hour

var ErrCachedStateTooOld = errors.New("cached state is too old")
var ErrClientIsNil = errors.New("client is nil")
var ErrMailboxMissing = errors.New("mailbox missing from response")
var ErrInboxMissingViewer = errors.New("inbox page didn't include the logged-in viewer")
var ErrNativeSessionMissing = errors.New("native Instagram session missing")
var ErrNativeUserNotFound = errors.New("native Instagram user not found")

func (c *Client) LoadState(state json.RawMessage) error {
	if c == nil {
		return ErrClientIsNil
	}
	var dumped dumpedState
	if err := json.Unmarshal(state, &dumped); err != nil {
		return err
	} else if !dumped.Timestamp.IsZero() && time.Since(dumped.Timestamp) > MaxCachedStateAge {
		return fmt.Errorf("%w (created at %s)", ErrCachedStateTooOld, dumped.Timestamp)
	}

	c.configs = dumped.Configs
	c.configs.SetClient(c)
	c.http.SetConfigs(c.configs)
	c.lastReload = dumped.Timestamp
	c.makeNewSocket()
	return nil
}

func (c *Client) SetSeqID(seqID int64, ts time.Time) {
	if c != nil {
		c.seqID.Store(seqID)
		c.seqIDTS = ts
	}
}

func (c *Client) HasSeqID() bool {
	return c != nil && c.seqID.Load() != 0
}

func (c *Client) DumpState() (json.RawMessage, error) {
	if c == nil || c.configs == nil {
		return nil, nil
	}
	return json.Marshal(&dumpedState{
		Configs:   c.configs,
		Timestamp: c.lastReload,
	})
}

func isAccountError(err error) bool {
	return errors.Is(err, httpclient.ErrChallengeRequired) ||
		errors.Is(err, httpclient.ErrCheckpointRequired) ||
		errors.Is(err, httpclient.ErrAccountSuspended) ||
		errors.Is(err, httpclient.ErrConsentRequired) ||
		errors.Is(err, httpclient.ErrTokenInvalidated)
}

func (c *Client) checkResponseError(err error) {
	if isAccountError(err) {
		_ = c.eventHandler(context.TODO(), &slidetypes.AuthError{Error: err})
	}
}
