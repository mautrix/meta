package connector

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"go.mau.fi/util/variationselector"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waMsgApplication"
	waTypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

var (
	_ bridgev2.EditHandlingNetworkAPI            = (*MetaClient)(nil)
	_ bridgev2.ReactionHandlingNetworkAPI        = (*MetaClient)(nil)
	_ bridgev2.RedactionHandlingNetworkAPI       = (*MetaClient)(nil)
	_ bridgev2.ReadReceiptHandlingNetworkAPI     = (*MetaClient)(nil)
	_ bridgev2.ChatViewingNetworkAPI             = (*MetaClient)(nil)
	_ bridgev2.TypingHandlingNetworkAPI          = (*MetaClient)(nil)
	_ bridgev2.MessageRequestAcceptingNetworkAPI = (*MetaClient)(nil)
	_ bridgev2.DeleteChatHandlingNetworkAPI      = (*MetaClient)(nil)
	_ bridgev2.RoomNameHandlingNetworkAPI        = (*MetaClient)(nil)
	_ bridgev2.RoomAvatarHandlingNetworkAPI      = (*MetaClient)(nil)
	_ bridgev2.DisappearTimerChangingNetworkAPI  = (*MetaClient)(nil)
)

var _ bridgev2.TransactionIDGeneratingNetwork = (*MetaConnector)(nil)

func (m *MetaConnector) GenerateTransactionID(userID id.UserID, roomID id.RoomID, eventType event.Type) networkid.RawTransactionID {
	return networkid.RawTransactionID(strconv.FormatInt(methods.GenerateEpochID(), 10))
}

var ErrServerRejectedMessage = bridgev2.WrapErrorInStatus(errors.New("server rejected message")).
	WithMessage("rejected by Facebook, if this keeps happening, check the Facebook website or app for a notice on your account").
	WithStatus(event.MessageStatusFail).
	WithErrorReason(event.MessageStatusNetworkError).
	WithIsCertain(true).
	WithSendNotice(true)

var ErrMessageNotConfirmed = bridgev2.WrapErrorInStatus(errors.New("server didn't confirm message")).
	WithMessage("Facebook didn't confirm that the message was sent").
	WithSendNotice(true)

var ErrNotConnected = bridgev2.WrapErrorInStatus(errors.New("not connected")).WithErrorAsMessage().WithSendNotice(true)

const ConnectWaitTimeout = 1 * time.Minute

const webStanzaIDPlatformBits = 0x1f << 17

func makeWAMessageID(otid int64) waTypes.MessageID {
	return strconv.FormatInt(otid&^webStanzaIDPlatformBits, 10)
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

// Relayed stickers and stickers from packs outside this account's tray are sent as images.
func (m *MetaClient) getTrayStickerID(ctx context.Context, msg *bridgev2.MatrixMessage) int64 {
	info := msg.Content.Info
	if msg.Event.Type != event.EventSticker || msg.OrigSender != nil || !m.LoginMeta.Platform.IsMessenger() ||
		info == nil || info.BridgedSticker == nil || info.BridgedSticker.Network != "facebook" {
		return 0
	}
	packID, ok := strings.CutPrefix(info.BridgedSticker.PackURL, stickerPackURLPrefix)
	stickerID, err := strconv.ParseInt(info.BridgedSticker.ID, 10, 64)
	if !ok || packID == "" || err != nil || stickerID <= 0 {
		return 0
	}
	packs, err := m.getStickerPacks(ctx)
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to check sticker tray, sending sticker as image")
		return 0
	}
	for _, pack := range packs {
		if pack.ID == packID {
			return stickerID
		}
	}
	return 0
}

