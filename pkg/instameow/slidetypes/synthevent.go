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
	"time"
)

type ClientEvent interface {
	isClientEvent()
}

func (*ResnapshotRequired) isClientEvent()      {}
func (*Connected) isClientEvent()               {}
func (*Disconnected) isClientEvent()            {}
func (*AuthError) isClientEvent()               {}
func (*SeqIDUpdate) isClientEvent()             {}
func (*ReconnectionStateUpdate) isClientEvent() {}
func (*CookiesUpdated) isClientEvent()          {}
func (*Delta) isClientEvent()                   {}
func (*TypingNotification) isClientEvent()      {}

type ResnapshotRequired struct{}

type Connected struct {
	SubscribedSeqID int64
	LatestSeqID     int64
}

type Disconnected struct {
	Error        error
	FailureCount int
}

type AuthError struct {
	Error error
}

type SeqIDUpdate struct {
	SeqID     int64
	Timestamp time.Time
}

type ReconnectionStateUpdate struct {
	State json.RawMessage
}

type CookiesUpdated struct{}
