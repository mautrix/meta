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
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
)

const (
	DGWConnectionError        status.BridgeStateErrorCode = "ig-dgw-connection-error"
	DGWConnectionUnauthorized status.BridgeStateErrorCode = "dgw-connection-unauthorized"
	DGWMainStreamClosed       status.BridgeStateErrorCode = "dgw-main-stream-closed"
	DGWMainStreamRejected     status.BridgeStateErrorCode = "ig-dgw-main-stream-rejected"
	MetaCookieRemoved         status.BridgeStateErrorCode = "meta-cookie-removed"
	MetaUserIDIsZero          status.BridgeStateErrorCode = "meta-user-id-is-zero"
	NativeIGMissingUserID     status.BridgeStateErrorCode = "ig-connect-missing-user-id"
	MetaRedirectedToLoginPage status.BridgeStateErrorCode = "meta-redirected-to-login"
	MetaNotLoggedIn           status.BridgeStateErrorCode = "meta-not-logged-in"
	MetaConnectError          status.BridgeStateErrorCode = "meta-connect-error"
	MetaGraphQLError          status.BridgeStateErrorCode = "meta-graphql-error"
	IGChallengeRequired       status.BridgeStateErrorCode = "ig-challenge-required"
	IGAccountSuspended        status.BridgeStateErrorCode = "ig-account-suspended"
	IGConsentRequired         status.BridgeStateErrorCode = "ig-consent-required"
	IGAccountRestricted       status.BridgeStateErrorCode = "ig-account-restricted"
	FBCheckpointRequired      status.BridgeStateErrorCode = "fb-checkpoint-required"
	MetaProxyUpdateFail       status.BridgeStateErrorCode = "meta-proxy-update-fail"
	MetaNotInstagram          status.BridgeStateErrorCode = "meta-not-instagram-account"
	IGWebPushStale            status.BridgeStateErrorCode = "ig-web-push-stale"
)

func init() {
	status.BridgeStateHumanErrors.Update(status.BridgeStateErrorMap{
		DGWConnectionError:        "Disconnected from server, trying to reconnect",
		DGWMainStreamClosed:       "Unexpected repeated error connecting to Instagram server",
		DGWMainStreamRejected:     "Instagram stopped accepting this session, please relogin to continue",
		DGWConnectionUnauthorized: "Logged out, please relogin to continue",
		MetaCookieRemoved:         "Logged out, please relogin to continue",
		MetaUserIDIsZero:          "Logged out, please relogin to continue",
		MetaRedirectedToLoginPage: "Logged out, please relogin to continue",
		MetaNotLoggedIn:           "Logged out, please relogin to continue",
		NativeIGMissingUserID:     "Logged out, please relogin to continue",
		IGAccountSuspended:        "Logged out, please check the Instagram website to continue",
		IGChallengeRequired:       "Challenge required, please check the Instagram website to continue",
		IGConsentRequired:         "Consent required, please check the Instagram website to continue",
		IGAccountRestricted:       "Instagram is limiting your account, please check the Instagram app or website to continue",
		FBCheckpointRequired:      "Checkpoint required, please check the Facebook website to continue",
		MetaConnectError:          "Unknown connection error",
		MetaProxyUpdateFail:       "Failed to update proxy",
		MetaNotInstagram:          "Non-Instagram login present on Instagram-only bridge",
		IGWebPushStale:            "Instagram stopped sending notifications, please relogin to restore them",
	})
}

