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

package directtypes

import (
	"strconv"
	"strings"
)

type PatchTargetKind int

const (
	PatchTargetUnknown PatchTargetKind = iota
	PatchTargetThread
	PatchTargetThreadPermissions
	PatchTargetItem
	PatchTargetReaction
	PatchTargetSeen
	PatchTargetTyping
)

type PatchTarget struct {
	Kind     PatchTargetKind
	ThreadID string
	ItemID   string
	UserPK   int64
}

func ParsePatchPath(path string) (target PatchTarget) {
	if rest, ok := strings.CutPrefix(path, "/direct_v2/inbox/threads/"); ok {
		parts := strings.Split(rest, "/")
		switch {
		case len(parts) == 1 && parts[0] != "":
			target = PatchTarget{Kind: PatchTargetThread, ThreadID: parts[0]}
		case len(parts) == 2 && parts[0] != "" && (parts[1] == "input_mode" || parts[1] == "broadcast_chat_collaborators"):
			target = PatchTarget{Kind: PatchTargetThreadPermissions, ThreadID: parts[0]}
		}
		return
	}
	rest, ok := strings.CutPrefix(path, "/direct_v2/threads/")
	if !ok {
		return
	}
	parts := strings.Split(rest, "/")
	target.ThreadID = parts[0]
	switch {
	case len(parts) == 3 && parts[1] == "items":
		target.Kind, target.ItemID = PatchTargetItem, parts[2]
	case len(parts) >= 4 && parts[1] == "items" && parts[3] == "reactions":
		target.Kind, target.ItemID = PatchTargetReaction, parts[2]
		if len(parts) == 6 && parts[4] == "likes" {
			target.UserPK, _ = strconv.ParseInt(parts[5], 10, 64)
		}
	case len(parts) == 4 && parts[1] == "participants" && parts[3] == "has_seen":
		target.Kind = PatchTargetSeen
		target.UserPK, _ = strconv.ParseInt(parts[2], 10, 64)
	case len(parts) >= 3 && parts[1] == "activity_indicator_id" && parts[2] != "" &&
		target.ThreadID != "" && strings.Trim(target.ThreadID, "0123456789") == "":
		target.Kind = PatchTargetTyping
	}
	return
}
