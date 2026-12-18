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

package igconnector

import (
	"context"

	"maunium.net/go/mautrix/bridgev2/database"

	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// newestPostbackMessage returns the newest message that has stored postback or quick reply buttons.
func newestPostbackMessage(msgs []*database.Message) *database.Message {
	var newest *database.Message
	for _, msg := range msgs {
		meta, ok := msg.Metadata.(*metaid.MessageMetadata)
		if !ok || len(meta.TapButtons()) == 0 {
			continue
		}
		if newest == nil || msg.Timestamp.After(newest.Timestamp) {
			newest = msg
		}
	}
	return newest
}

// sendButtonTap activates a button. Postbacks go out as postbacks. Quick replies go out as the title.
// An empty clientContext makes the client generate one. Native sessions are not handled here.
func (ic *IGClient) sendButtonTap(ctx context.Context, threadID string, button *metaid.PostbackButton, clientContext string) (string, error) {
	if button.IsQuickReply() {
		return ic.Client.SendQuickReplyWithContext(ctx, threadID, button.Title, button.Payload, clientContext)
	}
	return ic.Client.SendPostbackWithContext(ctx, threadID, button.Title, button.Payload, clientContext)
}
