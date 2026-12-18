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
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"
	"go.mau.fi/util/variationselector"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

var (
	_ bridgev2.EditHandlingNetworkAPI        = (*IGClient)(nil)
	_ bridgev2.ReactionHandlingNetworkAPI    = (*IGClient)(nil)
	_ bridgev2.RedactionHandlingNetworkAPI   = (*IGClient)(nil)
	_ bridgev2.ReadReceiptHandlingNetworkAPI = (*IGClient)(nil)
	//_ bridgev2.ChatViewingNetworkAPI             = (*IGClient)(nil)
	_ bridgev2.TypingHandlingNetworkAPI           = (*IGClient)(nil)
	_ bridgev2.MessageRequestAcceptingNetworkAPI  = (*IGClient)(nil)
	_ bridgev2.DeleteChatHandlingNetworkAPI       = (*IGClient)(nil)
	_ bridgev2.MuteHandlingNetworkAPI             = (*IGClient)(nil)
	_ bridgev2.TagHandlingNetworkAPI              = (*IGClient)(nil)
	_ bridgev2.RoomNameHandlingNetworkAPI         = (*IGClient)(nil)
	_ bridgev2.RoomAvatarHandlingNetworkAPI       = (*IGClient)(nil)
	_ bridgev2.UserBlockingNetworkAPI             = (*IGClient)(nil)
	_ bridgev2.ViewLimitedMediaHandlingNetworkAPI = (*IGClient)(nil)
	_ bridgev2.DisappearTimerChangingNetworkAPI   = (*IGClient)(nil)
	_ bridgev2.NetworkAPIWithUserID               = (*IGClient)(nil)
)

func (ic *IGClient) GetUserID() networkid.UserID {
	return networkid.UserID(ic.UserLogin.ID)
}

var _ bridgev2.TransactionIDGeneratingNetwork = (*IGConnector)(nil)

func (ic *IGConnector) GenerateTransactionID(userID id.UserID, roomID id.RoomID, eventType event.Type) networkid.RawTransactionID {
	return networkid.RawTransactionID(strconv.FormatInt(methods.GenerateEpochID(), 10))
}

func getOTID(inputTxnID networkid.RawTransactionID) int64 {
	if inputTxnID != "" {
		otid, err := strconv.ParseInt(string(inputTxnID), 10, 64)
		if err == nil && otid > 0 {
			return otid
		}
	}
	return methods.GenerateEpochID()
}

var ErrIGIDNotFound = bridgev2.WrapErrorInStatus(errors.New("IGID of thread not available")).
	WithIsCertain(true).WithSendNotice(true)

var errNativeUserUnknown = fmt.Errorf("%w (Instagram user ID not known)", instameow.ErrThreadNotFound)

func (ic *IGClient) fetchIGIDs(ctx context.Context, portal *bridgev2.Portal) error {
	fbid := metaid.ParseFBPortalID(portal.ID)
	if fbid == 0 {
		return fmt.Errorf("invalid portal ID")
	}
	res, thread, err := ic.fetchIGIDsDirect(ctx, fbid)
	if err != nil {
		return err
	}
	meta := portal.Metadata.(*metaid.PortalMetadata)
	meta.IGThreadID = res.LongID
	meta.IGID = res.ShortID
	if thread != nil {
		applyDMSettings(ctx, portal, thread.DMSettings, bridgev2.UpdateDisappearingSettingOpts{
			ExcludeFromTimeline: true,
		}, false)
	}
	return nil
}

func (ic *IGClient) ensureIGIDDirect(ctx context.Context, fbid int64) (string, error) {
	igid, err := ic.Main.DB.GetIGChatForFBID(ctx, fbid, ic.UserLogin.ID)
	if err != nil {
		return "", err
	} else if igid != "" {
		return igid, nil
	} else if ids, _, err := ic.fetchIGIDsDirect(ctx, fbid); err != nil {
		return "", err
	} else {
		return ids.ShortID, nil
	}
}

func (ic *IGClient) fetchIGIDsDirect(ctx context.Context, fbid int64) (*instameow.ThreadIGIDs, *slidetypes.ThreadInfo, error) {
	if ic.Client.HasNativeSession() {
		shortID, err := ic.Main.DB.GetIGChatForFBID(ctx, fbid, ic.UserLogin.ID)
		if err != nil {
			return nil, nil, err
		}
		longID, err := ic.Main.DB.GetIGThreadForFBID(ctx, fbid, ic.UserLogin.ID)
		if err != nil {
			return nil, nil, err
		} else if shortID != "" && longID != "" {
			return &instameow.ThreadIGIDs{LongID: longID, ShortID: shortID}, nil, nil
		}
		thread, _, err := ic.fetchNativeDM(ctx, fbid)
		if err != nil {
			return nil, nil, err
		}
		return &instameow.ThreadIGIDs{LongID: thread.ThreadID, ShortID: thread.ID}, thread, nil
	}
	res, err := ic.Client.FetchThreadID(ctx, fbid)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch IGIDs: %w", err)
	}
	err = ic.Main.DB.PutFBIDForIGThread(ctx, res.LongID, fbid, ic.UserLogin.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to save IG thread ID mapping %s<->%d: %w", res.LongID, fbid, err)
	}
	err = ic.Main.DB.PutFBIDForIGChat(ctx, res.ShortID, fbid, ic.UserLogin.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to save IG chat ID mapping %s<->%d: %w", res.ShortID, fbid, err)
	}
	return res, nil, nil
}

