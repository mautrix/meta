package httpclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/imroc/req/v3"
	utls "github.com/refraction-networking/utls"
	"github.com/rs/zerolog"
	"go.mau.fi/util/exhttp"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

type HTTPClient struct {
	parent          Client
	log             *zerolog.Logger
	graphQLRequests int
	lsRequests      int
	configs         *Configs

	HTTP             *http.Client
	HTTPSettings     exhttp.ClientSettings
	ownedTransport   *req.Transport
	uploadHTTP       *http.Client
	lsSyncHTTP       *http.Client
	nativeHTTP       *http.Client
	nativeUploadHTTP *http.Client
	websocketClient  *http.Client
	proxyAddr        string
	proxyLock        sync.Mutex
	GetNewProxy      func(ctx context.Context, reason string) (string, error)
	instagramNative  atomic.Bool

	LogRedactedLoginResponses bool
	USDID                     string

	// OnCookiesUpdated is called after a response changed the stored cookies.
	OnCookiesUpdated func(ctx context.Context)
}

type Client interface {
	GetPlatform() types.Platform
	GetLogger() *zerolog.Logger
	GetCookies() *cookies.Cookies
	GetEndpoint(name string) string
	IsAuthenticated() bool
}

func NewHTTPClient(cli Client, configs *Configs, settings exhttp.ClientSettings) *HTTPClient {
	c := &HTTPClient{
		parent:          cli,
		log:             cli.GetLogger(),
		graphQLRequests: 1,
		lsRequests:      0,
		configs:         configs,
	}
	c.SetConfig(settings)
	return c
}

func (c *HTTPClient) SetConfigs(configs *Configs) {
	if c == nil {
		return
	}
	c.configs = configs
}

func (c *HTTPClient) SetInstagramNativeMode(native bool) {
	if c.instagramNative.Swap(native) != native {
		c.SetConfig(c.HTTPSettings)
	}
}

func (c *HTTPClient) SetTransportOverride(transport http.RoundTripper) {
	c.HTTP.Timeout = 0
	if transport == nil {
		transport = c.ownedTransport
		c.HTTP.Timeout = c.HTTPSettings.GlobalTimeout
	}
	c.HTTP.Transport = transport
}

func (c *HTTPClient) GetHTTPClient() *http.Client {
	return c.HTTP
}

func (c *HTTPClient) GetNativeHTTPClient() *http.Client {
	if c.HTTP.Transport != c.ownedTransport || c.nativeHTTP == nil {
		return c.HTTP
	}
	return c.nativeHTTP
}

func (c *HTTPClient) SetConfig(settings exhttp.ClientSettings) {
	if c == nil {
		return
	}
	c.HTTPSettings = settings.
		WithGlobalTimeout(60 * time.Second).
		WithResponseHeaderTimeout(20 * time.Second)
	if c.proxyAddr != "" {
		c.HTTPSettings, _ = c.HTTPSettings.WithProxy(c.proxyAddr)
	}
	reqClient := c.newReqClient(c.isInstagramNative())
	uploadReqClient := c.newReqClient(c.isInstagramNative())
	lsSyncReqClient := c.newReqClient(c.isInstagramNative())
	wsClient := req.C().ImpersonateChrome()
	forceHTTP1ChromeFingerprint(wsClient)
	if DisableTLSVerification {
		wsClient.SetTLSClientConfig(&tls.Config{
			InsecureSkipVerify: true,
		})
	}

	oldHTTP := c.HTTP
	oldTransport := c.ownedTransport
	oldUploadHTTP := c.uploadHTTP
	oldLSSyncHTTP := c.lsSyncHTTP
	oldNativeHTTP := c.nativeHTTP
	oldNativeUploadHTTP := c.nativeUploadHTTP
	c.websocketClient = req.WithTransportOverride(c.HTTPSettings.WithGlobalTimeout(WebsocketHandshakeTimeout), wsClient).Compile()
	c.HTTP = req.WithTransportOverride(c.HTTPSettings, reqClient).Compile()
	c.ownedTransport = reqClient.GetTransport()
	uploadSettings := c.HTTPSettings.WithGlobalTimeout(MediaUploadTimeout).WithResponseHeaderTimeout(MediaUploadTimeout)
	c.uploadHTTP = req.WithTransportOverride(uploadSettings, uploadReqClient).Compile()
	c.uploadHTTP.CheckRedirect = c.checkHTTPRedirect
	lsSyncSettings := c.HTTPSettings.WithGlobalTimeout(LightspeedSyncTimeout).WithResponseHeaderTimeout(LightspeedSyncHeaderTimeout)
	c.lsSyncHTTP = req.WithTransportOverride(lsSyncSettings, lsSyncReqClient).Compile()
	c.lsSyncHTTP.CheckRedirect = c.checkHTTPRedirect
	c.HTTP.CheckRedirect = c.checkHTTPRedirect
	if c.parent.GetPlatform().IsMessengerLite() {
		c.nativeHTTP = req.WithTransportOverride(c.HTTPSettings, c.newReqClient(true)).Compile()
		c.nativeHTTP.CheckRedirect = c.checkHTTPRedirect
		c.nativeUploadHTTP = req.WithTransportOverride(uploadSettings, c.newReqClient(true)).Compile()
		c.nativeUploadHTTP.CheckRedirect = c.checkHTTPRedirect
	} else {
		c.nativeHTTP = nil
		c.nativeUploadHTTP = nil
	}
	if oldHTTP != nil && oldHTTP.Transport != oldTransport {
		c.SetTransportOverride(oldHTTP.Transport)
	}
	if oldTransport != nil {
		oldTransport.CloseIdleConnections()
	}
	if oldUploadHTTP != nil {
		oldUploadHTTP.CloseIdleConnections()
	}
	if oldLSSyncHTTP != nil {
		oldLSSyncHTTP.CloseIdleConnections()
	}
	if oldNativeHTTP != nil {
		oldNativeHTTP.CloseIdleConnections()
	}
	if oldNativeUploadHTTP != nil {
		oldNativeUploadHTTP.CloseIdleConnections()
	}
}

