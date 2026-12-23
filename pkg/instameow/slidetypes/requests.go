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
	"go.mau.fi/util/jsontime"
)

type SensitiveString struct {
	Value string `json:"sensitive_string_value"`
}

type SendTextRequest struct {
	IGThreadIGID              *string         `json:"ig_thread_igid"`
	OfflineThreadingID        string          `json:"offline_threading_id"`
	RecipientIGIDs            []string        `json:"recipient_igids"`
	RepliedToClientContext    *string         `json:"replied_to_client_context"`
	RepliedToItemID           *string         `json:"replied_to_item_id"`
	ReplyToMessageID          *string         `json:"reply_to_message_id"`
	Sampled                   any             `json:"sampled"`
	Text                      SensitiveString `json:"text"`
	Mentions                  []InputMention  `json:"mentions"`
	MentionedUserIDs          []string        `json:"mentioned_user_ids"`
	Commands                  []InputCommand  `json:"commands"`
	ForwardedFromThreadID     *string         `json:"forwarded_from_thread_id"` // Note: this is the long thread ID
	IsForwardedFromOwnMessage *bool           `json:"is_forwarded_from_own_message"`
	SendAttribution           *string         `json:"send_attribution"`
}

type SendMediaRequest struct {
	AttachmentFBID            string  `json:"attachment_fbid"`
	ThreadID                  string  `json:"thread_id"`
	OfflineThreadingID        string  `json:"offline_threading_id"`
	ReplyToMessageID          *string `json:"reply_to_message_id"`
	ForwardedFromThreadID     *string `json:"forwarded_from_thread_id"`
	IsForwardedFromOwnMessage *bool   `json:"is_forwarded_from_own_message"`
}

type EditMessageRequest struct {
	ThreadID           string          `json:"thread_id"`
	TargetItemID       string          `json:"target_item_id"`
	Body               SensitiveString `json:"body"`
	OfflineThreadingID string          `json:"offline_threading_id"`
	TargetMessageID    string          `json:"target_message_id"`
}

type UnsendMessageRequest struct {
	MessageID string   `json:"message_id"`
	SendData  SendData `json:"send_data"`
}

type MarkReadRequest struct {
	Metadata MarkReadMetadata `json:"metadata"`
	Data     MarkReadData     `json:"data"`
}

type MarkReadData struct {
	MessageID string `json:"message_id"`
	// Only present for the initial non-validation request (usually an empty string)
	ItemID *string `json:"item_id,omitempty"`
	// Only present for the validation request
	MessageTimestampMS jsontime.UnixMilliString `json:"message_timestamp_ms,omitzero"`
}

type DeleteThreadRequest struct {
	ThreadID   string `json:"thread_fbid"`
	MarkAsSpam bool   `json:"should_move_future_requests_to_spam"`
}

type LeaveThreadRequest struct {
	ThreadID string `json:"thread_fbid"`
}

type RemoveMemberRequest struct {
	ThreadID string `json:"thread_fbid"`
	UserIGID string `json:"user_igid"`
}

type AddMembersRequest struct {
	ThreadID                   string   `json:"thread_fbid"`
	UserIGIDs                  []string `json:"user_igids"`
	PinnedThreadsRenderEnabled bool     `json:"__relay_internal__pv__IGDPinnedThreadsRenderEnabledGKrelayprovider"`
	MaxUnreadMessagesCount     int      `json:"__relay_internal__pv__IGDMaxUnreadMessagesCountrelayprovider"`
	ThreadListActionsEnabled   bool     `json:"__relay_internal__pv__IGDThreadListActionsEnabledGKrelayprovider"`
}

func MakeAddMembersRequest(threadID string, userIGIDs ...string) *AddMembersRequest {
	return &AddMembersRequest{
		ThreadID:                   threadID,
		UserIGIDs:                  userIGIDs,
		PinnedThreadsRenderEnabled: true,
		MaxUnreadMessagesCount:     5,
		ThreadListActionsEnabled:   true,
	}
}

type ModifyAdminsRequest struct {
	ThreadID  string   `json:"thread_fbid"`
	UserIGIDs []string `json:"user_igids"`
}

type AcceptMessageRequestRequest struct {
	ThreadID           string  `json:"thread_fbid"`
	IGInboxFolder      *string `json:"ig_inbox_folder"`
	OfflineThreadingID string  `json:"offline_threading_id"`
}

type MuteThreadRequest struct {
	ThreadID           string `json:"thread_fbid"`
	MuteSeconds        int    `json:"mute_seconds"` // -1 for infinite, 0 to unmute
	OfflineThreadingID string `json:"offline_threading_id"`
}

