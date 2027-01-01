package igconnector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/status"

	"go.mau.fi/util/l10n"
	"go.mau.fi/util/shape"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

const (
	FlowIDCookies = "instagram"

	LoginStepIDCookies  = "fi.mau.meta.cookies"
	LoginStepIDComplete = "fi.mau.meta.complete"

	instagramWebLoggedInURLPattern = "^https://www\\.instagram\\.com/(?:direct/(?:inbox/|t/[0-9]+/)?|accounts/onetap/)?(?:\\?.*)?$"
)

const instagramInitJS = `if (/(^|\.)instagram\.com$/.test(location.hostname) && navigator.maxTouchPoints > 0) {
	Object.defineProperty(Navigator.prototype, "maxTouchPoints", {get: () => 0})
	const matchMedia = window.matchMedia.bind(window)
	window.matchMedia = query => matchMedia(String(query)
		.replace(/\(\s*hover\s*:\s*none\s*\)/gi, "(hover: hover)")
		.replace(/\(\s*pointer\s*:\s*coarse\s*\)/gi, "(pointer: fine)"))
}`

const instagramExtractJS = `(() => {
	if (window.mautrixInstagramLogin || !/(^|\.)instagram\.com$/.test(location.hostname)) {
		return Promise.resolve({})
	}
	window.mautrixInstagramLogin = true
	const config = name => {
		try {
			return require(name)
		} catch {}
	}
	const started = Date.now()
	const clicked = new Set()
	const declineCookies = setInterval(() => {
		const initial = config("InitialCookieConsent")
		const polaris = config("PolarisCookieConsent")
		const shown = initial?.shouldShowCookieBanner || polaris?.should_show_consent_dialog
		const dialogs = shown ? [...document.querySelectorAll("div[role=dialog]")].filter(dialog => /cookie/i.test(dialog.textContent)) : []
		const controls = dialogs.flatMap(dialog => [...dialog.querySelectorAll("button, [role=button]")])
		const label = control => (control.getAttribute("aria-label") || control.textContent || "").trim().toLowerCase()
		const decline = controls.find(control => ["decline optional cookies", "only allow essential cookies"].includes(label(control)))
		const fallback = !decline && !clicked.size && dialogs
			.map(dialog => dialog.querySelectorAll("button"))
			.find(buttons => buttons.length > 1)
		if (decline && !clicked.has(decline)) {
			clicked.add(decline)
			decline.click()
		} else if (fallback) {
			fallback[fallback.length - 1].click()
		}
		if (fallback || (clicked.size && !decline) || (initial && polaris && !shown) || Date.now() - started > 30000) {
			clearInterval(declineCookies)
		}
	}, 500)
	return Promise.resolve({})
})()`

func (ic *IGConnector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	switch flowID {
	case FlowIDAndroidNative:
		return &MetaNativeLogin{User: user, Main: ic, nativeLogin: true}, nil
	case FlowIDWebNative:
		return &MetaNativeLogin{
			User: user,
			Main: ic,
		}, nil
	case FlowIDCookies:
	default:
		return nil, bridgev2.ErrInvalidLoginFlowID
	}

	return &MetaCookieLogin{
		User: user,
		Main: ic,
	}, nil
}

var (
	loginFlowInstagram = bridgev2.LoginFlow{
		Name:        msgFlowCookiesName.Message(),
		Description: msgFlowCookiesDescription.Message(),
		ID:          FlowIDCookies,
	}
)

func (ic *IGConnector) GetLoginFlows() []bridgev2.LoginFlow {
	return []bridgev2.LoginFlow{loginFlowInstagramNative, loginFlowInstagram, loginFlowInstagramPassword}
}

type MetaCookieLogin struct {
	User *bridgev2.User
	Main *IGConnector
}

var _ bridgev2.LoginProcessCookies = (*MetaCookieLogin)(nil)

func cookieListToFields(cookies []cookies.MetaCookieName, domain string, required bool) []bridgev2.LoginCookieField {
	fields := make([]bridgev2.LoginCookieField, len(cookies))
	for i, cookie := range cookies {
		fields[i] = bridgev2.LoginCookieField{
			ID:       string(cookie),
			Required: required,
			Sources: []bridgev2.LoginCookieFieldSource{
				{
					Type:         bridgev2.LoginCookieTypeCookie,
					Name:         string(cookie),
					CookieDomain: domain,
				},
			},
		}
	}
	return fields
}

