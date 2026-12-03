package socket

import (
	"encoding/json"
	"fmt"
	"time"

	"go.mau.fi/util/exerrors"

	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

type GetContactsTask struct {
	Limit int64 `json:"limit,omitempty"`
}

func (t *GetContactsTask) GetLabel() string {
	return TaskLabels["GetContactsTask"]
}

func (t *GetContactsTask) Create() (any, string) {
	queueName := exerrors.Must(json.Marshal([]string{"search_contacts", methods.GenerateTimestampString()}))
	return t, string(queueName)
}

type GetContactsFullTask struct {
	ContactID int64 `json:"contact_id"`
}

func (t *GetContactsFullTask) GetLabel() string {
	return TaskLabels["GetContactsFullTask"]
}

func (t *GetContactsFullTask) Create() (any, string) {
	queueName := "cpq_v2"
	return t, queueName
}

type AddMessengerContactTask struct {
	ContactID int64 `json:"contact_id"`
}

func (t *AddMessengerContactTask) GetLabel() string {
	return TaskLabels["AddMessengerContactTask"]
}

func (t *AddMessengerContactTask) Create() (any, string) {
	return t, "add_messenger_contact"
}

type SearchUserTask struct {
	Query                string             `json:"query"`
	SupportedTypes       []table.SearchType `json:"supported_types"`       // [1,3,4,2,6,7,8,9] on instagram, also 13 on messenger
	SessionID            any                `json:"session_id"`            // null
	SurfaceType          int64              `json:"surface_type"`          // 15
	SelectedParticipants []int64            `json:"selected_participants"` // null
	GroupID              *int64             `json:"group_id"`              // null
	CommunityID          *int64             `json:"community_id"`          // null
	QueryID              *int64             `json:"query_id"`              // null

	Secondary bool `json:"-"`
}

func (t *SearchUserTask) GetLabel() string {
	if t.Secondary {
		return TaskLabels["SearchUserSecondaryTask"]
	}
	return TaskLabels["SearchUserTask"]
}

func (t *SearchUserTask) Create() (any, string) {
	if t.Secondary {
		return t, "search_secondary"
	}
	return t, fmt.Sprintf(`["search_primary",%d]`, time.Now().UnixMilli())
}

type SetUserBlockStatusTask struct {
	BlockeeID            int64  `json:"blockee_id"`
	RequestID            string `json:"request_id"`
	IsMessengerNoteBlock bool   `json:"is_messenger_note_block"`
	UserBlockAction      int    `json:"user_block_action"`
}

func (t *SetUserBlockStatusTask) GetLabel() string      { return "334" }
func (t *SetUserBlockStatusTask) Create() (any, string) { return t, "native_sync_block" }
