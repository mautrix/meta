package instameow

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" || session.DirectRegionHint != "" {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body, err := c.makeIGraphQLRequest(reqCtx, "IGRealtimeRegionHintQuery", "xdt_igd_msg_region", struct{}{})
	if err != nil {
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
		c.log.Debug().Msg("Region hint response didn't include a region")
		return
	}
	session = c.GetInstagramNativeSession()
	if session == nil {
		return
	}
	session.DirectRegionHint = resp.Data.Region.Region
	c.SetInstagramNativeSession(session)
	c.log.Debug().Str("region_hint", session.DirectRegionHint).Msg("Fetched region hint")
	if c.saveNativeSession != nil {
		if err = c.saveNativeSession(ctx, session); err != nil {
			c.log.Err(err).Msg("Failed to save region hint")
		}
	}
}

func (c *Client) nativeSocketHeaders() http.Header {
	session := c.mobileSession.Load()
	authorization, _ := json.Marshal(map[string]string{"authorization": session.Authorization})
	return nativeStreamHeaders(session, "OAuth "+base64.RawURLEncoding.EncodeToString(authorization), strconv.FormatInt(c.GetOwnFBID(), 10), "lightspeed")
}

func nativeStreamHeaders(session *types.InstagramNativeSession, authorization, userID, group string) http.Header {
	return http.Header{
		"Authorization":            {authorization},
		"User-Agent":               {useragent.IGAndroidUserAgent},
		"X-Dgw-Authtype":           {"6:0"},
		"X-Dgw-Uuid":               {userID},
		"X-Dgw-Regionhint":         {session.DirectRegionHint},
		"X-Dgw-Appid":              {useragent.IGAndroidAppID},
		"X-Dgw-Appversion":         {useragent.IGAndroidAppVersion},
		"X-Dgw-Deviceid":           {session.Device.DeviceID},
		"X-Dgw-Fdid":               {session.Device.PhoneID},
		"X-Dgw-Version":            {"8"},
		"X-Dgw-Osversion":          {useragent.IGAndroidOSVersion},
		"X-Dgw-Streamgrouptraceid": {uuid.NewString()},
		"X-Dgw-App-Stream-Group":   {group},
	}
}

func (c *Client) makeNativeStreamInitPayload(retryCount int, syncParameters, cursor []byte) ([]byte, error) {
	payload, err := json.Marshal(map[string]any{
		"database": "223", "epoch_id": methods.GenerateEpochID(), "format": "flatbuffer",
		"last_applied_cursor": string(cursor), "sync_params": string(syncParameters), "version": "-2",
	})
	if err != nil {
		return nil, err
	}
	userID := c.GetOwnFBID()
	if userID == 0 {
		return nil, ErrUserIDMissing
	}
	return marshalNativeStreamRequest(uint16(retryCount%65535+1), userID, payload), nil
}

func marshalNativeStreamRequest(requestID uint16, userID int64, payload []byte) []byte {
	b := flatbuffers.NewBuilder(len(payload) + 64)
	body := b.CreateByteString(payload)
	lightspeed.RequestStart(b)
	lightspeed.RequestAddRequestId(b, requestID)
	lightspeed.RequestAddRequestType(b, 2)
	lightspeed.RequestAddPayload(b, body)
	lightspeed.RequestAddUserId(b, userID)
	lightspeed.RequestAddTransport(b, 3)
	b.Finish(lightspeed.RequestEnd(b))
	return b.FinishedBytes()
}