func (ic *IGClient) doWaitMailboxProcessed(ctx context.Context) error {
	if waitChan := ic.waitMailboxProcessed.Load(); waitChan != nil {
		zerolog.Ctx(ctx).Warn().Msg("Blocking new event handling until mailbox is processed")
		select {
		case <-*waitChan:
			zerolog.Ctx(ctx).Warn().Msg("Mailbox processed, unblocking new event handling")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (ic *IGClient) handleIGEvent(ctx context.Context, rawEvt slidetypes.ClientEvent) error {
	switch evt := rawEvt.(type) {
	case *slidetypes.Connected:
		ic.permanentErrored.Store(false)
		ic.rejectedResnapshot.Store(false)
		ic.accountStateRechecks.Store(0)
		stale := ic.isWebPushStale(ctx)
		ic.webPushStaleReported.Store(stale)
		if stale {
			ic.sendWebPushStaleState()
		} else {
			ic.UserLogin.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
		}
		if evt.SubscribedSeqID >= evt.LatestSeqID {
			ic.catchingUpTo = 0
			go func() {
				if ic.doWaitMailboxProcessed(ctx) == nil {
					ic.caughtUp.Set()
				}
			}()
		} else {
			ic.catchingUpTo = evt.LatestSeqID
		}
		if !ic.Main.Bridge.Background && ic.Main.Config.ThreadBackfill.Enabled() {
			go func() {
				if ic.doWaitMailboxProcessed(ctx) == nil {
					ic.doChatBackfill(ctx, "", time.Time{})
				}
			}()
		}
		return nil
	case *slidetypes.Disconnected:
		stateEvt := status.StateTransientDisconnect
		errCode := DGWConnectionError
		var retErr error
		if dgw.IsUnauthorized(evt.Error) && ic.canReconnect() {
			ic.UserLogin.Log.Debug().Err(evt.Error).Msg("Doing full reconnect after connection was unauthorized")
			retErr = fmt.Errorf("connection unauthorized; doing full reconnect")
			go ic.FullReconnect(false, true)
		} else if dgw.IsUnauthorized(evt.Error) || errors.Is(evt.Error, instameow.ErrUserIDMissing) {
			stateEvt = status.StateBadCredentials
			errCode = DGWConnectionUnauthorized
			if errors.Is(evt.Error, instameow.ErrUserIDMissing) {
				errCode = NativeIGMissingUserID
			}
			retErr = fmt.Errorf("connection unauthorized; stop reconnects")
			ic.permanentErrored.Store(true)
			ic.cancelPeriodicReconnect()
		} else if errors.Is(evt.Error, instameow.ErrMainStreamRejected) && ic.rejectedResnapshot.Load() {
			stateEvt = status.StateBadCredentials
			errCode = DGWMainStreamRejected
			retErr = fmt.Errorf("main stream rejected after new snapshot; stop reconnects")
			ic.permanentErrored.Store(true)
			ic.cancelPeriodicReconnect()
		} else if errors.Is(evt.Error, instameow.ErrMainStreamRejected) && !ic.Main.Bridge.Background && !ic.rejectedResnapshot.Swap(true) {
			ic.UserLogin.Log.Debug().Err(evt.Error).Msg("Doing full reconnect with a new snapshot after main stream was rejected")
			retErr = fmt.Errorf("main stream rejected; doing full reconnect with a new snapshot")
			ic.cancelPeriodicReconnect()
			go ic.FullReconnect(true, false)
		} else if evt.FailureCount > 5 && errors.Is(evt.Error, instameow.ErrMainStreamClosed) {
			stateEvt = status.StateUnknownError
			errCode = DGWMainStreamClosed
			retErr = fmt.Errorf("main stream closed too many times; stop reconnects")
			ic.cancelPeriodicReconnect()
		}
		ic.UserLogin.BridgeState.Send(status.BridgeState{
			StateEvent: stateEvt,
			Error:      errCode,
			Info: map[string]any{
				"go_error": evt.Error.Error(),
			},
		})
		return retErr
	case *slidetypes.AuthError:
		if state := ic.errorToBridgeState(ctx, evt.Error); state != nil {
			ic.UserLogin.Log.Warn().Err(evt.Error).Msg("Got auth error event from request failing")
			ic.UserLogin.BridgeState.Send(*state)
		} else {
			ic.UserLogin.Log.Warn().Err(evt.Error).Msg("Got unrecognized auth error event")
		}
		return nil
	case *slidetypes.SeqIDUpdate:
		if err := ic.doWaitMailboxProcessed(ctx); err != nil {
			return err
		}
		err := ic.Main.DB.PutIGSeqID(ctx, ic.UserLogin.ID, evt.SeqID, evt.Timestamp)
		if err != nil {
			return err
		}
		if c := ic.catchingUpTo; c > 0 && evt.SeqID >= c {
			ic.caughtUp.Set()
		}
		return nil
	case *slidetypes.ReconnectionStateUpdate:
		return ic.Main.DB.PutReconnectionState(ctx, ic.UserLogin.ID, evt.State)
	case *slidetypes.ResnapshotRequired:
		ic.cancelPeriodicReconnect()
		_ = ic.doWaitMailboxProcessed(ctx)
		go ic.FullReconnect(true, false)
		return nil
	case *slidetypes.Delta:
		if err := ic.doWaitMailboxProcessed(ctx); err != nil {
			return err
		}
		return ic.handleDelta(ctx, evt)
	case *slidetypes.TypingNotification:
		return ic.handleTyping(ctx, evt)
	default:
		return fmt.Errorf("unrecognized event type: %T", rawEvt)
	}
}

func (ic *IGClient) wrapChatResync(thread *slidetypes.ThreadInfo, useBundle bool, source string) *simplevent.ChatResync {
	var bundle any
	// Fetching the entire inbox only returns stub messages which can't be used safely for backfilling.
	// Let FetchMessages fetch the full thread info in such cases (which happens after checking if backfill is needed).
	if useBundle {
		bundle = thread
	}
	return &simplevent.ChatResync{
		EventMeta: simplevent.EventMeta{
			Type:         bridgev2.RemoteEventChatResync,
			PortalKey:    ic.makePortalKey(thread.ThreadKey, thread.IsGroup),
			CreatePortal: true,
			LogContext: func(c zerolog.Context) zerolog.Context {
				return c.Str("resync_source", source)
			},
		},
		ChatInfo:            ic.wrapChatInfo(thread),
		LatestMessageTS:     thread.LastActivityTimestampMS.Time,
		BundledBackfillData: bundle,
	}
}

func bundleNativeThread(evt *simplevent.ChatResync, thread *slidetypes.ThreadInfo) {
	if thread.SlideMessages != nil {
		evt.BundledBackfillData = &nativeThreadBundle{Thread: thread}
	}
}

func (ic *IGClient) getAndResyncThread(ctx context.Context, threadIGID, source string) (networkid.PortalKey, error) {
	zerolog.Ctx(ctx).Debug().Str("thread_igid", threadIGID).Msg("Fetching and resyncing thread")
	resp, err := ic.Client.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(threadIGID))
	if err != nil {
		return networkid.PortalKey{}, fmt.Errorf("failed to get thread info for %s: %w", threadIGID, err)
	} else if resp.ThreadInfo.AsIGDirectThread == nil {
		zerolog.Ctx(ctx).Debug().
			Str("thread_igid", threadIGID).
			Msg("No thread info received for portal resync")
		return networkid.PortalKey{}, nil
	}
	zerolog.Ctx(ctx).Trace().
		Any("thread_resp", resp.ThreadInfo.AsIGDirectThread).
		Msg("Response for thread resync fetch")
	// This should be done by extra updates in the chat resync anyway, but do it here just to be safe
	err = ic.saveThreadMappings(ctx, resp.ThreadInfo.AsIGDirectThread)
	if err != nil {
		return networkid.PortalKey{}, fmt.Errorf("failed to save FBID for IG thread %s: %w", threadIGID, err)
	}
	evt := ic.wrapChatResync(resp.ThreadInfo.AsIGDirectThread, true, source)
	res := ic.UserLogin.QueueRemoteEvent(evt)
	if !res.Success {
		return evt.PortalKey, res.Error
	}
	return evt.PortalKey, nil
}

func (ic *IGClient) resyncMissingThread(threadIGID string, resync func(ctx context.Context, threadID, source string) (networkid.PortalKey, error)) {
	if !ic.missingThreads.Add(threadIGID) {
		return
	}
	defer ic.missingThreads.Remove(threadIGID)
	log := ic.UserLogin.Log.With().Str("action", "resync missing thread").Str("thread_igid", threadIGID).Logger()
	ctx := log.WithContext(ic.Main.Bridge.BackgroundCtx)
	delay := 2 * time.Second
	for range 10 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return
		}
		delay *= 2
		if ic.Client == nil {
			return
		} else if _, err := resync(ctx, threadIGID, "missing thread"); err == nil {
			return
		} else if !errors.Is(err, httpclient.ErrRateLimited) {
			log.Err(err).Msg("Failed to resync missing thread")
			return
		}
	}
	log.Warn().Msg("Giving up on resyncing missing thread")
}