func (ic *IGClient) fetchNativeDM(ctx context.Context, userID int64) (*slidetypes.ThreadInfo, *directtypes.User, error) {
	userIGID, err := ic.Main.DB.GetIGUserForFBID(ctx, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get IG user ID for %d: %w", userID, err)
	} else if userIGID == "" {
		return nil, nil, fmt.Errorf("%w for %d", errNativeUserUnknown, userID)
	}
	resp, err := ic.Client.FetchNativeThreadByParticipant(ctx, userIGID)
	if err != nil {
		return nil, nil, err
	}
	var user *directtypes.User
	for _, u := range resp.Users {
		if u != nil && u.InteropMessagingUserFBID == userID {
			user = u
		}
	}
	if resp.Thread == nil {
		return nil, user, fmt.Errorf("%w (no DM with IG user %s)", instameow.ErrThreadNotFound, userIGID)
	} else if resp.Thread.MessagingThreadKey != userID {
		return nil, user, fmt.Errorf("%w (DM with IG user %s has thread key %d)", instameow.ErrThreadNotFound, userIGID, resp.Thread.MessagingThreadKey)
	}
	thread := resp.Thread.ToSlide(ctx, ic.nativeViewer())
	return thread, user, ic.saveThreadMappings(ctx, thread)
}

func (ic *IGClient) ensureIGID(ctx context.Context, portal *bridgev2.Portal) (*metaid.PortalMetadata, error) {
	meta := portal.Metadata.(*metaid.PortalMetadata)
	if meta.IGID == "" || meta.IGThreadID == "" {
		err := ic.fetchIGIDs(ctx, portal)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrIGIDNotFound, err)
		}
		err = portal.Save(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to save portal after fetching IGID: %w", err)
		}
	}
	return meta, nil
}

func (ic *IGClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	if ic.LoginMeta.Cookies == nil {
		return nil, bridgev2.ErrNotLoggedIn
	}
	cli := ic.Client
	if cli == nil {
		return nil, wrapInstagramError(instameow.ErrClientIsNil)
	}
	_, err := ic.ensureIGID(ctx, msg.Portal)
	if errors.Is(err, instameow.ErrThreadNotFound) && msg.Content.MsgType == event.MsgText && msg.Portal.RoomType == database.RoomTypeDM {
		// Allow sending text DMs even if the thread isn't known
	} else if err != nil {
		return nil, err
	}
	log := zerolog.Ctx(ctx)

	otid := getOTID(msg.InputTransactionID)

	log.UpdateContext(func(c zerolog.Context) zerolog.Context {
		return c.Int64("otid", otid)
	})
	log.Debug().Msg("Sending Matrix message to Meta")
	converted, err := ic.Main.MsgConv.ToInstagram(ctx, cli, msg.Event, msg.Content, msg.ReplyTo, otid, msg.OrigSender != nil, msg.Portal, ic.getTrayStickerID(ctx, msg))
	if err != nil {
		if state := ic.errorToBridgeState(ctx, err); state != nil {
			ic.UserLogin.BridgeState.Send(*state)
		}
		return nil, wrapConversionError(err)
	}

	if req, ok := converted.(*directtypes.SendStoreStickerRequest); ok {
		return ic.sendNativeStoreSticker(ctx, msg, req)
	}
	var resp interface {
		GetMessage() slidetypes.SentMessage
	}
	var nativeDisappear *database.DisappearingSetting
	switch req := converted.(type) {
	case *slidetypes.SendTextRequest:
		resp, err = cli.SendMessage(ctx, req)
	case *directtypes.SendTextRequest:
		ic.fillNativeTextRequest(ctx, msg, req)
		nativeDisappear = ptr.Ptr(igconv.DisappearingSetting(req.Ephemeral))
		resp, err = cli.SendNativeText(ctx, req)
	case *slidetypes.SendMediaRequest:
		resp, err = retryFieldException(ctx, "media send", func() (*slidetypes.SendMediaResponse, error) {
			return cli.SendMedia(ctx, req)
		})
	case *slidetypes.SendStoreStickerRequest:
		resp, err = cli.SendStoreSticker(ctx, req)
	case *directtypes.SendMediaRequest:
		if !req.IsFile {
			req.ReplyTo, req.ReplyToUserID = ic.fillNativeReply(ctx, msg)
		}
		nativeDisappear = ptr.Ptr(igconv.DisappearingSetting(req.Ephemeral))
		resp, err = cli.SendNativeMedia(ctx, req)
	case *directtypes.SendRavenRequest:
		nativeDisappear = &database.DisappearingSetting{}
		resp, err = cli.SendRaven(ctx, req)
	default:
		return nil, fmt.Errorf("unexpected converted request type %T", converted)
	}
	if err != nil {
		return nil, wrapInstagramError(err)
	}

	respMsg := resp.GetMessage()
	dbMsg := &database.Message{
		ID:        metaid.MakeFBMessageID(respMsg.ID),
		SenderID:  networkid.UserID(ic.UserLogin.ID),
		Timestamp: respMsg.TimestampMS.Time,
	}
	if respMsg.IGItemID != "" {
		dbMsg.Metadata = &metaid.MessageMetadata{
			IGItemID:        respMsg.IGItemID,
			IGClientContext: respMsg.IGClientContext,
			IGItemType:      respMsg.IGItemType,
			IGDisappearing:  nativeDisappear != nil && nativeDisappear.Type != event.DisappearingTypeNone,
		}
	}
	return &bridgev2.MatrixMessageResponse{
		DB:          dbMsg,
		StreamOrder: respMsg.TimestampMS.UnixMilli(),
		Disappear:   nativeDisappear,
	}, nil
}

