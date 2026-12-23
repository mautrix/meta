package instameow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

func (c *Client) ensureRegionHint(ctx context.Context) {
	session := c.mobileSession.Load()
	if session == nil || session.Authorization == "" || session.DirectRegionHint != "" || !c.regionHintFetched.CompareAndSwap(false, true) {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body, err := c.makeIGraphQLRequest(reqCtx, "IGRealtimeRegionHintQuery", "xdt_igd_msg_region", struct{}{})
	if err != nil {
		if ctx.Err() != nil {
			c.regionHintFetched.Store(false)
			return
		}
		c.log.Warn().Err(err).Msg("Failed to fetch region hint")
		return
	}
	var resp struct {
		Data struct {
			Region struct {
				Region string `json:"region"`
			} `json:"xdt_igd_msg_region"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err = json.Unmarshal(body, &resp); err != nil {
		c.log.Warn().Err(err).Msg("Failed to parse region hint response")
		return
	} else if len(resp.Errors) > 0 {
		c.log.Warn().Str("error", resp.Errors[0].Message).Msg("Region hint query returned an error")
		return
	} else if resp.Data.Region.Region == "" {
		c.log.Warn().Str("response", string(body[:min(len(body), 512)])).Msg("Region hint response didn't include a region")
		return
	}
	c.nativeSessionLock.Lock()
	defer c.nativeSessionLock.Unlock()
	if ctx.Err() != nil {
		c.regionHintFetched.Store(false)
		return
	}
	updated := c.GetInstagramNativeSession()
	if updated == nil || updated.UserID != session.UserID {
		return
	}
	updated.DirectRegionHint = resp.Data.Region.Region
	c.SetInstagramNativeSession(updated)
	c.log.Debug().Str("region_hint", updated.DirectRegionHint).Msg("Fetched region hint")
	if c.saveNativeSession != nil {
		if err = c.saveNativeSession(ctx, updated); err != nil {
			c.log.Err(err).Msg("Failed to save region hint")
		}
	}
}

func (c *Client) nativeSocketHeaders() (http.Header, error) {
	session := c.mobileSession.Load()
	if session == nil {
		return nil, ErrNativeSessionMissing
	}
	authorization, _ := json.Marshal(map[string]string{"authorization": session.Authorization})
	return nativeStreamHeaders(session, base64.RawURLEncoding.EncodeToString(authorization), strconv.FormatInt(c.GetOwnFBID(), 10), "lightspeed", dgw.NewStreamGroupTraceID(), session.DirectRegionHint), nil
}

func nativeStreamHeaders(session *types.InstagramNativeSession, authorization, userID, group, traceID, regionHint string) http.Header {
	return (&dgw.NativeHeaders{
		Authorization:  authorization,
		AuthType:       "6:0",
		UserID:         userID,
		AppID:          useragent.IGAndroidAppID,
		AppVersion:     useragent.IGAndroidAppVersion,
		UserAgent:      useragent.IGAndroidUserAgent,
		DeviceID:       session.Device.DeviceID,
		FamilyDeviceID: session.Device.PhoneID,
		StreamGroup:    group,
		TraceID:        traceID,
		RegionHint:     regionHint,
	}).Build()
}

type mqttBypassStreamParameters struct {
	LoggingID           string `json:"x-dgw-loggingid"`
	StreamTraceID       string `json:"x-dgw-streamtraceid"`
	IsSampledForTracing string `json:"x-dgw-issampledfortracing"`
	MetadataTags        string `json:"x-dgw-app-x-dgw-metadatatags"`
}

func newMQTTBypassStreamParameters() (json.RawMessage, error) {
	return json.Marshal(&mqttBypassStreamParameters{
		LoggingID:           uuid.NewString(),
		StreamTraceID:       dgw.NewStreamGroupTraceID(),
		IsSampledForTracing: "0",
		MetadataTags:        "MqttBypass,No-RSClient",
	})
}

func (c *Client) makeNativeStreamInitPayload(retryCount int, syncParameters, cursor []byte) ([]byte, json.RawMessage, error) {
	payload, err := json.Marshal(map[string]any{
		"database": "223", "epoch_id": methods.GenerateEpochID(), "format": "flatbuffer",
		"last_applied_cursor": string(cursor), "sync_params": string(syncParameters), "version": "-2",
	})
	if err != nil {
		return nil, nil, err
	}
	userID := c.GetOwnFBID()
	if userID == 0 {
		return nil, nil, ErrUserIDMissing
	}
	dataTraceID := strconv.FormatUint(uint64(rand.Uint32()), 10)
	params, err := json.Marshal(map[string]string{
		"x-dgw-streamtraceid": dataTraceID + "_" + strconv.FormatInt(time.Now().UnixMilli(), 10),
	})
	if err != nil {
		return nil, nil, err
	}
	return dgw.MarshalLightspeedRequest(uint16(retryCount%65535+1), dgw.LightspeedRequestTypeSyncDelta, userID, dataTraceID, payload), params, nil
}
