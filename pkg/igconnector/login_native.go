// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Killian Lelong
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
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/util/l10n"
	"go.mau.fi/util/shape"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

const (
	FlowIDAndroidNative = "android"
	FlowIDWebNative     = "instagram-password"

	LoginStepIDCredentials  = "fi.mau.meta.instagram.credentials"
	LoginStepIDWebTwoFactor = "fi.mau.meta.instagram.web_two_factor"
	LoginStepIDWebChallenge = "fi.mau.meta.instagram.web_challenge"
	loginStepIDCAAPassword  = "fi.mau.meta.instagram.caa.password"
	loginStepIDCAADialog    = "fi.mau.meta.instagram.caa.dialog"

	loginStepIDWebTwoFactorMethod = "fi.mau.meta.instagram.web_two_factor_method"

	loginFieldIdentifier         = "username"
	loginFieldPassword           = "password"
	loginFieldWebTwoFactorCode   = "verification_code"
	loginFieldWebTwoFactorMethod = "verification_method"
)

var loginFlowInstagramNative = bridgev2.LoginFlow{
	Name:        msgFlowAndroidNativeName.Message(),
	Description: msgFlowAndroidNativeDescription.Message(),
	ID:          FlowIDAndroidNative,
}

var loginFlowInstagramPassword = bridgev2.LoginFlow{
	Name:        msgFlowWebNativeName.Message(),
	Description: msgFlowWebNativeDescription.Message(),
	ID:          FlowIDWebNative,
}

func getInstaNativeClient(
	ctx context.Context,
	log zerolog.Logger,
	conn *IGConnector,
	c *cookies.Cookies,
	userID id.UserID,
	useProxy bool,
	transport http.RoundTripper,
) (*instameow.Client, error) {
	var loginDevice *types.InstagramLoginDevice
	var vettedDeviceNonces map[string]types.InstagramVettedDeviceNonces
	if conn.DB != nil {
		var err error
		loginDevice, err = conn.DB.GetInstagramLoginDevice(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("failed to load Instagram app installation identity: %w", err)
		}
		vettedDeviceNonces, err = conn.DB.GetInstagramVettedDeviceNonces(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("failed to load Instagram vetted device nonces: %w", err)
		}
	}
	client := instameow.NewClient(instameow.ClientParams{
		Cookies:                   c,
		Log:                       log,
		Settings:                  conn.Bridge.GetHTTPClientSettings(),
		DisableTyping:             conn.Config.DisableTyping,
		LogRedactedLoginResponses: conn.Config.LogRedactedLoginResponses,
		MobileLoginDevice:         loginDevice,
		SaveMobileLoginDevice: func(ctx context.Context, device types.InstagramLoginDevice) error {
			if conn.DB == nil {
				return nil
			}
			return conn.DB.PutInstagramLoginDevice(ctx, userID, device)
		},
		VettedDeviceNonces: vettedDeviceNonces,
		SaveVettedDeviceNonces: func(ctx context.Context, igUserID string, nonces types.InstagramVettedDeviceNonces) error {
			if conn.DB == nil {
				return nil
			}
			return conn.DB.PutInstagramVettedDeviceNonces(ctx, userID, igUserID, nonces)
		},
		DeleteVettedDeviceNonces: func(ctx context.Context, igUserID string) error {
			if conn.DB == nil {
				return nil
			}
			return conn.DB.DeleteInstagramVettedDeviceNonces(ctx, userID, igUserID)
		},
	})
	if transport != nil {
		client.GetHTTP().GetNewProxy = nil
		client.GetHTTP().SetTransportOverride(transport)
	} else if useProxy && conn.Bridge.Config.Proxy.IsConfigured() {
		client.GetHTTP().GetNewProxy = conn.Bridge.GetProxy
		if !client.GetHTTP().UpdateProxy(ctx, "login") {
			return nil, errors.New("failed to update proxy")
		}
	}
	return client, nil
}

type MetaNativeLogin struct {
	User *bridgev2.User
	Main *IGConnector

	client                 *instameow.Client
	transport              bridgev2.FingerprintingRoundTripper
	nativeLogin            bool
	caaIdentifier          string
	caaPassword            string
	caaUserID              string
	webIdentifier          string
	webPassword            string
	webTwoFactor           *instameow.InstagramWebTwoFactorChallenge
	webSessionReady        bool
	pendingWebChallengeURL string
	webLoginRejections     int
	pendingNativeSession   *types.InstagramNativeSession
}

var _ bridgev2.LoginProcessUserInput = (*MetaNativeLogin)(nil)
var _ bridgev2.LoginProcessCookies = (*MetaNativeLogin)(nil)
var _ bridgev2.LoginProcessWithOverride = (*MetaNativeLogin)(nil)
var _ bridgev2.LoginProcessWithParams = (*MetaNativeLogin)(nil)
var _ bridgev2.LoginProcessDisplayAndWait = (*MetaNativeLogin)(nil)
var _ bridgev2.LoginProcessStepCancel = (*MetaNativeLogin)(nil)

