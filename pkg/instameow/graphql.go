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

package instameow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func (c *Client) SendMessage(ctx context.Context, req *slidetypes.SendTextRequest) (*slidetypes.SendTextResponse, error) {
	return makeGraphQLRequest[*slidetypes.SendTextResponse](ctx, c, "IGDirectTextSendMutation", req, true)
}

func (c *Client) SendMedia(ctx context.Context, req *slidetypes.SendMediaRequest) (*slidetypes.SendMediaResponse, error) {
	return makeGraphQLRequest[*slidetypes.SendMediaResponse](ctx, c, "IGDirectMediaSendMutation", req, true)
}

func (c *Client) SendStoreSticker(ctx context.Context, req *slidetypes.SendStoreStickerRequest) (*slidetypes.SendStoreStickerResponse, error) {
	return makeGraphQLRequest[*slidetypes.SendStoreStickerResponse](ctx, c, "IGDirectStoreStickerSendMutation", req, true)
}

func (c *Client) EditMessage(ctx context.Context, req *slidetypes.EditMessageRequest) (*slidetypes.EditMessageResponse, error) {
	return makeGraphQLRequest[*slidetypes.EditMessageResponse](ctx, c, "IGDirectEditMessageMutation", req, true)
}

func (c *Client) UnsendMessage(ctx context.Context, req *slidetypes.UnsendMessageRequest) (*slidetypes.UnsendMessageResponse, error) {
	return makeGraphQLRequest[*slidetypes.UnsendMessageResponse](ctx, c, "IGDMessageUnsendDialogOffMsysMutation", req, true)
}

func (c *Client) SendReaction(ctx context.Context, req *slidetypes.CreateReactionRequest) (*slidetypes.SendReactionResponse, error) {
	return makeGraphQLRequest[*slidetypes.SendReactionResponse](ctx, c, "IGDirectReactionSendMutation", req, true)
}

func (c *Client) MarkRead(ctx context.Context, req *slidetypes.MarkReadRequest) (*slidetypes.MarkReadResponse, error) {
	return makeGraphQLRequest[*slidetypes.MarkReadResponse](ctx, c, "useIGDMarkThreadAsReadMutation", req, true)
}

func (c *Client) MarkReadValidation(ctx context.Context, req *slidetypes.MarkReadRequest) (*slidetypes.MarkReadValidationResponse, error) {
	return makeGraphQLRequest[*slidetypes.MarkReadValidationResponse](ctx, c, "useIGDMarkThreadAsReadValidationMutation", req, false)
}

func (c *Client) DeleteThread(ctx context.Context, req *slidetypes.DeleteThreadRequest) (*slidetypes.DeleteThreadResponse, error) {
	return makeGraphQLRequest[*slidetypes.DeleteThreadResponse](ctx, c, "IGDInboxInfoDeleteThreadDialogOffMsysMutation", req, true)
}

func (c *Client) LeaveGroup(ctx context.Context, req *slidetypes.LeaveThreadRequest) (*slidetypes.LeaveThreadResponse, error) {
	return makeGraphQLRequest[*slidetypes.LeaveThreadResponse](ctx, c, "useIGDLeaveChatMutation", req, true)
}

func (c *Client) RemoveMember(ctx context.Context, req *slidetypes.RemoveMemberRequest) (*slidetypes.RemoveMemberResponse, error) {
	return makeGraphQLRequest[*slidetypes.RemoveMemberResponse](ctx, c, "IGDRemoveFromGroupDialogItemOffMsysMutation", req, true)
}

func (c *Client) AddMembers(ctx context.Context, req *slidetypes.AddMembersRequest) (*slidetypes.AddMembersResponse, error) {
	return makeGraphQLRequest[*slidetypes.AddMembersResponse](ctx, c, "IGDAddParticipantSubmitBarMutation", req, true)
}

