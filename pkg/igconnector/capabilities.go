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
	"sync"
	"time"

	"go.mau.fi/util/ffmpeg"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

var metaGeneralCaps = &bridgev2.NetworkGeneralCapabilities{
	DisappearingMessages: true,
	AggressiveUpdateInfo: false,
	ImplicitReadReceipts: true,
	Provisioning: bridgev2.ProvisioningCapabilities{
		ImagePackImport: true,
		ResolveIdentifier: bridgev2.ResolveIdentifierCapabilities{
			CreateDM: true,
			Search:   true,
		},
		GroupCreation: map[string]bridgev2.GroupTypeCapabilities{
			"group": {
				TypeDescription: "a group",
				Participants:    bridgev2.GroupFieldCapability{Allowed: true, Required: true, MinLength: 2, MaxLength: 250},
			},
		},
	},
}

func (ic *IGConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return metaGeneralCaps
}

func (ic *IGConnector) GetBridgeInfoVersion() (info, caps int) {
	return 1, 26
}

const MaxTextLength = 1000
const MaxFileSize = 25 * 1000 * 1000

func supportedIfFFmpeg() event.CapabilitySupportLevel {
	if ffmpeg.Supported() {
		return event.CapLevelPartialSupport
	}
	return event.CapLevelRejected
}

func capID() string {
	base := "fi.mau.instagram.capabilities.2026_12_18"
	if ffmpeg.Supported() {
		return base + "+ffmpeg"
	}
	return base
}

var igViewLimitedTypes = []*event.BeeperViewLimitedMedia{{Type: "count", Count: 1}, {Type: "count", Count: 2}}
var igDisappearingCap = &event.DisappearingTimerCapability{
	Types: []event.DisappearingType{
		event.DisappearingTypeAfterReadByRecipient,
		event.DisappearingTypeAfterSend,
	},
	Timers: []jsontime.Milliseconds{
		jsontime.MS(24 * time.Hour),
		jsontime.MS(7 * 24 * time.Hour),
	},
}

var igCaps *event.RoomFeatures
var igCapsGroup *event.RoomFeatures
var igCapsSelf *event.RoomFeatures
var igCapsNative map[*event.RoomFeatures]*event.RoomFeatures
var initCapsOnce sync.Once