func (m *MetaClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	if m.LoginMeta.Cookies == nil {
		return nil, bridgev2.ErrNotLoggedIn
	}
	log := zerolog.Ctx(ctx)

	portalMeta := msg.Portal.Metadata.(*metaid.PortalMetadata)
	otid := getOTID(msg.InputTransactionID)

	switch portalMeta.ThreadType {
	case table.ENCRYPTED_OVER_WA_ONE_TO_ONE, table.ENCRYPTED_OVER_WA_GROUP:
		if !m.e2eeConnectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return nil, ErrNotConnected
		}

		waMsg, waMeta, err := m.Main.MsgConv.ToWhatsApp(ctx, msg.Event, msg.Content, msg.Portal, m.E2EEClient, msg.OrigSender != nil, msg.ReplyTo)
		if err != nil {
			return nil, wrapConversionError(fmt.Errorf("failed to convert message: %w", err))
		}
		messageID := makeWAMessageID(otid)
		chatJID := portalMeta.JID(msg.Portal.ID)
		senderJID := m.WADevice.ID
		if waMeta == nil {
			waMeta = &waMsgApplication.MessageApplication_Metadata{}
		}
		resp, err := m.E2EEClient.SendFBMessage(ctx, chatJID, waMsg, waMeta, whatsmeow.SendRequestExtra{
			ID: messageID,
		})
		if err != nil {
			return nil, wrapMetaError(err)
		}
		m.uploadSentMessageToHistory(ctx, chatJID, messageID, "", waMsg, waMeta)
		dbMessageID := metaid.MakeWAMessageID(chatJID, senderJID.ToNonAD(), messageID)
		m.Main.AddMediaEditCache(msg.Portal, dbMessageID, &bridgev2.ConvertedMessagePart{Type: msg.Event.Type, Content: msg.Content})
		return &bridgev2.MatrixMessageResponse{
			DB: &database.Message{
				ID:        dbMessageID,
				SenderID:  networkid.UserID(m.UserLogin.ID),
				Timestamp: resp.Timestamp,
			},
			// Note: WhatsApp timestamps are seconds, but we use unix millis in order to match FB stream orders.
			StreamOrder: resp.Timestamp.UnixMilli(),
		}, nil
	default:
		if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return nil, ErrNotConnected
		}

		stickerID := m.getTrayStickerID(ctx, msg)
		tasks, err := m.Main.MsgConv.ToMeta(
			ctx, m.Client, msg.Event, msg.Content, msg.ReplyTo, msg.ThreadRoot, otid, msg.OrigSender != nil, msg.Portal, stickerID,
		)
		if errors.Is(err, types.ErrPleaseReloadPage) && m.canReconnect() {
			log.Debug().Err(err).Msg("Doing full reconnect and retrying upload")
			m.FullReconnect()
			if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
				return nil, ErrNotConnected
			}
			tasks, err = m.Main.MsgConv.ToMeta(
				ctx, m.Client, msg.Event, msg.Content, msg.ReplyTo, msg.ThreadRoot, otid, msg.OrigSender != nil, msg.Portal, stickerID,
			)
		}
		if errors.Is(err, httpclient.ErrTokenInvalidated) {
			if m.canReconnect() {
				go m.FullReconnect()
			}
			return nil, wrapMetaError(err)
		} else if errors.Is(err, httpclient.ErrConsentRequired) {
			m.permanentErrored.Store(true)
			m.metaState = status.BridgeState{
				StateEvent: status.StateBadCredentials,
				Error:      FBConsentRequired,
				UserAction: status.UserActionRestart,
			}
			m.sendBridgeState(m.metaState)
			return nil, wrapMetaError(err)
		} else if err != nil {
			return nil, wrapConversionError(fmt.Errorf("failed to convert message: %w", err))
		}

		log.UpdateContext(func(c zerolog.Context) zerolog.Context {
			return c.Int64("otid", otid)
		})
		log.Debug().Msg("Sending Matrix message to Meta")

		otidStr := strconv.FormatInt(otid, 10)

		var resp *table.LSTable

		// An attempt that fails after the tasks were written may still have been delivered, so later
		// failures can't be certain either.
		maybeSent := false
		for retries := 0; retries < 5; retries++ {
			if err = m.Client.WaitUntilCanSendMessages(ctx, 15*time.Second); err != nil {
				log.Err(err).Msg("Error waiting to be able to send messages, retrying")
			} else {
				resp, err = m.Client.ExecuteTasks(ctx, tasks...)
				if err == nil {
					break
				}
				log.Err(err).Msg("Failed to send message to Meta, retrying")
				maybeSent = true
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		if err != nil {
			err = wrapMetaError(err)
			if ms, ok := err.(bridgev2.MessageStatus); ok && maybeSent {
				err = ms.WithIsCertain(false)
			}
			return nil, err
		}

		log.Trace().Any("response", resp).Msg("Meta send response")
		log.Debug().Strs("response_table_fields", resp.NonNilFields()).Msg("Got Meta send response")
		var msgID string
		if resp != nil {
			for _, replace := range resp.LSReplaceOptimsiticMessage {
				if replace.OfflineThreadingId == otidStr {
					msgID = replace.MessageId
				}
			}
			if len(msgID) == 0 {
				log.Warn().Any("response", resp).Msg("Message send response didn't include message ID")
				for _, failed := range resp.LSMarkOptimisticMessageFailed {
					log.Warn().Str("message", failed.Message).Msg("Sending message failed (optimistic)")
					return nil, fmt.Errorf("%w: %s", ErrServerRejectedMessage, failed.Message)
				}
				for _, failed := range resp.LSHandleFailedTask {
					log.Warn().Str("message", failed.Message).Msg("Sending message failed (task)")
					return nil, fmt.Errorf("%w: %s", ErrMessageNotConfirmed, failed.Message)
				}
				return nil, fmt.Errorf("%w: message send response didn't include message ID", ErrMessageNotConfirmed)
			}
		}
		var parsedTSTime time.Time
		parsedTS, err := methods.ParseMessageID(msgID)
		if err != nil {
			log.Warn().Err(err).Str("message_id", msgID).Msg("Failed to parse message ID")
			return nil, fmt.Errorf("%w: failed to parse message ID: %v", ErrMessageNotConfirmed, err)
		} else {
			parsedTSTime = time.UnixMilli(parsedTS)
			if parsedTSTime.Before(time.Now().Add(-1 * time.Hour)) {
				log.Warn().
					Time("parsed_ts", parsedTSTime).
					Str("message_id", msgID).
					Msg("Message ID timestamp is too far in the past")
				parsedTSTime = time.Time{}
				parsedTS = 0
			} else if parsedTSTime.After(time.Now().Add(1 * time.Hour)) {
				log.Warn().
					Time("parsed_ts", parsedTSTime).
					Str("message_id", msgID).
					Msg("Message ID timestamp is too far in the future")
				parsedTSTime = time.Time{}
				parsedTS = 0
			}
		}

		dbMessageID := metaid.MakeFBMessageID(msgID)
		m.Main.AddMediaEditCache(msg.Portal, dbMessageID, &bridgev2.ConvertedMessagePart{Type: msg.Event.Type, Content: msg.Content})
		return &bridgev2.MatrixMessageResponse{
			DB: &database.Message{
				ID:        dbMessageID,
				SenderID:  networkid.UserID(m.UserLogin.ID),
				Timestamp: parsedTSTime,
			},
			StreamOrder: parsedTS,
		}, nil
	}
}

func (m *MetaClient) PreHandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	return bridgev2.MatrixReactionPreResponse{
		SenderID:     networkid.UserID(m.UserLogin.ID),
		EmojiID:      "",
		Emoji:        variationselector.Remove(msg.Content.RelatesTo.Key),
		MaxReactions: 1,
	}, nil
}

func wrapReaction(message *waConsumerApplication.ConsumerApplication_ReactionMessage) *waConsumerApplication.ConsumerApplication {
	return &waConsumerApplication.ConsumerApplication{
		Payload: &waConsumerApplication.ConsumerApplication_Payload{
			Payload: &waConsumerApplication.ConsumerApplication_Payload_Content{
				Content: &waConsumerApplication.ConsumerApplication_Content{
					Content: &waConsumerApplication.ConsumerApplication_Content_ReactionMessage{
						ReactionMessage: message,
					},
				},
			},
		},
	}
}

func wrapEdit(message *waConsumerApplication.ConsumerApplication_EditMessage) *waConsumerApplication.ConsumerApplication {
	return &waConsumerApplication.ConsumerApplication{
		Payload: &waConsumerApplication.ConsumerApplication_Payload{
			Payload: &waConsumerApplication.ConsumerApplication_Payload_Content{
				Content: &waConsumerApplication.ConsumerApplication_Content{
					Content: &waConsumerApplication.ConsumerApplication_Content_EditMessage{
						EditMessage: message,
					},
				},
			},
		},
	}
}

func wrapRevoke(message *waConsumerApplication.ConsumerApplication_RevokeMessage) *waConsumerApplication.ConsumerApplication {
	return &waConsumerApplication.ConsumerApplication{
		Payload: &waConsumerApplication.ConsumerApplication_Payload{
			Payload: &waConsumerApplication.ConsumerApplication_Payload_ApplicationData{
				ApplicationData: &waConsumerApplication.ConsumerApplication_ApplicationData{
					ApplicationContent: &waConsumerApplication.ConsumerApplication_ApplicationData_Revoke{
						Revoke: message,
					},
				},
			},
		},
	}
}