var errInstagramCAAUnsupportedStep = bridgev2.RespError{ErrCode: "FI.MAU.META_UNSUPPORTED_CAA_STEP", Err: "Instagram returned a sign-in step this bridge cannot safely complete", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUnsupported}
var errCAAFlowFailed = bridgev2.RespError{ErrCode: "FI.MAU.META_CAA_FAILED", Err: "Instagram couldn't complete this sign-in step. Try again.", StatusCode: http.StatusBadRequest}
var errCAAClientHTTPFailed = bridgev2.RespError{ErrCode: "FI.MAU.META_CAA_CLIENT_HTTP_FAILED", Err: "Instagram couldn't complete this sign-in step. Try again.", StatusCode: http.StatusBadRequest}
var errCAARequestFailed = bridgev2.RespError{ErrCode: "FI.MAU.META_CAA_REQUEST_FAILED", Err: "Couldn't reach Instagram. Try again.", StatusCode: http.StatusBadRequest}
var errMissingAuth = bridgev2.RespError{ErrCode: "FI.MAU.IG_MISSING_AUTH", Err: "Native auth token missing after login. Please try again.", StatusCode: http.StatusBadRequest}
var errUnexpectedCheckpoint = bridgev2.RespError{ErrCode: "FI.MAU.IG_CAA_FALLBACK_DISABLED", Err: "Instagram returned an unexpected verification step.", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUnsupported}
var errInstagramWebCheckpointUnsupported = bridgev2.RespError{ErrCode: "FI.MAU.META_UNSUPPORTED_WEB_CHECKPOINT", Err: "Instagram returned a verification step this bridge cannot safely complete. Finish it in Instagram, then start a new login.", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUnsupported}
var errInstagramRiskyContactPoint = bridgev2.RespError{ErrCode: "FI.MAU.META_RISKY_CONTACT_POINT", Err: "Instagram wants you to add a new email address to your account. Do that in the Instagram app or on instagram.com, then start a new login.", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUserAccount}
var errInstagramPasskeyRequired = loginerrors.WithMessage(loginerrors.MandatoryPasskey, "Instagram requires a passkey for this sign-in, which isn't supported. Add another two-factor method in Instagram, or use the cookie login instead.")
var errInstagramNoChallenge = bridgev2.RespError{ErrCode: "FI.MAU.META_NO_CHALLENGE", Err: "Instagram wants this sign-in approved on a device you've used before and isn't offering a code right now. Wait a few hours, then try once more.", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindRemoteLimit}
var errInstagramPasswordReset = loginerrors.PasswordResetRequired("Instagram")
var errInstagramWebChallenge = loginerrors.WithMessage(loginerrors.Challenge, "Instagram wants to confirm it's you before this sign-in can continue. Do that in the Instagram app or on instagram.com in your browser, wait a few minutes, then start a new login.")
var errInstagramWebCheckpointCAPTCHA = bridgev2.RespError{ErrCode: "FI.MAU.META_WEB_CHECKPOINT_CAPTCHA", Err: "Instagram requires an interactive CAPTCHA check. This login flow cannot display that check yet.", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUnsupported}

func (m *MetaNativeLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return m.StartWithParams(ctx, bridgev2.LoginStartParams{})
}

func (m *MetaNativeLogin) StartWithOverride(ctx context.Context, override *bridgev2.UserLogin) (*bridgev2.LoginStep, error) {
	return m.StartWithParams(ctx, bridgev2.LoginStartParams{Override: override})
}

func (m *MetaNativeLogin) StartWithParams(
	ctx context.Context,
	params bridgev2.LoginStartParams,
) (*bridgev2.LoginStep, error) {
	m.transport = params.HTTP
	step := instagramCredentialsStep(msgStepCredentialsInstructions.Message())
	if params.Override != nil {
		step.UserInputParams.Fields[0].DefaultValue = params.Override.RemoteProfile.Username
	}
	return step, nil
}

func (m *MetaNativeLogin) start(ctx context.Context, instructions l10n.Message) (*bridgev2.LoginStep, error) {
	m.clearCAAFallback()
	m.client = nil
	m.webIdentifier, m.webPassword = "", ""
	m.webTwoFactor = nil
	m.webSessionReady = false
	m.pendingWebChallengeURL = ""
	m.pendingNativeSession = nil
	if err := m.newClient(ctx); err != nil {
		return nil, err
	}
	return instagramCredentialsStep(instructions), nil
}

func (m *MetaNativeLogin) newClient(ctx context.Context) error {
	if m.User == nil || m.Main == nil {
		return errors.New("instagram login is not initialized")
	}
	log := m.User.Log.With().Str("component", "instagram_login").Logger()
	log.Debug().
		Bool("client_http", m.transport != nil).
		Bool("native_login", m.nativeLogin).
		Msg("Starting Instagram password login flow")
	if m.transport != nil {
		if m.nativeLogin {
			m.transport.SetFingerprint("instagram-android")
		} else {
			m.transport.SetFingerprint("chrome")
		}
	}
	var userID id.UserID
	if m.User.User != nil {
		userID = m.User.MXID
	} else if m.Main.DB != nil {
		return errors.New("instagram login user is missing database state")
	}
	loginCookies := &cookies.Cookies{Platform: types.Instagram}
	loginCookies.UpdateValues(nil)
	if !m.nativeLogin {
		var err error
		loginCookies, err = m.Main.loadInstagramWebDeviceCookies(ctx, m.User)
		if err != nil {
			return err
		}
	}
	client, err := getInstaNativeClient(
		ctx,
		log,
		m.Main,
		loginCookies,
		userID,
		m.Main.Config.ProxyOther,
		m.transport,
	)
	if err != nil {
		return err
	}
	m.client = client
	return nil
}

func (m *MetaNativeLogin) Cancel() {
	m.clearCAAFallback()
	m.client = nil
	m.webIdentifier, m.webPassword = "", ""
	m.webTwoFactor = nil
	m.webSessionReady = false
	m.pendingWebChallengeURL = ""
	m.pendingNativeSession = nil
	m.transport = nil
}

func (m *MetaNativeLogin) clearCAAFallback() {
	if m.caaIdentifier != "" && m.client != nil {
		m.client.ClearInstagramCAALoginState()
	}
	m.caaIdentifier, m.caaPassword, m.caaUserID = "", "", ""
}

