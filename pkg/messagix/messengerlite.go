package messagix

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/util/shape"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/crypto"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

type MessengerLiteMethods struct {
	client *Client

	browser *bloks.Browser

	deviceID       uuid.UUID
	familyDeviceID uuid.UUID
	machineID      string
	attestationKey *ecdsa.PrivateKey
	usdid          string
	nativeSession  *types.NativeSession
}

func (m *MessengerLiteMethods) GetNativeSession() *types.NativeSession {
	if m == nil {
		return nil
	}
	return m.nativeSession
}

func (m *MessengerLiteMethods) SetNativeSession(session *types.NativeSession) {
	if m == nil || session == nil {
		return
	}
	m.nativeSession = session
	m.deviceID = session.DeviceID
	m.familyDeviceID = session.FamilyDeviceID
}

func (m *MessengerLiteMethods) SetLoginDevice(device *types.MessengerLoginDevice) {
	if m == nil || device == nil || device.DeviceID == uuid.Nil || device.FamilyDeviceID == uuid.Nil {
		return
	}
	m.deviceID = device.DeviceID
	m.familyDeviceID = device.FamilyDeviceID
	m.machineID = device.MachineID
	m.usdid = device.USDID
	if der, err := base64.StdEncoding.DecodeString(device.AttestationKey); err == nil {
		if key, err := x509.ParseECPrivateKey(der); err == nil && key.Curve == elliptic.P256() {
			m.attestationKey = key
		}
	}
}

func (m *MessengerLiteMethods) GetLoginDevice() types.MessengerLoginDevice {
	device := types.MessengerLoginDevice{
		DeviceID:       m.deviceID,
		FamilyDeviceID: m.familyDeviceID,
		MachineID:      m.machineID,
		USDID:          m.usdid,
	}
	if m.attestationKey != nil {
		if der, err := x509.MarshalECPrivateKey(m.attestationKey); err == nil {
			device.AttestationKey = base64.StdEncoding.EncodeToString(der)
		}
	}
	return device
}

func (fb *MessengerLiteMethods) GetSuggestedDeviceID() uuid.UUID {
	if fb == nil {
		return uuid.Nil
	}
	return fb.deviceID
}

type LightspeedKeyResponse struct {
	KeyID     int    `json:"key_id"`
	PublicKey string `json:"public_key"`
}

func (fb *MessengerLiteMethods) getBrowserConfig() *bloks.BrowserConfig {
	return &bloks.BrowserConfig{
		Platform: fb.client.Platform,
		EncryptPassword: func(ctx context.Context, password string) (string, error) {
			key, err := fb.client.FetchLightspeedKey(ctx)
			if err != nil {
				return "", fmt.Errorf("fetching lightspeed key for messenger lite: %w", err)
			}

			encryptedPW, err := crypto.EncryptPassword(fb.client.Platform, key.KeyID, key.PublicKey, password)
			if err != nil {
				return "", fmt.Errorf("encrypting password for messenger lite: %w", err)
			}
			return encryptedPW, nil
		},
		MakeBloksRequest: func(ctx context.Context, doc *bloks.BloksDoc, appID string, inner bloks.BloksParamsInner, deviceID, familyDeviceID string) (*bloks.BloksBundle, error) {
			return fb.client.http.MakeBloksRequest(ctx, doc, appID, inner, deviceID, familyDeviceID, fb.machineID)
		},
		FetchAsset:     fb.fetchAsset,
		AttestationKey: fb.attestationKey,
	}
}

func (c *Client) makeMessengerLiteRequest(ctx context.Context, url, method string, headers http.Header, payload []byte, contentType types.ContentType) (*http.Response, []byte, error) {
	if c.Platform == types.MessengerLiteAndroid {
		return c.http.MakeNativeRequest(ctx, url, method, headers, payload, contentType)
	}
	return c.http.MakeRequest(ctx, url, method, headers, payload, contentType)
}