func (m *MetaClient) HandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	if m.LoginMeta.Cookies == nil {
		return nil, bridgev2.ErrNotLoggedIn
	}
	switch messageID := metaid.ParseMessageID(msg.TargetMessage.ID).(type) {
	case metaid.ParsedFBMessageID:
		if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return nil, ErrNotConnected
		}
		resp, err := m.Client.ExecuteTasks(ctx, &socket.SendReactionTask{
			ThreadKey:       msg.TargetMessage.Metadata.(*metaid.MessageMetadata).GetFBThreadKey(msg.Portal.ID),
			TimestampMs:     msg.Event.Timestamp,
			MessageID:       messageID.ID,
			Reaction:        msg.PreHandleResp.Emoji,
			ActorID:         metaid.ParseUserID(msg.PreHandleResp.SenderID),
			SyncGroup:       1,
			SendAttribution: table.MESSENGER_INBOX_IN_THREAD,
		})
		if err != nil {
			return nil, wrapMetaError(err)
		}
		// TODO fail if response doesn't contain LSReplaceOptimisticReaction?
		zerolog.Ctx(ctx).Trace().Any("response", resp).Msg("Meta reaction response")
		return &database.Reaction{}, nil
	case metaid.ParsedWAMessageID:
		if !m.e2eeConnectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return nil, ErrNotConnected
		}
		consumerMsg := wrapReaction(&waConsumerApplication.ConsumerApplication_ReactionMessage{
			Key:               m.messageIDToWAKey(messageID),
			Text:              ptr.Ptr(msg.PreHandleResp.Emoji),
			SenderTimestampMS: ptr.Ptr(msg.Event.Timestamp),
		})
		portalJID := msg.Portal.Metadata.(*metaid.PortalMetadata).JID(msg.Portal.ID)
		resp, err := m.E2EEClient.SendFBMessage(ctx, portalJID, consumerMsg, nil, whatsmeow.SendRequestExtra{
			ID: makeWAMessageID(getOTID(msg.InputTransactionID)),
		})
		zerolog.Ctx(ctx).Trace().Any("response", resp).Msg("WhatsApp reaction response")
		return nil, wrapMetaError(err)
	default:
		return nil, fmt.Errorf("invalid message ID")
	}
}

func (m *MetaClient) HandleMatrixReactionRemove(ctx context.Context, msg *bridgev2.MatrixReactionRemove) error {
	if m.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	switch messageID := metaid.ParseMessageID(msg.TargetReaction.MessageID).(type) {
	case metaid.ParsedFBMessageID:
		if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return ErrNotConnected
		}
		target, err := m.Main.Bridge.DB.Message.GetPartByID(ctx, msg.Portal.Receiver, msg.TargetReaction.MessageID, msg.TargetReaction.MessagePartID)
		if err != nil {
			return err
		} else if target == nil {
			return fmt.Errorf("reaction target message not found")
		}
		resp, err := m.Client.ExecuteTasks(ctx, &socket.SendReactionTask{
			ThreadKey:       target.Metadata.(*metaid.MessageMetadata).GetFBThreadKey(msg.Portal.ID),
			TimestampMs:     msg.Event.Timestamp,
			MessageID:       messageID.ID,
			Reaction:        "",
			ActorID:         metaid.ParseUserID(msg.TargetReaction.SenderID),
			SyncGroup:       1,
			SendAttribution: table.MESSENGER_INBOX_IN_THREAD,
		})
		if err != nil {
			return wrapMetaError(err)
		}
		zerolog.Ctx(ctx).Trace().Any("response", resp).Msg("Meta reaction remove response")
		return nil
	case metaid.ParsedWAMessageID:
		if !m.e2eeConnectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return ErrNotConnected
		}
		consumerMsg := wrapReaction(&waConsumerApplication.ConsumerApplication_ReactionMessage{
			Key:               m.messageIDToWAKey(messageID),
			Text:              ptr.Ptr(""),
			SenderTimestampMS: ptr.Ptr(msg.Event.Timestamp),
		})
		portalJID := msg.Portal.Metadata.(*metaid.PortalMetadata).JID(msg.Portal.ID)
		resp, err := m.E2EEClient.SendFBMessage(ctx, portalJID, consumerMsg, nil, whatsmeow.SendRequestExtra{
			ID: makeWAMessageID(getOTID(msg.InputTransactionID)),
		})
		zerolog.Ctx(ctx).Trace().Any("response", resp).Msg("WhatsApp reaction response")
		return wrapMetaError(err)
	default:
		return fmt.Errorf("invalid message ID")
	}
}