// TODO deduplicate this with mautrix-discord (and maybe shorten it, looks to be duplicating too much of req)
func forceHTTP1ChromeFingerprint(c *req.Client) {
	c.SetTLSHandshake(func(ctx context.Context, addr string, plainConn net.Conn) (net.Conn, *tls.ConnectionState, error) {
		hostname := addr
		if i := strings.LastIndex(addr, ":"); i != -1 {
			hostname = addr[:i]
		}

		spec, err := utls.UTLSIdToSpec(utls.HelloChrome_Auto)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to build Chrome uTLS spec: %w", err)
		}

		// The actual changes we're making here:
		exts := spec.Extensions[:0]
		for _, ext := range spec.Extensions {
			switch e := ext.(type) {
			case *utls.ApplicationSettingsExtension, *utls.ApplicationSettingsExtensionNew:
				continue
			case *utls.ALPNExtension:
				e.AlpnProtocols = []string{"http/1.1"}
			}
			exts = append(exts, ext)
		}
		spec.Extensions = exts

		tlsConfig := c.GetTLSClientConfig()
		uconn := utls.UClient(plainConn, &utls.Config{
			ServerName:         hostname,
			NextProtos:         []string{"http/1.1"},
			RootCAs:            tlsConfig.RootCAs,
			InsecureSkipVerify: tlsConfig.InsecureSkipVerify,
			KeyLogWriter:       tlsConfig.KeyLogWriter,
		}, utls.HelloCustom)
		if err := uconn.ApplyPreset(&spec); err != nil {
			return nil, nil, fmt.Errorf("failed to apply Chrome uTLS spec: %w", err)
		}
		if err := uconn.HandshakeContext(ctx); err != nil {
			return nil, nil, err
		}

		cs := uconn.ConnectionState()
		return uconn, &tls.ConnectionState{
			Version:            cs.Version,
			HandshakeComplete:  cs.HandshakeComplete,
			DidResume:          cs.DidResume,
			CipherSuite:        cs.CipherSuite,
			NegotiatedProtocol: cs.NegotiatedProtocol,
			ServerName:         cs.ServerName,
			PeerCertificates:   cs.PeerCertificates,
			VerifiedChains:     cs.VerifiedChains,
		}, nil
	})
}

func (c *HTTPClient) isInstagramNative() bool {
	return c.parent.GetPlatform().IsInstagram() && c.instagramNative.Load()
}

func (c *HTTPClient) newReqClient(androidNative bool) *req.Client {
	reqClient := req.C()
	if DisableTLSVerification {
		reqClient.SetTLSClientConfig(&tls.Config{
			InsecureSkipVerify: true,
		})
	}
	if androidNative {
		return reqClient.ImpersonateInstagramAndroid().
			SetHTTP2ReadIdleTimeout(15 * time.Second)
	}
	return reqClient.ImpersonateChrome()
}