func (m *MetaNativeLogin) SubmitUserInput(
	ctx context.Context,
	input map[string]string,
) (*bridgev2.LoginStep, error) {
	if m.client == nil {
		if err := m.newClient(ctx); err != nil {
			return nil, err
		}
	}
	if m.caaIdentifier != "" {
		return m.continueCAAFallback(ctx, input)
	}
	if m.nativeLogin && m.client.GetInstagramNativeSession() != nil {
		return m.complete(ctx)
	}
	if m.webSessionReady {
		return m.continueWebAccountManager(ctx, input)
	}
	if m.webTwoFactor != nil && m.webTwoFactor.AuthPlatform {
		return m.continueWebAuthPlatform(ctx, input)
	}
	if m.webTwoFactor != nil {
		if m.webTwoFactor.Method == "" && len(m.webTwoFactor.Methods) > 1 {
			return m.selectWebTwoFactorMethod(ctx, instameow.TwoFactorMethod(input[loginFieldWebTwoFactorMethod]))
		}
		verificationCode := strings.TrimSpace(input[loginFieldWebTwoFactorCode])
		if verificationCode == "" {
			return instagramWebTwoFactorStep(
				m.webTwoFactor,
				msgStepTwoFactorMissingInstructions.Message(),
			), nil
		}
		challenge, err := m.client.CompleteInstagramWebSessionTwoFactor(ctx, verificationCode)
		if err != nil {
			if httpclient.IsClientHTTPError(err) || errors.Is(err, instameow.ErrInstagramWebCheckpointRequestFailed) {
				m.User.Log.Warn().Err(err).Msg("Instagram web two-factor request failed on the client")
				return instagramWebTwoFactorStep(
					m.webTwoFactor,
					msgStepTwoFactorRetryInstructions.Message(),
				), nil
			} else if errors.Is(err, instameow.ErrInstagramWebCheckpointUnsupported) {
				return nil, errInstagramWebCheckpointUnsupported
			} else if errors.Is(err, instameow.ErrInstagramPasskeyRequired) {
				return nil, errInstagramPasskeyRequired
			} else if errors.Is(err, instameow.ErrInstagramWebCheckpointCAPTCHA) {
				return nil, errInstagramWebCheckpointCAPTCHA
			} else if errors.Is(err, instameow.ErrInstagramWebTwoFactorCodeResent) {
				return instagramWebTwoFactorStep(
					m.webTwoFactor,
					msgStepTwoFactorResentInstructions.Message(),
				), nil
			} else if errors.Is(err, instameow.ErrInstagramWebTwoFactorCodeRejected) {
				return instagramWebTwoFactorStep(
					m.webTwoFactor,
					msgStepTwoFactorRejectedInstructions.Message(),
				), nil
			} else if igErr, ok := errors.AsType[*instameow.InstagramWebTwoFactorError](err); ok {
				return instagramWebTwoFactorStep(m.webTwoFactor, l10n.Unlocalized(igErr.Message)), nil
			} else if errors.Is(err, httpclient.ErrRateLimited) {
				return nil, loginerrors.WithMessage(loginerrors.RateLimited, "Instagram is temporarily limiting verification attempts. Wait a while before starting a new login.")
			} else if errors.Is(err, httpclient.ErrAccountSuspended) {
				return nil, loginerrors.AccountSuspended
			}
			return nil, wrapInstagramRespError(fmt.Errorf("failed to complete Instagram web two-factor login: %w", err))
		} else if challenge != nil {
			return m.startWebChallenge(ctx, challenge)
		}
		m.webTwoFactor = nil
		m.webSessionReady = true
		return m.continueWebAccountManager(ctx, input)
	}

	identifier := strings.TrimSpace(input[loginFieldIdentifier])
	password := input[loginFieldPassword]
	if identifier == "" || password == "" {
		return instagramCredentialsStep(
			msgStepCredentialsMissingInstructions.Message(),
		), nil
	}
	m.clearCAAFallback()
	if m.nativeLogin {
		m.caaIdentifier = identifier
		return m.continueCAAFallback(ctx, map[string]string{
			loginFieldIdentifier: identifier,
			loginFieldPassword:   password,
		})
	}
	return m.submitWebCredentials(ctx, identifier, password, true)
}

