package instameow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	flatbuffers "github.com/google/flatbuffers/go"
	"github.com/google/uuid"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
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
	return nativeStreamHeaders(session, base64.RawURLEncoding.EncodeToString(authorization), strconv.FormatInt(c.GetOwnFBID(), 10), "lightspeed", newStreamGroupTraceID(), session.DirectRegionHint), nil
}

const nativeStreamAnalyticsTags = `{"network_tags":{"product":"` + useragent.IGAndroidAppID + `","purpose":"none","retry_attempt":"0"},"application_tags":"distribgw"}`

func nativeStreamHeaders(session *types.InstagramNativeSession, authorization, userID, group, traceID, regionHint string) http.Header {
	headers := http.Header{
		"Authorization":               {authorization},
		"User-Agent":                  {useragent.IGAndroidUserAgent},
		"X-Dgw-Authtype":              {"6:0"},
		"X-Dgw-Uuid":                  {userID},
		"X-Dgw-Appid":                 {useragent.IGAndroidAppID},
		"X-Dgw-Appversion":            {useragent.IGAndroidAppVersion},
		"X-Dgw-Deviceid":              {session.Device.DeviceID},
		"X-Dgw-Fdid":                  {session.Device.PhoneID},
		"X-Dgw-Version":               {"9"},
		"X-Dgw-Streamgrouptraceid":    {traceID},
		"X-Dgw-Loggingid":             {traceID},
		"X-Dgw-App-Stream-Group":      {group},
		"X-Fb-Friendly-Name":          {"StreamGroup:establishStream"},
		"X-Fb-Http-Engine":            {"Tigon/MNS/TCP"},
		"X-Fb-Request-Analytics-Tags": {nativeStreamAnalyticsTags},
		"X-Fb-Client-Ip":              {"True"},
		"X-Fb-Server-Cluster":         {"True"},
	}
	if regionHint != "" {
		headers.Set("X-Dgw-Regionhint", regionHint)
	}
	return headers
}

func newStreamGroupTraceID() string {
	return fmt.Sprintf("%d%d%d", rand.Uint32(), rand.Uint32(), rand.Uint32())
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
		StreamTraceID:       newStreamGroupTraceID(),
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
	return marshalNativeStreamRequest(uint16(retryCount%65535+1), userID, dataTraceID, payload), params, nil
}

func marshalNativeStreamRequest(requestID uint16, userID int64, dataTraceID string, payload []byte) []byte {
	b := flatbuffers.NewBuilder(len(payload) + 64)
	body := b.CreateByteString(payload)
	traceID := b.CreateString(dataTraceID)
	lightspeed.RequestStart(b)
	lightspeed.RequestAddRequestId(b, requestID)
	lightspeed.RequestAddRequestType(b, 2)
	lightspeed.RequestAddPayload(b, body)
	lightspeed.RequestAddUserId(b, userID)
	lightspeed.RequestAddTransport(b, 3)
	lightspeed.RequestAddDataTraceId(b, traceID)
	b.Finish(lightspeed.RequestEnd(b))
	return b.FinishedBytes()
}
