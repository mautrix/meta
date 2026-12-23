// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Tulir Asokan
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

package dgw

import (
	"fmt"
	"math/rand/v2"
	"net/http"

	flatbuffers "github.com/google/flatbuffers/go"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
)

type NativeHeaders struct {
	Authorization  string
	AuthType       string
	UserID         string
	AppID          string
	AppVersion     string
	OSVersion      string
	UserAgent      string
	DeviceID       string
	FamilyDeviceID string
	MachineID      string
	StreamGroup    string
	TraceID        string
	RegionHint     string
}

func (h *NativeHeaders) Build() http.Header {
	headers := http.Header{
		"Authorization":               {h.Authorization},
		"User-Agent":                  {h.UserAgent},
		"X-Dgw-Authtype":              {h.AuthType},
		"X-Dgw-Uuid":                  {h.UserID},
		"X-Dgw-Appid":                 {h.AppID},
		"X-Dgw-Appversion":            {h.AppVersion},
		"X-Dgw-Deviceid":              {h.DeviceID},
		"X-Dgw-Fdid":                  {h.FamilyDeviceID},
		"X-Dgw-Version":               {"9"},
		"X-Dgw-Streamgrouptraceid":    {h.TraceID},
		"X-Dgw-Loggingid":             {h.TraceID},
		"X-Dgw-App-Stream-Group":      {h.StreamGroup},
		"X-Fb-Friendly-Name":          {"StreamGroup:establishStream"},
		"X-Fb-Http-Engine":            {"Tigon/MNS/TCP"},
		"X-Fb-Request-Analytics-Tags": {`{"network_tags":{"product":"` + h.AppID + `","purpose":"none","retry_attempt":"0"},"application_tags":"distribgw"}`},
		"X-Fb-Client-Ip":              {"True"},
		"X-Fb-Server-Cluster":         {"True"},
	}
	if h.OSVersion != "" {
		headers.Set("X-Dgw-Osversion", h.OSVersion)
	}
	if h.MachineID != "" {
		headers.Set("X-Dgw-Mid", h.MachineID)
	}
	if h.RegionHint != "" {
		headers.Set("X-Dgw-Regionhint", h.RegionHint)
	}
	return headers
}

func NewStreamGroupTraceID() string {
	return fmt.Sprintf("%d%d%d", rand.Uint32(), rand.Uint32(), rand.Uint32())
}

const (
	LightspeedRequestTypeSyncSnapshot uint16 = 1
	LightspeedRequestTypeSyncDelta    uint16 = 2
	LightspeedRequestTypeTask         uint16 = 3
	LightspeedRequestTypeStateless    uint16 = 4
)

func MarshalLightspeedRequest(requestID, requestType uint16, userID int64, dataTraceID string, payload []byte) []byte {
	return MarshalLightspeedTaskRequest(requestID, requestType, userID, dataTraceID, nil, payload)
}

func MarshalLightspeedTaskRequest(requestID, requestType uint16, userID int64, dataTraceID string, taskLabels []int64, payload []byte) []byte {
	b := flatbuffers.NewBuilder(len(payload) + 64 + len(taskLabels)*8)
	body := b.CreateByteString(payload)
	var traceID flatbuffers.UOffsetT
	if dataTraceID != "" {
		traceID = b.CreateString(dataTraceID)
	}
	var labelsVec flatbuffers.UOffsetT
	if len(taskLabels) > 0 {
		lightspeed.RequestStartTaskLabelsVector(b, len(taskLabels))
		for i := len(taskLabels) - 1; i >= 0; i-- {
			b.PrependInt64(taskLabels[i])
		}
		labelsVec = b.EndVector(len(taskLabels))
	}
	lightspeed.RequestStart(b)
	lightspeed.RequestAddRequestId(b, requestID)
	lightspeed.RequestAddRequestType(b, requestType)
	lightspeed.RequestAddPayload(b, body)
	lightspeed.RequestAddUserId(b, userID)
	lightspeed.RequestAddTransport(b, 3)
	if dataTraceID != "" {
		lightspeed.RequestAddDataTraceId(b, traceID)
	}
	if len(taskLabels) > 0 {
		lightspeed.RequestAddTaskLabels(b, labelsVec)
	}
	b.Finish(lightspeed.RequestEnd(b))
	return b.FinishedBytes()
}