func (m *MetaNativeLogin) submitWebCredentials(
	ctx context.Context,
	identifier, password string,
	allowCAAFallback bool,
) (*bridgev2.LoginStep, error) {
	if allowCAAFallback {
		m.client.SetInstagramNativeSession(nil)
	}
	m.webIdentifier, m.webPassword = identifier, password
	challenge, err := m.client.CreateInstagramWebSession(ctx, identifier, password)
	if errors.Is(err, instameow.ErrInstagramWebCookieConsentRequired) {
		challenge, err = m.client.ContinueInstagramWebSessionAfterCookieConsent(ctx, identifier, password)
	}
	m.Main.saveInstagramWebDevice(ctx, m.User, m.client.GetCookies())
	if err != nil {
		if httpclient.IsClientHTTPError(err) || errors.Is(err, instameow.ErrInstagramWebCheckpointRequestFailed) {
			m.User.Log.Warn().Err(err).Msg("Instagram web login request failed on the client")
			return m.start(ctx, msgStepCredentialsRetryInstructions.Message())
		} else if errors.Is(err, instameow.ErrInstagramWebCheckpointUnsupported) {
			return nil, errInstagramWebCheckpointUnsupported
		} else if errors.Is(err, instameow.ErrInstagramPasskeyRequired) {
			return nil, errInstagramPasskeyRequired
		} else if errors.Is(err, instameow.ErrInstagramWebCheckpointCAPTCHA) {
			return nil, errInstagramWebCheckpointCAPTCHA
		} else if errors.Is(err, instameow.ErrInstagramWebLoginRejected) {
			m.clearCAAFallback()
			step, instructions, nativeErr := m.tryNativeLogin(ctx)
			if step != nil || nativeErr != nil {
				return step, nativeErr
			}
			m.webLoginRejections++
			if m.webLoginRejections > 1 {
				m.User.Log.Info().Err(err).Msg("Instagram rejected web login again, handing login to client webview")
				return m.instagramWebLoginStep(), nil
			}
			return instagramCredentialsStep(instructions), nil
		} else if errors.Is(err, instameow.ErrInstagramWebCredentialsRejected) {
			m.clearCAAFallback()
			return instagramCredentialsStep(
				msgStepCredentialsInvalidInstructions.Message(),
			), nil
		} else if errors.Is(err, instameow.ErrInstagramWebRegistrationOffered) {
			m.clearCAAFallback()
			return instagramCredentialsStep(
				msgStepCredentialsRegistrationInstructions.Message(),
			), nil
		} else if errors.Is(err, httpclient.ErrRateLimited) {
			return nil, loginerrors.WithMessage(loginerrors.RateLimited, "Instagram is temporarily limiting login attempts from this network. Wait a while or try a different network before starting a new login.")
		} else if errors.Is(err, httpclient.ErrAccountSuspended) {
			return nil, loginerrors.AccountSuspended
		} else if errors.Is(err, instameow.ErrInstagramWebAccountPendingDeletion) {
			return nil, bridgev2.RespError{ErrCode: "FI.MAU.META_ACCOUNT_PENDING_DELETION", Err: "Instagram reports that this account is scheduled for deletion. Open Instagram to review the deletion request before starting a new login.", StatusCode: http.StatusForbidden, LoginErrorKind: mautrix.LoginErrorKindUserAccount}
		} else if errors.Is(err, httpclient.ErrChallengeRequired) || errors.Is(err, httpclient.ErrCheckpointRequired) {
			if !allowCAAFallback {
				return nil, errUnexpectedCheckpoint
			}
			m.caaIdentifier = identifier
			m.caaPassword = password
			loginClient := m.client
			if loginClient == nil {
				return nil, bridgev2.ErrLoginStepCancelled
			}
			m.caaUserID = loginClient.GetCookies().Get(cookies.IGCookieDSUserID)
			return m.continueCAAFallback(ctx, map[string]string{
				loginFieldIdentifier: identifier,
				loginFieldPassword:   password,
			})
		} else if isMissingInstagramWebTwoFactorCSRF(err) {
			return m.start(ctx, msgStepCredentialsCSRFInstructions.Message())
		} else if igErr, ok := errors.AsType[*instameow.InstagramWebTwoFactorError](err); ok {
			m.clearCAAFallback()
			return instagramCredentialsStep(l10n.Unlocalized(igErr.Message)), nil
		}
		return nil, wrapInstagramRespError(fmt.Errorf("failed to create Instagram web session: %w", err))
	}
	if challenge != nil {
		return m.startWebChallenge(ctx, challenge)
	}
	m.webSessionReady = true
	return m.continueWebAccountManager(ctx, map[string]string{})
}

func (m *MetaNativeLogin) selectWebTwoFactorMethod(ctx context.Context, method instameow.TwoFactorMethod) (*bridgev2.LoginStep, error) {
	if !slices.Contains(m.webTwoFactor.Methods, method) {
		return instagramWebTwoFactorStep(m.webTwoFactor, l10n.Message{}), nil
	}
	challenge, err := m.client.SelectInstagramWebTwoFactorMethod(ctx, method)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		} else if errors.Is(err, httpclient.ErrAccountSuspended) {
			return nil, loginerrors.AccountSuspended
		}
		m.User.Log.Warn().Err(err).Str("challenge_type", string(method)).Msg("Failed to switch Instagram web two-factor method")
		return instagramWebTwoFactorStep(m.webTwoFactor, instagramWebTwoFactorSendFailedInstructions(m.webTwoFactor, err)), nil
	}
	m.webTwoFactor = challenge
	return instagramWebTwoFactorStep(challenge, l10n.Message{}), nil
}

func (m *MetaNativeLogin) startWebChallenge(ctx context.Context, challenge *instameow.InstagramWebTwoFactorChallenge) (*bridgev2.LoginStep, error) {
	m.webTwoFactor = challenge
	if challenge.ChallengeURL != "" {
		return m.instagramWebChallengeStep(challenge.ChallengeURL)
	}
	if challenge.AuthPlatform {
		return m.continueWebAuthPlatform(ctx, nil)
	}
	if challenge.SendError != nil {
		return instagramWebTwoFactorStep(challenge, instagramWebTwoFactorSendFailedInstructions(challenge, challenge.SendError)), nil
	}
	return instagramWebTwoFactorStep(challenge, l10n.Message{}), nil
}

func instagramWebTwoFactorSendFailedInstructions(challenge *instameow.InstagramWebTwoFactorChallenge, err error) l10n.Message {
	if igErr, ok := errors.AsType[*instameow.InstagramWebTwoFactorError](err); ok {
		return l10n.Unlocalized(igErr.Message)
	} else if len(challenge.Methods) < 2 {
		return l10n.Message{}
	}
	return msgStepTwoFactorSendFailedInstructions.Message()
}