func (ic *IGClient) ensurePortal(ctx context.Context, threadIGID string, allowCreate bool, source string) (networkid.PortalKey, bool, error) {
	if threadIGID == "" {
		return networkid.PortalKey{}, false, nil
	} else if fbid, err := ic.Main.DB.GetFBIDForIGChat(ctx, threadIGID, ic.UserLogin.ID); err != nil {
		return networkid.PortalKey{}, false, err
	} else if fbid == 0 {
		// resync
	} else if portal, err := ic.Main.Bridge.GetExistingPortalByKey(ctx, ic.makeUncertainPortalKey(fbid)); err != nil {
		return networkid.PortalKey{}, false, fmt.Errorf("failed to get existing portal for thread %s/%d: %w", threadIGID, fbid, err)
	} else if portal == nil {
		// resync
	} else {
		return portal.PortalKey, false, nil
	}
	if !allowCreate {
		return networkid.PortalKey{}, false, nil
	}
	key, err := ic.getAndResyncThread(ctx, threadIGID, source)
	return key, true, err
}

func (ic *IGClient) handleDelta(ctx context.Context, d *slidetypes.Delta) (retErr error) {
	log := zerolog.Ctx(ctx).With().
		Str("delta_type", cmp.Or(d.TypeName, d.IrisDeltaType)).
		Str("thread_fbid", d.ThreadIGID).
		Logger()
	ctx = log.WithContext(ctx)
	defer func() {
		v := recover()
		if v != nil {
			err, ok := v.(error)
			if !ok {
				err = fmt.Errorf("%v", v)
			}
			retErr = err
			stack := debug.Stack()
			log.Err(err).
				Bytes(zerolog.ErrorStackFieldName, stack).
				Msg("Panic in delta handler")
			ic.UserLogin.TrackAnalytics("Bridge Event Handler Panic", map[string]any{
				"error":        err.Error(),
				"stack":        string(stack),
				"handler_type": "*slidetypes.Delta",
			})
		}
	}()
	log.Trace().
		Type("event_struct", d.Data).
		RawJSON("event_data", d.Raw).
		Msg("Handling delta")

	if d.ParseErr != nil {
		log.Warn().Err(d.ParseErr).Msg("Ignoring unparseable native delta")
		return nil
	}
	allowCreate := true
	switch evt := d.Data.(type) {
	case *slidetypes.NativePatchEvent:
		return ic.handleNativeDelta(ctx, evt)
	case *slidetypes.DeleteThreadEvent, *slidetypes.DeleteMessageEvent, *slidetypes.DeleteReactionEvent,
		*slidetypes.ParticipantLeaveEvent, *slidetypes.MarkReadEvent, *slidetypes.MarkUnreadEvent,
		*slidetypes.ReadReceiptEvent:
		allowCreate = false
	case *slidetypes.PinThreadEvent:
		allowCreate = evt.IsPinned
	case *slidetypes.UpdateThreadFolderEvent:
		allowCreate = evt.Folder != "OTHER"
		log = log.With().
			Str("folder", evt.Folder).
			Str("ig_inbox_folder", evt.IGInboxFolder).
			Logger()
		ctx = log.WithContext(ctx)
	case *slidetypes.NewMessageEvent:
		// Some messages (maybe specifically raven messages?) don't have the top-level thread ID set,
		// so extract it from the message for finding the portal.
		if d.ThreadIGID == "" && evt.Message != nil && evt.Message.ThreadFBID != "" {
			d.ThreadIGID = evt.Message.ThreadFBID
		}
	case *slidetypes.AdminMessageEvent:
		if ic.pendingGroupCreations.Has(evt.Message.OfflineThreadingID) {
			log.Debug().
				Str("offline_threading_id", evt.Message.OfflineThreadingID).
				Str("thread_id", d.ThreadIGID).
				Msg("Ignoring create notice for pending creation")
			return nil
		}
	}

	portalKey, didResync, err := ic.ensurePortal(ctx, d.ThreadIGID, allowCreate, fmt.Sprintf("delta %s", d.TypeName))
	if errors.Is(err, httpclient.ErrRateLimited) {
		log.Warn().Err(err).Msg("Failed to get info for missing thread, will retry later")
		go ic.resyncMissingThread(d.ThreadIGID, ic.getAndResyncThread)
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to ensure portal for thread %s: %w", d.ThreadIGID, err)
	} else if portalKey.IsEmpty() {
		log.Warn().Msg("Ignoring event with no portal")
		return nil
	}

	var res bridgev2.EventHandlingResult
	switch evt := d.Data.(type) {
	case *slidetypes.NewMessageEvent:
		ic.checkWebPushStale(portalKey, evt.Message)
		res = ic.handleMessage(portalKey, evt.Message)
	case *slidetypes.AdminMessageEvent:
		res = ic.handleMessage(portalKey, evt.Message)
	case *slidetypes.EditMessageEvent:
		res = ic.handleEdit(portalKey, evt)
	case *slidetypes.CreateReactionEvent:
		res = ic.handleReaction(ctx, portalKey, evt)
	case *slidetypes.DeleteReactionEvent:
		res = ic.handleReactionDelete(ctx, portalKey, evt)
	case *slidetypes.DeleteMessageEvent:
		res = ic.handleMessageDelete(portalKey, evt.MessageID)
	case *slidetypes.DeleteThreadEvent:
		res = ic.handleThreadDelete(portalKey)
	case *slidetypes.PinThreadEvent:
		res = ic.handleThreadPin(portalKey, evt.IsPinned)
	case *slidetypes.UpdateThreadFolderEvent:
		res = ic.handleThreadFolder(portalKey, evt.Folder)
	case *slidetypes.UpdateThreadNameEvent:
		res = ic.handleThreadName(portalKey, evt)
	case *slidetypes.UpdateThreadImageEvent:
		res = ic.handleThreadImage(portalKey, evt)
	case *slidetypes.ParticipantJoinEvent:
		res = ic.handleGroupJoin(portalKey, evt)
		if res.Success && !didResync && ic.shouldResyncOnGroupJoin(ctx, portalKey, evt) {
			if _, resyncErr := ic.getAndResyncThread(ctx, d.ThreadIGID, "group join after read-only"); resyncErr != nil {
				log.Warn().Err(resyncErr).Msg("Failed to resync thread after group join")
			}
		}
	case *slidetypes.ParticipantLeaveEvent:
		res = ic.handleGroupLeave(portalKey, evt)
		if res.Success && !didResync &&
			evt.LeftParticipantFBID != 0 && evt.LeftParticipantFBID == evt.ViewerFBID &&
			evt.Thread.AsIGDirectThread != nil && evt.Thread.AsIGDirectThread.InputMode != slidetypes.InputModeEnabled {
			if _, resyncErr := ic.getAndResyncThread(ctx, d.ThreadIGID, "group leave input mode"); resyncErr != nil {
				log.Warn().Err(resyncErr).Msg("Failed to resync thread after group leave disabled input")
			}
		}
	case *slidetypes.AdminChangeEvent:
		// The event shape isn't great for making a chat info change event, just resync the chat info entirely
		if !didResync {
			_, err = ic.getAndResyncThread(ctx, d.ThreadIGID, "admin change event")
		}
		return err
	case *slidetypes.MarkReadEvent:
		res = ic.dispatchRead(portalKey, ic.selfEventSender(), evt.ReadTimestampMS.Time)
	case *slidetypes.MarkUnreadEvent:
		res = ic.dispatchUnread(portalKey, evt.MarkedAsUnread)
	case *slidetypes.ReadReceiptEvent:
		res = ic.dispatchRead(portalKey, ic.makeEventSender(evt.ReadReceipt.ParticipantFBID), evt.ReadReceipt.WatermarkTimestampMS.Time)
	case *slidetypes.MuteThreadEvent:
		res = ic.handleMuteThread(portalKey, evt.IsMutedNow)
	case *slidetypes.PinMessageEvent:
		res = ic.handlePinMessages(portalKey, evt)
	case slidetypes.UnknownEvent:
		log.Warn().Msg("Unrecognized event type in socket")
		return nil
	default:
		return fmt.Errorf("unrecognized event type: %T", d.Data)
	}
	if !res.Success {
		if res.Error == nil {
			return errors.New("failed to handle delta")
		}
		return res.Error
	}
	return nil
}