func (ic *IGClient) sendNativeStoreSticker(
	ctx context.Context, msg *bridgev2.MatrixMessage, req *directtypes.SendStoreStickerRequest,
) (*bridgev2.MatrixMessageResponse, error) {
	req.ReplyTo, _ = ic.fillNativeReply(ctx, msg)
	txnID := networkid.TransactionID(req.ClientContext)
	msg.AddPendingToSave(nil, txnID, func(evt bridgev2.RemoteMessage, dbMsg *database.Message) (bool, error) {
		switch echo := evt.(type) {
		case *simplevent.Message[*slidetypes.Message]:
			dbMsg.Metadata = &metaid.MessageMetadata{
				IGItemID:        echo.Data.IGItemID,
				IGClientContext: req.ClientContext,
				IGItemType:      echo.Data.IGItemType,
				IGDisappearing:  echo.Data.IGEphemeral != nil,
			}
		case *bridgev2.BackfillMessage:
			if len(echo.Parts) > 0 && echo.Parts[0].DBMetadata != nil {
				dbMsg.Metadata = echo.Parts[0].DBMetadata
			}
		}
		return true, nil
	})
	if err := ic.Client.SendNativeStoreSticker(ctx, req); err != nil {
		msg.RemovePending(txnID)
		return nil, wrapInstagramError(err)
	}
	return &bridgev2.MatrixMessageResponse{Pending: true}, nil
}

func (ic *IGClient) ensureNativeItem(ctx context.Context, portal *bridgev2.Portal, msg *database.Message) (*directtypes.ItemRef, error) {
	msgMeta := msg.Metadata.(*metaid.MessageMetadata)
	if msgMeta.IGItemType == "" {
		msgID, ok := metaid.ParseMessageID(msg.ID).(metaid.ParsedFBMessageID)
		if !ok {
			return nil, fmt.Errorf("unexpected parsed message ID type")
		}
		item, err := ic.Client.FetchNativeItem(ctx, portal.Metadata.(*metaid.PortalMetadata).IGThreadID, msgID.ID, msg.Timestamp)
		if err != nil {
			return nil, wrapInstagramError(fmt.Errorf("failed to fetch native item: %w", err))
		}
		msgMeta.IGItemID, msgMeta.IGClientContext, msgMeta.IGItemType, msgMeta.IGDisappearing = item.ItemID, item.ClientContext, item.ItemType, item.IsDisappearing
		if err = ic.Main.Bridge.DB.Message.Update(ctx, msg); err != nil {
			return nil, fmt.Errorf("failed to save native item: %w", err)
		}
	}
	return &directtypes.ItemRef{
		ItemID:        msgMeta.IGItemID,
		ClientContext: msgMeta.IGClientContext,
		ItemType:      msgMeta.IGItemType,
	}, nil
}

func (ic *IGClient) fillNativeReply(ctx context.Context, msg *bridgev2.MatrixMessage) (replyTo *directtypes.ItemRef, replyToUserID string) {
	if msg.ReplyTo == nil {
		return
	}
	var err error
	if replyTo, err = ic.ensureNativeItem(ctx, msg.Portal, msg.ReplyTo); err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to find reply target item, sending without reply")
		return nil, ""
	} else if replyToUserID, err = ic.getNativeUserID(ctx, msg.ReplyTo.SenderID); err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get IGID of reply target sender")
	}
	return
}

func (ic *IGClient) fillNativeTextRequest(ctx context.Context, msg *bridgev2.MatrixMessage, req *directtypes.SendTextRequest) {
	req.ReplyTo, req.ReplyToUserID = ic.fillNativeReply(ctx, msg)
	if len(req.Commands) > 0 {
		members, err := ic.Main.Bridge.Matrix.GetMembers(ctx, msg.Portal.MXID)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get room members for @everyone")
		}
		for mxid, member := range members {
			ghostID, ok := ic.Main.Bridge.Matrix.ParseGhostMXID(mxid)
			if !ok || member.Membership != event.MembershipJoin || ghostID == networkid.UserID(ic.UserLogin.ID) {
				continue
			} else if igid, err := ic.getNativeUserID(ctx, ghostID); err != nil {
				zerolog.Ctx(ctx).Warn().Err(err).Stringer("user_id", mxid).Msg("Failed to get IGID of room member")
			} else if igid != "" {
				req.MentionedUserIDs = append(req.MentionedUserIDs, igid)
			}
		}
		slices.Sort(req.MentionedUserIDs)
		if len(req.MentionedUserIDs) == 0 {
			zerolog.Ctx(ctx).Warn().Msg("No IGIDs of room members found, sending @everyone as plain text")
			offset := req.Commands[0].Offset
			utf16Text := textfmt.NewUTF16String(req.Text)
			req.Text = slices.Concat(utf16Text[:offset+1], utf16Text[offset+2:]).String()
			for i := range req.MentionedEntities {
				if req.MentionedEntities[i].Offset > offset {
					req.MentionedEntities[i].Offset--
				}
			}
			req.Commands = nil
		}
	}
}