func (m *MetaNativeLogin) CancelStep(ctx context.Context) (*bridgev2.LoginStep, error) {
	if m.caaIdentifier != "" {
		if err := m.client.CancelInstagramCAALoginStep(ctx); err != nil {
			return nil, wrapInstagramRespError(err)
		}
		return m.continueCAAFallback(ctx, nil)
	}
	if m.client != nil && m.client.HasInstagramWebCaptcha() {
		m.Cancel()
		return nil, bridgev2.ErrLoginStepCancelled
	}
	if m.webTwoFactor != nil && m.webTwoFactor.Method != "" && len(m.webTwoFactor.Methods) > 1 {
		if challenge := m.client.ResetInstagramWebTwoFactorMethod(); challenge != nil {
			m.webTwoFactor = challenge
			return instagramWebTwoFactorStep(challenge, l10n.Message{}), nil
		}
	}
	if m.client == nil || m.webTwoFactor == nil || !m.webTwoFactor.AuthPlatform {
		return nil, bridgev2.ErrLoginStepCancelled
	}
	return m.continueWebAuthPlatform(ctx, map[string]string{"back": "true"})
}

func (m *MetaNativeLogin) continueWebAuthPlatform(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	client := m.client
	if client == nil {
		return nil, bridgev2.ErrLoginStepCancelled
	}
	step, err := client.DoInstagramWebAuthPlatformSteps(ctx, input)
	return m.handleWebAuthPlatformResult(ctx, step, err)
}

func (m *MetaNativeLogin) instagramWebChallengeStep(challengeURL string) (*bridgev2.LoginStep, error) {
	if parsed, err := url.Parse(challengeURL); err == nil {
		m.User.Log.Info().
			Str("challenge_url", shape.URL(challengeURL)).
			Str("next_url", shape.URL(parsed.Query().Get("next"))).
			Msg("Instagram returned a web challenge")
		switch strings.Trim(parsed.Path, "/") {
		case "accounts/update_risky_contactpoint":
			return nil, errInstagramRiskyContactPoint
		case "auth_platform/no_challenge", "auth_platform/lrr_limbo":
			return nil, errInstagramNoChallenge
		case "auth_platform/reset_password":
			return nil, errInstagramPasswordReset
		case "challenge":
			return nil, errInstagramWebChallenge
		}
	}
	step := m.instagramWebviewStep(challengeURL)
	step.CookiesParams.InitialCookies = m.instagramWebviewSessionCookies()
	return step, nil
}

// instagramWebviewStep hands a verification the bridge cannot drive itself to
// a client webview. The client loads the trusted instagram.com challenge URL,
// carries the session forward, and submits the resulting cookies once it lands on
// a logged-in URL.
func (m *MetaNativeLogin) instagramWebviewStep(challengeURL string) *bridgev2.LoginStep {
	m.pendingWebChallengeURL = challengeURL
	if m.Main.Config.LogRedactedLoginResponses {
		// The URL carries verification tokens, so it is logged only under the
		// redacted-login-response debug flag, for reproduction.
		m.User.Log.Debug().Str("challenge_url", challengeURL).Msg("Handing Instagram web challenge to client webview")
	}
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeCookies,
		StepID:       LoginStepIDWebChallenge,
		Instructions: msgStepWebChallengeInstructions.Message(),
		CookiesParams: &bridgev2.LoginCookiesParams{
			URL:            challengeURL,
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
}

func (m *MetaNativeLogin) instagramWebviewSessionCookies() []bridgev2.LoginCookie {
	loginCookies := m.client.GetCookies()
	if loginCookies == nil || loginCookies.Get(cookies.IGCookieSessionID) == "" {
		return nil
	}
	return instagramWebviewCookies(loginCookies, loginCookies.GetNames()...)
}

func isInstagramHTTPOnlyCookie(name cookies.MetaCookieName) bool {
	switch name {
	case cookies.IGCookieSessionID,
		cookies.MetaCookieDatr,
		cookies.IGCookieDeviceID,
		cookies.IGCookieMachineID,
		cookies.IGCookieRUR,
		cookies.IGCookieSHBID,
		cookies.IGCookieSHBTS,
		cookies.MetaCookiePSL,
		cookies.MetaCookiePSN:
		return true
	default:
		return false
	}
}

func instagramWebviewCookies(loginCookies *cookies.Cookies, names ...string) []bridgev2.LoginCookie {
	initialCookies := make([]bridgev2.LoginCookie, 0, len(names))
	for _, name := range names {
		metaName := cookies.MetaCookieName(name)
		value := loginCookies.Get(metaName)
		if value == "" || strings.ContainsAny(value, ";\r\n") {
			continue
		}
		initialCookies = append(initialCookies, bridgev2.LoginCookie{
			Name:     name,
			Value:    value,
			Domain:   ".instagram.com",
			Path:     "/",
			Secure:   true,
			HTTPOnly: isInstagramHTTPOnlyCookie(metaName),
		})
	}
	return initialCookies
}

func (m *MetaNativeLogin) instagramWebLoginStep() *bridgev2.LoginStep {
	loginStep := m.instagramWebviewStep("https://www.instagram.com/accounts/login/")
	loginStep.Instructions = msgStepWebLoginInstructions.Message()
	if loginCookies := m.client.GetCookies(); loginCookies != nil {
		loginStep.CookiesParams.InitialCookies = instagramWebviewCookies(
			loginCookies,
			string(cookies.IGCookieMachineID),
			string(cookies.IGCookieDeviceID),
			string(cookies.MetaCookieDatr),
		)
	}
	return loginStep
}

func (m *MetaNativeLogin) SubmitCookies(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if m.caaIdentifier != "" {
		return m.continueCAAFallback(ctx, input)
	}
	if m.pendingWebChallengeURL != "" {
		step, err := submitInstagramCookies(ctx, m.Main, m.User, input, m.pendingNativeSession)
		if err == nil {
			m.pendingWebChallengeURL = ""
			m.pendingNativeSession = nil
		}
		return step, err
	}
	if m.client == nil || !m.client.HasInstagramWebCaptcha() {
		return nil, errInstagramWebCheckpointUnsupported
	}
	step, err := m.client.SubmitInstagramWebCaptcha(ctx, input["captcha_token"], input["captcha_user_agent"], input["captcha_client_hints"])
	return m.handleWebAuthPlatformResult(ctx, step, err)
}

func (m *MetaNativeLogin) handleWebAuthPlatformResult(ctx context.Context, step *bridgev2.LoginStep, err error) (*bridgev2.LoginStep, error) {
	if challengeURL, ok := instameow.InstagramWebChallengeURL(err); ok {
		m.webTwoFactor = nil
		return m.instagramWebChallengeStep(challengeURL)
	} else if errors.Is(err, instameow.ErrInstagramWebLoginRejected) {
		m.clearCAAFallback()
		m.webTwoFactor = nil
		nativeStep, instructions, nativeErr := m.tryNativeLogin(ctx)
		if nativeStep != nil || nativeErr != nil {
			return nativeStep, nativeErr
		}
		m.webLoginRejections++
		if m.webLoginRejections > 1 {
			m.User.Log.Info().Err(err).Msg("Instagram rejected web login after AuthPlatform again, handing login to client webview")
			return m.instagramWebLoginStep(), nil
		}
		m.User.Log.Info().Err(err).Msg("Instagram rejected web login after AuthPlatform, asking for credentials again")
		return instagramCredentialsStep(instructions), nil
	} else if errors.Is(err, instameow.ErrInstagramPasskeyRequired) {
		return nil, errInstagramPasskeyRequired
	} else if errors.Is(err, instameow.ErrInstagramWebCheckpointCAPTCHA) {
		return nil, errInstagramWebCheckpointCAPTCHA
	} else if errors.Is(err, httpclient.ErrRateLimited) {
		return nil, loginerrors.WithMessage(loginerrors.RateLimited, "Instagram is temporarily limiting verification attempts. Wait a while before starting a new login.")
	} else if errors.Is(err, httpclient.ErrAccountSuspended) {
		return nil, loginerrors.AccountSuspended
	} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, bridgev2.ErrLoginStepCancelled) {
		return nil, err
	} else if errors.Is(err, instameow.ErrInstagramAuthPlatformApprovalExpired) {
		return nil, loginerrors.AFADStopped
	} else if errors.Is(err, instameow.ErrInstagramWebCheckpointRequestFailed) {
		return nil, bridgev2.RespError{ErrCode: "FI.MAU.META_WEB_CHECKPOINT_FAILED", Err: "The Instagram verification request did not complete. Start a new login when your connection is stable.", StatusCode: http.StatusInternalServerError}.WithInternalError(err)
	} else if err != nil {
		return nil, errInstagramWebCheckpointUnsupported.WithInternalError(err)
	} else if step != nil {
		return step, nil
	}
	m.webTwoFactor, m.webSessionReady = nil, true
	return m.continueWebAccountManager(ctx, nil)
}