func (c *HTTPClient) uploadClient() *http.Client {
	if c.HTTP.Transport != c.ownedTransport {
		return c.HTTP
	}
	return c.uploadHTTP
}

func (c *HTTPClient) nativeUploadClient() *http.Client {
	if c.HTTP.Transport != c.ownedTransport || c.nativeUploadHTTP == nil {
		return c.uploadClient()
	}
	return c.nativeUploadHTTP
}

func (c *HTTPClient) lsSyncClient() *http.Client {
	if c.HTTP.Transport != c.ownedTransport {
		return c.HTTP
	}
	return c.lsSyncHTTP
}

func (c *HTTPClient) SetProxy(proxyAddr string) error {
	if c == nil {
		return nil
	}
	proxyParsed, err := url.Parse(proxyAddr)
	if err != nil {
		return err
	}

	c.proxyAddr = proxyAddr
	c.SetConfig(c.HTTPSettings)

	c.log.Debug().
		Str("scheme", proxyParsed.Scheme).
		Str("host", proxyParsed.Host).
		Msg("Using proxy")
	return nil
}

func (c *HTTPClient) UpdateProxy(ctx context.Context, reason string) bool {
	if c == nil || c.GetNewProxy == nil {
		return true
	}
	if proxyAddr, err := c.GetNewProxy(ctx, reason); err != nil {
		c.log.Err(err).Str("reason", reason).Msg("Failed to get new proxy")
		return false
	} else if err = c.SetProxy(proxyAddr); err != nil {
		c.log.Err(err).Str("reason", reason).Msg("Failed to set new proxy")
		return false
	}
	return true
}

func (c *HTTPClient) changeProxyAfter(ctx context.Context, prevProxy, reason string) bool {
	if c.GetNewProxy == nil {
		return false
	}
	c.proxyLock.Lock()
	defer c.proxyLock.Unlock()
	if c.proxyAddr != prevProxy {
		return true
	}
	proxyAddr, err := c.GetNewProxy(ctx, reason)
	if err != nil {
		c.log.Err(err).Str("reason", reason).Msg("Failed to get new proxy")
		return false
	} else if proxyAddr == prevProxy {
		return false
	} else if err = c.SetProxy(proxyAddr); err != nil {
		c.log.Err(err).Str("reason", reason).Msg("Failed to set new proxy")
		return false
	}
	return true
}

var DisableTLSVerification = false
var WebsocketHandshakeTimeout = 20 * time.Second
var MediaUploadTimeout = 5 * time.Minute
var LightspeedSyncHeaderTimeout = 60 * time.Second
var LightspeedSyncTimeout = 90 * time.Second

func (c *HTTPClient) GetWebsocketDialer() *websocket.DialOptions {
	if c == nil {
		return nil
	}
	return &websocket.DialOptions{HTTPClient: c.websocketClient}
}

