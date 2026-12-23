package httpclient

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/go-querystring/query"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/random"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

type RUploadMedia struct {
	Filename  string
	MimeType  string
	MediaData []byte

	IsVoiceClip bool
	DurationMS  int
}

func ruploadNamespace(mimeType string) string {
	switch {
	case mimeType == "image/gif":
		return "messenger_gif"
	case strings.HasPrefix(mimeType, "image/"):
		return "messenger_image"
	case strings.HasPrefix(mimeType, "video/"):
		return "messenger_video"
	case strings.HasPrefix(mimeType, "audio/"):
		return "messenger_audio"
	default:
		return "messenger_file"
	}
}

func (c *HTTPClient) SendRUploadRequest(ctx context.Context, session *types.NativeSession, media *RUploadMedia) (int64, error) {
	if c == nil {
		return 0, fmt.Errorf("client is nil")
	} else if session == nil || session.AccessToken == "" {
		return 0, fmt.Errorf("no native session")
	}
	namespace := ruploadNamespace(media.MimeType)
	entityName := fmt.Sprintf("%s-0-%d", hex.EncodeToString(random.Bytes(16)), len(media.MediaData))

	h := http.Header{}
	h.Set("authorization", "OAuth "+session.AccessToken)
	switch session.AppID {
	case useragent.MessengerLiteIOSAppID:
		h.Set("user-agent", useragent.MessengerLiteIOSUserAgent)
		h.Set("x-fb-http-engine", "Tigon/MNS/TCP")
		h.Set("x-fb-device-id", strings.ToUpper(session.DeviceID.String()))
		h.Set("x-fb-family-device-id", strings.ToUpper(session.FamilyDeviceID.String()))
	case useragent.MessengerLiteAndroidAppID:
		h.Set("user-agent", useragent.MessengerLiteAndroidUserAgent)
		h.Set("x-fb-http-engine", "Tigon/Liger")
	default:
		return 0, fmt.Errorf("unsupported native session app %s", session.AppID)
	}
	h.Set("x-fb-friendly-name", "post_resumable_upload_session")
	h.Set("x-fb-client-ip", "True")
	h.Set("x-fb-server-cluster", "True")
	h.Set("accept-language", "en-US")
	h.Set("offset", "0")
	h.Set("x-entity-length", strconv.Itoa(len(media.MediaData)))
	h.Set("x-entity-name", url.QueryEscape(cmp.Or(media.Filename, entityName)))
	h.Set("x-entity-type", media.MimeType)
	h.Set("attempt_id", strconv.FormatUint(binary.BigEndian.Uint64(random.Bytes(8))>>1, 10))
	switch namespace {
	case "messenger_image", "messenger_gif":
		h.Set("image_type", "FILE_ATTACHMENT")
	case "messenger_video":
		h.Set("video_type", "FILE_ATTACHMENT")
	case "messenger_file":
		h.Set("file_type", "FILE_ATTACHMENT")
	case "messenger_audio":
		if media.IsVoiceClip {
			h.Set("audio_type", "VOICE_MESSAGE")
			h.Set("duration", strconv.Itoa(media.DurationMS))
		}
	}

	reqURL := fmt.Sprintf("https://rupload.facebook.com/%s/%s", namespace, entityName)
	getClient := c.uploadClient
	if session.AppID == useragent.MessengerLiteAndroidAppID {
		getClient = c.nativeUploadClient
	}
	_, body, err := c.makeRequest(ctx, getClient, reqURL, http.MethodPost, h, media.MediaData, "application/octet-stream", func(e *zerolog.Event) *zerolog.Event {
		return e.Str("rupload_namespace", namespace)
	})
	return parseRUploadResponse(body, err)
}