type PinThreadRequest struct {
	ThreadID string `json:"thread_fbid"`
	Pin      bool   `json:"pin"`
}

type PinMessageRequest struct {
	ThreadID               string `json:"thread_fbid"`
	MessageID              string `json:"message_id"`
	ShouldReplaceOldestPin *bool  `json:"should_replace_oldest_pin,omitempty"`
}

type CreateReactionRequest struct {
	Input ReactionInput `json:"input"`
}

type ReactionStatus string

const (
	ReactionStatusCreated ReactionStatus = "created"
	ReactionStatusDeleted ReactionStatus = "deleted"
)

type ReactionInput struct {
	Emoji          string         `json:"emoji"`
	ItemID         string         `json:"item_id"`
	MessageID      string         `json:"message_id"`
	ReactionStatus ReactionStatus `json:"reaction_status"`
	ThreadID       string         `json:"thread_id"`
}

type GetThreadInfoRequest struct {
	MinUQSeqID *int64 `json:"min_uq_seq_id"`
	ThreadFBID string `json:"thread_fbid"`

	EnableOffMsysChatThemesQE      bool `json:"__relay_internal__pv__IGDEnableOffMsysChatThemesQErelayprovider"`
	InitialMessagePageCount        int  `json:"__relay_internal__pv__IGDInitialMessagePageCountrelayprovider"`
	PolarisAIGMAccountLabelEnabled bool `json:"__relay_internal__pv__PolarisAIGMAccountLabelEnabledrelayprovider"`
}

func MakeGetThreadInfoRequest(threadID string) *GetThreadInfoRequest {
	return &GetThreadInfoRequest{
		MinUQSeqID:                     nil,
		ThreadFBID:                     threadID,
		EnableOffMsysChatThemesQE:      false,
		InitialMessagePageCount:        20,
		PolarisAIGMAccountLabelEnabled: false,
	}
}

type PaginateMessagesRequest struct {
	AfterCursor             *string `json:"after"`
	BeforeCursor            *string `json:"before"`
	FirstN                  int     `json:"first"`
	LastN                   *int    `json:"last"`
	NewerThanMessageID      *string `json:"newer_than_message_id"`
	OlderThanMessageID      *string `json:"older_than_message_id"`
	ThreadID                string  `json:"id"`
	InitialMessagePageCount int     `json:"__relay_internal__pv__IGDInitialMessagePageCountrelayprovider"`
}

type GetMailboxRequest struct {
	DeviceIDForIrisSubscription    string `json:"device_id_for_iris_subscription"`
	IsProfessionalAccountGK        bool   `json:"__relay_internal__pv__IGDIsProfessionalAccountGKrelayprovider"`
	PinnedThreadsRenderEnabledGK   bool   `json:"__relay_internal__pv__IGDPinnedThreadsRenderEnabledGKrelayprovider"`
	MaxUnreadMessagesCount         int    `json:"__relay_internal__pv__IGDMaxUnreadMessagesCountrelayprovider"`
	PolarisAIGMAccountLabelEnabled bool   `json:"__relay_internal__pv__PolarisAIGMAccountLabelEnabledrelayprovider"`
	ThreadListActionsEnabledGK     bool   `json:"__relay_internal__pv__IGDThreadListActionsEnabledGKrelayprovider"`
}

func MakeMailboxRequest(deviceID string) *GetMailboxRequest {
	return &GetMailboxRequest{
		DeviceIDForIrisSubscription:    deviceID,
		IsProfessionalAccountGK:        false,
		PinnedThreadsRenderEnabledGK:   true,
		MaxUnreadMessagesCount:         5,
		PolarisAIGMAccountLabelEnabled: false,
		ThreadListActionsEnabledGK:     true,
	}
}

type GetMessageRequestsRequest struct {
	DeviceIDForIrisSubscription  string `json:"device_id_for_iris_subscription"`
	NewerThanTimestampMS         int64  `json:"__relay_internal__pv__IGD30DayAgoTimestampMsrelayprovider,string"`
	PinnedThreadsRenderEnabledGK bool   `json:"__relay_internal__pv__IGDPinnedThreadsRenderEnabledGKrelayprovider"`
	MaxUnreadMessagesCount       int    `json:"__relay_internal__pv__IGDMaxUnreadMessagesCountrelayprovider"`
	ThreadListActionsEnabledGK   bool   `json:"__relay_internal__pv__IGDThreadListActionsEnabledGKrelayprovider"`
}

