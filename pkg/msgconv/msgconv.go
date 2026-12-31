// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2024 Tulir Asokan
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

package msgconv

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/crypto/canonicaljson"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metadb"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

const ExtraSizeHeadroom = 1500

func EventSizeLimit(ctx context.Context, portal *bridgev2.Portal) int {
	if portal != nil && portal.Bridge != nil {
		if limiter, ok := portal.Bridge.Matrix.(bridgev2.MatrixConnectorWithEventSizeLimit); ok {
			return limiter.GetEventSizeLimit(ctx, portal.MXID)
		}
	}
	return 48000
}

func ExtraBudget(ctx context.Context, portal *bridgev2.Portal, content *event.MessageEventContent, extra map[string]any) int {
	return EventSizeLimit(ctx, portal) - ExtraSizeHeadroom - JSONSize(content) - JSONSize(extra)
}

func JSONSize(val any) int {
	if val == nil {
		return 0
	}
	data, err := canonicaljson.Marshal(val)
	if err != nil {
		data, err = json.Marshal(val)
		if err != nil {
			return 0
		}
	}
	return len(data)
}

func jsonRuneLen(r rune) int {
	switch r {
	case '"', '\\', '\b', '\f', '\n', '\r', '\t':
		return 2
	}
	if r < 0x20 {
		return 6
	}
	return utf8.RuneLen(r)
}

func JSONStringSize(s string) int {
	n := 2
	for _, r := range s {
		n += jsonRuneLen(r)
	}
	return n
}

func TruncateJSONString(s string, maxBytes int, isHTML bool) string {
	if maxBytes <= 2 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if JSONStringSize(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	suffix := ellipsis
	suffixLen := len(ellipsis)
	if maxBytes < 2+suffixLen {
		suffix = ""
		suffixLen = 0
	}
	limit := maxBytes - 2 - suffixLen
	used := 0
	cutoff := 0
	for i, r := range s {
		rl := jsonRuneLen(r)
		if used+rl > limit {
			break
		}
		used += rl
		cutoff = i + utf8.RuneLen(r)
	}
	out := s[:cutoff]
	if isHTML {
		lastTagEnd := strings.LastIndexByte(out, '>')
		if idx := strings.LastIndexByte(out, '<'); idx > lastTagEnd {
			out = out[:idx]
		} else if idx = strings.LastIndexByte(out, '&'); idx > lastTagEnd && idx > strings.LastIndexByte(out, ';') {
			out = out[:idx]
		}
	}
	return out + suffix
}

type MessageConverter struct {
	Bridge          *bridgev2.Bridge
	MaxFileSize     int64
	AsyncFiles      bool
	DisableViewOnce bool
	BridgeMode      types.Platform
	HTMLParser      *textfmt.MatrixHTMLParser
	DB              *metadb.MetaDB
	DirectMedia     bool
}

func New(br *bridgev2.Bridge, db *metadb.MetaDB) *MessageConverter {
	mc := &MessageConverter{
		Bridge:      br,
		MaxFileSize: 50 * 1024 * 1024,
		DB:          db,
		HTMLParser:  textfmt.NewMatrixParser(br),
	}
	return mc
}