func (ic *IGClient) makeMessageEventMeta(portalKey networkid.PortalKey, msg *slidetypes.Message, evtType bridgev2.RemoteEventType) simplevent.EventMeta {
	if msg == nil {
		return simplevent.EventMeta{
			Type:      evtType,
			PortalKey: portalKey,
		}
	}
	return simplevent.EventMeta{
		Type:         evtType,
		PortalKey:    portalKey,
		Sender:       ic.makeMessageSender(msg),
		CreatePortal: true,
		Timestamp:    msg.TimestampMS.Time,
		StreamOrder:  msg.TimestampMS.UnixMilli(),
	}
}

func (ic *IGClient) handleMessage(portalKey networkid.PortalKey, msg *slidetypes.Message) bridgev2.EventHandlingResult {
	ic.updateGhostFromEvent(msg.Sender)
	return ic.UserLogin.QueueRemoteEvent(ic.wrapMessage(portalKey, msg))
}

func (ic *IGClient) wrapMessage(portalKey networkid.PortalKey, msg *slidetypes.Message) *simplevent.Message[*slidetypes.Message] {
	msgID := metaid.MakeFBMessageID(msg.ID)
	evt := &simplevent.Message[*slidetypes.Message]{
		EventMeta: ic.makeMessageEventMeta(portalKey, msg, bridgev2.RemoteEventMessage),
		//TransactionID: msg.OfflineThreadingID,
		Data: msg,
		ID:   msgID,
		ConvertMessageFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, data *slidetypes.Message) (*bridgev2.ConvertedMessage, error) {
			return ic.Main.MsgConv.ToMatrix(ctx, portal, ic.Client, ic.UserLogin, intent, msgID, data, ic.Main.Config.DisableXMAAlways), ctx.Err()
		},
	}
	if msg.IGItemID != "" {
		evt.TransactionID = networkid.TransactionID(msg.OfflineThreadingID)
	}
	return evt
}

