package instameow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/google/go-querystring/query"
	"github.com/rs/zerolog"
	"go.mau.fi/util/jsonbytes"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type PushKeys struct {
	P256DH jsonbytes.UnpaddedURLBytes `json:"p256dh"`
	Auth   jsonbytes.UnpaddedURLBytes `json:"auth"`
}

type pushRegisterQuery struct {
	DeviceToken      string `url:"device_token,omitempty"`
	DeviceType       string `url:"device_type,omitempty"`
	MID              string `url:"mid,omitempty"`
	SubscriptionKeys string `url:"subscription_keys,omitempty"`
	Jazoest          string `url:"jazoest,omitempty"`
	FBDTSG           string `url:"fb_dtsg,omitempty"`
}

func (c *Client) RegisterPushNotifications(ctx context.Context, endpoint string, keys PushKeys) error {
	if c == nil {
		return ErrClientIsNil
	}
	jsonKeys, err := json.Marshal(&keys)
	if err != nil {
		return err
	}

	form, err := query.Values(&pushRegisterQuery{
		SubscriptionKeys: string(jsonKeys),
		DeviceType:       "web_vapid",
		DeviceToken:      endpoint,
		Jazoest:          c.configs.Jazoest,
		MID:              c.GetCookies().Get(cookies.IGCookieMachineID),
		FBDTSG:           c.configs.BrowserConfigTable.DTSGInitData.Token,
	})
	if err != nil {
		return err
	}

	headers := c.http.BuildHeaders(true, false)
	headers.Set("x-requested-with", "XMLHttpRequest")
	headers.Set("Referer", c.GetEndpoint("base_url"))

	resp, body, err := c.http.MakeRequest(
		ctx, c.GetEndpoint("web_push"), http.MethodPost, headers, []byte(form.Encode()), types.FORM,
	)
	if err != nil {
		c.checkResponseError(err)
		return err
	}

	resBody := &struct {
		Status string `json:"status"`
	}{}

	err = json.Unmarshal(body, resBody)
	if err != nil {
		return fmt.Errorf("failed to parse response (status %d, content type %q, title %q): %w",
			resp.StatusCode, resp.Header.Get("Content-Type"), htmlTitle(body), err)
	} else if resBody.Status != "ok" {
		return fmt.Errorf("unexpected response status: %s", resBody.Status)
	}

	return nil
}

func (c *Client) Logout(ctx context.Context) error {
	if c == nil {
		return ErrClientIsNil
	}
	var endpoint string
	var headers http.Header
	var form url.Values
	if session := c.GetInstagramNativeSession(); session != nil && session.Authorization != "" {
		endpoint = instagramMobileAPIBase + "accounts/logout/"
		headers = c.instagramAccountManagerHeaders()
		form = url.Values{
			"device_id":                     {session.Device.AndroidDeviceID},
			"guid":                          {session.Device.DeviceID},
			"phone_id":                      {session.Device.PhoneID},
			"prevent_remove_device_from_wa": {"true"},
			"_uuid":                         {session.Device.DeviceID},
		}
	} else {
		endpoint = c.GetEndpoint("logout")
		headers = c.http.BuildHeaders(true, false)
		headers.Set("x-csrftoken", c.cookies.Get(cookies.IGCookieCSRFToken))
		headers.Set("x-requested-with", "XMLHttpRequest")
		headers.Set("Referer", c.GetEndpoint("base_url")+"/")
		form = url.Values{
			"one_tap_app_login": {"0"},
			"user_id":           {c.cookies.Get(cookies.IGCookieDSUserID)},
		}
		if c.configs.Jazoest != "" {
			form.Set("jazoest", c.configs.Jazoest)
		}
	}
	_, body, err := c.http.MakeRequestOnce(ctx, endpoint, http.MethodPost, headers, []byte(form.Encode()), types.FORM)
	if err != nil {
		return err
	}
	var resBody struct {
		Status string `json:"status"`
	}
	if err = json.Unmarshal(body, &resBody); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	} else if resBody.Status != "ok" {
		return fmt.Errorf("unexpected response status: %s", resBody.Status)
	}
	return nil
}

var ErrMediaNotFound = errors.New("instagram media not found")

func (c *Client) FetchMedia(ctx context.Context, mediaID, mediaShortcode string) (*responses.FetchMediaResponse, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if c.HasNativeSession() {
		return c.fetchNativeMedia(ctx, mediaID)
	}
	h := c.http.BuildHeaders(true, false)
	// IG web's PolarisInstajax doesn't send these on REST calls (x-mid only before cookie consent)
	for _, key := range []string{"x-fb-lsd", "x-mid", "dpr", "viewport-width"} {
		h.Del(key)
	}
	if h.Get("x-ig-www-claim") == "" {
		h.Set("x-ig-www-claim", "0")
	}
	if siteData := c.configs.BrowserConfigTable.PolarisSiteData; siteData.SendDeviceIDHeader && siteData.DeviceID != "" {
		h.Set("x-web-device-id", siteData.DeviceID)
	}
	h.Set("x-requested-with", "XMLHttpRequest")
	referer := c.GetEndpoint("base_url")
	if mediaShortcode != "" {
		referer = fmt.Sprintf("%s/p/%s/", referer, mediaShortcode)
	}
	h.Set("referer", referer)
	h.Set("sec-fetch-dest", "empty")
	h.Set("sec-fetch-mode", "cors")
	h.Set("sec-fetch-site", "same-origin")
	h.Set("X-Web-Session-ID", c.configs.WebSessionID)
	reqUrl := fmt.Sprintf(c.GetEndpoint("media_info"), mediaID)

	resp, respBody, err := c.http.MakeRequest(ctx, reqUrl, http.MethodGet, h, nil, types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return nil, fmt.Errorf("failed to fetch the media by id %s: %w", mediaID, wrapMediaNotFound(ctx, mediaID, resp, respBody, err))
	}

	var mediaInfo *responses.FetchMediaResponse
	err = json.Unmarshal(respBody, &mediaInfo)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal response bytes into *responses.FetchMediaResponse (statusCode=%d): %w", resp.StatusCode, err)
	}

	return mediaInfo, nil
}