func (m *MetaClient) HandleMatrixEdit(ctx context.Context, edit *bridgev2.MatrixEdit) error {
	if edit.EditTarget.Metadata.(*metaid.MessageMetadata).PollResponse {
		return bridgev2.ErrEditsNotSupported
	}
	if m.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	log := zerolog.Ctx(ctx)
	otid := getOTID(edit.InputTransactionID)
	switch messageID := metaid.ParseMessageID(edit.EditTarget.ID).(type) {
	case metaid.ParsedFBMessageID:
		if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return ErrNotConnected
		}
		fakeSendTasks, err := m.Main.MsgConv.ToMeta(
			ctx, m.Client, edit.Event, edit.Content, nil, nil, otid, false, edit.Portal, 0,
		)
		if err != nil {
			return wrapConversionError(fmt.Errorf("failed to convert message: %w", err))
		}

		fakeTask := fakeSendTasks[0].(*socket.SendMessageTask)

		editTask := &socket.EditMessageTask{
			MessageID: messageID.ID,
			Text:      fakeTask.Text,
		}

		newEditCount := int64(edit.EditTarget.EditCount) + 1

		// This channel will receive any extra edit responses we receive that AREN'T listed
		// as responses for the edit request we are about to submit. Sometimes you submit a
		// request ID for an edit and you get a response for that request ID indicating your
		// edit was reverted, but it actually wasn't, and you get a subsequent message, not
		// associated with your request ID, telling you that the edit was successful. So in
		// case the normal response is bad, we have to wait a bit to see if there is a
		// follow-up response that corrects it. AFAICT, there is no way to look at the
		// initial response and tell if it is real or fake. ^_^
		cursedExtraEdits := make(chan *FBEditEvent, 5)
		m.editChannels.Set(editTask.MessageID, cursedExtraEdits)
		defer m.editChannels.Delete(editTask.MessageID)

		var resp *table.LSTable
		resp, err = m.Client.ExecuteTasks(ctx, editTask)
		log.Trace().Any("response", resp).Msg("Meta edit response")
		if err != nil {
			return wrapMetaError(fmt.Errorf("failed to send edit to Meta: %w", err))
		}

		if len(resp.LSEditMessage) == 0 {
			log.Debug().Msg("Edit response didn't contain new edit?")
			return nil
		}
		editMsg := resp.LSEditMessage[0]

		if editMsg.MessageID != editTask.MessageID {
			log.Debug().Msg("Edit response contained different message ID")
			return nil
		}

		if editMsg.Text != editTask.Text {
			log.Warn().Msg("Server returned edit with different text, waiting to see if this is corrected")
			// Wait at most 5 seconds for a success acknowledgment to show up. It
			// usually shows up after around 100ms, but in case of network delays, it
			// could be longer. Abort immediately in case we do receive a success
			// acknowledgment, so that the delay only occurs in the rare case that an
			// edit actually is rejected.
			after := time.After(5 * time.Second)
		loop:
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-after:
					log.Warn().Msg("Timed out waiting for edit correction, edit was actually rejected")
					return fmt.Errorf("edit reverted")
				case newEditMsg := <-cursedExtraEdits:
					if newEditMsg.Text == editTask.Text {
						log.Info().Msg("Server accepted edit after previously rejecting it")
						editMsg = newEditMsg.LSEditMessage
						break loop
					} else {
						log.Warn().Msg("Server returned another edit with different text, continuing to wait")
					}
				}
			}
		}

		if editMsg.EditCount != newEditCount {
			log.Warn().
				Int64("expected_edit_count", newEditCount).
				Int64("actual_edit_count", resp.LSEditMessage[0].EditCount).
				Msg("Edit count mismatch")
		}
		edit.EditTarget.EditCount = int(editMsg.EditCount)

		return nil
	case metaid.ParsedWAMessageID:
		if !m.e2eeConnectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return ErrNotConnected
		}
		consumerMsg := wrapEdit(&waConsumerApplication.ConsumerApplication_EditMessage{
			Key:         m.messageIDToWAKey(messageID),
			Message:     m.Main.MsgConv.TextToWhatsApp(ctx, edit.Portal, edit.Content),
			TimestampMS: ptr.Ptr(edit.Event.Timestamp),
		})
		edit.EditTarget.Metadata.(*metaid.MessageMetadata).EditTimestamp = edit.Event.Timestamp
		portalJID := edit.Portal.Metadata.(*metaid.PortalMetadata).JID(edit.Portal.ID)
		resp, err := m.E2EEClient.SendFBMessage(ctx, portalJID, consumerMsg, nil, whatsmeow.SendRequestExtra{
			ID: makeWAMessageID(otid),
		})
		log.Trace().Any("response", resp).Msg("WhatsApp edit response")
		return wrapMetaError(err)
	default:
		return fmt.Errorf("invalid message ID")
	}
}

func (m *MetaClient) HandleMatrixMessageRemove(ctx context.Context, msg *bridgev2.MatrixMessageRemove) error {
	if msg.TargetMessage.Metadata.(*metaid.MessageMetadata).PollResponse {
		return bridgev2.ErrRedactionsNotSupported
	}
	if m.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	log := zerolog.Ctx(ctx)
	switch messageID := metaid.ParseMessageID(msg.TargetMessage.ID).(type) {
	case metaid.ParsedFBMessageID:
		if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return ErrNotConnected
		}
		resp, err := m.Client.ExecuteTasks(ctx, &socket.DeleteMessageTask{MessageId: messageID.ID})
		// TODO does the response data need to be checked?
		log.Trace().Any("response", resp).Msg("Meta delete response")
		return wrapMetaError(err)
	case metaid.ParsedWAMessageID:
		if !m.e2eeConnectWaiter.WaitTimeout(ConnectWaitTimeout) {
			return ErrNotConnected
		}
		consumerMsg := wrapRevoke(&waConsumerApplication.ConsumerApplication_RevokeMessage{
			Key: m.messageIDToWAKey(messageID),
		})
		portalJID := msg.Portal.Metadata.(*metaid.PortalMetadata).JID(msg.Portal.ID)
		revokeID := makeWAMessageID(getOTID(msg.InputTransactionID))
		waMeta := &waMsgApplication.MessageApplication_Metadata{}
		resp, err := m.E2EEClient.SendFBMessage(ctx, portalJID, consumerMsg, waMeta, whatsmeow.SendRequestExtra{
			ID: revokeID,
		})
		log.Trace().Any("response", resp).Msg("WhatsApp delete response")
		if err != nil {
			return wrapMetaError(err)
		}
		m.uploadSentMessageToHistory(ctx, portalJID, revokeID, messageID.ID, consumerMsg, waMeta)
		return nil
	default:
		return fmt.Errorf("invalid message ID")
	}
}

