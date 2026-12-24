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
	"bytes"
	"encoding/json"
	"fmt"

	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type DeltaEvent interface {
	isDeltaEvent()
}

func (*NewMessageEvent) isDeltaEvent()         {}
func (*AdminMessageEvent) isDeltaEvent()       {}
func (*CreateReactionEvent) isDeltaEvent()     {}
func (*DeleteReactionEvent) isDeltaEvent()     {}
func (*MarkReadEvent) isDeltaEvent()           {}
func (*MarkUnreadEvent) isDeltaEvent()         {}
func (*ReadReceiptEvent) isDeltaEvent()        {}
func (*EditMessageEvent) isDeltaEvent()        {}
func (*ReplaceMessageEvent) isDeltaEvent()     {}
func (*DeleteMessageEvent) isDeltaEvent()      {}
func (*FBDeleteMessageEvent) isDeltaEvent()    {}
func (*DeleteThreadEvent) isDeltaEvent()       {}
func (*UpdateThreadFolderEvent) isDeltaEvent() {}
func (*PinThreadEvent) isDeltaEvent()          {}
func (*PinMessageEvent) isDeltaEvent()         {}
func (*UpdateThreadNameEvent) isDeltaEvent()   {}
func (*UpdateThreadImageEvent) isDeltaEvent()  {}
func (*ParticipantLeaveEvent) isDeltaEvent()   {}
func (*ParticipantJoinEvent) isDeltaEvent()    {}
func (*AdminChangeEvent) isDeltaEvent()        {}
func (*MuteThreadEvent) isDeltaEvent()         {}
func (UnknownEvent) isDeltaEvent()             {}
func (IgnoredEvent) isDeltaEvent()             {}

type NewMessageEvent struct {
	ThreadReadStateEffect string   `json:"thread_read_state_effect"`
	Message               *Message `json:"message"`

	BumpThread *struct {
		ParentThreadKey types.StringOrInt `json:"parent_thread_key"`
	} `json:"bump_thread"`
	ThreadListsByFolder []struct {
		Folder struct {
			SystemFolder string `json:"system_folder"`
		} `json:"folder"`
	} `json:"thread_lists_by_folder"`

	Unrecognized map[string]any `json:",unknown"`
}

type AdminMessageEvent struct {
	SkipBumpThread bool     `json:"skip_bump_thread"`
	Message        *Message `json:"message"`

	Unrecognized map[string]any `json:",unknown"`
}

type CreateReactionEvent struct {
	MessageID string   `json:"message_id"`
	Reaction  Reaction `json:"reaction"`

	ReactedToMessageSenderFBID string `json:"reacted_to_message_sender_fbid"`

	Unrecognized map[string]any `json:",unknown"`
}

type DeleteReactionEvent struct {
	MessageID      string            `json:"message_id"`
	Reaction       Reaction          `json:"reaction"`
	ActorFBID      types.StringOrInt `json:"actor_fbid"`
	AttachmentFBID string            `json:"attachment_fbid"`

	Unrecognized map[string]any `json:",unknown"`
}

type MarkReadEvent struct {
	ReadTimestampMS jsontime.UnixMilliString `json:"read_timestamp_ms"`

	Unrecognized map[string]any `json:",unknown"`
}

type MarkUnreadEvent struct {
	MarkedAsUnread bool `json:"marked_as_unread"`

	Unrecognized map[string]any `json:",unknown"`
}

type ReadReceiptEvent struct {
	ReadReceipt ReadReceipt `json:"read_receipt"`

	Unrecognized map[string]any `json:",unknown"`
}

type EditMessageEvent struct {
	MessageID             string `json:"message_id"`
	TextBody              string `json:"text_body"`
	IGDSnippet            string `json:"igd_snippet"`
	SlideEditHistoryEntry struct {
		TimestampMS jsontime.UnixMilliString `json:"timestamp_ms"`
	} `json:"slide_edit_history_entry"`
	EditCount int `json:"-"`

	Unrecognized map[string]any `json:",unknown"`
}

type ReplaceMessageEvent struct {
	ReplacedMessageID string         `json:"replaced_message_id"`
	Message           *Message       `json:"message"`
	Unrecognized      map[string]any `json:",unknown"`
}

type DeleteMessageEvent struct {
	MessageID       string         `json:"message_id"`
	RecallMessageID string         `json:"recall_message_id"`
	Unrecognized    map[string]any `json:",unknown"`
}

type FBDeleteMessageEvent struct {
	MessageID    string         `json:"message_id"`
	Unrecognized map[string]any `json:",unknown"`
}

type DeleteThreadEvent struct {
	Unrecognized map[string]any `json:",unknown"`
}

type UpdateThreadNameEvent struct {
	Message    *Message `json:"message"`
	ThreadName string   `json:"thread_name"`

	Unrecognized map[string]any `json:",unknown"`
}