func (ic *IGClient) getNativeUserID(ctx context.Context, userID networkid.UserID) (string, error) {
	if userID == networkid.UserID(ic.UserLogin.ID) {
		return ic.Client.GetInstagramNativeSession().UserID, nil
	} else if igid := metaid.ParseIGUserID(userID); igid != 0 {
		return strconv.FormatInt(igid, 10), nil
	}
	return ic.Main.DB.GetIGUserForFBID(ctx, metaid.ParseUserID(userID))
}

const errCodeFieldException = 1675030

func isFieldException(err error) bool {
	var gqlErr *types.GraphQLError
	return errors.As(err, &gqlErr) && gqlErr.Code == errCodeFieldException
}

func retryFieldException[T any](ctx context.Context, action string, fn func() (T, error)) (T, error) {
	resp, err := fn()
	for attempt := 1; attempt <= 2 && isFieldException(err); attempt++ {
		zerolog.Ctx(ctx).Warn().Err(err).
			Int("attempt", attempt).
			Str("action", action).
			Msg("Instagram rejected request with field_exception, retrying")
		select {
		case <-time.After(time.Duration(attempt) * 2 * time.Second):
		case <-ctx.Done():
			return resp, err
		}
		resp, err = fn()
		if err == nil {
			zerolog.Ctx(ctx).Info().Int("attempt", attempt).Str("action", action).Msg("Instagram request succeeded after retry")
		}
	}
	return resp, err
}

func (ic *IGClient) PreHandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	return bridgev2.MatrixReactionPreResponse{
		SenderID:     networkid.UserID(ic.UserLogin.ID),
		EmojiID:      "",
		Emoji:        variationselector.Remove(msg.Content.RelatesTo.Key),
		MaxReactions: 1,
	}, nil
}

func (ic *IGClient) HandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	if ic.LoginMeta.Cookies == nil {
		return nil, bridgev2.ErrNotLoggedIn
	}
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return nil, err
	}
	if ic.Client.HasNativeSession() {
		target, err := ic.ensureNativeItem(ctx, msg.Portal, msg.TargetMessage)
		if err != nil {
			return nil, err
		} else if err = ic.Client.SendNativeReaction(ctx, meta.IGThreadID, target, msg.PreHandleResp.Emoji, false); err != nil {
			return nil, wrapInstagramError(err)
		}
		return &database.Reaction{}, nil
	}
	msgID, ok := metaid.ParseMessageID(msg.TargetMessage.ID).(metaid.ParsedFBMessageID)
	if !ok {
		return nil, fmt.Errorf("unexpected parsed message ID type")
	}
	req := &slidetypes.CreateReactionRequest{Input: slidetypes.ReactionInput{
		Emoji:          msg.PreHandleResp.Emoji,
		ItemID:         "",
		MessageID:      msgID.ID,
		ReactionStatus: slidetypes.ReactionStatusCreated,
		ThreadID:       meta.IGID,
	}}
	resp, err := retryFieldException(ctx, "reaction send", func() (*slidetypes.SendReactionResponse, error) {
		return ic.Client.SendReaction(ctx, req)
	})
	if err != nil {
		return nil, wrapInstagramError(err)
	}
	var reactionTS time.Time
	for _, react := range resp.Message.Reactions {
		if react.SenderFBID == metaid.ParseUserLoginID(ic.UserLogin.ID) {
			reactionTS = react.ReactionTimestampMS.Time
			break
		}
	}
	return &database.Reaction{
		Timestamp: reactionTS,
	}, nil
}

func (ic *IGClient) HandleMatrixReactionRemove(ctx context.Context, msg *bridgev2.MatrixReactionRemove) error {
	if ic.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	if ic.Client.HasNativeSession() {
		meta, err := ic.ensureIGID(ctx, msg.Portal)
		if err != nil {
			return err
		}
		targetMsg, err := ic.Main.Bridge.DB.Message.GetPartByID(ctx, msg.Portal.Receiver, msg.TargetReaction.MessageID, msg.TargetReaction.MessagePartID)
		if err != nil {
			return fmt.Errorf("failed to get reaction target: %w", err)
		} else if targetMsg == nil {
			return bridgev2.ErrTargetMessageNotFound
		}
		target, err := ic.ensureNativeItem(ctx, msg.Portal, targetMsg)
		if err != nil {
			return err
		}
		return wrapInstagramError(ic.Client.SendNativeReaction(ctx, meta.IGThreadID, target, msg.TargetReaction.Emoji, true))
	}
	meta := msg.Portal.Metadata.(*metaid.PortalMetadata)
	if meta.IGID == "" {
		// TODO fetch?
		return fmt.Errorf("portal metadata missing IGID")
	}
	msgID, ok := metaid.ParseMessageID(msg.TargetReaction.MessageID).(metaid.ParsedFBMessageID)
	if !ok {
		return fmt.Errorf("unexpected parsed message ID type")
	}
	_, err := ic.Client.SendReaction(ctx, &slidetypes.CreateReactionRequest{Input: slidetypes.ReactionInput{
		Emoji:          msg.TargetReaction.Emoji,
		ItemID:         "",
		MessageID:      msgID.ID,
		ReactionStatus: slidetypes.ReactionStatusDeleted,
		ThreadID:       meta.IGID,
	}})
	return wrapInstagramError(err)
}

