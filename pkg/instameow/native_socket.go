package instameow

import (
	"encoding/base64"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"

	flatbuffers "github.com/google/flatbuffers/go"
	"github.com/google/uuid"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

func (c *Client) nativeSocketHeaders() http.Header {
	session := c.mobileSession.Load()
	if session == nil {
		return nil
	}
	authorization, _ := json.Marshal(map[string]string{"authorization": session.Authorization})
	return nativeStreamHeaders(session, base64.RawURLEncoding.EncodeToString(authorization), strconv.FormatInt(c.GetOwnFBID(), 10), "lightspeed")
}

const nativeStreamAnalyticsTags = `{"network_tags":{"product":"` + useragent.IGAndroidAppID + `","purpose":"none","retry_attempt":"0"},"application_tags":"distribgw"}`

func nativeStreamHeaders(session *types.InstagramNativeSession, authorization, userID, group string) http.Header {
	traceID := newStreamGroupTraceID(group)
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
	}
	if session.DirectRegionHint != "" && (group == "lightspeed" || group == "MqttBypass") {
		headers.Set("X-Dgw-Regionhint", session.DirectRegionHint)
	}
	return headers
}

func newStreamGroupTraceID(group string) string {
	if group == "MqttBypass" {
		return uuid.NewString()
	}
	return randomTraceID(3)
}

func randomTraceID(parts int) string {
	var buf strings.Builder
	for range parts {
		buf.WriteString(strconv.FormatUint(uint64(rand.Uint32()), 10))
	}
	return buf.String()
}

func nativeStreamParameters(traceID string) json.RawMessage {
	params, _ := json.Marshal(map[string]string{"x-dgw-streamtraceid": traceID})
	return params
}

func (c *Client) makeNativeStreamInitPayload(retryCount int, dataTraceID string, syncParameters, cursor []byte) ([]byte, error) {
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
	return marshalNativeStreamRequest(uint16(retryCount%65535+1), userID, dataTraceID, payload), nil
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