func (c *Client) AddAdmins(ctx context.Context, req *slidetypes.ModifyAdminsRequest) (*slidetypes.AddAdminsResponse, error) {
	return makeGraphQLRequest[*slidetypes.AddAdminsResponse](ctx, c, "IGDAddAdminDialogItemOffMsysMutation", req, true)
}

func (c *Client) RemoveAdmins(ctx context.Context, req *slidetypes.ModifyAdminsRequest) (*slidetypes.RemoveAdminsResponse, error) {
	return makeGraphQLRequest[*slidetypes.RemoveAdminsResponse](ctx, c, "IGDRemoveAdminDialogItemOffMsysMutation", req, true)
}

func (c *Client) AcceptMessageRequest(ctx context.Context, req *slidetypes.AcceptMessageRequestRequest) (*slidetypes.AcceptMessageRequestResponse, error) {
	return makeGraphQLRequest[*slidetypes.AcceptMessageRequestResponse](ctx, c, "useIGDirectAcceptMessageRequestMutation", req, true)
}

func (c *Client) MuteThread(ctx context.Context, req *slidetypes.MuteThreadRequest) (*slidetypes.MuteThreadResponse, error) {
	return makeGraphQLRequest[*slidetypes.MuteThreadResponse](ctx, c, "IGDInboxInfoMuteToggleOffMsysMutation", req, true)
}

func (c *Client) PinThread(ctx context.Context, req *slidetypes.PinThreadRequest) (*slidetypes.PinThreadResponse, error) {
	return makeGraphQLRequest[*slidetypes.PinThreadResponse](ctx, c, "useIGDPinThreadMutation", req, true)
}

func (c *Client) PinMessage(ctx context.Context, req *slidetypes.PinMessageRequest) (*slidetypes.PinMessageResponse, error) {
	return makeGraphQLRequest[*slidetypes.PinMessageResponse](ctx, c, "useIGDPinMessageOffMsysMutation", req, true)
}

func (c *Client) UnpinMessage(ctx context.Context, req *slidetypes.PinMessageRequest) (*slidetypes.UnpinMessageResponse, error) {
	return makeGraphQLRequest[*slidetypes.UnpinMessageResponse](ctx, c, "useIGDUnpinMessageOffMsysMutation", req, true)
}

func (c *Client) GetMailbox(ctx context.Context) (*slidetypes.MailboxResponse, error) {
	return makeGraphQLRequest[*slidetypes.MailboxResponse](
		ctx, c, "PolarisDirectInboxQuery",
		slidetypes.MakeMailboxRequest(c.configs.BrowserConfigTable.IGDMqttWebDeviceID.ClientID),
		false,
	)
}

func (c *Client) GetMessageRequests(ctx context.Context, newerThanTimestampMS int64) (*slidetypes.MailboxResponse, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	return makeGraphQLRequest[*slidetypes.MailboxResponse](
		ctx, c, "PolarisDirectMessageRequestQuery",
		slidetypes.MakeMessageRequestsRequest(c.configs.BrowserConfigTable.IGDMqttWebDeviceID.ClientID, newerThanTimestampMS),
		true,
	)
}

func (c *Client) PaginateMailbox(ctx context.Context, req *slidetypes.PaginateMailboxRequest) (*slidetypes.PaginateMailboxResponse, error) {
	return makeGraphQLRequest[*slidetypes.PaginateMailboxResponse](ctx, c, "IGDThreadListOffMsysPaginationQuery", req, true)
}

func (c *Client) GetThread(ctx context.Context, req *slidetypes.GetThreadInfoRequest) (*slidetypes.ThreadInfoResponse, error) {
	resp, err := makeGraphQLRequest[*slidetypes.ThreadInfoResponse](ctx, c, "IGDThreadDetailQuery", req, true)
	if err != nil && resp != nil && resp.ThreadInfo.AsIGDirectThread != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Thread info response contained errors, ignoring")
		err = nil
	}
	return resp, err
}