func (ic *IGClient) HandleMatrixEdit(ctx context.Context, edit *bridgev2.MatrixEdit) error {
	if edit.EditTarget.Metadata.(*metaid.MessageMetadata).PollResponse {
		return bridgev2.ErrEditsNotSupported
	}
	if ic.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	meta, err := ic.ensureIGID(ctx, edit.Portal)
	if err != nil {
		return err
	}
	text, _ := ic.Main.MsgConv.HTMLParser.Parse(ctx, edit.Content, edit.Portal)
	if ic.Client.HasNativeSession() {
		target, err := ic.ensureNativeItem(ctx, edit.Portal, edit.EditTarget)
		if err != nil {
			return err
		}
		return wrapInstagramError(ic.Client.EditNativeItem(ctx, meta.IGThreadID, target, text))
	}
	otid := getOTID(edit.InputTransactionID)
	messageID, ok := metaid.ParseMessageID(edit.EditTarget.ID).(metaid.ParsedFBMessageID)
	if !ok {
		return fmt.Errorf("unexpected parsed message ID type")
	}
	req := &slidetypes.EditMessageRequest{
		ThreadID:           meta.IGID,
		TargetItemID:       "",
		Body:               slidetypes.SensitiveString{Value: text},
		OfflineThreadingID: strconv.FormatInt(otid, 10),
		TargetMessageID:    messageID.ID,
	}
	_, err = retryFieldException(ctx, "edit", func() (*slidetypes.EditMessageResponse, error) {
		return ic.Client.EditMessage(ctx, req)
	})
	if err != nil {
		return wrapInstagramError(err)
	}
	edit.EditTarget.EditCount++
	return nil
}

func (ic *IGClient) HandleMatrixMessageRemove(ctx context.Context, msg *bridgev2.MatrixMessageRemove) error {
	if msg.TargetMessage.Metadata.(*metaid.MessageMetadata).PollResponse {
		return bridgev2.ErrRedactionsNotSupported
	}
	if ic.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return err
	}
	if ic.Client.HasNativeSession() {
		target, err := ic.ensureNativeItem(ctx, msg.Portal, msg.TargetMessage)
		if err != nil {
			return err
		}
		return wrapInstagramError(ic.Client.DeleteNativeItem(ctx, meta.IGThreadID, target))
	}
	messageID, ok := metaid.ParseMessageID(msg.TargetMessage.ID).(metaid.ParsedFBMessageID)
	if !ok {
		return fmt.Errorf("unexpected parsed message ID type")
	}
	_, err = ic.Client.UnsendMessage(ctx, &slidetypes.UnsendMessageRequest{
		MessageID: messageID.ID,
		SendData: slidetypes.SendData{
			ThreadID: meta.IGThreadID,
		},
	})
	return wrapInstagramError(err)
}

func (ic *IGClient) HandleMatrixReadReceipt(ctx context.Context, receipt *bridgev2.MatrixReadReceipt) error {
	if ic.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	meta, err := ic.ensureIGID(ctx, receipt.Portal)
	if err != nil {
		return err
	}
	if !receipt.ReadUpTo.After(receipt.LastRead) {
		return nil
	}
	readUpTo := receipt.ExactMessage
	if readUpTo == nil {
		var err error
		readUpTo, err = receipt.Portal.Bridge.DB.Message.GetLastNonFakePartAtOrBeforeTime(ctx, receipt.Portal.PortalKey, receipt.ReadUpTo)
		if err != nil {
			return fmt.Errorf("failed to get last read message: %w", err)
		} else if readUpTo == nil {
			return fmt.Errorf("last read message not found")
		}
	}
	if ic.Client.HasNativeSession() {
		msgMeta := readUpTo.Metadata.(*metaid.MessageMetadata)
		target := &directtypes.ItemRef{
			ItemID:        msgMeta.IGItemID,
			ClientContext: msgMeta.IGClientContext,
			ItemType:      msgMeta.IGItemType,
		}
		if target.ItemID == "" {
			var err error
			target, err = ic.ensureNativeItem(ctx, receipt.Portal, readUpTo)
			if err != nil {
				return err
			}
		}
		var disappearing *directtypes.ItemRef
		if msgMeta.IGDisappearing {
			disappearing = target
		} else {
			disappearing = ic.findNewestDisappearingItem(ctx, receipt.Portal.PortalKey, receipt.LastRead, readUpTo.Timestamp)
		}
		return wrapInstagramError(ic.Client.MarkNativeItemSeen(ctx, meta.IGThreadID, target.ItemID, disappearing))
	}
	messageID, ok := metaid.ParseMessageID(readUpTo.ID).(metaid.ParsedFBMessageID)
	if !ok {
		return fmt.Errorf("unexpected parsed message ID type")
	}
	resp1, err := ic.Client.MarkRead(ctx, &slidetypes.MarkReadRequest{
		Metadata: slidetypes.MarkReadMetadata{IGThreadIGID: meta.IGThreadID},
		Data: slidetypes.MarkReadData{
			MessageID: messageID.ID,
			ItemID:    ptr.Ptr(""),
		},
	})
	if err != nil {
		return wrapInstagramError(err)
	}
	resp2, err := ic.Client.MarkReadValidation(ctx, &slidetypes.MarkReadRequest{
		Metadata: slidetypes.MarkReadMetadata{IGThreadIGID: meta.IGThreadID},
		Data: slidetypes.MarkReadData{
			MessageID:          messageID.ID,
			MessageTimestampMS: jsontime.UnixMilliString{Time: readUpTo.Timestamp},
		},
	})
	if err != nil {
		return wrapInstagramError(err)
	}
	zerolog.Ctx(ctx).Trace().
		Any("mark_read_resp", resp1).
		Any("validation_resp", resp2).
		Msg("Sent read receipt to Instagram")
	return nil
}