func (ic *IGClient) updateGhostFromEvent(sender *slidetypes.MessageSender) {
	if sender == nil || sender.UserDict.InteropMessagingUserFBID == 0 {
		return
	}
	log := ic.UserLogin.Log.With().
		Str("action", "update ghost from event").
		Int64("user_id", sender.UserDict.InteropMessagingUserFBID).
		Logger()
	ctx := log.WithContext(ic.Main.Bridge.BackgroundCtx)
	ghost, err := ic.Main.Bridge.GetGhostByID(ctx, metaid.MakeUserID(sender.UserDict.InteropMessagingUserFBID))
	if err != nil {
		log.Err(err).Msg("Failed to get ghost")
		return
	}
	if ghost.Name == "" {
		ghost.UpdateInfo(ctx, ic.wrapUserInfo(&sender.UserDict))
	} else {
		// Already have a name, do update in background
		go ghost.UpdateInfo(ctx, ic.wrapUserInfo(&sender.UserDict))
	}
}

func (ic *IGClient) handleEdit(portalKey networkid.PortalKey, evt *slidetypes.EditMessageEvent) bridgev2.EventHandlingResult {
	msgID := metaid.MakeFBMessageID(evt.MessageID)
	return ic.UserLogin.QueueRemoteEvent(&simplevent.Message[string]{
		EventMeta: simplevent.EventMeta{
			Type:        bridgev2.RemoteEventEdit,
			PortalKey:   portalKey,
			Sender:      bridgev2.EventSender{ForceEditOrigSender: true},
			Timestamp:   evt.SlideEditHistoryEntry.TimestampMS.Time,
			StreamOrder: evt.SlideEditHistoryEntry.TimestampMS.UnixMilli(),
		},
		Data:          evt.TextBody,
		TargetMessage: msgID,
		ConvertEditFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, newText string) (*bridgev2.ConvertedEdit, error) {
			if len(existing) == 0 {
				return nil, fmt.Errorf("no existing message found for edit event %s", msgID)
			} else if len(existing) > 1 {
				zerolog.Ctx(ctx).Warn().
					Int("existing_count", len(existing)).
					Msg("Multiple existing messages found for edit event, using the first one")
			}
			if evt.EditCount > 0 {
				if existing[0].EditCount >= evt.EditCount {
					return nil, bridgev2.ErrIgnoringRemoteEvent
				}
				existing[0].EditCount = evt.EditCount
			}
			return &bridgev2.ConvertedEdit{
				ModifiedParts: []*bridgev2.ConvertedEditPart{{
					Part:    existing[0],
					Type:    event.EventMessage,
					Content: ic.Main.MsgConv.MetaToMatrixText(ctx, newText, nil),
				}},
			}, nil
		},
	})
}