func (m *MetaNativeLogin) tryNativeLogin(ctx context.Context) (*bridgev2.LoginStep, l10n.Message, error) {
	identifier, password := m.webIdentifier, m.webPassword
	webClient := m.client
	if m.webLoginRejections > 0 || webClient == nil || identifier == "" || password == "" {
		return nil, msgStepCredentialsLoginRejectedInstructions.Message(), nil
	}
	m.nativeLogin = true
	_, err := m.start(ctx, l10n.Message{})
	var step *bridgev2.LoginStep
	if err == nil {
		step, err = m.client.DoInstagramCAALoginSteps(ctx, map[string]string{
			loginFieldIdentifier: identifier,
			loginFieldPassword:   password,
		})
	}
	if err == nil && (step == nil || (step.StepID != loginStepIDCAAPassword && step.StepID != loginStepIDCAADialog)) {
		m.User.Log.Info().Msg("Instagram rejected web login, continuing with native login")
		m.caaIdentifier = identifier
		if step == nil {
			step, err = m.continueCAAFallback(ctx, nil)
		}
		return step, l10n.Message{}, err
	}
	m.nativeLogin = false
	m.client = webClient
	if m.transport != nil {
		m.transport.SetFingerprint("chrome")
	}
	if errors.Is(err, bridgev2.ErrLoginStepCancelled) {
		return nil, l10n.Message{}, bridgev2.ErrLoginStepCancelled
	} else if ctx.Err() != nil {
		return nil, l10n.Message{}, wrapInstagramRespError(ctx.Err())
	}
	stepID := ""
	if step != nil {
		stepID = step.StepID
	}
	m.User.Log.Info().Err(err).Str("step_id", stepID).Msg("Instagram rejected native login too, continuing with web login")
	if stepID == loginStepIDCAADialog && !step.Instructions.IsLocalizable() {
		return nil, step.Instructions, nil
	}
	return nil, msgStepCredentialsLoginRejectedInstructions.Message(), nil
}