func (c *HTTPClient) SendInstagramRUploadRequest(ctx context.Context, media *MercuryUploadMedia) (int64, error) {
	if c == nil {
		return 0, fmt.Errorf("client is nil")
	}
	namespace := ruploadNamespace(media.MimeType)
	sessionID := uuid.NewString()
	queryValues, err := query.Values(c.NewHTTPQuery())
	if err != nil {
		return 0, fmt.Errorf("failed to convert HttpQuery into query.Values for rupload: %w", err)
	}

	h := c.BuildHeaders(true, false)
	for _, sameOriginHeader := range []string{"x-csrftoken", "x-mid", "x-ig-www-claim", "x-ig-app-id", "x-fb-lsd", "x-asbd-id"} {
		h.Del(sameOriginHeader)
	}
	h.Set("origin", c.parent.GetEndpoint("base_url"))
	h.Set("referer", c.parent.GetEndpoint("base_url")+"/")
	h.Set("priority", "u=1, i")
	h.Set("sec-fetch-dest", "empty")
	h.Set("sec-fetch-mode", "cors")
	h.Set("sec-fetch-site", "same-site")
	h.Set("x-ig-d", "www")
	h.Set("ig-u-ds-user-id", c.parent.GetCookies().Get(cookies.IGCookieDSUserID))
	h.Set("offset", "0")
	h.Set("x-entity-length", strconv.Itoa(len(media.MediaData)))
	h.Set("x-entity-name", url.PathEscape(cmp.Or(media.Filename, sessionID)))
	h.Set("x-entity-type", media.MimeType)
	switch namespace {
	case "messenger_image", "messenger_gif":
		h.Set("image_type", "FILE_ATTACHMENT")
	case "messenger_video":
		h.Set("video_type", "FILE_ATTACHMENT")
	case "messenger_audio":
		if media.IsVoiceClip {
			h.Set("audio_type", "fb_voice_message")
			if media.WaveformData != nil {
				waveform, err := json.Marshal(map[string]any{
					"amplitudes":    media.WaveformData.Amplitudes,
					"sampling_freq": media.WaveformData.SamplingFrequency,
				})
				if err != nil {
					return 0, fmt.Errorf("failed to marshal waveform: %w", err)
				}
				h.Set("waveform_data", string(waveform))
			}
		} else {
			h.Set("audio_type", "FILE_ATTACHMENT")
		}
	case "messenger_file":
		h.Set("file_type", "FILE_ATTACHMENT")
	}

	reqURL := fmt.Sprintf("%s%s/%s?%s", c.parent.GetEndpoint("rupload"), namespace, sessionID, queryValues.Encode())
	_, body, err := c.makeRequestOnce(ctx, c.uploadClient(), reqURL, http.MethodPost, h, media.MediaData, types.NONE)
	return parseRUploadResponse(body, err)
}

func (c *HTTPClient) SendInstagramAppRUploadRequest(ctx context.Context, reqURL string, h http.Header, data []byte) (*http.Response, int64, error) {
	resp, body, err := c.makeRequestOnce(ctx, c.uploadClient(), reqURL, http.MethodPost, h, data, types.NONE)
	mediaID, err := parseRUploadResponse(body, err)
	return resp, mediaID, err
}

func parseRUploadResponse(body []byte, err error) (int64, error) {
	if err != nil {
		var errResp struct {
			DebugInfo struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"debug_info"`
		}
		if json.Unmarshal(body, &errResp) == nil && errResp.DebugInfo.Message != "" {
			return 0, fmt.Errorf("failed to send rupload request: %w (%s: %s)", err, errResp.DebugInfo.Type, errResp.DebugInfo.Message)
		}
		return 0, fmt.Errorf("failed to send rupload request: %w", err)
	}
	var resp struct {
		MediaID json.Number `json:"media_id"`
	}
	if err = json.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("failed to parse rupload response: %w", err)
	}
	mediaID, err := resp.MediaID.Int64()
	if err != nil || mediaID == 0 {
		return 0, fmt.Errorf("no media ID in rupload response")
	}
	return mediaID, nil
}