func MakeMessageRequestsRequest(deviceID string, newerThanTimestampMS int64) *GetMessageRequestsRequest {
	return &GetMessageRequestsRequest{
		DeviceIDForIrisSubscription:  deviceID,
		NewerThanTimestampMS:         newerThanTimestampMS,
		PinnedThreadsRenderEnabledGK: true,
		MaxUnreadMessagesCount:       5,
		ThreadListActionsEnabledGK:   true,
	}
}

type PaginateMailboxRequest struct {
	Count                int    `json:"count"`
	Cursor               string `json:"cursor"`
	Folder               string `json:"folder"`
	NewerThanTimestampMS *int64 `json:"newer_than_timestamp_ms,string"`
	ViewerFBID           int64  `json:"id,string"`

	IGDPinnedThreadsRenderEnabledGK bool `json:"__relay_internal__pv__IGDPinnedThreadsRenderEnabledGKrelayprovider"`
	IGDMaxUnreadMessagesCount       int  `json:"__relay_internal__pv__IGDMaxUnreadMessagesCountrelayprovider"`
	PolarisAIGMAccountLabelEnabled  bool `json:"__relay_internal__pv__PolarisAIGMAccountLabelEnabledrelayprovider"`
	IGDThreadListActionsEnabledGK   bool `json:"__relay_internal__pv__IGDThreadListActionsEnabledGKrelayprovider"`
}

func MakePaginateMailboxRequest(viewerFBID int64, cursor, folder string, newerThanTimestampMS *int64) *PaginateMailboxRequest {
	return &PaginateMailboxRequest{
		Count:                           5,
		Cursor:                          cursor,
		Folder:                          folder,
		NewerThanTimestampMS:            newerThanTimestampMS,
		ViewerFBID:                      viewerFBID,
		IGDPinnedThreadsRenderEnabledGK: true,
		IGDMaxUnreadMessagesCount:       5,
		PolarisAIGMAccountLabelEnabled:  false,
		IGDThreadListActionsEnabledGK:   true,
	}
}

type GetProfilePageRequest struct {
	EnableIntegrityFilters          bool   `json:"enable_integrity_filters"`
	ID                              string `json:"id"`
	CannesGuardianExperienceEnabled bool   `json:"__relay_internal__pv__PolarisCannesGuardianExperienceEnabledrelayprovider"`
	CASB976ProfileEnabled           bool   `json:"__relay_internal__pv__PolarisCASB976ProfileEnabledrelayprovider"`
	WebSchoolsEnabled               bool   `json:"__relay_internal__pv__PolarisWebSchoolsEnabledrelayprovider"`
	RepostsConsumptionEnabled       bool   `json:"__relay_internal__pv__PolarisRepostsConsumptionEnabledrelayprovider"`
}

func MakeProfilePageRequest(igid string) *GetProfilePageRequest {
	return &GetProfilePageRequest{
		EnableIntegrityFilters:          true,
		ID:                              igid,
		CannesGuardianExperienceEnabled: true,
		CASB976ProfileEnabled:           false,
		WebSchoolsEnabled:               false,
		RepostsConsumptionEnabled:       true,
	}
}

type SearchRequest struct {
	SearchText string `json:"search_text"`
}

type SendStoreStickerRequest struct {
	Data     StoreStickerData `json:"data"`
	SendData StickerSendData  `json:"send_data"`
}

type StoreStickerData struct {
	StickerID string `json:"sticker_id"`
}

type StickerSendData struct {
	ThreadID                  string  `json:"thread_id"`
	OfflineThreadingID        string  `json:"offline_threading_id"`
	ReplyToMessageID          *string `json:"reply_to_message_id"`
	RecipientUsers            *string `json:"recipient_users"`
	ForwardedFromThreadID     *string `json:"forwarded_from_thread_id"`
	IsForwardedFromOwnMessage *bool   `json:"is_forwarded_from_own_message"`
}

type StickerTrayRequest struct {
	SearchQuery string `json:"search_query"`
}

type NativeStickerTrayRequest struct {
	Data NativeStickerTrayQuery `json:"data"`
}

type NativeStickerTrayQuery struct {
	StickerTypes        []string          `json:"sticker_types"`
	PreferredSizeConfig StickerSizeConfig `json:"preferred_size_config"`
	RequestSurface      string            `json:"request_surface"`
}

type StickerSizeConfig struct {
	Full int `json:"full"`
}

type CreateGroupRequest struct {
	RecipientFBIDs     []string `json:"recipient_eimu_fbids"`
	OfflineThreadingID string   `json:"offline_threading_id"`
	EntryPoint         any      `json:"entry_point"`
}

type GetUserInfoByFBIDRequest struct {
	MessagingUserFBID int64 `json:"messaging_user_fbid,string"`
}