func (m *MetaNativeLogin) continueCAAFallback(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if password := input[loginFieldPassword]; password != "" && !m.nativeLogin {
		m.caaPassword = password
	}
	var step *bridgev2.LoginStep
	var err error
	if m.nativeLogin {
		step, err = m.client.DoInstagramCAALoginSteps(ctx, input)
	} else {
		step, err = m.client.DoInstagramCAALoginStepsExactAccount(ctx, input, m.caaIdentifier, m.caaUserID)
	}
	if errors.Is(err, bridgev2.ErrLoginStepCancelled) {
		return nil, err
	} else if err != nil {
		m.clearCAAFallback()
		if errors.Is(err, httpclient.ErrRateLimited) {
			return nil, loginerrors.RateLimited
		} else if errors.Is(err, httpclient.ErrAccountSuspended) {
			return nil, loginerrors.AccountSuspended
		} else if httpclient.IsClientHTTPError(err) {
			m.User.Log.Warn().Err(err).Msg("Instagram CAA login request failed on the client")
			if !m.webSessionReady {
				return m.start(ctx, msgStepCredentialsRetryInstructions.Message())
			}
			return nil, errCAAClientHTTPFailed.WithInternalError(err)
		} else if errors.Is(err, instameow.ErrInstagramCAAUnsafeAccountStep) {
			return nil, errInstagramCAAUnsupportedStep
		} else if errors.Is(err, instameow.ErrInstagramAccountManagerTwoFactorRequired) {
			return m.start(ctx, msgStepCredentialsTwoFactorInstructions.Message())
		}
		var responseError bridgev2.RespError
		if errors.As(err, &responseError) {
			return nil, err
		} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, wrapInstagramRespError(err)
		} else if errors.Is(err, httpclient.ErrRequestFailed) {
			return nil, errCAARequestFailed.WithInternalError(err)
		}
		zerolog.Ctx(ctx).Err(err).Msg("Unexpected error during Instagram CAA login flow")
		if bloks.IsUnsupportedFlowError(err) {
			return nil, errCAAFlowFailed.WithInternalError(err).WithLoginErrorKind(mautrix.LoginErrorKindUnsupported)
		}
		return nil, errCAAFlowFailed.WithInternalError(err)
	} else if step != nil {
		return step, nil
	}
	if m.nativeLogin {
		nativeSession := m.client.GetInstagramNativeSession()
		m.clearCAAFallback()
		if nativeSession == nil || nativeSession.Authorization == "" || nativeSession.UserID == "" {
			return nil, errMissingAuth
		}
		m.client.SetInstagramNativeSession(nativeSession)
		return m.complete(ctx)
	}
	identifier, password := m.caaIdentifier, m.caaPassword
	m.clearCAAFallback()
	return m.submitWebCredentials(ctx, identifier, password, false)
}

func (m *MetaNativeLogin) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	return m.SubmitUserInput(ctx, map[string]string{})
}

func (m *MetaNativeLogin) continueWebAccountManager(
	ctx context.Context,
	input map[string]string,
) (*bridgev2.LoginStep, error) {
	step, err := m.client.DoInstagramWebAccountManagerSteps(ctx, input)
	if challengeURL, ok := instameow.InstagramWebRedirectChallengeURL(err); ok {
		return m.instagramWebChallengeStep(challengeURL)
	} else if errors.Is(err, httpclient.ErrChallengeRequired) || errors.Is(err, httpclient.ErrCheckpointRequired) {
		return nil, errInstagramWebCheckpointUnsupported
	} else if errors.Is(err, httpclient.ErrConsentRequired) {
		return nil, loginerrors.Consent
	} else if errors.Is(err, httpclient.ErrRateLimited) {
		return nil, loginerrors.RateLimited
	} else if errors.Is(err, httpclient.ErrAccountSuspended) {
		return nil, loginerrors.AccountSuspended
	} else if errors.Is(err, instameow.ErrInstagramAccountManagerTwoFactorRequired) {
		return m.start(ctx, msgStepCredentialsTwoFactorInstructions.Message())
	} else if errors.Is(err, instameow.ErrInstagramAccountManagerSwitchFailed) {
		return m.start(ctx, msgStepCredentialsSwitchFailedInstructions.Message())
	} else if err != nil {
		return nil, wrapInstagramRespError(fmt.Errorf("failed to select Instagram web Account Manager profile: %w", err))
	} else if step != nil {
		return step, nil
	}
	return m.complete(ctx)
}

func (m *MetaNativeLogin) complete(ctx context.Context) (*bridgev2.LoginStep, error) {
	loginClient := m.client
	if loginClient == nil {
		return nil, bridgev2.ErrLoginStepCancelled
	}
	log := m.User.Log.With().Str("component", "instameow").Logger()
	loginCookies := loginClient.GetCookies()
	if missingCookies := loginCookies.GetMissingCookieNames(); len(missingCookies) > 0 {
		return nil, loginerrors.MissingCookies.AppendMessage(": %v", missingCookies)
	}
	m.clearCAAFallback()
	client, err := getInstaClient(ctx, log, m.Main, loginCookies, m.Main.Config.ProxyOther)
	if err != nil {
		return nil, err
	}
	loginTransport := m.transport
	m.transport = nil
	var restoreTransport func()
	if loginTransport != nil {
		client.GetHTTP().SetTransportOverride(loginTransport)
		restoreTransport = func() {
			if loginTransport != nil {
				client.GetHTTP().SetTransportOverride(nil)
				loginTransport = nil
			}
		}
		defer restoreTransport()
	}
	var nativeSession *types.InstagramNativeSession
	if m.nativeLogin {
		nativeSession = loginClient.GetInstagramNativeSession()
	}
	step, err := loginWithCookies(ctx, log, client, m.User, m.Main, loginCookies, nativeSession, m.nativeLogin, restoreTransport)
	if challengeURL, ok := instameow.InstagramWebRedirectChallengeURL(err); ok {
		m.pendingNativeSession = nativeSession
		return m.instagramWebChallengeStep(challengeURL)
	}
	var requestErr *url.Error
	if ctx.Err() == nil && httpclient.IsClientHTTPError(err) && errors.As(err, &requestErr) &&
		requestErr.Op == "Get" && requestErr.URL == client.GetEndpoint("messages") {
		m.transport = loginTransport
		return &bridgev2.LoginStep{
			Type:         bridgev2.LoginStepTypeUserInput,
			StepID:       "fi.mau.meta.instagram.inbox_retry",
			Instructions: msgStepInboxRetryInstructions.Message(),
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{{
				Type: bridgev2.LoginInputFieldTypeSelect, ID: "retry", Name: msgFieldRetryName.Message(),
				Options: []bridgev2.LoginInputOption{{Value: "Retry loading inbox", Label: msgFieldRetryOptionRetry.Message()}},
			}}},
		}, nil
	}
	return step, err
}