type UpdateThreadImageEvent struct {
	Message               *Message `json:"message"`
	IsCustomThreadPicture bool     `json:"is_custom_thread_picture"`
	ThreadImage           struct {
		URI string `json:"uri"`
	} `json:"thread_image"`
	ThreadImageWithFallback *struct {
		URI                  string            `json:"uri"`
		FallbackURI          string            `json:"fallback_uri"`
		ExpirationTimestampS types.StringOrInt `json:"expiration_timestamp_s"`
	} `json:"thread_image_with_fallback"`

	Unrecognized map[string]any `json:",unknown"`
}

type UpdateThreadFolderEvent struct {
	Folder        string `json:"folder"`
	IGInboxFolder string `json:"ig_inbox_folder"`

	Unrecognized map[string]any `json:",unknown"`
}

type PinThreadEvent struct {
	IsPinned bool `json:"is_pinned"`

	Unrecognized map[string]any `json:",unknown"`
}

type PinMessageEvent struct {
	PinnedMessages   []string `json:"pinned_messages"`
	UnpinnedMessages []string `json:"unpinned_messages"`

	Unrecognized map[string]any `json:",unknown"`
}

type ParticipantLeaveEvent struct {
	ActorFBID           int64                `json:"actor_fbid,string"`
	LeftParticipantFBID int64                `json:"left_participant_fbid,string"`
	ViewerFBID          int64                `json:"viewer_fbid,string"`
	Thread              AsThread[TinyThread] `json:"thread"`
	Message             *Message             `json:"message"`

	Unrecognized map[string]any `json:",unknown"`
}

type ParticipantJoinEvent struct {
	Message           *Message                         `json:"message"`
	Thread            AsThread[ParticipantsOnlyThread] `json:"thread"`
	AddedParticipants *struct {
		ParticipantList []struct {
			ContactID   types.StringOrInt `json:"contact_id"`
			Participant *struct {
				ID   types.StringOrInt `json:"id"`
				Name string            `json:"name"`
			} `json:"participant"`
		} `json:"participant_list"`
	} `json:"added_participants"`
}

type AdminChangeEvent struct {
	AdminIGIDs []string `json:"admin_igids"`

	Unrecognized map[string]any `json:",unknown"`
}

type MuteThreadEvent struct {
	IsMutedNow      bool               `json:"is_muted_now"`
	MuteUntilTimeMS *types.StringOrInt `json:"mute_until_time_ms"`

	Unrecognized map[string]any `json:",unknown"`
}

type UnknownEvent map[string]any

type IgnoredEvent map[string]any

type DeltaWrapper struct {
	Data struct {
		SlideDeltaProcessor         []*Delta `json:"slide_delta_processor"`
		MIRealtimeMessagingPayloads []*Delta `json:"mi_realtime_messaging_payloads"`
	} `json:"data"`
}

type Delta struct {
	TypeName   string            `json:"__typename"`
	UQSeqID    int64             `json:"uq_seq_id,string"`
	ThreadIGID string            `json:"thread_fbid"`
	ThreadKey  types.StringOrInt `json:"thread_key"`
	Data       DeltaEvent        `json:"-"`
	Raw        json.RawMessage   `json:"-"`

	IrisDeltaType string `json:"iris_delta_type"`
	ParseErr      error  `json:"-"`
}

const (
	NativeDeltaMarkThreadUnread = "deltaIGMarkThreadUnread"
	NativeDeltaThreadName       = "deltaThreadName"
	NativeDeltaThreadMute       = "deltaThreadMuteSettings"
	NativeDeltaNonPersisted     = "deltaNonPersistedPayload"
	NativeDeltaNoOp             = "deltaNoOp"
)

type NativePatchEvent struct {
	DeltaType      string
	PatchDeltaType string
	Event          string
	Ops            []PatchOp
}

type PatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

func (op *PatchOp) UnmarshalJSON(data []byte) error {
	type rawPatchOp PatchOp
	if err := json.Unmarshal(data, (*rawPatchOp)(op)); err != nil {
		return err
	}
	op.Value = unwrapJSONString(op.Value)
	return nil
}

func (*NativePatchEvent) isDeltaEvent() {}

func (evt *NativePatchEvent) AddsItem() bool {
	switch evt.PatchDeltaType {
	case "deltaNewMessage", "deltaNewRavenMessage", "deltaGenieMessage", "deltaAdminTextMessage",
		"deltaThreadName", "deltaParticipantsAddedToGroupThread", "deltaParticipantLeftGroupThread":
		return true
	default:
		return false
	}
}

func unwrapJSONString(data json.RawMessage) json.RawMessage {
	var str string
	if len(data) > 0 && data[0] == '"' && json.Unmarshal(data, &str) == nil {
		return json.RawMessage(str)
	}
	return data
}