func (m *MetaClient) HandleMatrixReadReceipt(ctx context.Context, receipt *bridgev2.MatrixReadReceipt) error {
	if m.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	}
	if receipt.Receipt.IsThread() || !receipt.ReadUpTo.After(receipt.LastRead) {
		return nil
	}
	go m.syncStaleCommunityPortal(m.Main.Bridge.BackgroundCtx, receipt.Portal)
	if receipt.LastRead.IsZero() {
		receipt.LastRead = receipt.ReadUpTo.Add(-5 * time.Second)
	}
	messages, err := receipt.Portal.Bridge.DB.Message.GetMessagesBetweenTimeQuery(ctx, receipt.Portal.PortalKey, receipt.LastRead, receipt.ReadUpTo)
	if err != nil {
		return fmt.Errorf("failed to get messages to mark as read: %w", err)
	} else if len(messages) == 0 {
		return nil
	}
	log := zerolog.Ctx(ctx)
	log.Trace().
		Time("last_read", receipt.LastRead).
		Time("read_up_to", receipt.ReadUpTo).
		Int("message_count", len(messages)).
		Msg("Handling read receipt")
	portalMeta := receipt.Portal.Metadata.(*metaid.PortalMetadata)
	if portalMeta.FBThreadKey == 0 && portalMeta.ThreadType == table.ENCRYPTED_OVER_WA_ONE_TO_ONE && !receipt.Implicit && !receipt.Portal.MessageRequest {
		m.fetchHybridThreadKey(ctx, receipt.Portal, receipt.ReadUpTo)
	}
	waMessagesToRead := make(map[waTypes.JID][]string)
	fbMessagesToRead := make(map[int64]time.Time)
	for _, msg := range messages {
		switch messageID := metaid.ParseMessageID(msg.ID).(type) {
		case metaid.ParsedFBMessageID:
			threadKey := msg.Metadata.(*metaid.MessageMetadata).GetFBThreadKey(msg.Room.ID)
			if fbMessagesToRead[threadKey].Before(msg.Timestamp) {
				fbMessagesToRead[threadKey] = msg.Timestamp
			}
		case metaid.ParsedWAMessageID:
			readTS := msg.Timestamp
			if readTS.Nanosecond() == 0 {
				readTS = readTS.Add(999 * time.Millisecond)
			}
			if portalMeta.FBThreadKey != 0 && fbMessagesToRead[portalMeta.FBThreadKey].Before(readTS) {
				fbMessagesToRead[portalMeta.FBThreadKey] = readTS
			}
			if msg.SenderID == networkid.UserID(m.UserLogin.ID) {
				continue
			}
			var key waTypes.JID
			// In group chats, group receipts by sender. In DMs, just use blank key (no participant field).
			if messageID.Sender != messageID.Chat {
				key = messageID.Sender
			}
			waMessagesToRead[key] = append(waMessagesToRead[key], messageID.ID)
		}
	}
	for threadID, fbMessageToReadTS := range fbMessagesToRead {
		if threadID == 0 || receipt.Implicit {
			continue
		}
		var syncGroup int64 = 1
		if threadID == portalMeta.FBThreadKey {
			syncGroup = 95
		}
		// TODO set sync group to 104 for community groups?
		resp, err := m.Client.ExecuteTasks(ctx, &socket.ThreadMarkReadTask{
			ThreadId:            threadID,
			LastReadWatermarkTs: fbMessageToReadTS.UnixMilli(),
			SyncGroup:           syncGroup,
		})
		log.Trace().Any("response", resp).Msg("Read receipt send response")
		if err != nil {
			log.Err(err).Time("read_watermark", fbMessageToReadTS).Msg("Failed to send read receipt")
		} else {
			log.Debug().Time("read_watermark", fbMessageToReadTS).Msg("Read receipt sent")
		}
	}
	portalJID := portalMeta.JID(receipt.Portal.ID)
	if len(waMessagesToRead) > 0 && !portalJID.IsEmpty() {
		for messageSender, ids := range waMessagesToRead {
			err = m.E2EEClient.MarkRead(ctx, ids, receipt.Receipt.Timestamp, portalJID, messageSender)
			if err != nil {
				log.Err(err).Strs("ids", ids).Msg("Failed to mark messages as read")
			}
		}
	}
	return nil
}

func (m *MetaClient) startHybridThreadKeyRequest(threadJID int64, bumpTS time.Time) bool {
	if threadJID == 0 || networkid.UserLoginID(strconv.FormatInt(threadJID, 10)) == m.UserLogin.ID {
		return false
	}
	if bumpTS.IsZero() || m.Client == nil || !m.connectWaiter.IsSet() {
		return false
	}
	return m.requestedHybridKeys.Add(threadJID)
}

func (m *MetaClient) runHybridThreadKeyRequest(ctx context.Context, threadJID int64, bumpTS time.Time) int64 {
	log := zerolog.Ctx(ctx)
	fbThreadKey, err := m.CreateWhatsAppDM(ctx, threadJID, bumpTS)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to fetch hybrid thread key")
		m.requestedHybridKeys.Remove(threadJID)
		return 0
	} else if fbThreadKey == 0 {
		log.Warn().Msg("Didn't get a hybrid thread key")
		return 0
	}
	log.Debug().Int64("fb_thread_key", fbThreadKey).Msg("Fetched hybrid thread key")
	if err = m.Main.DB.PutHybridThreadMapping(ctx, m.UserLogin.ID, fbThreadKey, threadJID, int64(table.ENCRYPTED_OVER_WA_ONE_TO_ONE)); err != nil {
		log.Warn().Err(err).Msg("Failed to persist hybrid thread mapping")
	}
	return fbThreadKey
}

func (m *MetaClient) requestHybridThreadKeyAsync(threadJID int64, bumpTS time.Time) {
	if !m.startHybridThreadKeyRequest(threadJID, bumpTS) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.Main.Bridge.BackgroundCtx, ConnectWaitTimeout)
		defer cancel()
		log := m.UserLogin.Log.With().Int64("thread_jid", threadJID).Logger()
		m.runHybridThreadKeyRequest(log.WithContext(ctx), threadJID, bumpTS)
	}()
}

func (m *MetaClient) fetchHybridThreadKey(ctx context.Context, portal *bridgev2.Portal, bumpTS time.Time) {
	log := zerolog.Ctx(ctx)
	threadJID := metaid.ParseFBPortalID(portal.ID)
	if networkid.UserLoginID(portal.ID) == m.UserLogin.ID {
		return
	}
	fbThreadKey, _, err := m.Main.DB.GetHybridThreadInfoByJID(ctx, m.UserLogin.ID, threadJID)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to get persisted hybrid thread key")
	}
	if fbThreadKey == 0 {
		if !m.startHybridThreadKeyRequest(threadJID, bumpTS) {
			return
		}
		fbThreadKey = m.runHybridThreadKeyRequest(ctx, threadJID, bumpTS)
		if fbThreadKey == 0 {
			return
		}
	}
	portal.Metadata.(*metaid.PortalMetadata).FBThreadKey = fbThreadKey
	err = portal.Save(ctx)
	if err != nil {
		log.Err(err).Msg("Failed to save portal after fetching hybrid thread key")
	}
}

func (m *MetaClient) clearHybridMessageRequest(ctx context.Context, portal *bridgev2.Portal) {
	portalMeta := portal.Metadata.(*metaid.PortalMetadata)
	fbThreadKey := portalMeta.FBThreadKey
	if fbThreadKey == 0 {
		var err error
		fbThreadKey, _, err = m.Main.DB.GetHybridThreadInfoByJID(ctx, m.UserLogin.ID, metaid.ParseFBPortalID(portal.ID))
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get persisted hybrid thread key")
			return
		}
	}
	if fbThreadKey != 0 {
		if err := m.Main.DB.SetHybridThreadMessageRequest(ctx, m.UserLogin.ID, fbThreadKey, false); err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to clear persisted hybrid message request status")
		}
	}
}