func (c *Client) makeMessengerLiteRequestOnce(ctx context.Context, url, method string, headers http.Header, payload []byte, contentType types.ContentType) (*http.Response, []byte, error) {
	if c.Platform == types.MessengerLiteAndroid {
		return c.http.MakeNativeRequestOnce(ctx, url, method, headers, payload, contentType)
	}
	return c.http.MakeRequestOnce(ctx, url, method, headers, payload, contentType)
}

// fetch arbitrary assets (CAPTCHA text/audio) using the same HTTP client as the main Client instance
func (fb *MessengerLiteMethods) fetchAsset(ctx context.Context, url string) ([]byte, string, error) {
	app, err := fb.client.getMessengerLiteApp()
	if err != nil {
		return nil, "", err
	}
	headers := http.Header{}
	headers.Set("accept", "*/*")
	headers.Set("accept-language", "en-US,en;q=0.9")
	headers.Set("user-agent", app.UserAgent)

	resp, body, err := fb.client.makeMessengerLiteRequest(ctx, url, http.MethodGet, headers, nil, types.NONE)
	if err != nil {
		return nil, "", err
	}
	return body, resp.Header.Get("Content-Type"), nil
}

// messengerLiteApp is the first-party app that we pretend to be when making
// non-Bloks messenger lite requests.
type messengerLiteApp struct {
	AppID       string
	AccessToken string
	UserAgent   string
}

func (c *Client) getMessengerLiteApp() (*messengerLiteApp, error) {
	switch c.Platform {
	case types.MessengerLiteIOS:
		return &messengerLiteApp{
			AppID:       useragent.MessengerLiteIOSAppID,
			AccessToken: useragent.MessengerLiteIOSAccessToken,
			UserAgent:   useragent.MessengerLiteIOSUserAgent,
		}, nil
	case types.MessengerLiteAndroid:
		return &messengerLiteApp{
			AppID:       useragent.MessengerLiteAndroidAppID,
			AccessToken: useragent.MessengerLiteAndroidAccessToken,
			UserAgent:   useragent.MessengerLiteAndroidUserAgent,
		}, nil
	default:
		return nil, fmt.Errorf("platform %s does not support messenger lite auth requests", c.Platform.String())
	}
}

func (c *Client) FetchLightspeedKey(ctx context.Context) (*LightspeedKeyResponse, error) {
	endpoint := c.GetEndpoint("pwd_key")

	app, err := c.getMessengerLiteApp()
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"access_token": app.AccessToken,
		"device_id":    bloks.FormatDeviceID(c.Platform, c.MessengerLite.deviceID),
		"machine_id":   c.MessengerLite.machineID,
		"version":      "3",
	}
	if c.Platform == types.MessengerLiteAndroid {
		delete(params, "machine_id")
		params["flow"] = "CONTROLLER_INITIALIZATION"
		params["version"] = "2"
	}

	query := url.Values{}
	for key, value := range params {
		query.Set(key, fmt.Sprintf("%v", value)) // Convert `any` to string
	}
	fullURL := endpoint + "?" + query.Encode()

	analyticsTags, err := httpclient.MakeRequestAnalyticsHeader(app.AppID)
	if err != nil {
		return nil, err
	}

	headers := map[string]string{
		"accept":                      "*/*",
		"x-fb-appid":                  app.AppID,
		"x-fb-request-analytics-tags": analyticsTags,
		"user-agent":                  app.UserAgent,
		"accept-language":             "en-US,en;q=0.9",
		"request_token":               uuid.New().String(),
	}

	httpHeaders := http.Header{}
	for k, v := range headers {
		httpHeaders.Set(k, v)
	}

	_, responseBytes, err := c.makeMessengerLiteRequest(ctx, fullURL, "GET", httpHeaders, nil, types.NONE)
	if err != nil {
		return nil, err
	}

	var response LightspeedKeyResponse
	err = json.Unmarshal(responseBytes, &response)
	if err != nil {
		return nil, err
	}

	return &response, nil
}