func wrapMediaNotFound(ctx context.Context, mediaID string, resp *http.Response, body []byte, err error) error {
	if resp == nil || resp.StatusCode != http.StatusBadRequest {
		return err
	}
	httpclient.AddRedactedResponse(zerolog.Ctx(ctx).Warn().Str("media_id", mediaID), body).
		Msg("Media info request failed with HTTP 400")
	var errResp responses.FetchMediaResponse
	if json.Unmarshal(body, &errResp) == nil && errResp.Message == "Media not found or unavailable" {
		return fmt.Errorf("%w: %w", ErrMediaNotFound, err)
	}
	return err
}

func (c *Client) fetchNativeMedia(ctx context.Context, mediaID string) (*responses.FetchMediaResponse, error) {
	resp, body, err := c.makeNativeRequest(ctx, http.MethodGet, "media/"+url.PathEscape(mediaID)+"/info/", "", nil, types.NONE)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch the media by id %s: %w", mediaID, wrapMediaNotFound(ctx, mediaID, resp, body, err))
	}
	var mediaInfo responses.FetchMediaResponse
	if err = json.Unmarshal(body, &mediaInfo); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response bytes into *responses.FetchMediaResponse: %w", err)
	}
	return &mediaInfo, nil
}

func (c *Client) FetchReel(ctx context.Context, reelIDs []string, mediaID string) (*responses.ReelInfoResponse, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if c.HasNativeSession() {
		return c.fetchNativeReel(ctx, reelIDs)
	}
	h := c.http.BuildHeaders(true, false)
	h.Set("x-requested-with", "XMLHttpRequest")
	h.Set("referer", c.GetEndpoint("base_url"))
	h.Set("sec-fetch-dest", "empty")
	h.Set("sec-fetch-mode", "cors")
	h.Set("sec-fetch-site", "same-origin")
	h.Set("X-Web-Session-ID", c.configs.WebSessionID)
	h.Set("x-instagram-ajax", c.configs.BrowserConfigTable.InstagramWebPushInfo.RolloutHash)
	reelIDsJSON, err := json.Marshal(reelIDs)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	if mediaID != "" {
		form.Set("media_id", mediaID)
	}
	form.Set("reel_ids", string(reelIDsJSON))
	form.Set("fb_dtsg", c.configs.BrowserConfigTable.DTSGInitData.Token)
	form.Set("jazoest", c.configs.Jazoest)

	resp, respBody, err := c.http.MakeRequest(ctx, c.GetEndpoint("reels_media"), http.MethodPost, h, []byte(form.Encode()), types.FORM)
	if err != nil {
		c.checkResponseError(err)
		return nil, fmt.Errorf("failed to fetch reels by ids %v: %w", reelIDs, err)
	}

	var reelInfo *responses.ReelInfoResponse
	err = json.Unmarshal(respBody, &reelInfo)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal response bytes into *responses.ReelInfoResponse (statusCode=%d): %w", resp.StatusCode, err)
	}

	return reelInfo, nil
}

func (c *Client) fetchNativeReel(ctx context.Context, reelIDs []string) (*responses.ReelInfoResponse, error) {
	session := c.GetInstagramNativeSession()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	body, err := c.makeNativeSignedRequest(ctx, "feed/reels_media/", &reelsMediaPayload{
		nativeUserIDs: newNativeUserIDs(session),
		Reason:        "on_tap",
		ReelIDs:       reelIDs,
		Source:        "reel_direct",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch reels by ids %v: %w", reelIDs, err)
	}
	var reelInfo responses.ReelInfoResponse
	if err = json.Unmarshal(body, &reelInfo); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response bytes into *responses.ReelInfoResponse: %w", err)
	}
	return &reelInfo, nil
}

type reelsMediaPayload struct {
	nativeUserIDs
	Reason  string   `json:"reason"`
	ReelIDs []string `json:"reel_ids"`
	Source  string   `json:"source"`
}

func htmlTitle(body []byte) string {
	_, after, found := bytes.Cut(body, []byte("<title"))
	if !found {
		return ""
	}
	_, after, found = bytes.Cut(after, []byte(">"))
	if !found {
		return ""
	}
	title, _, _ := bytes.Cut(after, []byte("</title>"))
	return string(bytes.TrimSpace(title[:min(len(title), 200)]))
}
