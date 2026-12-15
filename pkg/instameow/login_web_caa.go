// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Killian Lelong
// SPDX-License-Identifier: AGPL-3.0-or-later

package instameow

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"go.mau.fi/util/random"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/crypto"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
)

const instagramCAAWebLoginDocID = "28077768681846394"
const instagramCAAWebLoginOperation = "useCDSWebLoginMutation"
const instagramCAAWebLoginRoute = "comet.igweb.PolarisCAAIGLoginHomepageRoute"

type instagramCAALoginPage struct {
	form, encryption, props            gjson.Result
	consent, polarisConsent            gjson.Result
	cookieDomain, deferredCookies      gjson.Result
	granularConsent, skipConsentReload gjson.Result
}

// Only inert JSON is inspected. A CAA page with incomplete or unsupported state
// must not fall through to AJAX and submit a password to a different protocol.
func parseInstagramCAALoginPage(body []byte) (*instagramCAALoginPage, error) {
	if len(body) > 4<<20 {
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	page := &instagramCAALoginPage{}
	selected, indicated, invalid := false, false, false
	set := func(dst *gjson.Result, value gjson.Result) {
		if dst.Exists() && dst.Raw != value.Raw {
			invalid = true
		}
		*dst = value
	}
	var visit func(gjson.Result, int)
	visit = func(value gjson.Result, depth int) {
		if depth > 64 {
			invalid = true
			return
		}
		if value.IsObject() {
			if deferred := value.Get("deferredCookies"); deferred.Exists() {
				set(&page.deferredCookies, deferred)
			}
			if gate := value.Get("gkxData.3123.result"); gate.Exists() {
				set(&page.granularConsent, gate)
			}
			if gate := value.Get("qexData.4809.r"); gate.Exists() {
				set(&page.skipConsentReload, gate)
			}
			if value.Get("ef_page").String() == "PolarisCAAIGLoginHomepageRoute" {
				indicated = true
			}
			if route := value.Get("initialRouteInfo.route"); route.Exists() {
				if route.Get("canonicalRouteName").String() == instagramCAAWebLoginRoute {
					selected = true
					set(&page.props, route.Get("rootView.props"))
				}
			}
			if form := value.Get("caa_login_form_data"); form.Exists() {
				indicated = true
				set(&page.form, form)
			}
			if encryption := value.Get("caa_password_encryption_data.encryption_data"); encryption.Exists() {
				set(&page.encryption, encryption)
			}
		}
		if value.IsArray() {
			module := value.Array()
			if len(module) >= 3 && module[1].IsArray() && module[2].IsObject() {
				switch module[0].String() {
				case "InitialCookieConsent":
					set(&page.consent, module[2])
				case "PolarisCookieConsent":
					set(&page.polarisConsent, module[2])
				case "CookieDomain":
					set(&page.cookieDomain, module[2])
				}
			}
		}
		if value.IsObject() || value.IsArray() {
			value.ForEach(func(_, child gjson.Result) bool { visit(child, depth+1); return !invalid })
		}
	}
	err := visitInstagramJSONScripts(body, func(data []byte) error {
		if !gjson.ValidBytes(data) {
			return ErrInstagramWebCheckpointUnsupported
		}
		visit(gjson.ParseBytes(data), 0)
		return nil
	})
	if err != nil || invalid {
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	if !selected && !indicated {
		return nil, nil
	}
	if !selected || !page.form.IsObject() || !page.encryption.IsObject() || page.props.Get("appId").Int() != 1217981644879628 {
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	return page, nil
}

func (c *Client) instagramCAAWebLoginVariables(page *instagramCAALoginPage, identifier, password string) ([]byte, error) {
	form := page.form
	// Do not fabricate browser-collected signals or solve an unobserved challenge.
	if form.Get("shared_prefs").Bool() || form.Get("ab_testing_enabled").Bool() || form.Get("send_screen_dimensions").Bool() ||
		form.Get("sketch_seed1").Type != gjson.Null || form.Get("sketch_seed2").Type != gjson.Null || form.Get("timestamp").Type != gjson.Null ||
		page.props.Get("next").Type != gjson.Null || page.props.Get("authDomainDataKey").Type != gjson.Null || page.props.Get("forceAuthentication").Bool() {
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	keyID := page.encryption.Get("key_id")
	publicKey := page.encryption.Get("public_key").String()
	if keyID.Type != gjson.Number || keyID.Int() < 0 || keyID.Int() > 255 || keyID.Float() != float64(keyID.Int()) || len(publicKey) != 64 {
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	encrypted, err := crypto.EncryptInstagramWebPassword(int(keyID.Int()), publicKey, password)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInstagramWebCheckpointRequestFailed, err)
	}
	extra := map[string]string{
		"ab_test_data": "", "shared_prefs_data": "", "cuid": form.Get("idd_user_crypted_uid").String(),
		"guid": "f" + hex.EncodeToString(random.Bytes(8)), "jazoest": form.Get("jazoest.value").String(),
		"lgndim": "", "lgnjs": strconv.FormatInt(time.Now().Unix(), 10), "lgnrnd": form.Get("lgnrnd").String(),
		"locale": form.Get("locale").String(), "login_source": strings.ToLower(form.Get("login_source").String()),
		"lsd": form.Get("lsd.value").String(), "next": "", "prefill_contact_point": form.Get("prefill_contactpoint").String(),
		"prefill_source": form.Get("prefill_source").String(), "prefill_type": "", "skstamp": "", "timezone": "",
	}
	if form.Get("prefill_contactpoint").Type != gjson.Null {
		extra["prefill_type"] = "contact_point"
	}
	deviceID := c.configs.BrowserConfigTable.PolarisSiteData.DeviceID
	if deviceID == "" {
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	sensitive := instagramWebTwoFactorSensitiveCode{Value: encrypted}
	return json.Marshal(map[string]any{"scale": c.configs.BrowserConfigTable.SiteData.Pr, "input": map[string]any{
		"actor_id": "0", "client_mutation_id": "1", "access_flow_version": "pre_mt_behavior",
		"account_recovery_entry_point": nil, "app": "instagram", "auth_domain_data_key": nil,
		"caa_login_request_extra_info": extra, "credential_type": "password", "dyi_job_id": "",
		"enc_password": sensitive, "password": sensitive, "event_request_id": uuid.NewString(),
		"identifier": identifier, "ig_web_device_id": deviceID, "initial_request_id": "1", "lids": nil,
		"login_source": "COMET_HEADERLESS_LOGIN", "next": nil, "passkey_payload": nil, "persistent": true,
		"query_params": "{}", "trusted_device_records": "{}", "use_uid_to_login": false, "waterfall_id": uuid.NewString(),
	}})
}

func (c *Client) createInstagramCAAWebSession(ctx context.Context, page *instagramCAALoginPage, identifier, password string) (*InstagramWebTwoFactorChallenge, error) {
	variables, err := c.instagramCAAWebLoginVariables(page, identifier, password)
	if err != nil {
		return nil, err
	}
	csrf := c.cookies.Get(cookies.IGCookieCSRFToken)
	body, err := c.instagramCAAWebMutation(ctx, instagramCAAWebLoginOperation, instagramCAAWebLoginDocID, variables)
	if err != nil {
		return nil, err
	}
	return c.handleInstagramCAAWebLoginResponse(ctx, body, identifier, csrf)
}

func (c *Client) instagramCAAWebMutation(ctx context.Context, operation, docID string, variables []byte) ([]byte, error) {
	config := c.configs.BrowserConfigTable
	rq := c.http.NewHTTPQuery()
	rq.FbAPIReqFriendlyName, rq.DocID = operation, docID
	rq.Variables, rq.Crn = string(variables), instagramCAAWebLoginRoute
	rq.CometReq = strconv.FormatInt(config.SiteData.CometEnv, 10)
	csrf := c.cookies.Get(cookies.IGCookieCSRFToken)
	sprinkle := config.SprinkleConfig
	if rq.Lsd == "" || csrf == "" || sprinkle.ParamName != "jazoest" || (!sprinkle.ShouldRandomize && sprinkle.Version <= 0) {
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	// A rejected or lost response is terminal for this submission, never a reason
	// to try AJAX or the mobile password endpoint with the same credentials.
	return c.instagramWebGraphQLRequest(ctx, rq, c.GetEndpoint("login"), csrf, nil)
}

// instagramWebChallengeFromRedirect returns a webview challenge for a CAA login
// response whose redirect_uri points at a verification the bridge cannot complete
// itself, or nil if there is no trusted instagram.com URL to hand off.
func instagramWebChallengeFromRedirect(data gjson.Result) *InstagramWebTwoFactorChallenge {
	field := data.Get("redirect_uri")
	if field.Type != gjson.String {
		return nil
	}
	redirect := strings.TrimSpace(field.String())
	if redirect == "" {
		return nil
	}
	if target, valid := resolveInstagramAuthPlatformURL("https://www.instagram.com/", redirect); valid {
		return &InstagramWebTwoFactorChallenge{ChallengeURL: target.String()}
	} else if target, valid := resolveInstagramAuthPlatformWebviewURL("https://www.instagram.com/", redirect); valid {
		return &InstagramWebTwoFactorChallenge{ChallengeURL: target.String()}
	}
	return nil
}

func (c *Client) handleInstagramCAAWebLoginResponse(ctx context.Context, body []byte, identifier, csrf string) (*InstagramWebTwoFactorChallenge, error) {
	body = bytes.TrimPrefix(bytes.TrimSpace(body), httpclient.AntiJSPrefix)
	if !gjson.ValidBytes(body) {
		return nil, ErrInstagramWebCheckpointRequestFailed
	}
	root := gjson.ParseBytes(body)
	data := root.Get("data.caa_login_web")
	graphErrors := root.Get("errors")
	if !data.IsObject() || (graphErrors.Type != gjson.Null && (!graphErrors.IsArray() || len(graphErrors.Array()) != 0)) || root.Get("error").Exists() {
		return nil, ErrInstagramWebCheckpointRequestFailed
	}
	errorStyle := data.Get("error_style").String()
	switch errorStyle {
	case "INLINE", "INLINE_PASSWORD", "GENERIC_BANNER", "RATE_LIMIT_BANNER":
	default:
		errorStyle = "other"
	}
	deletion := data.Get("stop_deletion_payload")
	logEvent := c.log.Debug().Int64("error_code", data.Get("error_code").Int()).
		Str("error_style", errorStyle).
		Stringer("error_style_type", data.Get("error_style").Type).
		Stringer("error_code_type", data.Get("error_code").Type).
		Bool("error_code_is_numeric_zero", data.Get("error_code").Type == gjson.Number && data.Get("error_code").Float() == 0).
		Stringer("error_message_type", data.Get("error_message").Type).
		Bool("error_message_is_object", data.Get("error_message").IsObject()).
		Stringer("error_message_text_type", data.Get("error_message.text").Type).
		Str("error_message", data.Get("error_message.text").Str).
		Bool("authenticated", data.Get("ig_authenticated").Bool()).
		Str("authenticated_type", data.Get("ig_authenticated").Type.String()).
		Bool("has_redirect", data.Get("redirect_uri").String() != "").
		Bool("has_two_factor", data.Get("two_factor_result").Type != gjson.Null).
		Bool("has_error_message", data.Get("error_message.text").String() != "").
		Bool("has_recovery", data.Get("reg_nta_context").Type != gjson.Null).
		Bool("recaptcha_needed", data.Get("recaptcha_needed").Bool()).
		Bool("is_ig_login_recaptcha", data.Get("is_ig_login_recaptcha").Bool()).
		Bool("has_oauth", data.Get("should_show_google_oauth_after_failure").Bool() || data.Get("google_oauth_uri").String() != "").
		Bool("has_pending_deletion", deletion.Get("stop_deletion_date").Type != gjson.Null && deletion.Get("stop_deletion_nonce").Type != gjson.Null).
		Bool("session_cookie_present", c.cookies.Get(cookies.IGCookieSessionID) != "")
	if redirect := data.Get("redirect_uri").String(); redirect != "" && c.logRedactedLoginResponses {
		logEvent = logEvent.Str("redirect_uri", redirect)
	}
	logEvent.Msg("Instagram CAA login response")
	// GraphQL also returns this object with null fields when no deletion is pending.
	if deletion.Get("stop_deletion_date").Type != gjson.Null && deletion.Get("stop_deletion_nonce").Type != gjson.Null {
		return nil, ErrInstagramWebAccountPendingDeletion
	}
	if twoFactor := data.Get("two_factor_result"); twoFactor.Type != gjson.Null && twoFactor.String() != "" {
		var result instagramWebLoginResponse
		if twoFactor.Type != gjson.String || json.Unmarshal([]byte(twoFactor.String()), &result) != nil || !result.TwoFactorRequired {
			return nil, ErrInstagramWebCheckpointUnsupported
		}
		return c.captureInstagramWebTwoFactor(ctx, result, identifier, csrf, http.StatusOK)
	}
	if data.Get("is_ig_login_recaptcha").Bool() {
		if challenge := instagramWebChallengeFromRedirect(data); challenge != nil {
			return challenge, nil
		}
		return nil, ErrInstagramWebCheckpointCAPTCHA
	}
	if field := data.Get("redirect_uri"); field.Type == gjson.String && strings.TrimSpace(field.String()) != "" {
		redirect := field.String()
		if target, valid := resolveInstagramAuthPlatformURL("https://www.instagram.com/", redirect); valid {
			if strings.HasPrefix(target.Path, "/auth_platform/") {
				challenge, err := c.startInstagramAuthPlatform(ctx, redirect, "")
				// A credential rejection may also carry an AuthPlatform redirect. Give
				// verification priority, but retain the rejection if it only logs us out.
				if errors.Is(err, errInstagramAuthPlatformLoggedOut) && data.Get("error_code").Int() == 1348009 &&
					data.Get("error_style").String() == "GENERIC_BANNER" && !data.Get("ig_authenticated").Bool() {
					return nil, ErrInstagramWebCredentialsRejected
				}
				return challenge, err
			}
			// One-tap is optional, but its query can carry a required continuation.
			code := data.Get("error_code")
			optionalOneTap := target.Path == "/accounts/onetap/" && target.RawQuery == "" && data.Get("ig_authenticated").Type == gjson.True &&
				(code.Type == gjson.Null || (code.Type == gjson.Number && code.Float() == 0)) && c.instagramCAAWebSessionReady()
			if !optionalOneTap {
				// A redirect alone is not successful authentication. The existing terminal
				// verifier requires a complete session and matching session/user cookies.
				c.webAuthPlatform = &instagramAuthPlatformState{url: mustParseURL(c.GetEndpoint("login"))}
				if err := c.advanceInstagramAuthPlatform(ctx, target.String()); err != nil {
					c.webAuthPlatform = nil
					if challengeURL, ok := InstagramWebChallengeURL(err); ok {
						return &InstagramWebTwoFactorChallenge{ChallengeURL: challengeURL}, nil
					}
					// An interactive verification the bridge cannot drive itself is handed
					// to a client webview via the trusted instagram.com URL. Every other
					// error (credential rejection, rate limits, cancellation) is preserved.
					if errors.Is(err, ErrInstagramWebCheckpointCAPTCHA) || errors.Is(err, ErrInstagramWebCheckpointUnsupported) {
						return &InstagramWebTwoFactorChallenge{ChallengeURL: target.String()}, nil
					}
					return nil, err
				}
				if c.webAuthPlatform != nil {
					return &InstagramWebTwoFactorChallenge{AuthPlatform: true}, nil
				}
				return nil, nil
			}
		} else if challenge := instagramWebChallengeFromRedirect(data); challenge != nil {
			return challenge, nil
		} else {
			return nil, ErrInstagramWebCheckpointUnsupported
		}
	}
	// The frontend applies generic error flags only after two-factor/redirect
	// dispatch. recaptcha_needed can accompany an ordinary AuthPlatform redirect;
	// only is_ig_login_recaptcha selects its interactive CAPTCHA dialog.
	if data.Get("reg_nta_context").Type != gjson.Null {
		return nil, ErrInstagramWebRegistrationOffered
	} else if data.Get("recaptcha_needed").Bool() {
		if challenge := instagramWebChallengeFromRedirect(data); challenge != nil {
			return challenge, nil
		}
		return nil, ErrInstagramWebCheckpointCAPTCHA
	} else if data.Get("error_style").String() == "RATE_LIMIT_BANNER" {
		return nil, httpclient.ErrRateLimited
	}
	if data.Get("ig_authenticated").Bool() {
		if code := data.Get("error_code"); code.Type != gjson.Null && code.String() != "0" {
			return nil, ErrInstagramWebCheckpointUnsupported
		}
		if c.instagramCAAWebSessionReady() {
			return nil, nil
		}
		return nil, ErrInstagramWebCheckpointUnsupported
	}
	// INLINE is the frontend's recoverable input-error style, not a server failure.
	if (errorStyle == "INLINE" || errorStyle == "INLINE_PASSWORD") && data.Get("error_message.text").String() != "" {
		return nil, ErrInstagramWebCredentialsRejected
	}
	style, message, code := data.Get("error_style"), data.Get("error_message"), data.Get("error_code")
	text := message.Get("text")
	if data.Get("ig_authenticated").Type == gjson.False && (style.Type == gjson.Null || style.String() == "GENERIC_BANNER") &&
		(message.Type == gjson.Null || message.IsObject()) && (text.Type == gjson.Null || text.Type == gjson.String) &&
		((style.String() == "GENERIC_BANNER" && text.String() != "") || code.Type == gjson.Null || (code.Type == gjson.Number && code.Float() == 0)) &&
		!data.Get("should_show_google_oauth_after_failure").Bool() && data.Get("google_oauth_uri").String() == "" {
		return nil, ErrInstagramWebLoginRejected
	}
	return nil, ErrInstagramWebCheckpointUnsupported
}

func (c *Client) instagramCAAWebSessionReady() bool {
	c.ensureInstagramWebUserID()
	userID := c.cookies.Get(cookies.IGCookieDSUserID)
	return len(c.cookies.GetMissingCookieNames()) == 0 && userID != "" && instagramWebUserIDFromSessionID(c.cookies.Get(cookies.IGCookieSessionID)) == userID
}