type HTTPQuery struct {
	AcceptOnlyEssential  string `url:"accept_only_essential,omitempty"`
	Av                   string `url:"av,omitempty"`          // not required
	User                 string `url:"__user,omitempty"`      // not required
	A                    string `url:"__a,omitempty"`         // 1 or 0 whether to include "suggestion_keys" or not in the response - no idea what this is
	Req                  string `url:"__req,omitempty"`       // not required
	Hs                   string `url:"__hs,omitempty"`        // not required
	Dpr                  string `url:"dpr,omitempty"`         // not required
	Ccg                  string `url:"__ccg,omitempty"`       // not required
	Rev                  string `url:"__rev,omitempty"`       // not required
	S                    string `url:"__s,omitempty"`         // not required
	Hsi                  string `url:"__hsi,omitempty"`       // not required
	Dyn                  string `url:"__dyn,omitempty"`       // not required
	Csr                  string `url:"__csr,omitempty"`       // not required
	CometReq             string `url:"__comet_req,omitempty"` // not required but idk what this is
	FbDtsg               string `url:"fb_dtsg,omitempty"`
	Jazoest              string `url:"jazoest,omitempty"`                  // not required
	Lsd                  string `url:"lsd,omitempty"`                      // required
	SpinR                string `url:"__spin_r,omitempty"`                 // not required
	SpinB                string `url:"__spin_b,omitempty"`                 // not required
	SpinT                string `url:"__spin_t,omitempty"`                 // not required
	Jssesw               string `url:"__jssesw,omitempty"`                 // not required
	FbAPICallerClass     string `url:"fb_api_caller_class,omitempty"`      // not required
	FbAPIReqFriendlyName string `url:"fb_api_req_friendly_name,omitempty"` // not required
	Variables            string `url:"variables,omitempty"`
	ServerTimestamps     string `url:"server_timestamps,omitempty"` // "true" or "false"
	DocID                string `url:"doc_id,omitempty"`
	D                    string `url:"__d,omitempty"`               // for insta
	AppID                string `url:"app_id,omitempty"`            // not required
	PushEndpoint         string `url:"push_endpoint,omitempty"`     // not required
	SubscriptionKeys     string `url:"subscription_keys,omitempty"` // not required
	DeviceToken          string `url:"device_token,omitempty"`      // not required
	DeviceType           string `url:"device_type,omitempty"`       // not required
	Mid                  string `url:"mid,omitempty"`               // not required
	Aaid                 string `url:"__aaid,omitempty"`

	ClientPreviousActorID string `url:"client_previous_actor_id,omitempty"` // not required
	RouteURL              string `url:"route_url,omitempty"`                // not required
	RoutingNamespace      string `url:"routing_namespace,omitempty"`        // not required
	Crn                   string `url:"__crn,omitempty"`                    // not required

	// The following keys are used for Messenger Lite:

	Method string `url:"method,omitempty"`
	Pretty string `url:"pretty,omitempty"` // "true" or "false"
	Format string `url:"format,omitempty"`
	// ServerTimestamps
	Locale  string `url:"locale,omitempty"`
	Purpose string `url:"purpose,omitempty"`
	// FbAPIReqFriendlyName
	ClientDocID                                 string `url:"client_doc_id,omitempty"`
	EnableCanonicalNaming                       string `url:"enable_canonical_naming,omitempty"`                          // "true" or "false"
	EnableCanonicalVariableOverrides            string `url:"enable_canonical_variable_overrides,omitempty"`              // "true" or "false"
	EnableCanonicalNamingAmbiguousTypePrefixing string `url:"enable_canonical_naming_ambiguous_type_prefixing,omitempty"` // "true" or "false"
	// Variables
	FbAPIClientContext string `url:"fb_api_client_context,omitempty"`
	FbAPIAnalyticsTags string `url:"fb_api_analytics_tags,omitempty"`
	ClientTraceID      string `url:"client_trace_id,omitempty"`
}

func (c *HTTPClient) NewHTTPQuery() *HTTPQuery {
	c.graphQLRequests++
	siteConfig := c.configs.BrowserConfigTable.SiteData
	dpr := strconv.FormatFloat(siteConfig.Pr, 'g', 4, 64)
	query := &HTTPQuery{
		User:     c.configs.BrowserConfigTable.CurrentUserInitialData.UserID,
		A:        "1",
		Req:      strconv.FormatInt(int64(c.graphQLRequests), 36),
		Hs:       siteConfig.HasteSession,
		Dpr:      dpr,
		Ccg:      c.configs.BrowserConfigTable.WebConnectionClassServerGuess.ConnectionClass,
		Rev:      strconv.Itoa(siteConfig.SpinR),
		S:        c.configs.WebSessionID,
		Hsi:      siteConfig.Hsi,
		Dyn:      c.configs.Bitmap.CompressedStr,
		Csr:      c.configs.CSRBitmap.CompressedStr,
		CometReq: c.configs.CometReq,
		FbDtsg:   c.configs.BrowserConfigTable.DTSGInitData.Token,
		Jazoest:  c.configs.Jazoest,
		Lsd:      c.configs.LSDToken,
		SpinR:    strconv.Itoa(siteConfig.SpinR),
		SpinB:    siteConfig.SpinB,
		SpinT:    strconv.Itoa(siteConfig.SpinT),
	}
	/*if c.configs.BrowserConfigTable.CurrentUserInitialData.UserID != "0" {
		query.Av = c.configs.BrowserConfigTable.CurrentUserInitialData.UserID
	}*/
	if c.parent.GetPlatform() == types.Instagram {
		query.D = "www"
		query.Jssesw = "1"
	} else {
		query.Aaid = "0"
	}
	return query
}

const MaxHTTPRetries = 5