func (m *MetaClient) hasRepliedToPortal(ctx context.Context, portal *bridgev2.Portal) bool {
	if portal == nil || portal.MXID == "" {
		return false
	}
	msgs, err := portal.Bridge.DB.Message.GetLastNInPortal(ctx, portal.PortalKey, 20)
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to check recent messages in portal")
		return false
	}
	selfID := networkid.UserID(m.UserLogin.ID)
	for _, msg := range msgs {
		if msg.SenderID != selfID || strings.HasPrefix(string(msg.MXID), "~fake:") {
			continue
		}
		if waID, ok := metaid.ParseMessageID(msg.ID).(metaid.ParsedWAMessageID); ok && strings.HasPrefix(waID.ID, "call-") {
			continue
		}
		return true
	}
	return false
}

// Note: the handling of typing notifications for facebook E2EE is
// very similar to the handling of typing notifications in the
// whatsapp bridge, because they both use the same API.

func (m *MetaClient) HandleMatrixViewingChat(ctx context.Context, msg *bridgev2.MatrixViewingChat) error {
	go m.syncStaleCommunityPortal(m.Main.Bridge.BackgroundCtx, msg.Portal)
	if m.E2EEClient == nil {
		return nil
	}

	// WhatsApp only sends typing notifications if the user is set
	// to online, and Facebook uses WhatsApp for E2EE chats,
	// therefore we need to set online status for typing
	// notifications to work properly.
	presence := waTypes.PresenceUnavailable
	if msg.Portal != nil {
		portalMeta := msg.Portal.Metadata.(*metaid.PortalMetadata)
		if portalMeta.ThreadType.IsWhatsApp() {
			presence = waTypes.PresenceAvailable
		}
	}

	if m.waLastPresence != presence {
		err := m.updateWAPresence(ctx, presence)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to set presence when viewing chat")
		}
	}

	// No codepaths where we return an error, yet
	return nil
}

func (m *MetaClient) HandleMatrixTyping(ctx context.Context, msg *bridgev2.MatrixTyping) error {
	portalMeta := msg.Portal.Metadata.(*metaid.PortalMetadata)
	if portalMeta.ThreadType.IsWhatsApp() {
		portalJID := msg.Portal.Metadata.(*metaid.PortalMetadata).JID(msg.Portal.ID)
		var chatPresence waTypes.ChatPresence
		var mediaPresence waTypes.ChatPresenceMedia
		if msg.IsTyping {
			chatPresence = waTypes.ChatPresenceComposing
		} else {
			chatPresence = waTypes.ChatPresencePaused
		}
		switch msg.Type {
		case bridgev2.TypingTypeText:
			mediaPresence = waTypes.ChatPresenceMediaText
		case bridgev2.TypingTypeRecordingMedia:
			mediaPresence = waTypes.ChatPresenceMediaAudio
		case bridgev2.TypingTypeUploadingMedia:
			return nil
		}

		if m.Main.Config.SendPresenceOnTyping {
			err := m.updateWAPresence(ctx, waTypes.PresenceAvailable)
			if err != nil {
				zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to set presence on typing")
			}
		}
		return wrapMetaError(m.E2EEClient.SendChatPresence(ctx, portalJID, chatPresence, mediaPresence))
	}
	threadID := metaid.ParseFBPortalID(msg.Portal.ID)
	isGroupThread := int64(1)
	if portalMeta.ThreadType.IsOneToOne() {
		isGroupThread = 0
	}
	isTyping := int64(0)
	if msg.IsTyping {
		isTyping = 1
	}
	return wrapMetaError(m.Client.ExecuteStatelessTask(ctx, &socket.UpdatePresenceTask{
		ThreadKey:     threadID,
		IsGroupThread: isGroupThread,
		IsTyping:      isTyping,
		Attribution:   0,
		SyncGroup:     1,
		ThreadType:    int64(portalMeta.ThreadType),
	}))
}

func (t *MetaClient) HandleMatrixDeleteChat(ctx context.Context, chat *bridgev2.MatrixDeleteChat) error {
	portalMeta := chat.Portal.Metadata.(*metaid.PortalMetadata)
	platform := t.LoginMeta.Platform
	threadID := metaid.ParseFBPortalID(chat.Portal.ID)

	zerolog.Ctx(ctx).Info().
		Int64("thread_id", threadID).
		Any("platform", platform).
		Bool("is_whatsapp_e2ee", portalMeta.ThreadType.IsWhatsApp()).
		Msg("Deleting chat")

	if chat.Portal.RoomType != database.RoomTypeDM {
		memberInfo, err := t.Main.Bridge.Matrix.GetMemberInfo(ctx, chat.Portal.MXID, t.UserLogin.UserMXID)
		if err != nil {
			return fmt.Errorf("failed to get own member info: %w", err)
		} else if memberInfo.Membership == event.MembershipJoin {
			if portalMeta.ThreadType == table.ENCRYPTED_OVER_WA_GROUP {
				err = t.E2EEClient.LeaveGroup(ctx, portalMeta.JID(chat.Portal.ID))
			} else {
				_, err = t.Client.ExecuteTasks(ctx, &socket.RemoveParticipantTask{
					ThreadID:  threadID,
					ContactID: metaid.ParseUserLoginID(t.UserLogin.ID),
					SyncGroup: 1,
				})
			}
			if err != nil {
				return wrapMetaError(fmt.Errorf("failed to leave group before deleting chat: %w", err))
			}
		}
	}

	syncGroup := int64(1)
	if portalMeta.ThreadType.IsWhatsApp() && portalMeta.FBThreadKey != 0 {
		threadID = portalMeta.FBThreadKey
		syncGroup = 95
	}
	_, err := t.Client.ExecuteTasks(ctx, &socket.DeleteThreadTask{
		ThreadKey:  threadID,
		RemoveType: 0,
		SyncGroup:  syncGroup,
	})
	return wrapMetaError(err)
}