func (ic *IGClient) findNewestDisappearingItem(
	ctx context.Context, portalKey networkid.PortalKey, after, upTo time.Time,
) *directtypes.ItemRef {
	if minStart := upTo.Add(-7 * 24 * time.Hour); after.Before(minStart) {
		after = minStart
	}
	parts, err := ic.Main.Bridge.DB.Message.GetMessagesBetweenTimeQuery(ctx, portalKey, after, upTo)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to look up disappearing messages for read receipt")
		return nil
	}
	var newestTS time.Time
	var newest *directtypes.ItemRef
	for _, part := range parts {
		partMeta, ok := part.Metadata.(*metaid.MessageMetadata)
		if !ok || !partMeta.IGDisappearing || partMeta.IGItemID == "" {
			continue
		}
		if newest == nil || !part.Timestamp.Before(newestTS) {
			newestTS = part.Timestamp
			newest = &directtypes.ItemRef{
				ItemID:        partMeta.IGItemID,
				ClientContext: partMeta.IGClientContext,
				ItemType:      partMeta.IGItemType,
			}
		}
	}
	return newest
}

func (ic *IGClient) HandleMatrixViewLimitedMedia(ctx context.Context, msg *bridgev2.MatrixViewLimitedMedia) error {
	msgMeta, ok := msg.Message.Metadata.(*metaid.MessageMetadata)
	if !ok || msgMeta.IGItemID == "" || msgMeta.ViewLimit == 0 {
		return bridgev2.RespError(mautrix.MInvalidParam.WithMessage("Message isn't view-limited media"))
	} else if msg.Content.Type != "count" || msg.Content.Count < 1 || msg.Content.Count > msgMeta.ViewLimit {
		return bridgev2.RespError(mautrix.MInvalidParam.WithMessage("View count must be between 1 and %d", msgMeta.ViewLimit))
	}
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err == nil {
		err = ic.Client.MarkVisualItemSeen(ctx, meta.IGThreadID, msgMeta.IGItemID, msg.Content.Count < msgMeta.ViewLimit)
	}
	if err != nil {
		return wrapInstagramRespError(err)
	}
	return nil
}

func (ic *IGClient) HandleMatrixDeleteChat(ctx context.Context, chat *bridgev2.MatrixDeleteChat) error {
	meta, err := ic.ensureIGID(ctx, chat.Portal)
	if errors.Is(err, instameow.ErrThreadNotFound) {
		zerolog.Ctx(ctx).Debug().Err(err).Msg("Ignoring thread not found error on delete chat request")
		return nil
	} else if err != nil {
		return err
	}
	leftGroup := false
	if chat.Portal.RoomType != database.RoomTypeDM {
		memberInfo, err := ic.Main.Bridge.Matrix.GetMemberInfo(ctx, chat.Portal.MXID, ic.UserLogin.UserMXID)
		if err != nil {
			return fmt.Errorf("failed to get own member info: %w", err)
		} else if memberInfo.Membership == event.MembershipJoin {
			if ic.Client.HasNativeSession() {
				err = ic.Client.LeaveNativeThread(ctx, meta.IGThreadID)
			} else {
				_, err = ic.Client.LeaveGroup(ctx, &slidetypes.LeaveThreadRequest{ThreadID: meta.IGID})
			}
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Msg("Failed to leave group on delete chat request")
			} else {
				leftGroup = true
			}
		}
	}
	if ic.Client.HasNativeSession() {
		err = ic.Client.HideNativeThread(ctx, meta.IGThreadID)
	} else {
		_, err = retryFieldException(ctx, "delete thread", func() (*slidetypes.DeleteThreadResponse, error) {
			return ic.Client.DeleteThread(ctx, &slidetypes.DeleteThreadRequest{
				ThreadID:   meta.IGID,
				MarkAsSpam: false,
			})
		})
	}
	if err != nil && leftGroup {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Ignoring delete thread error after leaving group")
		return nil
	} else if isFieldException(err) {
		resp, fetchErr := retryFieldException(ctx, "delete thread probe", func() (*slidetypes.PaginateMessagesResponse, error) {
			return ic.Client.PaginateMessages(ctx, &slidetypes.PaginateMessagesRequest{
				ThreadID:                meta.IGID,
				FirstN:                  20,
				InitialMessagePageCount: 20,
			})
		})
		if isFieldException(fetchErr) || (fetchErr == nil && (resp == nil || resp.ThreadInfo.AsIGDirectThread == nil)) {
			zerolog.Ctx(ctx).Warn().Err(err).AnErr("fetch_error", fetchErr).
				Msg("Instagram thread inaccessible, deleting chat locally")
			return nil
		}
	}
	return wrapInstagramError(err)
}