func (m *MetaCookieLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	step := &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeCookies,
		StepID:       LoginStepIDCookies,
		Instructions: msgStepCookiesInstructions.Message(),
		CookiesParams: &bridgev2.LoginCookiesParams{
			URL:            "https://www.instagram.com/accounts/login/",
			UserAgentHints: []bridgev2.UserAgentHint{bridgev2.UserAgentHintDesktop},
			Fields: append(
				cookieListToFields(cookies.IGRequiredCookies, "instagram.com", true),
				cookieListToFields(cookies.IGOptionalCookies, "instagram.com", false)...,
			),
			WaitForURLPattern: instagramWebLoggedInURLPattern,
			InitJS:            instagramInitJS,
			ExtractJS:         instagramExtractJS,
		},
	}
	if deviceCookies, err := m.Main.loadInstagramWebDeviceCookies(ctx, m.User); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to load Instagram web device for cookie login")
	} else if len(deviceCookies.GetNames()) > 0 {
		step.CookiesParams.InitialCookies = instagramWebviewCookies(
			deviceCookies,
			string(cookies.IGCookieMachineID),
			string(cookies.IGCookieDeviceID),
			string(cookies.MetaCookieDatr),
		)
	}
	return step, nil
}

func (m *MetaCookieLogin) Cancel() {}

func getInstaClient(ctx context.Context, log zerolog.Logger, conn *IGConnector, c *cookies.Cookies, useProxy bool) (*instameow.Client, error) {
	client := instameow.NewClient(instameow.ClientParams{
		Cookies:                   c,
		Log:                       log,
		Settings:                  conn.Bridge.GetHTTPClientSettings(),
		DisableTyping:             conn.Config.DisableTyping,
		LogRedactedLoginResponses: conn.Config.LogRedactedLoginResponses,
	})
	if useProxy && conn.Bridge.Config.Proxy.IsConfigured() {
		client.GetHTTP().GetNewProxy = conn.Bridge.GetProxy
		if !client.GetHTTP().UpdateProxy(ctx, "login") {
			return nil, fmt.Errorf("failed to update proxy")
		}
	}
	return client, nil
}

type redirectedLoginError struct {
	bridgev2.RespError
	cause error
}

func (e redirectedLoginError) Unwrap() []error {
	return []error{e.RespError, e.cause}
}

func loginWithCookies(
	ctx context.Context,
	log zerolog.Logger,
	client *instameow.Client,
	bridgeUser *bridgev2.User,
	conn *IGConnector,
	c *cookies.Cookies,
	nativeSession *types.InstagramNativeSession,
	requireNative bool,
	beforeClientStart func(),
) (*bridgev2.LoginStep, error) {
	log.Debug().
		Strs("cookie_names", shape.Keys(c.GetAll())).
		Msg("Logging in with cookies")
	if requireNative {
		if nativeSession == nil || nativeSession.Authorization == "" || nativeSession.UserID != c.Get(cookies.IGCookieDSUserID) {
			return nil, errMissingAuth
		}
		client.SetInstagramNativeSession(nativeSession)
	}
	user, mailbox, err := client.LoadIndex(ctx)
	if err != nil {
		log.Err(err).Msg("Failed to load messages page for login")
		if errors.Is(err, httpclient.ErrRateLimited) {
			return nil, loginerrors.RateLimited
		} else if errors.Is(err, httpclient.ErrChallengeRequired) {
			return nil, redirectedLoginError{loginerrors.Challenge, err}
		} else if errors.Is(err, httpclient.ErrCheckpointRequired) {
			return nil, redirectedLoginError{loginerrors.Checkpoint, err}
		} else if errors.Is(err, httpclient.ErrConsentRequired) {
			return nil, loginerrors.Consent
		} else if errors.Is(err, httpclient.ErrAccountSuspended) {
			return nil, loginerrors.AccountSuspended
		} else if errors.Is(err, httpclient.ErrTokenInvalidated) {
			return nil, loginerrors.TokenInvalidated
		} else if errors.Is(err, httpclient.ErrUnexpectedError) {
			return nil, fmt.Errorf("%w: %w", loginerrors.InboxLoadFailed.WithInternalError(err), err)
		} else {
			return nil, fmt.Errorf("%w: %w", loginerrors.Unknown.WithInternalError(err), err)
		}
	}
	if requireNative {
		nativeSession = client.GetInstagramNativeSession()
	}

	ownFBID := client.GetOwnFBID()
	if ownFBID == 0 {
		return nil, fmt.Errorf("own fbid not found")
	}
	if nativeSession != nil && (nativeSession.UserID != user.ID || nativeSession.UserID != c.Get(cookies.IGCookieDSUserID)) {
		nativeSession = nil
	}
	if requireNative && (nativeSession == nil || nativeSession.Authorization == "") {
		return nil, errMissingAuth
	}
	client.SetInstagramNativeSession(nativeSession)
	loginID := metaid.MakeUserLoginID(ownFBID)
	var loginUA string
	if req, ok := ctx.Value("fi.mau.provision.request").(*http.Request); ok {
		loginUA = req.Header.Get("User-Agent")
	}

	ul, err := bridgeUser.NewLogin(ctx, &database.UserLogin{
		ID:         loginID,
		RemoteName: user.GetName(),
		RemoteProfile: status.RemoteProfile{
			Name: user.GetName(),
		},
		Metadata: &metaid.UserLoginMetadata{
			Platform:               c.Platform,
			Cookies:                c,
			LoginUA:                loginUA,
			IGID:                   user.ID,
			InstagramNativeSession: nativeSession,
		},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to save new login: %w", err)
	}
	if nativeSession == nil {
		conn.saveInstagramWebDevice(ctx, bridgeUser, c)
	}
	if beforeClientStart != nil {
		beforeClientStart()
	}

	igClient := ul.Client.(*IGClient)
	igClient.newLogin = true
	// Override the client because LoadMessagesPage saves some state and we don't want to call it again
	client.SetLogger(ul.Log.With().Str("component", "instameow").Logger())
	client.SetEventHandler(igClient.handleIGEvent)
	client.SetSaveNativeSession(igClient.saveNativeSession)
	igClient.lastFullReconnect = time.Now()
	igClient.Client = client

	dumpedState, err := client.DumpState()
	if err != nil {
		log.Warn().Err(err).Msg("Failed to dump initial reconnection state")
	} else if err = conn.DB.PutReconnectionState(ctx, ul.ID, dumpedState); err != nil {
		log.Warn().Err(err).Msg("Failed to save initial reconnection state")
	}

	backgroundCtx := ul.Log.WithContext(conn.Bridge.BackgroundCtx)
	ul.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnecting})
	go func() {
		igClient.connectWithMailbox(backgroundCtx, backgroundCtx, user, mailbox)
		igClient.schedulePeriodicReconnect(backgroundCtx)
		zerolog.Ctx(ctx).Debug().Msg("Processed mailbox after login, connecting to DGW")
		go igClient.Client.Connect(backgroundCtx)
		igClient.refreshVettedDeviceNonces(backgroundCtx, true)
	}()
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeComplete,
		StepID:       LoginStepIDComplete,
		Instructions: msgStepCompleteInstructions.Render(l10n.Params{"name": user.GetName(), "id": string(ul.ID)}),
		CompleteParams: &bridgev2.LoginCompleteParams{
			UserLoginID: ul.ID,
			UserLogin:   ul,
		},
	}, nil
}