func (m *MetaClient) HandleMatrixAcceptMessageRequest(ctx context.Context, msg *bridgev2.MatrixAcceptMessageRequest) error {
	threadID := metaid.ParseFBPortalID(msg.Portal.ID)
	platform := m.LoginMeta.Platform

	// Hybrid (E2EE) threads must be accepted in sync group 95 using their original Facebook thread
	// key rather than the WhatsApp thread JID the portal is keyed by.
	portalMeta := msg.Portal.Metadata.(*metaid.PortalMetadata)
	threadKey := threadID
	syncGroup := int64(1)
	if portalMeta.ThreadType.IsWhatsApp() {
		if portalMeta.FBThreadKey == 0 {
			if fbKey, _, err := m.Main.DB.GetHybridThreadInfoByJID(ctx, m.UserLogin.ID, threadID); err != nil {
				zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get persisted hybrid thread key")
			} else if fbKey != 0 {
				portalMeta.FBThreadKey = fbKey
				if err = msg.Portal.Save(ctx); err != nil {
					zerolog.Ctx(ctx).Err(err).Msg("Failed to save portal after restoring hybrid thread key")
				}
			}
		}
		if portalMeta.FBThreadKey != 0 {
			threadKey = portalMeta.FBThreadKey
			syncGroup = 95
		}
	}

	zerolog.Ctx(ctx).Info().
		Int64("thread_id", threadID).
		Int64("thread_key", threadKey).
		Int64("sync_group", syncGroup).
		Any("platform", platform).
		Bool("implicit", msg.Content != nil && msg.Content.IsImplicit).
		Msg("Accepting message request")
	_, err := m.Client.ExecuteTasks(ctx, &socket.AcceptMessageRequestTask{
		ThreadKey: threadKey,
		SyncGroup: syncGroup,
	})
	if err == nil {
		m.clearHybridMessageRequest(ctx, msg.Portal)
	}
	return wrapMetaError(err)
}

var _ bridgev2.MuteHandlingNetworkAPI = (*MetaClient)(nil)

func (m *MetaClient) HandleMute(ctx context.Context, msg *bridgev2.MatrixMute) error {
	portalMeta := msg.Portal.Metadata.(*metaid.PortalMetadata)
	threadKey := metaid.ParseFBPortalID(msg.Portal.ID)
	syncGroup := int64(1)
	if portalMeta.ThreadType.IsWhatsApp() {
		if portalMeta.FBThreadKey == 0 {
			return fmt.Errorf("encrypted chat has no Messenger thread key")
		}
		threadKey = portalMeta.FBThreadKey
		syncGroup = 95
	}
	var muteExpireTimeMS int64
	if mutedUntil := msg.Content.GetMutedUntilTime(); mutedUntil == event.MutedForever {
		muteExpireTimeMS = -1
	} else if mutedUntil.After(time.Now()) {
		muteExpireTimeMS = mutedUntil.UnixMilli()
	}
	resp, err := m.Client.ExecuteTasks(ctx, &socket.MuteThreadTask{
		ThreadKey:        threadKey,
		MuteExpireTimeMS: muteExpireTimeMS,
		SyncGroup:        syncGroup,
	}, &socket.MuteCallsFromThreadTask{
		ThreadKey:             threadKey,
		MuteCallsExpireTimeMS: muteExpireTimeMS,
		RequestID:             uuid.NewString(),
		SyncGroup:             syncGroup,
	})
	if err == nil && len(resp.LSIssueNewError) > 0 {
		err = fmt.Errorf("%w: %s", ErrServerRejectedMessage, resp.LSIssueNewError[0].ErrorMessage)
	}
	return wrapMetaError(err)
}

func (m *MetaClient) HandleMatrixRoomName(ctx context.Context, msg *bridgev2.MatrixRoomName) (bool, error) {
	if msg.Portal.RoomType == database.RoomTypeDM {
		return false, fmt.Errorf("renaming not supported in DMs")
	}
	_, err := m.Client.ExecuteTasks(ctx, &socket.RenameThreadTask{
		ThreadKey:  metaid.ParseFBPortalID(msg.Portal.ID),
		ThreadName: msg.Content.Name,
		SyncGroup:  1,
	})
	if err != nil {
		return false, wrapMetaError(err)
	}
	return true, nil
}

func (m *MetaClient) HandleMatrixDisappearingTimer(ctx context.Context, msg *bridgev2.MatrixDisappearingTimer) (bool, error) {
	portalMeta := msg.Portal.Metadata.(*metaid.PortalMetadata)
	if portalMeta.ThreadType != table.ENCRYPTED_OVER_WA_ONE_TO_ONE {
		return false, fmt.Errorf("disappearing timer can only be changed in encrypted DMs")
	} else if !m.e2eeConnectWaiter.WaitTimeout(ConnectWaitTimeout) {
		return false, ErrNotConnected
	}
	_, err := m.E2EEClient.SendFBMessage(ctx, portalMeta.JID(msg.Portal.ID), nil, &waMsgApplication.MessageApplication_Metadata{
		Ephemeral: &waMsgApplication.MessageApplication_Metadata_ChatEphemeralSetting{
			ChatEphemeralSetting: &waMsgApplication.MessageApplication_EphemeralSetting{
				EphemeralExpiration:     proto.Uint32(uint32(msg.Content.Timer.Seconds())),
				EphemeralityType:        waMsgApplication.MessageApplication_EphemeralSetting_UNKNOWN.Enum(),
				IsEphemeralSettingReset: proto.Bool(false),
			},
		},
	})
	if err != nil {
		return false, wrapMetaError(err)
	}
	portalMeta.EphemeralSettingTimestamp = msg.Event.Timestamp
	msg.Portal.Disappear = database.DisappearingSettingFromEvent(msg.Content)
	return true, nil
}

func (m *MetaClient) HandleMatrixRoomAvatar(ctx context.Context, msg *bridgev2.MatrixRoomAvatar) (bool, error) {
	if msg.Portal.RoomType == database.RoomTypeDM {
		return false, fmt.Errorf("changing avatar not supported in DMs")
	} else if m.Client == nil {
		return false, bridgev2.ErrNotLoggedIn
	}
	threadID := metaid.ParseFBPortalID(msg.Portal.ID)
	var imageID int64
	if msg.Content.URL != "" {
		var err error
		imageID, err = mediadl.ReuploadFileToMeta(ctx, m.Client.GetHTTP(), m.Client.MessengerLite.GetNativeSession(), msg.Portal, &event.MessageEventContent{
			MsgType:  event.MsgImage,
			URL:      msg.Content.URL,
			FileName: "avatar.jpg",
			Info:     &event.FileInfo{},
		})
		if err != nil {
			return false, wrapMetaError(fmt.Errorf("failed to upload avatar: %w", err))
		}
		if imageID == 0 {
			return false, fmt.Errorf("no image ID received from upload")
		}
	}
	resp, err := m.Client.ExecuteTasks(ctx, &socket.SetThreadImageTask{
		ThreadKey: threadID,
		ImageID:   imageID,
		SyncGroup: 1,
	})
	if err == nil && len(resp.LSIssueNewError) > 0 {
		err = fmt.Errorf("%w: %s", ErrServerRejectedMessage, resp.LSIssueNewError[0].ErrorMessage)
	}
	if err != nil {
		return false, wrapMetaError(err)
	}
	// TODO update portal metadata
	return true, nil
}