func (c *Client) PaginateMessages(ctx context.Context, req *slidetypes.PaginateMessagesRequest) (*slidetypes.PaginateMessagesResponse, error) {
	resp, err := makeGraphQLRequest[*slidetypes.PaginateMessagesResponse](ctx, c, "IGDMessageListOffMsysQuery", req, true)
	if err != nil && resp != nil && resp.ThreadInfo.AsIGDirectThread != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Message pagination response contained errors, ignoring")
		err = nil
	}
	return resp, err
}

func (c *Client) GetProfile(ctx context.Context, igid string) (*slidetypes.ProfilePageResponse, error) {
	return makeGraphQLRequest[*slidetypes.ProfilePageResponse](ctx, c, "PolarisProfilePageContentQuery", slidetypes.MakeProfilePageRequest(igid), true)
}

func (c *Client) GetUserForNewDM(ctx context.Context, fbid int64) (*slidetypes.UserInfoResponse, error) {
	return makeGraphQLRequest[*slidetypes.UserInfoResponse](ctx, c, "useIGDCreateOptimisticThreadUserQuery", &slidetypes.GetUserInfoByFBIDRequest{MessagingUserFBID: fbid}, true)
}

func (c *Client) SearchUsers(ctx context.Context, query string) (*slidetypes.SearchResponse, error) {
	return makeGraphQLRequest[*slidetypes.SearchResponse](ctx, c, "IGDOmniPickerSearchResultsListQuery", slidetypes.SearchRequest{SearchText: query}, true)
}

const nativeStickerTraySize = 240

func (c *Client) GetStickerTray(ctx context.Context) (*slidetypes.StickerTrayResponse, error) {
	if c.HasNativeSession() {
		return c.getNativeStickerTray(ctx)
	}
	return makeGraphQLRequest[*slidetypes.StickerTrayResponse](ctx, c, "IGDComposerRichContentStickersV2Query", slidetypes.StickerTrayRequest{}, true)
}