func (ic *IGClient) handleReaction(ctx context.Context, portalKey networkid.PortalKey, evt *slidetypes.CreateReactionEvent) bridgev2.EventHandlingResult {
	if evt.Reaction.LogMessageID != "" {
		err := ic.Main.DB.PutIGReaction(ctx, portalKey, evt.MessageID, evt.Reaction.SenderFBID, evt.Reaction.LogMessageID)
		if err != nil {
			return bridgev2.EventHandlingResultFailed.WithError(fmt.Errorf("failed to store reaction mapping in db: %w", err))
		}
	}
	reaction := &simplevent.Reaction{
		EventMeta: simplevent.EventMeta{
			Type:        bridgev2.RemoteEventReaction,
			PortalKey:   portalKey,
			Sender:      ic.makeEventSender(evt.Reaction.SenderFBID),
			Timestamp:   evt.Reaction.ReactionTimestampMS.Time,
			StreamOrder: evt.Reaction.ReactionTimestampMS.UnixMilli(),
		},
		TargetMessage: metaid.MakeFBMessageID(evt.MessageID),
		Emoji:         evt.Reaction.Reaction,
	}
	targetPart, err := ic.getReactionTargetPart(ctx, portalKey, reaction.TargetMessage, reaction.Sender.Sender)
	if err != nil {
		return bridgev2.EventHandlingResultFailed.WithError(fmt.Errorf("failed to get reaction target part from db: %w", err))
	} else if targetPart != nil {
		return ic.UserLogin.QueueRemoteEvent(&partReaction{Reaction: reaction, TargetPart: *targetPart})
	}
	return ic.UserLogin.QueueRemoteEvent(reaction)
}

func (ic *IGClient) getReactionTargetPart(ctx context.Context, portalKey networkid.PortalKey, messageID networkid.MessageID, sender networkid.UserID) (*networkid.PartID, error) {
	existing, err := ic.Main.Bridge.DB.Reaction.GetByIDWithoutMessagePart(ctx, portalKey.Receiver, messageID, sender, "")
	if err != nil {
		return nil, err
	} else if existing != nil {
		return &existing.MessagePartID, nil
	}
	textPart, err := ic.Main.Bridge.DB.Message.GetPartByID(ctx, portalKey.Receiver, messageID, igconv.XMATextBodyPartID)
	if err != nil {
		return nil, err
	} else if textPart != nil {
		return &textPart.PartID, nil
	}
	return nil, nil
}

type partReaction struct {
	*simplevent.Reaction
	TargetPart networkid.PartID
}

var _ bridgev2.RemoteEventWithTargetPart = (*partReaction)(nil)

func (evt *partReaction) GetTargetMessagePart() networkid.PartID {
	return evt.TargetPart
}

func (ic *IGClient) handleReactionDelete(ctx context.Context, portalKey networkid.PortalKey, evt *slidetypes.DeleteReactionEvent) bridgev2.EventHandlingResult {
	targetMsgID := evt.MessageID
	reactionSenderFBID := evt.Reaction.SenderFBID
	if reactionSenderFBID == 0 {
		var err error
		targetMsgID, reactionSenderFBID, err = ic.Main.DB.GetIGReactionTarget(ctx, portalKey, evt.Reaction.LogMessageID)
		if err != nil {
			return bridgev2.EventHandlingResultFailed.WithError(fmt.Errorf("failed to get reaction target from db: %w", err))
		} else if targetMsgID == "" {
			zerolog.Ctx(ctx).Warn().
				Stringer("portal_key", portalKey).
				Str("delete_id", evt.MessageID).
				Str("reaction_message_id", evt.Reaction.LogMessageID).
				Msg("Dropping reaction delete of unknown reaction message ID")
			return bridgev2.EventHandlingResultIgnored
		}
	}
	return ic.UserLogin.QueueRemoteEvent(&simplevent.Reaction{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventReactionRemove,
			PortalKey: portalKey,
			Sender:    ic.makeEventSender(reactionSenderFBID),
		},
		TargetMessage: metaid.MakeFBMessageID(targetMsgID),
	})
}