func isMissingInstagramWebTwoFactorCSRF(err error) bool {
	return err != nil && strings.Contains(err.Error(), "instagram web two-factor challenge is missing a CSRF token")
}

func instagramCredentialsStep(instructions l10n.Message) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       LoginStepIDCredentials,
		Instructions: instructions,
		UserInputParams: &bridgev2.LoginUserInputParams{
			Fields: []bridgev2.LoginInputDataField{
				{
					Type:           bridgev2.LoginInputFieldTypeUsername,
					ID:             loginFieldIdentifier,
					Name:           msgFieldUsernameName.Message(),
					Description:    msgFieldUsernameDescription.Message(),
					AutofillDomain: "instagram.com",
				},
				{
					Type:           bridgev2.LoginInputFieldTypePassword,
					ID:             loginFieldPassword,
					Name:           msgFieldPasswordName.Message(),
					Description:    msgFieldPasswordDescription.Message(),
					AutofillDomain: "instagram.com",
				},
			},
		},
	}
}

func instagramWebTwoFactorStep(
	challenge *instameow.InstagramWebTwoFactorChallenge,
	instructions l10n.Message,
) *bridgev2.LoginStep {
	if challenge != nil && challenge.Method == "" && len(challenge.Methods) > 1 {
		if instructions.IsZero() {
			instructions = msgStepTwoFactorMethodInstructions.Message()
		}
		return &bridgev2.LoginStep{
			Type:         bridgev2.LoginStepTypeUserInput,
			StepID:       loginStepIDWebTwoFactorMethod,
			Instructions: instructions,
			UserInputParams: &bridgev2.LoginUserInputParams{
				Fields: []bridgev2.LoginInputDataField{instagramWebTwoFactorMethodField(challenge)},
			},
		}
	}
	if instructions.IsZero() {
		switch {
		case challenge != nil && challenge.Method == instameow.TwoFactorMethodTOTP:
			instructions = msgStepTwoFactorTOTPInstructions.Message()
		case challenge != nil && challenge.Method == instameow.TwoFactorMethodEmail:
			instructions = msgStepTwoFactorEmailInstructions.Message()
		case challenge != nil && challenge.SMSOrWhatsApp:
			instructions = msgStepTwoFactorSMSOrWhatsAppInstructions.Message()
		case challenge != nil && challenge.Method == instameow.TwoFactorMethodSMS:
			instructions = msgStepTwoFactorSMSInstructions.Message()
		case challenge != nil && challenge.Method == instameow.TwoFactorMethodWhatsApp:
			instructions = msgStepTwoFactorWhatsAppInstructions.Message()
		default:
			instructions = msgStepTwoFactorInstructions.Message()
		}
	}
	var autofillDomain string
	if challenge != nil && challenge.Method == instameow.TwoFactorMethodTOTP {
		autofillDomain = "instagram.com"
	}
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       LoginStepIDWebTwoFactor,
		Instructions: instructions,
		UserInputParams: &bridgev2.LoginUserInputParams{
			Fields: []bridgev2.LoginInputDataField{
				{
					Type:           bridgev2.LoginInputFieldType2FACode,
					ID:             loginFieldWebTwoFactorCode,
					Name:           msgFieldVerificationCodeName.Message(),
					Description:    msgFieldVerificationCodeDescription.Message(),
					AutofillDomain: autofillDomain,
				},
			},
			CanCancel: challenge != nil && len(challenge.Methods) > 1,
		},
	}
}

func instagramWebTwoFactorMethodField(challenge *instameow.InstagramWebTwoFactorChallenge) bridgev2.LoginInputDataField {
	phone := l10n.Params{"phone": challenge.MaskedPhoneNumber}
	options := make([]bridgev2.LoginInputOption, len(challenge.Methods))
	for i, method := range challenge.Methods {
		options[i].Value = string(method)
		switch {
		case method == instameow.TwoFactorMethodTOTP:
			options[i].Label = msgFieldTwoFactorMethodOptionTOTP.Message()
		case method == instameow.TwoFactorMethodSMS && challenge.MaskedPhoneNumber != "":
			options[i].Label = msgFieldTwoFactorMethodOptionSMSTo.Render(phone)
		case method == instameow.TwoFactorMethodSMS:
			options[i].Label = msgFieldTwoFactorMethodOptionSMS.Message()
		case method == instameow.TwoFactorMethodWhatsApp && challenge.MaskedPhoneNumber != "":
			options[i].Label = msgFieldTwoFactorMethodOptionWhatsAppTo.Render(phone)
		case method == instameow.TwoFactorMethodWhatsApp:
			options[i].Label = msgFieldTwoFactorMethodOptionWhatsApp.Message()
		}
	}
	return bridgev2.LoginInputDataField{
		Type:         bridgev2.LoginInputFieldTypeSelect,
		ID:           loginFieldWebTwoFactorMethod,
		Name:         msgFieldTwoFactorMethodName.Message(),
		DefaultValue: string(challenge.Methods[0]),
		Options:      options,
	}
}