func parseNativePatch(deltaType string, data []byte) (DeltaEvent, error) {
	var wrapper struct {
		LegacyRestPostProcessor json.RawMessage `json:"legacy_rest_post_processor"`
	}
	var patch struct {
		Event     string          `json:"event"`
		DeltaType string          `json:"delta_type"`
		Data      json.RawMessage `json:"data"`
	}
	evt := &NativePatchEvent{DeltaType: deltaType}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, err
	} else if raw := unwrapJSONString(wrapper.LegacyRestPostProcessor); len(raw) == 0 || string(raw) == "null" {
		return evt, nil
	} else if err = json.Unmarshal(raw, &patch); err != nil {
		return nil, err
	}
	evt.Event, evt.PatchDeltaType = patch.Event, patch.DeltaType
	if evt.Event != "patch" {
		return evt, nil
	} else if err := json.Unmarshal(patch.Data, &evt.Ops); err != nil {
		return nil, err
	}
	return evt, nil
}

type marshalableDelta Delta

func (d *Delta) UnmarshalJSON(data []byte) error {
	err := json.Unmarshal(data, (*marshalableDelta)(d))
	if err != nil {
		return fmt.Errorf("failed to parse delta: %w", err)
	}
	d.Raw = bytes.Clone(data)
	if d.IrisDeltaType != "" {
		if d.Data, err = parseNativePatch(d.IrisDeltaType, data); err != nil {
			d.Data = UnknownEvent{}
			d.ParseErr = fmt.Errorf("failed to parse native delta: %w", err)
		}
		return nil
	}
	switch d.TypeName {
	case "SlideUQPPCreateReaction", "FBCreateReactionMessagingPayload":
		d.Data = &CreateReactionEvent{}
	case "SlideUQPPDeleteReaction", "FBDeleteReactionMessagingPayload":
		d.Data = &DeleteReactionEvent{}
	case "SlideUQPPMarkRead", "FBMarkReadMessagingPayload":
		d.Data = &MarkReadEvent{}
	case "SlideUQPPIGMarkThreadUnread":
		d.Data = &MarkUnreadEvent{}
	case "SlideUQPPReadReceipt", "FBReadReceiptMessagingPayload":
		d.Data = &ReadReceiptEvent{}
	case "SlideUQPPNewMessage", "SlideUQPPNewRavenMessage", "SlideUQPPNewGenieMessage", "FBNewMessageMessagingPayload":
		d.Data = &NewMessageEvent{}
	case "FBReplaceMessageMessagingPayload":
		d.Data = &ReplaceMessageEvent{}
	case "SlideUQPPAdminTextMessage":
		d.Data = &AdminMessageEvent{}
	case "SlideUQPPEditMessage", "FBEditMessageMessagingPayload":
		d.Data = &EditMessageEvent{}
	case "SlideUQPPDeleteMessage", "FBRecallMessageMessagingPayload":
		d.Data = &DeleteMessageEvent{}
	case "FBMessageDeleteMessagingPayload":
		d.Data = &FBDeleteMessageEvent{}
	case "SlideUQPPDeleteThread":
		d.Data = &DeleteThreadEvent{}
	case "SlideUQPPUpdateThreadFolder":
		d.Data = &UpdateThreadFolderEvent{}
	case "SlideUQPPThreadName", "FBChangeThreadNameMessagingPayload":
		d.Data = &UpdateThreadNameEvent{}
	case "SlideUQPPThreadImage", "FBChangeThreadImageMessagingPayload":
		d.Data = &UpdateThreadImageEvent{}
	case "SlideUQPPParticipantLeftGroupThread", "FBParticipantLeftGroupThreadMessagingPayload":
		d.Data = &ParticipantLeaveEvent{}
	case "SlideUQPPParticipantsAddedToGroupThread", "FBParticipantsAddedToGroupThreadMessagingPayload":
		d.Data = &ParticipantJoinEvent{}
	case "SlideUQPPGenericMapAdminsKeyMutation":
		d.Data = &AdminChangeEvent{}
	case "SlideUQPPChangeMuteSettings", "FBChangeMuteSettingsMessagingPayload":
		d.Data = &MuteThreadEvent{}
	case "SlideUQPPPinnedThread":
		d.Data = &PinThreadEvent{}
	case "SlideUQPPPinUnpinMessage":
		d.Data = &PinMessageEvent{}
	default:
		var raw map[string]any
		err = json.Unmarshal(data, &raw)
		switch d.TypeName {
		case "SlideUQPPNotYetImplementedMutation", "SlideUQPPNoOpMutation",
			// These have no data, so they're ignored
			"SlideUQPPCreate1To1Thread", "SlideUQPPUserReachabilityStatus":
			d.Data = IgnoredEvent(raw)
		default:
			d.Data = UnknownEvent(raw)
		}
		return err
	}
	err = json.Unmarshal(data, d.Data)
	if err != nil {
		return fmt.Errorf("failed to parse delta data into %T: %w", d.Data, err)
	}
	return nil
}

func (d *Delta) MarshalJSON() ([]byte, error) {
	return d.Raw, nil
}