func (ic *IGClient) HandleMatrixAcceptMessageRequest(ctx context.Context, msg *bridgev2.MatrixAcceptMessageRequest) error {
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		// TODO treat 404 as success? (thread already deleted)
		return err
	}

	if ic.Client.HasNativeSession() {
		return wrapInstagramError(ic.Client.ApproveNativeThread(ctx, meta.IGThreadID))
	}
	_, err = ic.Client.AcceptMessageRequest(ctx, &slidetypes.AcceptMessageRequestRequest{
		ThreadID:           meta.IGID,
		IGInboxFolder:      nil,
		OfflineThreadingID: strconv.FormatInt(getOTID(msg.InputTransactionID), 10),
	})
	return wrapInstagramError(err)
}

func (ic *IGClient) HandleMatrixDisappearingTimer(ctx context.Context, msg *bridgev2.MatrixDisappearingTimer) (bool, error) {
	if !ic.Client.HasNativeSession() || (msg.Portal.RoomType == database.RoomTypeDM && ic.IsThisUser(ctx, msg.Portal.OtherUserID)) {
		return false, bridgev2.ErrDisappearingTimerUnsupported
	}
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return false, err
	}
	var settings *slidetypes.DMSettings
	switch msg.Content.Timer.Duration {
	case 0:
		settings = &slidetypes.DMSettings{Mode: false, ViewTTLSec: -1}
	case 24 * time.Hour:
		settings = &slidetypes.DMSettings{Mode: true, TTLSec: 604800, ViewTTLSec: 86400}
	case 7 * 24 * time.Hour:
		settings = &slidetypes.DMSettings{Mode: true, TTLSec: 604800, ViewTTLSec: -1}
	default:
		return false, bridgev2.ErrDisappearingTimerUnsupported
	}
	if err = ic.Client.SetNativeDisappearingSettings(ctx, meta.IGThreadID, settings); err != nil {
		return false, wrapInstagramError(err)
	}
	if !settings.Mode {
		meta.IGDMSettings = nil
	} else {
		meta.IGDMSettings = settings
	}
	desired := igconv.DisappearingSetting(settings)
	if msg.Content.Type != desired.Type {
		msg.Portal.Disappear = database.DisappearingSettingFromEvent(msg.Content)
		msg.Portal.UpdateDisappearingSetting(ctx, desired, bridgev2.UpdateDisappearingSettingOpts{
			ExcludeFromTimeline: true,
		})
	} else {
		msg.Portal.Disappear = desired
	}
	return true, nil
}

func (ic *IGClient) HandleMatrixRoomName(ctx context.Context, msg *bridgev2.MatrixRoomName) (bool, error) {
	if msg.Portal.RoomType == database.RoomTypeDM {
		return false, fmt.Errorf("renaming not supported in DMs")
	} else if ic.Client.HasNativeSession() {
		meta, err := ic.ensureIGID(ctx, msg.Portal)
		if err != nil {
			return false, err
		}
		err = ic.Client.UpdateNativeThreadTitle(ctx, meta.IGThreadID, msg.Content.Name)
		return err == nil, wrapInstagramError(err)
	}
	// Note: technically this should use the IGID, but only groups can be renamed
	// and the IGID is always the same as the FB thread key there.
	threadID := strconv.FormatInt(metaid.ParseFBPortalID(msg.Portal.ID), 10)
	err := ic.Client.EditGroupTitle(ctx, threadID, msg.Content.Name)
	return err == nil, wrapInstagramError(err)
}

func (ic *IGClient) HandleMatrixRoomAvatar(ctx context.Context, msg *bridgev2.MatrixRoomAvatar) (bool, error) {
	if msg.Portal.RoomType == database.RoomTypeDM {
		return false, fmt.Errorf("changing avatar not supported in DMs")
	}
	// Note: technically this should use the IGID, but only groups can have avatars
	// and the IGID is always the same as the FB thread key there.
	threadID := strconv.FormatInt(metaid.ParseFBPortalID(msg.Portal.ID), 10)
	if msg.Content.URL == "" {
		err := ic.Client.RemoveGroupAvatar(ctx, threadID)
		if err != nil {
			return false, wrapInstagramError(fmt.Errorf("failed to remove Instagram avatar: %w", err))
		}
		return true, nil
	}
	data, err := ic.Main.Bridge.Bot.DownloadMedia(ctx, msg.Content.URL, nil)
	if err != nil {
		return false, fmt.Errorf("failed to download avatar: %w", err)
	}
	err = ic.Client.EditGroupAvatar(ctx, threadID, data)
	if err != nil {
		return false, wrapInstagramError(fmt.Errorf("failed to set Instagram avatar: %w", err))
	}
	return true, nil
}