func (m *MetaClient) HandleMatrixMembership(ctx context.Context, msg *bridgev2.MatrixMembershipChange) (*bridgev2.MatrixMembershipResult, error) {
	if (msg.Type.IsSelf && msg.OrigSender != nil) || msg.Portal.RoomType == database.RoomTypeDM {
		return nil, nil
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

	portalMeta := msg.Portal.Metadata.(*metaid.PortalMetadata)
	if portalMeta.ThreadType == table.ENCRYPTED_OVER_WA_GROUP {
		portalJID := portalMeta.JID(msg.Portal.ID)
		targetJID := waTypes.NewJID(strconv.FormatInt(targetID, 10), waTypes.MessengerServer)
		var action whatsmeow.ParticipantChange
		switch msg.Type {
		case bridgev2.Invite:
			action = whatsmeow.ParticipantChangeAdd
		case bridgev2.Kick:
			action = whatsmeow.ParticipantChangeRemove
		case bridgev2.Leave:
			return nil, wrapMetaError(m.E2EEClient.LeaveGroup(ctx, portalJID))
		default:
			return nil, nil
		}
		resp, err := m.E2EEClient.UpdateGroupParticipants(ctx, portalJID, []waTypes.JID{targetJID}, action)
		if err != nil {
			return nil, wrapMetaError(err)
		} else if len(resp) == 0 {
			return nil, fmt.Errorf("no response for participant change")
		} else if resp[0].Error != 0 {
			return nil, fmt.Errorf("failed to change participant: code %d", resp[0].Error)
		}
		return &bridgev2.MatrixMembershipResult{RedirectTo: metaid.MakeWAUserID(resp[0].JID)}, nil
	}

	threadID := metaid.ParseFBPortalID(msg.Portal.ID)
	var task socket.Task
	switch msg.Type {
	case bridgev2.Invite:
		task = &socket.AddParticipantsTask{
			ThreadKey:  threadID,
			ContactIDs: []int64{targetID},
			SyncGroup:  1,
		}
	case bridgev2.Kick, bridgev2.Leave:
		task = &socket.RemoveParticipantTask{
			ThreadID:  threadID,
			ContactID: targetID,
			SyncGroup: 1,
		}
	default:
		return nil, nil
	}
	_, err := m.Client.ExecuteTasks(ctx, task)
	if err != nil {
		return nil, wrapMetaError(err)
	}
	return &bridgev2.MatrixMembershipResult{}, nil
}

var _ bridgev2.PowerLevelHandlingNetworkAPI = (*MetaClient)(nil)

var ErrUnsupportedPowerLevelChange = bridgev2.WrapErrorInStatus(errors.New("only admin and regular member levels are supported in Messenger groups")).
	WithIsCertain(true).
	WithErrorAsMessage().
	WithStatus(event.MessageStatusFail).
	WithErrorReason(event.MessageStatusUnsupported)

func (m *MetaClient) HandleMatrixPowerLevels(ctx context.Context, msg *bridgev2.MatrixPowerLevelChange) (bool, error) {
	if !m.LoginMeta.Platform.IsMessenger() || msg.Portal.Metadata.(*metaid.PortalMetadata).ThreadType != table.GROUP_THREAD {
		return false, bridgev2.ErrPowerLevelsNotSupported
	}
	threadID := metaid.ParseFBPortalID(msg.Portal.ID)
	tasks := make([]socket.Task, 0, len(msg.Users))
	for _, change := range msg.Users {
		wasAdmin := change.OrigLevel >= powerGroupAdmin
		isAdmin := change.NewIsSet && change.NewLevel >= powerGroupModerator
		if wasAdmin == isAdmin {
			return false, ErrUnsupportedPowerLevelChange
		}
		var contactID int64
		switch target := change.Target.(type) {
		case *bridgev2.Ghost:
			contactID = metaid.ParseUserID(target.ID)
		case *bridgev2.UserLogin:
			contactID = metaid.ParseUserLoginID(target.ID)
		}
		if contactID == 0 {
			return false, ErrUnsupportedPowerLevelChange
		}
		task := &socket.UpdateAdminTask{
			ThreadKey: threadID,
			ContactID: contactID,
		}
		if isAdmin {
			task.IsAdmin = 1
		}
		tasks = append(tasks, task)
	}
	if len(tasks) == 0 {
		return false, nil
	}
	resp, err := m.Client.ExecuteTasks(ctx, tasks...)
	if err != nil {
		return false, wrapMetaError(err)
	} else if len(resp.LSIssueNewError) > 0 {
		return false, fmt.Errorf("%w: %s", ErrServerRejectedMessage, resp.LSIssueNewError[0].ErrorMessage)
	}
	return true, nil
}

var _ bridgev2.UserBlockingNetworkAPI = (*MetaClient)(nil)

func (m *MetaClient) HandleMatrixBlockUser(ctx context.Context, msg *bridgev2.MatrixBlockUser) error {
	if m.Client == nil {
		return bridgev2.ErrNotLoggedIn
	}
	if msg.Content.ReportSpam {
		return fmt.Errorf("spam reporting is not supported")
	}
	userID := metaid.ParseUserID(msg.Portal.OtherUserID)
	if userID == 0 {
		return fmt.Errorf("DM recipient is unknown")
	}
	action := 0
	if msg.Content.Block {
		action = 1
	}
	resp, err := m.Client.ExecuteTasks(ctx, &socket.SetUserBlockStatusTask{
		BlockeeID:       userID,
		RequestID:       uuid.NewString(),
		UserBlockAction: action,
	})
	if err == nil {
		zerolog.Ctx(ctx).Debug().Any("block_response", resp).Msg("Raw response data for block update")
		for _, reset := range resp.LSResetUserBlockStatus {
			if reset.ContactID == userID && !reset.Success {
				return fmt.Errorf("block status update was rejected by server")
			}
		}
	}
	return wrapMetaError(err)
}