type RawCookie struct {
	Domain           string `json:"domain"`
	Expires          string `json:"expires"`
	ExpiresTimestamp int64  `json:"expires_timestamp"`
	HttpOnly         *bool  `json:"httponly"` // nullable
	Name             string `json:"name"`
	Path             string `json:"path"`
	SameSite         string `json:"samesite"`
	Secure           bool   `json:"secure"`
	Value            string `json:"value"`
}

type BloksLoginActionResponsePayload struct {
	AccessToken                   string `json:"access_token"`
	AnalyticsClaim                string `json:"analytics_claim"`
	AutoLoginSSO                  bool   `json:"auto_login_sso"`
	Confirmed                     bool   `json:"confirmed"`
	CredentialType                string `json:"credential_type"`
	HasEncryptedBackup            bool   `json:"has_encrypted_backup"`
	Identifier                    string `json:"identifier"`
	IsAccountConfirmed            bool   `json:"is_account_confirmed"`
	IsAymhSurveyEligible          bool   `json:"is_aymh_survey_eligible"`
	IsFBOnlyNotAllowedInMessenger bool   `json:"is_fb_only_not_allowed_in_msgr"`
	IsGamingConsented             bool   `json:"is_gaming_consented"`
	IsLisaSSOLogin                bool   `json:"is_lisa_sso_login"`
	IsMarketplaceConsented        bool   `json:"is_marketplace_consented"`
	IsMSplitAccount               bool   `json:"is_msplit_account"`
	IsSpectraAccount              bool   `json:"is_spectra_account"`
	MachineID                     string `json:"machine_id"`
	RefreshNonce                  bool   `json:"refresh_nonce"`
	Secret                        string `json:"secret"`
	SessionKey                    string `json:"session_key"`
	UID                           int64  `json:"uid"`
	UserStorageKey                string `json:"user_storage_key"`

	SessionCookies []RawCookie `json:"session_cookies"`
}

func (m *MessengerLiteMethods) convertCookies(rawCookies []RawCookie) *cookies.Cookies {
	newCookies := &cookies.Cookies{Platform: m.client.Platform}
	newCookies.UpdateValues(make(map[cookies.MetaCookieName]string))
	for _, raw := range rawCookies {
		newCookies.Set(cookies.MetaCookieName(raw.Name), raw.Value)
	}
	return newCookies
}

// SessionForAppOptions overrides the parameters of the create_session_for_app
// request. The zero value makes the same request the official app does.
type SessionForAppOptions struct {
	Endpoint string
	NewAppID string
	AppAuth  bool
}

type SessionForAppResponse struct {
	AccessToken    string      `json:"access_token"`
	SessionKey     string      `json:"session_key"`
	Secret         string      `json:"secret"`
	MachineID      string      `json:"machine_id"`
	AnalyticsClaim string      `json:"analytics_claim"`
	UID            json.Number `json:"uid"`
	SessionCookies []RawCookie `json:"session_cookies"`

	// The legacy REST API returns errors in the body with a 200 status
	ErrorCode    int    `json:"error_code"`
	ErrorSubcode int    `json:"error_subcode"`
	ErrorMsg     string `json:"error_msg"`
	// ...while the graph API uses the usual graph error object
	Error *SessionForAppError `json:"error"`
}

type SessionForAppError struct {
	Message        string          `json:"message"`
	Type           string          `json:"type"`
	Code           int             `json:"code"`
	Subcode        int             `json:"error_subcode"`
	ErrorUserTitle string          `json:"error_user_title"`
	ErrorUserMsg   string          `json:"error_user_msg"`
	ErrorData      json.RawMessage `json:"error_data"`
	FBTraceID      string          `json:"fbtrace_id"`
}

func (resp *SessionForAppResponse) Err() error {
	if resp.Error != nil {
		err := fmt.Errorf("session-for-app error %d/%d: %s", resp.Error.Code, resp.Error.Subcode, resp.Error.Message)
		if resp.Error.Code == 405 {
			return fmt.Errorf("%w: %w", httpclient.ErrCheckpointRequired, err)
		}
		return err
	} else if resp.ErrorCode != 0 {
		return fmt.Errorf("session-for-app error %d/%d: %s", resp.ErrorCode, resp.ErrorSubcode, resp.ErrorMsg)
	}
	return nil
}

