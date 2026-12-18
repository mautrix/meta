package metaid

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"

	"go.mau.fi/util/exerrors"
	"go.mau.fi/util/random"
	waTypes "go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/pushcrypto"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type MessageMetadata struct {
	FBThreadKey     int64  `json:"fb_thread_key,omitempty"`
	IGItemID        string `json:"ig_item_id,omitempty"`
	IGClientContext string `json:"ig_client_context,omitempty"`
	IGItemType      string `json:"ig_item_type,omitempty"`
	IGDisappearing  bool   `json:"ig_disappearing,omitzero"`
	ViewLimit       int    `json:"view_limit,omitzero"`
	EditTimestamp   int64  `json:"edit_timestamp,omitempty"`
	// Default direct media meta. Used for blob media, whatsapp media and old XMA media
	DirectMediaMeta json.RawMessage `json:"direct_media_meta,omitempty"`
	// New XMA direct media meta.
	XMADirectMediaMeta   json.RawMessage   `json:"xma_media_meta,omitempty"`
	LinkPreviewMediaMeta []json.RawMessage `json:"link_preview_media_meta,omitempty"`
	// Metadata for postponed fetching of XMA media.
	XMAFetchMeta *XMAFetchMeta `json:"xma_fetch_meta,omitempty"`
	XMAFetched   bool          `json:"xma_fetched,omitempty"`

	PollID        int64              `json:"poll_id,omitzero"`
	PollQuestion  string             `json:"poll_question,omitempty"`
	PollAnswers   []table.PollOption `json:"poll_answers,omitempty"`
	PollOptions   map[string]int64   `json:"poll_options,omitempty"`
	PollVotes     map[int64]PollVote `json:"poll_votes,omitempty"`
	PollFetched   bool               `json:"poll_fetched,omitzero"`
	PollUpdatedMS int64              `json:"poll_updated_ms,omitzero"`
	PollResponse  bool               `json:"poll_response,omitzero"`

	DecryptionFailed bool `json:"decryption_failed,omitempty"`
}

type PollVote struct {
	OptionIDs   []int64 `json:"option_ids"`
	TimestampMS int64   `json:"timestamp_ms"`
}

func (m *MessageMetadata) GetFBThreadKey(portalID networkid.PortalID) int64 {
	if m.FBThreadKey != 0 {
		return m.FBThreadKey
	}
	return ParseFBPortalID(portalID)
}

type XMAFetchMeta struct {
	TargetURL string `json:"target_url,omitempty"`
	TargetID  int64  `json:"target_id,omitempty"`
	IsStory   bool   `json:"is_story,omitempty"`
}

type GhostMetadata struct {
	Username string `json:"username,omitempty"`
	IGID     string `json:"igid,omitempty"`
}

type UserLoginMetadata struct {
	Platform               types.Platform                `json:"platform"`
	Cookies                *cookies.Cookies              `json:"cookies"`
	WADeviceID             uint16                        `json:"wa_device_id,omitempty"`
	PushKeys               *pushcrypto.PushKeys          `json:"push_keys,omitempty"`
	LoginUA                string                        `json:"login_ua,omitempty"`
	IGID                   string                        `json:"igid,omitempty"`
	NativeSession          *types.NativeSession          `json:"native_session,omitempty"`
	NativePushKeys         *pushcrypto.NativePushKeys    `json:"native_push_keys,omitempty"`
	NativePushToken        string                        `json:"native_push_token,omitempty"`
	InstagramNativeSession *types.InstagramNativeSession `json:"instagram_native_session,omitempty"`
	HistoryDevice          *securehistory.Device         `json:"history_device,omitempty"`
	HistorySkipped         bool                          `json:"history_skipped,omitempty"`
	NativeMailboxCursor    string                        `json:"native_mailbox_cursor,omitempty"`
	NativeMailboxSentinel  string                        `json:"native_mailbox_sentinel,omitempty"`

	// Thread backfill state
	BackfillCompleted     bool   `json:"backfill_completed,omitempty"`
	E2EEBackfillCompleted bool   `json:"e2ee_backfill_completed,omitempty"`
	ThreadBackfillCursor  string `json:"thread_backfill_cursor,omitempty"`
}

func (m *UserLoginMetadata) CopyFrom(other any) {
	updated := *other.(*UserLoginMetadata)
	if m.Platform.IsMessenger() && updated.Platform.IsMessenger() {
		if m.HistoryDevice != nil {
			updated.HistoryDevice = m.HistoryDevice
		}
		updated.HistorySkipped = m.HistorySkipped
	}
	*m = updated
}

func (m *UserLoginMetadata) GeneratePushKeys() {
	privateKey := exerrors.Must(ecdh.P256().GenerateKey(rand.Reader))
	m.PushKeys = &pushcrypto.PushKeys{
		P256DH:  privateKey.Public().(*ecdh.PublicKey).Bytes(),
		Auth:    random.Bytes(16),
		Private: privateKey.Bytes(),
	}
}

type PortalMetadata struct {
	ThreadType     table.ThreadType `json:"thread_type"`
	WhatsAppServer string           `json:"whatsapp_server,omitempty"`

	// FBThreadKey is the original Facebook thread key for hybrid threads. The portal is keyed by the
	// WhatsApp thread JID (the result of MapWhatsAppThreadKey), but some tasks (e.g. accepting a
	// message request or deleting the legacy thread) need the original Facebook key instead.
	FBThreadKey int64 `json:"fb_thread_key,omitempty"`

	IGID         string                 `json:"igid,omitempty"`
	IGThreadID   string                 `json:"ig_thread_id,omitempty"`
	IGDMSettings *slidetypes.DMSettings `json:"ig_dm_settings,omitempty"`

	EphemeralSettingTimestamp int64 `json:"ephemeral_setting_timestamp,omitempty"`
	CheckedActivityTS         int64 `json:"checked_activity_ts,omitempty"`

	CommunitySyncStale bool `json:"community_sync_stale,omitempty"`
}

func (meta *PortalMetadata) JID(id networkid.PortalID) waTypes.JID {
	jid := ParseWAPortalID(id, meta.WhatsAppServer)
	if jid.Server == "" {
		switch meta.ThreadType {
		case table.ENCRYPTED_OVER_WA_GROUP:
			jid.Server = waTypes.GroupServer
		//case table.ENCRYPTED_OVER_WA_ONE_TO_ONE:
		//	jid.Server = waTypes.DefaultUserServer
		default:
			jid.Server = waTypes.MessengerServer
		}
	}
	return jid
}