func (c *Client) getNativeStickerTray(ctx context.Context) (*slidetypes.StickerTrayResponse, error) {
	resp, err := makeNativeGraphQLRequest[*slidetypes.StickerTrayResponse](ctx, c, "IGStickerConsolidatedQuery", "xig_igd_stickers_query", &slidetypes.NativeStickerTrayRequest{
		Data: slidetypes.NativeStickerTrayQuery{
			StickerTypes:        []string{"FIRST_PARTY_STICKER"},
			PreferredSizeConfig: slidetypes.StickerSizeConfig{Full: nativeStickerTraySize},
			RequestSurface:      "direct_sticker",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch sticker tray: %w", err)
	} else if resp == nil {
		return nil, errors.New("sticker tray missing from response")
	}
	return resp, nil
}

func (c *Client) CreateGroup(ctx context.Context, req *slidetypes.CreateGroupRequest) (*slidetypes.CreateGroupResponse, error) {
	return makeGraphQLRequest[*slidetypes.CreateGroupResponse](ctx, c, "useCreateOpenGroupThreadOffMsysMutation", req, true)
}

func (c *Client) EditGroupTitle(ctx context.Context, threadID, newTitle string) error {
	_, err := makeGraphQLRequest[noResp](ctx, c, "IGDEditThreadNameDialogOffMsysMutation", &graphql.IGEditGroupTitleGraphQLRequestPayload{
		ThreadID: threadID,
		NewTitle: newTitle,
	}, true)
	return err
}

func (c *Client) SetUserBlocked(ctx context.Context, userID string, blocked bool) error {
	name := "IGDBlockUserDialogOffMsysUnblockMutation"
	variables := map[string]any{"target_user_id": userID}
	if blocked {
		name = "IGDBlockUserDialogOffMsysMutation"
		variables["surface"] = "direct_thread_info"
	}
	resp, err := makeGraphQLRequest[map[string]any](ctx, c, name, variables, true)
	if err != nil {
		return err
	}
	field := "xdt_unblock"
	if blocked {
		field = "xdt_block_v2"
	}
	if resp[field] == nil {
		return fmt.Errorf("missing %s in block status response", field)
	}
	return nil
}

type noResp = json.RawMessage

func (c *Client) checkAccountNotice(ctx context.Context) {
	if c.HasNativeSession() {
		return
	}
	c.noticeCheckLock.Lock()
	if time.Since(c.lastNoticeCheck) < 8*time.Hour {
		c.noticeCheckLock.Unlock()
		return
	}
	c.lastNoticeCheck = time.Now()
	c.noticeCheckLock.Unlock()
	zerolog.Ctx(ctx).Debug().Msg("Got content unavailable error, reloading index to check for account notices")
	didReload, err := c.ReloadIndex(context.WithoutCancel(ctx))
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to reload index after content unavailable error")
		c.checkResponseError(err)
	} else if !didReload {
		c.noticeCheckLock.Lock()
		c.lastNoticeCheck = time.Time{}
		c.noticeCheckLock.Unlock()
	}
}

const graphQLErrorCodeRateLimited = 1675004

func isGraphQLRateLimitError(resp *types.ErrorResponse) bool {
	if resp.ErrorCode == graphQLErrorCodeRateLimited {
		return true
	}
	for _, gqlErr := range resp.Errors {
		if gqlErr != nil && gqlErr.Code == graphQLErrorCodeRateLimited {
			return true
		}
	}
	return false
}

func makeGraphQLRequest[T any](ctx context.Context, c *Client, name string, req any, allowReload bool) (resp T, err error) {
	if c == nil {
		err = ErrClientIsNil
		return
	}
	allowReload = allowReload && !c.HasNativeSession()
	_, respData, err := c.http.MakeGraphQLRequest(ctx, name, req)
	if err != nil {
		c.checkResponseError(err)
		return
	}
	var wrappedResp graphql.Response[T]
	err = json.Unmarshal(respData, &wrappedResp)
	if err != nil {
		err = fmt.Errorf("failed to unmarshal %T: %w", resp, err)
		return
	}
	if wrappedResp.AsError() != nil {
		zerolog.Ctx(ctx).Warn().
			Str("graphql_method", name).
			Int("error_code", wrappedResp.ErrorCode).
			Str("error_summary", wrappedResp.ErrorSummary).
			Str("redirect_path", wrappedResp.RedirectPath()).
			Any("graphql_errors", wrappedResp.Errors).
			Msg("GraphQL request returned an error")
	}
	if allowReload && wrappedResp.ErrorCode == types.ErrContentUnavailable.ErrorCode {
		c.checkAccountNotice(ctx)
	} else if allowReload && wrappedResp.ErrorCode == types.ErrPleaseReloadPage.ErrorCode {
		zerolog.Ctx(ctx).Warn().Err(wrappedResp.AsError()).
			Msg("Got please reload page error, reloading index and retrying")
		didReload, reloadErr := c.ReloadIndex(context.WithoutCancel(ctx))
		if reloadErr != nil {
			zerolog.Ctx(ctx).Err(reloadErr).Msg("Failed to reload page to retry GraphQL request")
		} else if didReload {
			zerolog.Ctx(ctx).Debug().Msg("Successfully reloaded index, retrying GraphQL request")
			return makeGraphQLRequest[T](ctx, c, name, req, false)
		} else {
			zerolog.Ctx(ctx).Debug().Msg("Didn't reload index, not retrying GraphQL request")
		}
	}
	err = wrappedResp.AsError()
	if err != nil && isGraphQLRateLimitError(&wrappedResp.ErrorResponse) {
		err = fmt.Errorf("%w: %w", httpclient.ErrRateLimited, err)
	}
	return wrappedResp.Data, err
}