func (m *MessengerLiteMethods) GetSessionForApp(ctx context.Context, accessToken string, opts SessionForAppOptions) (*SessionForAppResponse, error) {
	app, err := m.client.getMessengerLiteApp()
	if err != nil {
		return nil, err
	}

	endpoint := opts.Endpoint
	if endpoint == "" {
		endpoint = m.client.GetEndpoint("session_for_app")
	}
	newAppID := opts.NewAppID
	if newAppID == "" {
		newAppID = app.AppID
	}

	params := url.Values{}
	params.Set("format", "json")
	params.Set("access_token", accessToken)
	params.Set("new_app_id", newAppID)
	params.Set("generate_session_cookies", "1")
	params.Set("generate_analytics_claim", "1")
	if m.deviceID != uuid.Nil {
		params.Set("device_id", m.deviceID.String())
	}
	if m.machineID != "" {
		params.Set("machine_id", m.machineID)
	} else {
		params.Set("generate_machine_id", "1")
	}

	analyticsTags, err := httpclient.MakeRequestAnalyticsHeader(app.AppID)
	if err != nil {
		return nil, err
	}

	headers := http.Header{}
	for k, v := range map[string]string{
		"accept":                      "*/*",
		"x-fb-appid":                  app.AppID,
		"x-fb-request-analytics-tags": analyticsTags,
		"user-agent":                  app.UserAgent,
		"accept-language":             "en-US,en;q=0.9",
		"request_token":               uuid.New().String(),
	} {
		headers.Set(k, v)
	}
	if opts.AppAuth {
		headers.Set("authorization", "OAuth "+app.AccessToken)
	}

	// The legacy REST host answers with a 200 and the error in the body, while
	// the graph hosts use a normal HTTP error status, so parse the body first
	// either way and only fall back to the HTTP error if it isn't usable.
	_, responseBytes, reqErr := m.client.makeMessengerLiteRequest(ctx, endpoint, "POST", headers, []byte(params.Encode()), types.FORM)

	var response SessionForAppResponse
	err = json.Unmarshal(responseBytes, &response)
	switch {
	case err == nil && response.Err() != nil:
		return nil, response.Err()
	case reqErr != nil:
		return nil, fmt.Errorf("requesting session for app: %w", reqErr)
	case err != nil:
		return nil, fmt.Errorf("parsing session-for-app response: %w", err)
	}
	return &response, nil
}

func (m *MessengerLiteMethods) Logout(ctx context.Context) error {
	session := m.GetNativeSession()
	if session == nil || session.AccessToken == "" {
		return nil
	}
	app, err := m.client.getMessengerLiteApp()
	if err != nil {
		return err
	}
	analyticsTags, err := httpclient.MakeRequestAnalyticsHeader(app.AppID)
	if err != nil {
		return err
	}
	params := url.Values{
		"format":                   {"json"},
		"device_id":                {session.DeviceID.String()},
		"retain_for_dbl":           {"false"},
		"fb_api_req_friendly_name": {"logout"},
	}
	headers := http.Header{}
	headers.Set("accept", "*/*")
	headers.Set("authorization", "OAuth "+session.AccessToken)
	headers.Set("user-agent", app.UserAgent)
	headers.Set("x-fb-appid", app.AppID)
	headers.Set("x-fb-friendly-name", "logout")
	headers.Set("x-fb-request-analytics-tags", analyticsTags)
	_, _, err = m.client.makeMessengerLiteRequestOnce(ctx, m.client.GetEndpoint("expire_session"), http.MethodPost, headers, []byte(params.Encode()), types.FORM)
	return err
}