func (ic *IGConnector) loadInstagramWebDeviceCookies(ctx context.Context, user *bridgev2.User) (*cookies.Cookies, error) {
	loginCookies := &cookies.Cookies{Platform: types.Instagram}
	loginCookies.UpdateValues(nil)
	if ic == nil || ic.DB == nil || user == nil || user.User == nil {
		return loginCookies, nil
	}
	webDevice, err := ic.DB.GetInstagramWebDevice(ctx, user.MXID)
	if err != nil {
		return nil, fmt.Errorf("failed to load Instagram web device: %w", err)
	}
	if webDevice != nil {
		loginCookies.Set(cookies.IGCookieMachineID, webDevice.MachineID)
		loginCookies.Set(cookies.IGCookieDeviceID, webDevice.DeviceID)
		if webDevice.Datr != "" {
			loginCookies.Set(cookies.MetaCookieDatr, webDevice.Datr)
		}
	}
	return loginCookies, nil
}

func (ic *IGConnector) saveInstagramWebDevice(ctx context.Context, user *bridgev2.User, c *cookies.Cookies) {
	if ic.DB == nil || c == nil {
		return
	}
	device := types.InstagramWebDevice{
		MachineID: c.Get(cookies.IGCookieMachineID),
		DeviceID:  c.Get(cookies.IGCookieDeviceID),
		Datr:      c.Get(cookies.MetaCookieDatr),
	}
	if device.MachineID == "" || device.DeviceID == "" {
		return
	}
	if err := ic.DB.PutInstagramWebDevice(ctx, user.MXID, device); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save Instagram web device")
	}
}

func submitInstagramCookies(ctx context.Context, conn *IGConnector, user *bridgev2.User, strCookies map[string]string, nativeSession *types.InstagramNativeSession) (*bridgev2.LoginStep, error) {
	c := &cookies.Cookies{Platform: types.Instagram}
	strCookiesCopy := map[cookies.MetaCookieName]string{}
	for key, val := range strCookies {
		if val == "" {
			continue
		}
		strCookiesCopy[cookies.MetaCookieName(key)] = val
	}
	c.UpdateValues(strCookiesCopy)

	missingCookies := c.GetMissingCookieNames()
	if len(missingCookies) > 0 {
		return nil, loginerrors.MissingCookies.AppendMessage(": %v", missingCookies)
	}

	log := user.Log.With().Str("component", "instameow").Logger()
	client, err := getInstaClient(ctx, log, conn, c, conn.Config.ProxyOther)
	if err != nil {
		return nil, err
	}
	return loginWithCookies(ctx, log, client, user, conn, c, nativeSession, false, nil)
}

func (m *MetaCookieLogin) SubmitCookies(ctx context.Context, strCookies map[string]string) (*bridgev2.LoginStep, error) {
	return submitInstagramCookies(ctx, m.Main, m.User, strCookies, nil)
}