func initCaps() {
	igCaps = &event.RoomFeatures{
		ID: capID(),
		Formatting: event.FormattingFeatureMap{
			event.FmtUserLink:      event.CapLevelFullySupported,
			event.FmtCodeBlock:     event.CapLevelFullySupported,
			event.FmtInlineCode:    event.CapLevelFullySupported,
			event.FmtBold:          event.CapLevelFullySupported,
			event.FmtItalic:        event.CapLevelFullySupported,
			event.FmtStrikethrough: event.CapLevelFullySupported,
			event.FmtBlockquote:    event.CapLevelFullySupported,
		},
		File: event.FileFeatureMap{
			event.MsgImage: {
				MimeTypes: map[string]event.CapabilitySupportLevel{
					"image/jpeg": event.CapLevelFullySupported,
					"image/png":  event.CapLevelFullySupported,
					"image/gif":  event.CapLevelFullySupported,
					"image/webp": event.CapLevelFullySupported,
				},
				Caption: event.CapLevelDropped,
				MaxSize: MaxFileSize,
			},
			event.MsgVideo: {
				MimeTypes: map[string]event.CapabilitySupportLevel{
					"video/mp4":       event.CapLevelFullySupported,
					"video/quicktime": event.CapLevelFullySupported,
					"video/webm":      event.CapLevelFullySupported,
					"video/ogg":       event.CapLevelFullySupported,
				},
				Caption: event.CapLevelDropped,
				MaxSize: MaxFileSize,
			},
			event.MsgAudio: {
				MimeTypes: map[string]event.CapabilitySupportLevel{
					"audio/mpeg": event.CapLevelFullySupported,
					"audio/mp4":  event.CapLevelFullySupported,
					"audio/wav":  event.CapLevelFullySupported,
				},
				Caption: event.CapLevelDropped,
				MaxSize: MaxFileSize,
			},
			event.CapMsgGIF: {
				MimeTypes: map[string]event.CapabilitySupportLevel{
					"image/gif": event.CapLevelFullySupported,
				},
				Caption:   event.CapLevelDropped,
				MaxSize:   MaxFileSize,
				MaxWidth:  mediadl.MaxGIFDimension,
				MaxHeight: mediadl.MaxGIFDimension,
			},
			event.CapMsgSticker: {
				MimeTypes: map[string]event.CapabilitySupportLevel{
					"image/png":  event.CapLevelFullySupported,
					"image/webp": event.CapLevelFullySupported,
				},
				Caption: event.CapLevelDropped,
				MaxSize: MaxFileSize,
			},
			event.CapMsgVoice: {
				MimeTypes: map[string]event.CapabilitySupportLevel{
					"audio/mp4": event.CapLevelFullySupported,
					"audio/ogg": supportedIfFFmpeg(),
				},
				Caption: event.CapLevelDropped,
				MaxSize: MaxFileSize,
			},
		},
		MaxTextLength:       MaxTextLength,
		Reply:               event.CapLevelFullySupported,
		Edit:                event.CapLevelFullySupported,
		EditMaxCount:        5,
		EditMaxAge:          ptr.Ptr(jsontime.S(15 * time.Minute)),
		Delete:              event.CapLevelFullySupported,
		DeleteForMe:         false,
		Reaction:            event.CapLevelFullySupported,
		ReactionCount:       1,
		TypingNotifications: true,
		MessageRequest: &event.MessageRequestFeatures{
			AcceptWithButton: event.CapLevelFullySupported,
		},
		//LocationMessage: event.CapLevelPartialSupport,
		DeleteChat: true,
	}

	igCapsGroup = igCaps.Clone()
	igCapsGroup.ID += "+group"
	igCapsGroup.Formatting[event.FmtAtRoomMention] = event.CapLevelFullySupported
	igCapsGroup.State = event.StateFeatureMap{
		event.StateRoomName.Type:   {Level: event.CapLevelFullySupported},
		event.StateRoomAvatar.Type: {Level: event.CapLevelFullySupported},
	}
	igCapsGroup.MemberActions = map[event.MemberAction]event.CapabilitySupportLevel{
		event.MemberActionLeave:  event.CapLevelFullySupported,
		event.MemberActionInvite: event.CapLevelFullySupported,
		event.MemberActionKick:   event.CapLevelFullySupported,
	}

	igCapsSelf = igCaps.Clone()
	igCapsSelf.ID += "+self"

	igCaps.BlockUser = true

	igCapsNative = make(map[*event.RoomFeatures]*event.RoomFeatures, 3)
	for _, caps := range []*event.RoomFeatures{igCaps, igCapsGroup, igCapsSelf} {
		native := caps.Clone()
		native.ID += "+native"
		native.File[event.MsgImage].ViewLimitedTypes = igViewLimitedTypes
		native.File[event.MsgVideo].ViewLimitedTypes = igViewLimitedTypes
		native.File[event.MsgFile] = &event.FileFeatures{
			MimeTypes: map[string]event.CapabilitySupportLevel{"*/*": event.CapLevelFullySupported},
			Caption:   event.CapLevelDropped,
			MaxSize:   MaxFileSize,
		}
		if caps != igCapsSelf {
			if native.State == nil {
				native.State = event.StateFeatureMap{}
			}
			native.State[event.StateBeeperDisappearingTimer.Type] = &event.StateFeatures{Level: event.CapLevelFullySupported}
			native.DisappearingTimer = igDisappearingCap.Clone()
		}
		igCapsNative[caps] = native
	}
	nativeGroup := igCapsNative[igCapsGroup]
	nativeGroup.Poll = event.CapLevelPartialSupport
	nativeGroup.PollEnd = event.CapLevelUnsupported
	nativeGroup.PollHiddenVotes = event.CapLevelUnsupported
	nativeGroup.PollDuplicateOptions = event.CapLevelUnsupported
	nativeGroup.PollMultipleChoiceOnly = true
}

func (ic *IGClient) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	caps := igCapsGroup
	if portal.RoomType == database.RoomTypeDM {
		caps = igCaps
		if ic.IsThisUser(ctx, portal.OtherUserID) {
			caps = igCapsSelf
		}
	}
	if ic.Client.HasNativeSession() {
		return igCapsNative[caps]
	}
	return caps
}