func (ic *IGClient) handleMessageDelete(portalKey networkid.PortalKey, id string) bridgev2.EventHandlingResult {
	return ic.UserLogin.QueueRemoteEvent(&simplevent.MessageRemove{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMessageRemove,
			PortalKey: portalKey,
		},
		TargetMessage: metaid.MakeFBMessageID(id),
	})
}

func (ic *IGClient) handleThreadDelete(portalKey networkid.PortalKey) bridgev2.EventHandlingResult {
	return ic.UserLogin.QueueRemoteEvent(&simplevent.ChatDelete{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventChatDelete,
			PortalKey: portalKey,
		},
		OnlyForMe: true,
	})
}

func (ic *IGClient) handleThreadFolder(portalKey networkid.PortalKey, folder string) bridgev2.EventHandlingResult {
	isRequest := folder == "PENDING" || folder == "SPAM"
	return ic.UserLogin.QueueRemoteEvent(&simplevent.ChatInfoChange{
		EventMeta: simplevent.EventMeta{
			Type:         bridgev2.RemoteEventChatInfoChange,
			PortalKey:    portalKey,
			CreatePortal: !isRequest && folder != "OTHER",
		},
		ChatInfoChange: &bridgev2.ChatInfoChange{
			ChatInfo: &bridgev2.ChatInfo{MessageRequest: &isRequest},
		},
	})
}

func (ic *IGClient) handleThreadPin(portalKey networkid.PortalKey, isPinned bool) bridgev2.EventHandlingResult {
	var tag event.RoomTag
	if isPinned {
		tag = event.RoomTagFavourite
	}
	return ic.UserLogin.QueueRemoteEvent(&simplevent.ChatInfoChange{
		EventMeta: simplevent.EventMeta{
			Type:         bridgev2.RemoteEventChatInfoChange,
			PortalKey:    portalKey,
			CreatePortal: isPinned,
		},
		ChatInfoChange: &bridgev2.ChatInfoChange{
			ChatInfo: &bridgev2.ChatInfo{
				UserLocal: &bridgev2.UserLocalPortalInfo{
					Tag: &tag,
				},
			},
		},
	})
}

func (ic *IGClient) handleMessageChatInfoChange(
	portalKey networkid.PortalKey,
	msg *slidetypes.Message,
	change *bridgev2.ChatInfo,
	members ...bridgev2.ChatMember,
) bridgev2.EventHandlingResult {
	var memberChanges *bridgev2.ChatMemberList
	meta := ic.makeMessageEventMeta(portalKey, msg, bridgev2.RemoteEventChatInfoChange)
	if len(members) > 0 {
		memberChanges = &bridgev2.ChatMemberList{
			MemberMap: make(bridgev2.ChatMemberMap, len(members)),
		}
		for _, m := range members {
			memberChanges.MemberMap.Add(m)
			if m.Membership == event.MembershipLeave {
				meta.CreatePortal = false
			}
		}
	}
	return ic.UserLogin.QueueRemoteEvent(&simplevent.ChatInfoChange{
		EventMeta: meta,
		ChatInfoChange: &bridgev2.ChatInfoChange{
			ChatInfo:      change,
			MemberChanges: memberChanges,
		},
	})
}

func (ic *IGClient) handleThreadName(portalKey networkid.PortalKey, evt *slidetypes.UpdateThreadNameEvent) bridgev2.EventHandlingResult {
	return ic.handleMessageChatInfoChange(portalKey, evt.Message, &bridgev2.ChatInfo{
		Name: &evt.ThreadName,
	})
}

func (ic *IGClient) handleThreadImage(portalKey networkid.PortalKey, evt *slidetypes.UpdateThreadImageEvent) bridgev2.EventHandlingResult {
	return ic.handleMessageChatInfoChange(portalKey, evt.Message, &bridgev2.ChatInfo{
		Avatar: wrapAvatar(evt.ThreadImage.URI),
	})
}

func (ic *IGClient) handleGroupJoin(portalKey networkid.PortalKey, evt *slidetypes.ParticipantJoinEvent) bridgev2.EventHandlingResult {
	if evt.Thread.AsIGDirectThread == nil {
		return bridgev2.EventHandlingResultIgnored
	}
	members := &bridgev2.ChatMemberList{
		MemberMap: make(bridgev2.ChatMemberMap, len(evt.Thread.AsIGDirectThread.Users)),
	}
	for _, member := range evt.Thread.AsIGDirectThread.Users {
		members.MemberMap.Add(bridgev2.ChatMember{
			EventSender: ic.makeEventSender(member.InteropMessagingUserFBID),
			Membership:  event.MembershipJoin,
			UserInfo:    ic.wrapUserInfo(member),
		})
	}
	return ic.handleMessageChatInfoChange(portalKey, evt.Message, &bridgev2.ChatInfo{
		Name:    &evt.Thread.AsIGDirectThread.ThreadTitle,
		Members: members,
	})
}