func (m *MessengerLiteMethods) ExchangeTransientToken(ctx context.Context, accessToken string) (*cookies.Cookies, error) {
	resp, err := m.GetSessionForApp(ctx, accessToken, SessionForAppOptions{})
	if err != nil {
		return nil, err
	}
	pureNative := m.client.Platform == types.MessengerLiteAndroid && m.client.nativeMailboxEnabled
	newCookies := m.convertCookies(resp.SessionCookies)
	if !pureNative && !newCookies.IsLoggedIn() {
		return nil, fmt.Errorf("session-for-app response is missing cookies: %v", newCookies.GetMissingCookieNames())
	}
	m.machineID = cmp.Or(resp.MachineID, m.machineID)
	if m.client.Platform == types.MessengerLiteIOS && resp.AccessToken != "" {
		m.SetNativeSession(&types.NativeSession{
			AccessToken:    resp.AccessToken,
			AppID:          useragent.MessengerLiteIOSAppID,
			DeviceID:       m.deviceID,
			FamilyDeviceID: m.familyDeviceID,
			MachineID:      m.machineID,
		})
	} else if m.client.Platform == types.MessengerLiteAndroid {
		uid, err := resp.UID.Int64()
		cookieUID := newCookies.GetUserID()
		if err != nil || uid <= 0 || (cookieUID > 0 && uid != cookieUID) || (!pureNative && uid != cookieUID) {
			return nil, fmt.Errorf("session-for-app response account does not match cookies")
		} else if resp.AccessToken == "" {
			return nil, fmt.Errorf("session-for-app response is missing an access token")
		}
		m.SetNativeSession(&types.NativeSession{
			AccessToken:    resp.AccessToken,
			AppID:          useragent.MessengerLiteAndroidAppID,
			DeviceID:       m.deviceID,
			FamilyDeviceID: m.familyDeviceID,
			MachineID:      m.machineID,
		})
	}
	return newCookies, nil
}

// For testing only
func (m *MessengerLiteMethods) SetDeviceIdentifiers(deviceID uuid.UUID) {
	m.deviceID = deviceID
}

// For testing only
func (m *MessengerLiteMethods) SetMachineID(machineID string) {
	m.machineID = machineID
}

const messengerLiteAutomaticStepLimit = 16