var (
	ErrTokenInvalidated         = errors.New("access token is no longer valid")
	ErrTokenInvalidatedRedirect = fmt.Errorf("%w: redirected", ErrTokenInvalidated)
	ErrChallengeRequired        = errors.New("challenge required")
	ErrCheckpointRequired       = errors.New("checkpoint required")
	ErrConsentRequired          = errors.New("consent required")
	ErrAccountSuspended         = errors.New("account suspended")
	ErrRequestFailed            = errors.New("failed to send request")
	ErrResponseReadFailed       = errors.New("failed to read response body")
	ErrUnexpectedError          = errors.New("server returned unexpected HTTP status")
	ErrRateLimited              = fmt.Errorf("%w 429", ErrUnexpectedError)
	ErrPageInternalServerError  = errors.New("page returned internal server error")
	ErrMaxRetriesReached        = errors.New("maximum retries reached")
	ErrTooManyRedirects         = errors.New("too many redirects")
	ErrUserIDIsZero             = fmt.Errorf("%w: user id in initial data is zero", ErrTokenInvalidated)
	ErrVersionIDNotFound        = errors.New("version ID not found")
)

type RedirectedError struct {
	Type error
	URL  string
}

func (re RedirectedError) Error() string {
	if errors.Is(re.Type, ErrChallengeRequired) || errors.Is(re.Type, ErrCheckpointRequired) {
		return fmt.Sprintf("%v: redirected", re.Type)
	}
	return fmt.Sprintf("%v: redirected to %s", re.Type, re.URL)
}

func (re RedirectedError) Unwrap() error {
	return re.Type
}

func GetErrorRedirectURL(err error) string {
	if re, ok := errors.AsType[RedirectedError](err); ok {
		return re.URL
	}
	return ""
}