func (ic *IGClient) HandleMatrixMembership(ctx context.Context, msg *bridgev2.MatrixMembershipChange) (*bridgev2.MatrixMembershipResult, error) {
	if (msg.Type.IsSelf && msg.OrigSender != nil) || msg.Portal.RoomType == database.RoomTypeDM {
		return nil, nil
	}

	native := ic.Client.HasNativeSession()
	var threadID string
	if native {
		meta, err := ic.ensureIGID(ctx, msg.Portal)
		if err != nil {
			return nil, err
		}
		threadID = meta.IGThreadID
	} else {
		// Note: technically this should use the IGID, but only groups can have member changes
		// and the IGID is always the same as the FB thread key there.
		threadID = strconv.FormatInt(metaid.ParseFBPortalID(msg.Portal.ID), 10)
	}

	var targetID int64
	switch target := msg.Target.(type) {
	case *bridgev2.Ghost:
		targetID = metaid.ParseUserID(target.ID)
	case *bridgev2.UserLogin:
		targetID = metaid.ParseUserLoginID(target.ID)
	default:
		return nil, fmt.Errorf("unknown membership target type %T", target)
	}
	if targetID == 0 {
		return nil, fmt.Errorf("invalid target user ID")
	}
	targetIGID, err := ic.Main.DB.GetIGUserForFBID(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("failed to get IGID for target user: %w", err)
	} else if targetIGID == "" && (!native || msg.Type != bridgev2.Leave) {
		return nil, fmt.Errorf("target user IGID not found")
	}

	switch msg.Type {
	case bridgev2.Invite:
		if native {
			err = ic.Client.AddNativeThreadUser(ctx, threadID, targetIGID)
		} else {
			// TODO sync with thread info?
			//var resp *slidetypes.AddMembersResponse
			_, err = ic.Client.AddMembers(ctx, slidetypes.MakeAddMembersRequest(threadID, targetIGID))
		}
	case bridgev2.Kick:
		if native {
			err = ic.Client.RemoveNativeThreadUser(ctx, threadID, targetIGID)
		} else {
			_, err = ic.Client.RemoveMember(ctx, &slidetypes.RemoveMemberRequest{
				ThreadID: threadID,
				UserIGID: targetIGID,
			})
		}
	case bridgev2.Leave:
		if native {
			err = ic.Client.LeaveNativeThread(ctx, threadID)
		} else {
			_, err = ic.Client.LeaveGroup(ctx, &slidetypes.LeaveThreadRequest{ThreadID: threadID})
		}
	default:
		return nil, nil
	}
	if err != nil {
		return nil, wrapInstagramError(err)
	}
	return &bridgev2.MatrixMembershipResult{}, nil
}

func (ic *IGClient) HandleMatrixTyping(ctx context.Context, msg *bridgev2.MatrixTyping) error {
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return err
	}
	return wrapInstagramError(ic.Client.SetTyping(ctx, meta.IGID, msg.IsTyping))
}

func (ic *IGClient) HandleMute(ctx context.Context, msg *bridgev2.MatrixMute) error {
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return err
	}
	var muteSeconds int
	dur := msg.Content.GetMuteDuration()
	if dur <= 0 {
		muteSeconds = int(dur)
	} else {
		muteSeconds = int(dur.Seconds())
	}
	if ic.Client.HasNativeSession() {
		return wrapInstagramError(ic.Client.MuteNativeThread(ctx, meta.IGThreadID, strconv.FormatInt(getOTID(msg.InputTransactionID), 10), muteSeconds))
	}
	_, err = ic.Client.MuteThread(ctx, &slidetypes.MuteThreadRequest{
		ThreadID:           meta.IGID,
		MuteSeconds:        muteSeconds,
		OfflineThreadingID: strconv.FormatInt(getOTID(msg.InputTransactionID), 10),
	})
	return err
}

func (ic *IGClient) HandleRoomTag(ctx context.Context, msg *bridgev2.MatrixRoomTag) error {
	meta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return err
	}
	_, pinned := msg.Content.Tags[event.RoomTagFavourite]
	if ic.Client.HasNativeSession() {
		return wrapInstagramError(ic.Client.PinNativeThread(ctx, meta.IGThreadID, pinned))
	}
	_, err = ic.Client.PinThread(ctx, &slidetypes.PinThreadRequest{
		ThreadID: meta.IGID,
		Pin:      pinned,
	})
	return err
}

func (ic *IGClient) HandleMatrixBlockUser(ctx context.Context, msg *bridgev2.MatrixBlockUser) error {
	if ic.Client == nil {
		return bridgev2.ErrNotLoggedIn
	}
	if msg.Content.ReportSpam {
		return fmt.Errorf("spam reporting is not supported")
	}
	userID := metaid.ParseUserID(msg.Portal.OtherUserID)
	if userID == 0 {
		return fmt.Errorf("DM recipient is unknown")
	}
	igid, err := ic.Main.DB.GetIGUserForFBID(ctx, userID)
	if err != nil {
		return err
	}
	if igid == "" {
		return fmt.Errorf("recipient Instagram ID is unknown")
	}
	if ic.Client.HasNativeSession() {
		return wrapInstagramError(ic.Client.SetNativeUserBlocked(ctx, igid, msg.Content.Block))
	}
	return wrapInstagramError(ic.Client.SetUserBlocked(ctx, igid, msg.Content.Block))
}
