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

import "cmp"

type MailboxResponse struct {
	Mailbox   *Mailbox `json:"get_slide_mailbox_for_iris_subscription"`
	FBMailbox *Mailbox `json:"get_fb_mailbox_for_iris_subscription"`
}

func (r *MailboxResponse) GetMailbox() *Mailbox {
	if r == nil {
		return nil
	}
	return cmp.Or(r.Mailbox, r.FBMailbox)
}

type PaginateMailboxResponse struct {
	Mailbox *MailboxPage `json:"fetch__SlideMailbox"`
}

type ThreadInfoResponse struct {
	ThreadInfo WrappedThreadInfo `json:"get_slide_thread_nullable"`
}

type PaginateMessagesResponse struct {
	// Note: this will only contain slide_messages and id
	ThreadInfo AsThread[MessagesOnlyThread] `json:"fetch__SlideThread"`
}

type SendTextResponse struct {
	Message SentMessage `json:"xig_direct_text_send_with_slide_messaging_response"`
}

func (str *SendTextResponse) GetMessage() SentMessage {
	return str.Message
}

type SendMediaResponse struct {
	Message SentMessage `json:"xig_direct_media_send_with_slide_messaging_response"`
}

func (smr *SendMediaResponse) GetMessage() SentMessage {
	return smr.Message
}

type SendStoreStickerResponse struct {
	Message SentMessage `json:"direct_store_sticker_send_with_slide_response"`
}

func (sssr *SendStoreStickerResponse) GetMessage() SentMessage {
	return sssr.Message
}

type EditMessageResponse struct {
	Message SentMessage `json:"direct_edit_message_with_slide_messaging_response"`
}

type UnsendMessageResponse struct {
	DirectUnsendMessage bool `json:"direct_unsend_message"`
}

type ReactionUpdateMessage struct {
	ID        string     `json:"id"`
	Reactions []Reaction `json:"reactions"`
}

type SendReactionResponse struct {
	Message ReactionUpdateMessage `json:"xig_direct_reaction_send_with_slide_messaging_response"`
}

type MarkReadResponse struct {
	ReadReceipt ReadReceipt `json:"xig_direct_item_seen_mutation_with_slide_messaging_response"`
}

type MarkReadValidationResponse struct {
	Validated bool `json:"xig_direct_mark_read_id_validation"`
}

type ProfilePageResponse struct {
	User   *User `json:"user"`
	Viewer *User `json:"viewer"`
}

type DeleteThreadResponse struct {
	HideThread struct {
		ID string `json:"id"`
	} `json:"ig_direct_hide_thread"`
}

type LeaveThreadResponse struct {
	Thread MemberListThread `json:"xig_ig_direct_leave_thread"`
}

type RemoveMemberResponse struct {
	Thread MemberListThread `json:"xig_direct_remove_thread_user"`
}

type AddMembersResponse struct {
	Thread *ThreadInfo `json:"xig_ig_direct_add_users"`
}

type AddAdminsResponse struct {
	Thread AdminListThread `json:"xig_direct_add_admins"`
}

type RemoveAdminsResponse struct {
	Thread AdminListThread `json:"xig_direct_remove_admins"`
}

type AcceptMessageRequestResponse struct {
	Data struct {
		Folder       string `json:"folder"`
		ThreadID     string `json:"id"`
		SystemFolder string `json:"system_folder"`
	} `json:"ig_direct_accept_message_request"`
}

type MuteThreadResponse struct {
	Data struct {
		IsMuted   bool   `json:"ig_direct_mute_thread"`
		MuteUntil *int64 `json:"mute_until"` // null if unmuted, -1 if permanent
		ThreadID  string `json:"id"`
	} `json:"xig_direct_mute_thread_with_fbid"`
}
type PinThreadResponse struct {
	Data struct {
		IsPin    bool   `json:"is_pin"`
		ThreadID string `json:"id"`
	} `json:"xig_direct_pin_thread"`
}

type PinMessageResponseData struct {
	ID             string          `json:"id"`
	PinnedMessages []PinnedMessage `json:"pinned_messages"`
}

type PinMessageResponse struct {
	Data PinMessageResponseData `json:"xig_direct_pin_message"`
}

type UnpinMessageResponse struct {
	Data PinMessageResponseData `json:"xig_direct_unpin_message"`
}

type PinnedMessage struct {
	ID        string `json:"id"`
	MessageID string `json:"message_id"`
}

type SearchResponse struct {
	Data struct {
		Results []*SearchResult `json:"search_messenger_contact_v2"`
	} `json:"xfb_combinedIGSearchQuery"`
}

type CreateGroupResponse struct {
	Data struct {
		ID     string            `json:"id"`
		Thread *FolderOnlyThread `json:"as_ig_direct_thread"`
	} `json:"xig_ig_direct_create_thread"`
}

type StickerTrayResponse struct {
	Data struct {
		Sections struct {
			Edges []struct {
				Node *StickerTraySection `json:"node"`
			} `json:"edges"`
		} `json:"sections"`
	} `json:"xig_igd_stickers_query"`
}

type StickerTraySection struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Type     string          `json:"type"`
	IconV2   StickerTrayIcon `json:"icon_v2"`
	IconV3   StickerTrayIcon `json:"icon_v3"`
	Stickers struct {
		Edges []struct {
			Node *TraySticker `json:"node"`
		} `json:"edges"`
	} `json:"stickers"`
}

type StickerTrayIcon struct {
	LightSelected string `json:"light_selected"`
}

func (section *StickerTraySection) IconURL() string {
	if section.IconV2.LightSelected != "" {
		return section.IconV2.LightSelected
	}
	return section.IconV3.LightSelected
}

type TraySticker struct {
	ID           string `json:"id"`
	AltText      string `json:"alt_text"`
	AnimatedInfo *struct {
		WebP *struct {
			URL    string `json:"url"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"webp"`
	} `json:"animated_info"`
}

type UserInfoResponse struct {
	Data *User `json:"xig_user_from_messaging_user_fbid"`
}