func (c *HTTPClient) instagramNativeAccountError(status int, headers http.Header, body []byte) error {
	if !c.instagramNative.Load() || status < 400 || headers.Get("authorization") == "" || !bytes.Contains(body, []byte(`_required"`)) {
		return nil
	}
	var resp struct {
		Message      string `json:"message"`
		LogoutReason int    `json:"logout_reason"`
		Challenge    struct {
			URL string `json:"url"`
		} `json:"challenge"`
		CheckpointURL string `json:"checkpoint_url"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return nil
	}
	switch resp.Message {
	case "login_required":
		return fmt.Errorf("%w: login_required (logout_reason %d)", ErrTokenInvalidated, resp.LogoutReason)
	case "challenge_required":
		return RedirectedError{Type: ErrChallengeRequired, URL: resp.Challenge.URL}
	case "checkpoint_required":
		return RedirectedError{Type: ErrCheckpointRequired, URL: resp.CheckpointURL}
	}
	return nil
}

func accountVerificationPath(path string) (challenge, checkpoint bool) {
	path = "/" + strings.Trim(path, "/") + "/"
	challenge = strings.Contains(path, "/challenge/") ||
		strings.Contains(path, "/auth_platform/") ||
		path == "/accounts/scraping_warning/" ||
		path == "/accounts/update_risky_contactpoint/"
	return challenge, strings.Contains(path, "/checkpoint/")
}

func IsPermanentRequestError(err error) bool {
	return errors.Is(err, ErrTokenInvalidated) ||
		errors.Is(err, ErrChallengeRequired) ||
		errors.Is(err, ErrCheckpointRequired) ||
		errors.Is(err, ErrConsentRequired) ||
		errors.Is(err, ErrAccountSuspended) ||
		errors.Is(err, ErrRateLimited) ||
		errors.Is(err, ErrTooManyRedirects)
}

func (c *HTTPClient) checkHTTPRedirect(req *http.Request, via []*http.Request) error {
	if req.Response == nil {
		return nil
	}
	if len(via) > 5 {
		return ErrTooManyRedirects
	}
	challengeRedirect, checkpointRedirect := accountVerificationPath(req.URL.Path)
	if !strings.HasSuffix(req.URL.Hostname(), "fbcdn.net") && !strings.HasSuffix(req.URL.Hostname(), "facebookcooa4ldbat4g7iacswl3p2zrf5nuylvnhxn6kqolvojixwid.onion") {
		logEvent := c.log.Warn()
		if challengeRedirect || checkpointRedirect {
			logEvent = logEvent.Str("redirect_type", "account_verification")
		} else {
			var prevURL string
			if len(via) > 0 {
				previous := via[len(via)-1].URL
				previousChallenge, previousCheckpoint := accountVerificationPath(previous.Path)
				if previousChallenge || previousCheckpoint {
					prevURL = "account_verification"
				} else {
					prevURL = previous.String()
				}
			}
			logEvent = logEvent.Stringer("url", req.URL).Str("prev_url", prevURL)
		}
		logEvent.Msg("HTTP request was redirected")
	}
	if challengeRedirect {
		return RedirectedError{Type: ErrChallengeRequired, URL: req.URL.String()}
	} else if req.URL.Path == "/accounts/suspended/" {
		return RedirectedError{Type: ErrAccountSuspended, URL: req.URL.String()}
	} else if req.URL.Path == "/consent/" || req.URL.Path == "/terms/unblock/" || strings.HasPrefix(req.URL.Path, "/privacy/consent/") {
		return RedirectedError{Type: ErrConsentRequired, URL: req.URL.String()}
	} else if checkpointRedirect {
		return RedirectedError{Type: ErrCheckpointRequired, URL: req.URL.String()}
	}
	respCookies := req.Response.Cookies()
	for _, cookie := range respCookies {
		if (cookie.Name == "xs" || cookie.Name == "sessionid") && cookie.MaxAge < 0 {
			return fmt.Errorf("%w: %s cookie was deleted", ErrTokenInvalidated, cookie.Name)
		}
	}
	if req.URL.Path == "/login.php" {
		return fmt.Errorf("%w to %s", ErrTokenInvalidatedRedirect, req.URL.String())
	}
	return nil
}

func (c *HTTPClient) MakeRequest(
	ctx context.Context,
	url string,
	method string,
	headers http.Header,
	payload []byte,
	contentType types.ContentType,
) (*http.Response, []byte, error) {
	return c.makeRequest(ctx, c.GetHTTPClient, url, method, headers, payload, contentType, func(e *zerolog.Event) *zerolog.Event {
		return e
	})
}

func (c *HTTPClient) MakeNativeRequest(
	ctx context.Context,
	url string,
	method string,
	headers http.Header,
	payload []byte,
	contentType types.ContentType,
) (*http.Response, []byte, error) {
	return c.makeRequest(ctx, c.GetNativeHTTPClient, url, method, headers, payload, contentType, func(e *zerolog.Event) *zerolog.Event {
		return e
	})
}

func IsClientHTTPError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "error from client: ")
}

func isClientHTTP(resp *http.Response, err error) bool {
	return IsClientHTTPError(err) || (resp != nil && resp.Proto == "MauClientHTTP/1.0")
}

func (c *HTTPClient) makeRequest(
	ctx context.Context,
	getClient func() *http.Client,
	url string,
	method string,
	headers http.Header,
	payload []byte,
	contentType types.ContentType,
	logContext func(e *zerolog.Event) *zerolog.Event,
) (*http.Response, []byte, error) {
	var attempts int
	var changedProxy bool
	var rateLimitErr error
	for {
		attempts++
		start := time.Now()
		proxyAddr := c.proxyAddr
		resp, respDat, err := c.makeRequestOnce(ctx, getClient(), url, method, headers, payload, contentType)
		dur := time.Since(start)
		if err == nil {
			logContext(c.log.Debug()).
				Str("url", url).
				Str("method", method).
				Dur("duration", dur).
				Int("status_code", resp.StatusCode).
				Msg("Request successful")
			return resp, respDat, nil
		} else if errors.Is(err, ErrRateLimited) && !changedProxy && !isClientHTTP(resp, err) && ctx.Err() == nil && c.changeProxyAfter(ctx, proxyAddr, "rate_limited") {
			changedProxy = true
			rateLimitErr = err
			logContext(c.log.Warn().Err(err)).
				Str("url", url).
				Str("method", method).
				Dur("duration", dur).
				Msg("Request rate limited, retrying with new proxy")
			if ctx.Err() != nil {
				return resp, respDat, err
			}
			continue
		} else if attempts > MaxHTTPRetries {
			logContext(c.log.Err(err)).
				Str("url", url).
				Str("method", method).
				Dur("duration", dur).
				Msg("Request failed, giving up")
			return resp, respDat, fmt.Errorf("%w: %w", ErrMaxRetriesReached, err)
		} else if IsPermanentRequestError(err) ||
			(resp != nil && resp.StatusCode < 500 && resp.StatusCode != 429) ||
			ctx.Err() != nil ||
			isClientHTTP(resp, err) {
			logContext(c.log.Err(err)).
				Str("url", url).
				Str("method", method).
				Dur("duration", dur).
				Msg("Request failed, cannot be retried")
			if rateLimitErr != nil && ctx.Err() != nil && !errors.Is(err, ErrRateLimited) {
				return resp, respDat, fmt.Errorf("%w: %w", rateLimitErr, err)
			}
			return resp, respDat, err
		}
		backoff := time.Duration(attempts) * 3 * time.Second
		if resp != nil && resp.StatusCode == 429 {
			backoff *= 2
		}
		logContext(c.log.Err(err)).
			Str("url", url).
			Str("method", method).
			Dur("duration", dur).
			Dur("backoff", backoff).
			Msg("Request failed, retrying")
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			if rateLimitErr != nil {
				return resp, nil, fmt.Errorf("%w: %w", rateLimitErr, ctx.Err())
			}
			return resp, nil, ctx.Err()
		}
	}
}

func (c *HTTPClient) MakeRequestOnce(ctx context.Context, url string, method string, headers http.Header, payload []byte, contentType types.ContentType) (*http.Response, []byte, error) {
	return c.makeRequestOnce(ctx, c.HTTP, url, method, headers, payload, contentType)
}

func (c *HTTPClient) MakeNativeRequestOnce(ctx context.Context, url string, method string, headers http.Header, payload []byte, contentType types.ContentType) (*http.Response, []byte, error) {
	return c.makeRequestOnce(ctx, c.GetNativeHTTPClient(), url, method, headers, payload, contentType)
}

// MakeRequestOnceNoRedirect returns the first response so callers can persist
// cookies before deciding whether a redirect target is safe to follow.
func (c *HTTPClient) MakeRequestOnceNoRedirect(ctx context.Context, url string, method string, headers http.Header, payload []byte, contentType types.ContentType) (*http.Response, []byte, error) {
	httpClient := *c.HTTP
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return c.makeRequestOnce(ctx, &httpClient, url, method, headers, payload, contentType)
}

func (c *HTTPClient) makeRequestOnce(ctx context.Context, httpClient *http.Client, requestURL string, method string, headers http.Header, payload []byte, contentType types.ContentType) (*http.Response, []byte, error) {
	newRequest, err := http.NewRequestWithContext(ctx, method, requestURL, bytes.NewBuffer(payload))
	if err != nil {
		return nil, nil, err
	}

	if contentType != types.NONE {
		headers.Set("content-type", string(contentType))
	}

	newRequest.Header = headers

	response, err := httpClient.Do(newRequest)
	defer func() {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
	}()
	if err != nil {
		if response != nil && (errors.Is(err, ErrChallengeRequired) || errors.Is(err, ErrCheckpointRequired)) {
			// Keep checkpoint cookies without rotating the proxy. http.Client.Do
			// wraps the redirect error with a URL that may contain private tokens.
			return response, nil, errors.Unwrap(err)
		}
		challengePath, checkpointPath := accountVerificationPath(newRequest.URL.Path)
		if challengePath || checkpointPath {
			err = errors.Unwrap(err)
		}
		if ctx.Err() == nil {
			c.UpdateProxy(ctx, fmt.Sprintf("http request error: %v", err.Error()))
		}
		return nil, nil, fmt.Errorf("%w: %w", ErrRequestFailed, err)
	}
	responseBody, readErr := io.ReadAll(response.Body)
	if response.StatusCode == http.StatusTooManyRequests {
		return response, responseBody, ErrRateLimited
	} else if readErr != nil {
		return response, nil, fmt.Errorf("%w: %w", ErrResponseReadFailed, readErr)
	} else if err = c.instagramNativeAccountError(response.StatusCode, headers, responseBody); err != nil {
		return response, responseBody, err
	}

	if response.StatusCode >= 400 {
		// Return the body as well: some APIs only explain what went wrong there.
		return response, responseBody, fmt.Errorf("%w %d", ErrUnexpectedError, response.StatusCode)
	}

	return response, responseBody, nil
}

func (c *HTTPClient) fetchPageData(ctx context.Context, page string) ([]byte, error) {
	headers := c.BuildHeaders(true, true)
	//headers.Set("host", m.client.getEndpoint("host"))
	response, responseBody, err := c.makeRequest(ctx, c.GetHTTPClient, page, "GET", headers, nil, types.NONE, func(e *zerolog.Event) *zerolog.Event {
		return e.Strs("cookie_names", c.parent.GetCookies().GetNames())
	})
	if response != nil {
		c.updateCookies(ctx, response)
		if err != nil && c.LogRedactedLoginResponses {
			evt := c.log.Debug().
				Str("url", page).
				Int("status_code", response.StatusCode).
				Str("content_type", response.Header.Get("content-type")).
				Strs("cookie_names", c.parent.GetCookies().GetNames())
			AddRedactedResponse(evt, responseBody).Msg("Page request failed")
		}
		if errors.Is(err, ErrUnexpectedError) && response.StatusCode == http.StatusInternalServerError {
			err = fmt.Errorf("%w: %w", ErrPageInternalServerError, err)
		}
	}
	return responseBody, err
}

func (c *HTTPClient) updateCookies(ctx context.Context, resp *http.Response) {
	update := c.parent.GetCookies().UpdateFromResponse(resp)
	if !update.Changed || c.OnCookiesUpdated == nil {
		return
	} else if update.RemovedSession || isAccountRedirect(resp) {
		c.log.Debug().
			Int("status_code", resp.StatusCode).
			Bool("removed_session", update.RemovedSession).
			Msg("Not reporting cookie changes from a response that ended the session or redirected away")
		return
	}
	c.OnCookiesUpdated(ctx)
}

// Redirects only reach this point when checkHTTPRedirect refused to follow them
// (login, checkpoint, challenge, consent and suspension pages).
func isAccountRedirect(resp *http.Response) bool {
	return resp.StatusCode >= 300 && resp.StatusCode < 400
}

func (c *HTTPClient) BuildHeaders(withCookies, isSecFetchDocument bool) http.Header {
	headers := http.Header{}
	if isSecFetchDocument {
		headers.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	} else {
		headers.Set("accept", "*/*")
	}
	headers.Set("accept-language", "en-US,en;q=0.9")
	headers.Set("dpr", useragent.DPR)
	headers.Set("user-agent", useragent.UserAgent)
	headers.Set("sec-ch-ua", useragent.SecCHUserAgent)
	headers.Set("sec-ch-ua-platform", useragent.SecCHPlatform)
	headers.Set("sec-ch-prefers-color-scheme", useragent.SecCHPrefersColorScheme)
	headers.Set("sec-ch-ua-full-version-list", useragent.SecCHFullVersionList)
	headers.Set("sec-ch-ua-mobile", useragent.SecCHMobile)
	headers.Set("sec-ch-ua-model", useragent.SecCHModel)
	headers.Set("sec-ch-ua-platform-version", useragent.SecCHPlatformVersion)

	if isSecFetchDocument {
		headers.Set("sec-fetch-dest", "document")
		headers.Set("sec-fetch-mode", "navigate")
		headers.Set("sec-fetch-site", "none") // header is required, otherwise they dont send the csr bitmap data in the response. lets also include the other headers to be sure
		headers.Set("sec-fetch-user", "?1")
		headers.Set("upgrade-insecure-requests", "1")
	} else {
		c.addFacebookHeaders(&headers)
		if !c.parent.GetPlatform().IsMessenger() {
			c.addInstagramHeaders(&headers)
		}
	}

	if c.parent.GetCookies() != nil && withCookies {
		if cookieStr := c.parent.GetCookies().String(); cookieStr != "" {
			headers.Set("cookie", cookieStr)
		}
		w, _ := c.parent.GetCookies().GetViewports()
		headers.Set("viewport-width", w)
		headers.Set("x-asbd-id", useragent.ASBDID)
	}
	return headers
}

func (c *HTTPClient) addFacebookHeaders(h *http.Header) {
	if c != nil && c.configs != nil && c.configs.LSDToken != "" {
		h.Set("x-fb-lsd", c.configs.LSDToken)
	}
}

func (c *HTTPClient) addInstagramHeaders(h *http.Header) {
	if c == nil || c.configs == nil {
		return
	}
	if csrfToken := c.parent.GetCookies().Get(cookies.IGCookieCSRFToken); csrfToken != "" {
		h.Set("x-csrftoken", csrfToken)
	}

	if mid := c.parent.GetCookies().Get(cookies.IGCookieMachineID); mid != "" {
		h.Set("x-mid", mid)
	}

	if c.configs.BrowserConfigTable != nil {
		if wwwClaim := c.parent.GetCookies().GetWWWClaim(); wwwClaim != "" {
			h.Set("x-ig-www-claim", wwwClaim)
		}
		h.Set("x-ig-app-id", c.configs.BrowserConfigTable.CurrentUserInitialData.AppID)
	}
	h.Set("X-IG-Max-Touch-Points", "0")
}