func (m *MessengerLiteMethods) DoLoginSteps(ctx context.Context, userInput map[string]string) (*bridgev2.LoginStep, *cookies.Cookies, error) {
	if m.browser == nil {
		if m.attestationKey == nil {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				return nil, nil, fmt.Errorf("generate attestation key: %w", err)
			}
			m.attestationKey = key
		}
		if m.usdid == "" {
			m.usdid = strings.ToUpper(uuid.New().String())
		}
		m.client.http.USDID = m.usdid
		b, err := bloks.NewBrowser(m.getBrowserConfig())
		if err != nil {
			return nil, nil, fmt.Errorf("construct browser: %w", err)
		}
		if m.deviceID != uuid.Nil && m.familyDeviceID != uuid.Nil {
			b.Bridge.DeviceID = bloks.FormatDeviceID(m.client.Platform, m.deviceID)
			b.Bridge.FamilyDeviceID = bloks.FormatDeviceID(m.client.Platform, m.familyDeviceID)
			b.Bridge.MachineID = m.machineID
		}
		m.browser = b

		// these values are generated by us, they are known safe
		m.deviceID = uuid.MustParse(m.browser.Bridge.DeviceID)
		m.familyDeviceID = uuid.MustParse(m.browser.Bridge.FamilyDeviceID)
		m.machineID = m.browser.Bridge.MachineID
	}

	for automaticSteps := 0; m.browser.State != bloks.StateSuccess; automaticSteps++ {
		if automaticSteps >= messengerLiteAutomaticStepLimit {
			return nil, nil, errors.New("messenger lite login exceeded automatic step limit")
		} else if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		step, err := m.browser.DoLoginStep(ctx, userInput)
		if err != nil {
			return nil, nil, err
		}
		if step != nil {
			if step.UserInputParams != nil {
				inputs := []string{}
				for _, input := range step.UserInputParams.Fields {
					inputs = append(inputs, input.ID)
				}
				m.client.Logger.Debug().Strs("inputs", inputs).Msg("Requesting user input")
			}
			return step, nil, nil
		}
	}

	var loginRespPayload BloksLoginActionResponsePayload
	err := json.Unmarshal([]byte(m.browser.LoginData), &loginRespPayload)
	if err != nil {
		return nil, nil, fmt.Errorf("parsing login response data: %w", err)
	}

	if len(loginRespPayload.SessionCookies) == 0 {
		if loginRespPayload.AccessToken == "" {
			return nil, nil, loginerrors.MissingCookies.AppendMessage(". Meta returned incomplete credentials after login. If you don't have MFA enabled, please turn it on for your Facebook account. Otherwise, it may help to try again, log in from the official app/website first, or change the MFA settings for your Facebook account")
		}
		m.machineID = cmp.Or(loginRespPayload.MachineID, m.machineID)
		m.client.Logger.Debug().
			Str("credential_type", loginRespPayload.CredentialType).
			Msg("Exchanging login access token for session cookies")
		newCookies, err := m.ExchangeTransientToken(ctx, loginRespPayload.AccessToken)
		if err != nil {
			m.client.Logger.Warn().Err(err).
				Str("credential_type", loginRespPayload.CredentialType).
				Msg("Failed to exchange access token for session cookies")
			switch {
			case errors.Is(err, httpclient.ErrCheckpointRequired):
				return nil, nil, loginerrors.Checkpoint
			case errors.Is(err, httpclient.ErrTokenInvalidated):
				return nil, nil, loginerrors.TokenInvalidated
			case errors.Is(err, httpclient.ErrRateLimited):
				return nil, nil, loginerrors.RateLimited
			case httpclient.IsClientHTTPError(err):
				return nil, nil, loginerrors.ClientHTTPFailed.WithInternalError(err)
			default:
				return nil, nil, loginerrors.TokenExchange
			}
		}
		pureNative := m.client.Platform == types.MessengerLiteAndroid && m.client.nativeMailboxEnabled
		if loginRespPayload.UID != 0 && ((newCookies.GetUserID() > 0 && newCookies.GetUserID() != loginRespPayload.UID) || (!pureNative && newCookies.GetUserID() != loginRespPayload.UID)) {
			return nil, nil, loginerrors.TokenExchange
		}
		m.client.Logger.Debug().
			Str("credential_type", loginRespPayload.CredentialType).
			Strs("cookie_names", shape.Keys(newCookies.GetAll())).
			Msg("Exchanged access token for session cookies")
		return nil, newCookies, nil
	}

	pureNative := m.client.Platform == types.MessengerLiteAndroid && m.client.nativeMailboxEnabled && loginRespPayload.AccessToken != "" && loginRespPayload.UID > 0
	newCookies := m.convertCookies(loginRespPayload.SessionCookies)
	if (!pureNative && (newCookies.GetUserID() <= 0 || (loginRespPayload.UID != 0 && loginRespPayload.UID != newCookies.GetUserID()))) ||
		(pureNative && newCookies.GetUserID() > 0 && loginRespPayload.UID != newCookies.GetUserID()) {
		return nil, nil, loginerrors.TokenExchange
	}
	m.machineID = cmp.Or(loginRespPayload.MachineID, m.machineID)
	if m.client.Platform.IsMessengerLite() && loginRespPayload.AccessToken != "" {
		app, err := m.client.getMessengerLiteApp()
		if err != nil {
			return nil, nil, err
		}
		m.SetNativeSession(&types.NativeSession{
			AccessToken:    loginRespPayload.AccessToken,
			AppID:          app.AppID,
			DeviceID:       m.deviceID,
			FamilyDeviceID: m.familyDeviceID,
			MachineID:      m.machineID,
		})
	}
	return nil, newCookies, nil
}

func (m *MessengerLiteMethods) CancelLoginStep(ctx context.Context) error {
	if m.browser == nil {
		return fmt.Errorf("login browser is not initialized")
	}
	return m.browser.CancelLoginStep(ctx)
}