func (ic *IGClient) shouldResyncOnGroupJoin(ctx context.Context, portalKey networkid.PortalKey, evt *slidetypes.ParticipantJoinEvent) bool {
	ownFBID := metaid.ParseUserLoginID(ic.UserLogin.ID)
	if evt.Thread.AsIGDirectThread != nil {
		for _, member := range evt.Thread.AsIGDirectThread.Users {
			if member != nil && member.InteropMessagingUserFBID == ownFBID {
				return true
			}
		}
	}
	portal, err := ic.Main.Bridge.GetExistingPortalByKey(ctx, portalKey)
	if err != nil || portal == nil {
		return false
	}
	mode := portal.Metadata.(*metaid.PortalMetadata).IGInputMode
	return mode == slidetypes.InputModeRemovedFromGroup || mode == slidetypes.InputModeLeftGroup
}

func (ic *IGClient) handleGroupLeave(portalKey networkid.PortalKey, evt *slidetypes.ParticipantLeaveEvent) bridgev2.EventHandlingResult {
	var info bridgev2.ChatInfo
	if evt.Thread.AsIGDirectThread != nil {
		info.Name = &evt.Thread.AsIGDirectThread.ThreadTitle
	}
	return ic.handleMessageChatInfoChange(portalKey, evt.Message, &info, bridgev2.ChatMember{
		EventSender: ic.makeEventSender(evt.LeftParticipantFBID),
		Membership:  event.MembershipLeave,
	})
}

func (ic *IGClient) dispatchRead(portalKey networkid.PortalKey, sender bridgev2.EventSender, ts time.Time) bridgev2.EventHandlingResult {
	return ic.UserLogin.QueueRemoteEvent(&simplevent.Receipt{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventReadReceipt,
			PortalKey: portalKey,
			Sender:    sender,
		},
		ReadUpTo:            ts,
		ReadUpToStreamOrder: ts.UnixMilli(),
	})
}

func (ic *IGClient) dispatchUnread(portalKey networkid.PortalKey, unread bool) bridgev2.EventHandlingResult {
	return ic.UserLogin.QueueRemoteEvent(&simplevent.MarkUnread{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMarkUnread,
			PortalKey: portalKey,
			Sender:    ic.selfEventSender(),
		},
		Unread: unread,
	})
}

func (ic *IGClient) handleMuteThread(portalKey networkid.PortalKey, isMuted bool) bridgev2.EventHandlingResult {
	// The event doesn't tell us when the chat gets unmuted
	mutedUntil := event.MutedForever
	if !isMuted {
		mutedUntil = bridgev2.Unmuted
	}
	return ic.UserLogin.QueueRemoteEvent(&simplevent.ChatInfoChange{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventChatInfoChange,
			PortalKey: portalKey,
		},
		ChatInfoChange: &bridgev2.ChatInfoChange{
			ChatInfo: &bridgev2.ChatInfo{
				UserLocal: &bridgev2.UserLocalPortalInfo{
					MutedUntil: &mutedUntil,
				},
			},
		},
	})
}

func (ic *IGClient) handlePinMessages(key networkid.PortalKey, evt *slidetypes.PinMessageEvent) bridgev2.EventHandlingResult {
	// TODO pinned messages aren't plumbed through bridgev2 yet
	return bridgev2.EventHandlingResultIgnored
}

func (ic *IGClient) handleTyping(ctx context.Context, evt *slidetypes.TypingNotification) error {
	threadKey, err := ic.Main.DB.GetFBIDForIGThread(ctx, evt.ThreadID, ic.UserLogin.ID)
	if err != nil {
		return fmt.Errorf("failed to get FBID for IG thread %s: %w", evt.ThreadID, err)
	} else if threadKey == 0 {
		return nil
	}
	userID, err := ic.Main.DB.GetFBIDForIGUser(ctx, strconv.FormatInt(evt.SenderID, 10))
	if err != nil {
		return fmt.Errorf("failed to get FBID for IG user %d: %w", evt.SenderID, err)
	} else if userID == 0 {
		return nil
	}
	timeout := 6 * time.Second
	if evt.ActivityStatus == 0 {
		timeout = 0
	}
	res := ic.UserLogin.QueueRemoteEvent(&simplevent.Typing{
		EventMeta: simplevent.EventMeta{
			Type:              bridgev2.RemoteEventTyping,
			PortalKey:         ic.makeUncertainPortalKey(threadKey),
			UncertainReceiver: true,
			Sender:            ic.makeEventSender(userID),
			Timestamp:         evt.Timestamp.Time,
		},
		Timeout: timeout,
		Type:    bridgev2.TypingTypeText,
	})
	if !res.Success {
		return res.Error
	}
	return nil
}
