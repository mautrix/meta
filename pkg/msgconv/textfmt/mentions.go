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

package textfmt

import (
	"context"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/rs/zerolog"
	"go.mau.fi/util/random"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
)

type UTF16String []uint16

func NewUTF16String(s string) UTF16String {
	return utf16.Encode([]rune(s))
}

func (u UTF16String) String() string {
	return string(utf16.Decode(u))
}

type wrappedMention struct {
	socket.Mention
	Placeholder string
	OrigText    string
}

func parseMetaMentions(ctx context.Context, text string, mentions []socket.Mention) (string, []*wrappedMention) {
	if len(mentions) == 0 {
		return text, nil
	}
	utf16Text := NewUTF16String(text)
	outList := make([]*wrappedMention, 0, len(mentions))
	prevEnd := 0
	var output strings.Builder
	var droppedSameOffset int
	keptTypes := make(map[socket.MentionType]int)
	droppedTypes := make(map[socket.MentionType]int)
	for _, mention := range mentions {
		if mention.Offset < prevEnd {
			droppedTypes[mention.Type]++
			if len(outList) > 0 && mention.Offset == outList[len(outList)-1].Offset {
				droppedSameOffset++
			}
			continue
		} else if mention.Offset >= len(utf16Text) || mention.Length < 0 {
			zerolog.Ctx(ctx).Warn().Msg("Ignoring mention outside of message")
			continue
		}
		end := len(utf16Text)
		if mention.Length < end-mention.Offset {
			end = mention.Offset + mention.Length
		}
		placeholder := random.String(10)
		output.WriteString(utf16Text[prevEnd:mention.Offset].String())
		output.WriteString(placeholder)
		outList = append(outList, &wrappedMention{
			Mention:     mention,
			Placeholder: placeholder,
			OrigText:    utf16Text[mention.Offset:end].String(),
		})
		prevEnd = end
		keptTypes[mention.Type]++
	}
	if len(droppedTypes) > 0 {
		zerolog.Ctx(ctx).Warn().
			Int("mention_count", len(mentions)).
			Int("dropped_same_offset", droppedSameOffset).
			Bool("sorted", sort.IsSorted(socket.Mentions(mentions))).
			Any("kept_types", keptTypes).
			Any("dropped_types", droppedTypes).
			Msg("Ignoring overlapping mentions in message")
	}
	output.WriteString(utf16Text[prevEnd:].String())
	return output.String(), outList
}
