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

package slidetypes

import (
	"encoding/json"
	"strings"

	"go.mau.fi/util/jsontime"
)

type StreamControllerEvent struct {
	Event string    `json:"event"` // usually "patch"
	Data  []PatchOp `json:"data"`
}

type StreamControllerPayload struct {
	Data map[string]json.RawMessage `json:"data"`
}

func (p *StreamControllerPayload) RealtimeEvent() (StreamControllerEvent, bool, error) {
	raw, ok := p.Data["xdt_direct_realtime_event"]
	if !ok {
		for key, val := range p.Data {
			if strings.Contains(key, "xdt_direct_realtime_event") {
				raw = val
				ok = true
				break
			}
		}
	}
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return StreamControllerEvent{}, false, nil
	}
	var evt StreamControllerEvent
	if err := json.Unmarshal(raw, &evt); err != nil {
		return StreamControllerEvent{}, false, err
	}
	return evt, true, nil
}

type TypingNotification struct {
	ThreadID string `json:"-"` // This is parsed from the path above

	Timestamp      jsontime.UnixMicro `json:"timestamp"`
	SenderID       int64              `json:"sender_id"`
	TTL            int                `json:"ttl"`
	ActivityStatus int                `json:"activity_status"`
	Attribution    any                `json:"attribution"`
}
