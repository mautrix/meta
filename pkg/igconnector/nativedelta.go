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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exslices"
	"go.mau.fi/util/jsontime"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

type nativeThread struct {
	portalKey networkid.PortalKey
	id        string
	resynced  bool
}

func (ic *IGClient) handleNativeDelta(ctx context.Context, evt *slidetypes.NativePatchEvent) error {
	if evt.DeltaType == slidetypes.NativeDeltaNoOp && evt.AddsItem() {
		ic.resyncNativeRequests(ctx)
		return nil
	} else if evt.Event != "patch" {
		zerolog.Ctx(ctx).Debug().Str("event", evt.Event).Msg("Ignoring native delta without a patch")
		return nil
	}
	for _, op := range evt.Ops {
		log := zerolog.Ctx(ctx).With().Str("op", op.Op).Str("path", op.Path).Logger()
		res, err := ic.handleNativeOp(log.WithContext(ctx), evt, op)
		if err != nil {
			return fmt.Errorf("failed to handle native %s on %s: %w", op.Op, op.Path, err)
		} else if !res.Success {
			return cmp.Or(res.Error, errors.New("failed to handle native delta"))
		}
	}
	return nil
}

func (ic *IGClient) handleNativeOp(
	ctx context.Context, evt *slidetypes.NativePatchEvent, op slidetypes.PatchOp,
) (bridgev2.EventHandlingResult, error) {
	target := directtypes.ParsePatchPath(op.Path)
	threadID := target.ThreadID
	var create func() (networkid.PortalKey, error)
	var handle func(thread nativeThread) (bridgev2.EventHandlingResult, error)
	switch target.Kind {
	case directtypes.PatchTargetThread:
		switch op.Op {
		case "remove":
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleThreadDelete(thread.portalKey), nil
			}
		case "replace":
			var update directtypes.Thread
			if err := json.Unmarshal(op.Value, &update); err != nil {
				return ignoreInvalidNativeOp(ctx, err)
			} else if update.ThreadID != threadID || update.ThreadV2ID == "" || update.MessagingThreadKey == 0 {
				zerolog.Ctx(ctx).Debug().Msg("Ignoring native thread replace without a full thread")
				return bridgev2.EventHandlingResultIgnored, nil
			}
			if update.Pending || update.Spam {
				create = func() (networkid.PortalKey, error) {
					return ic.queueNativeThread(ctx, &update, "native delta")
				}
			}
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeThreadUpdate(ctx, thread, evt, &update)
			}
		}
	case directtypes.PatchTargetItem:
		switch op.Op {
		case "add":
			var item directtypes.Item
			if err := json.Unmarshal(op.Value, &item); err != nil {
				return ignoreInvalidNativeOp(ctx, err)
			} else if item.ClientContext != "" && ic.pendingGroupCreations.Has(item.ClientContext) {
				zerolog.Ctx(ctx).Debug().
					Str("offline_threading_id", item.ClientContext).
					Msg("Ignoring native item for pending group creation")
				return bridgev2.EventHandlingResultIgnored, nil
			}
			create = func() (networkid.PortalKey, error) {
				return ic.resyncNativeThread(ctx, threadID, "native delta")
			}
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeItem(ctx, thread, evt, &item)
			}
		case "remove":
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeItemDelete(ctx, thread, target.ItemID)
			}
		case "replace":
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeEdit(ctx, thread, target.ItemID, op.Value)
			}
		}
	case directtypes.PatchTargetReaction:
		if target.UserPK != 0 {
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeReaction(ctx, thread, target.ItemID, target.UserPK, op.Op == "remove", op.Value)
			}
		}
	case directtypes.PatchTargetDMSettings:
		if op.Op == "replace" || op.Op == "add" {
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeDMSettings(ctx, thread, op.Value)
			}
		}
	case directtypes.PatchTargetSeen:
		if op.Op == "replace" {
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeSeen(ctx, thread, target.UserPK, op.Value)
			}
		}
	}
	if handle == nil {
		zerolog.Ctx(ctx).Debug().Msg("Ignoring unhandled native delta op")
		return bridgev2.EventHandlingResultIgnored, nil
	}
	thread, err := ic.getNativeThread(ctx, threadID, create)
	if errors.Is(err, httpclient.ErrRateLimited) {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get info for missing thread, will retry later")
		go ic.resyncMissingThread(threadID, ic.resyncNativeThread)
		return bridgev2.EventHandlingResultIgnored, nil
	} else if err != nil {
		return bridgev2.EventHandlingResult{}, err
	} else if thread.portalKey.IsEmpty() {
		zerolog.Ctx(ctx).Warn().Msg("Ignoring native delta for unknown thread")
		return bridgev2.EventHandlingResultIgnored, nil
	}
	thread.id = threadID
	return handle(thread)
}

func ignoreInvalidNativeOp(ctx context.Context, err error) (bridgev2.EventHandlingResult, error) {
	zerolog.Ctx(ctx).Warn().Err(err).Msg("Ignoring native delta op with an invalid value")
	return bridgev2.EventHandlingResultIgnored, nil
}

func (ic *IGClient) getNativeThread(ctx context.Context, threadID string, create func() (networkid.PortalKey, error)) (nativeThread, error) {
	if fbid, err := ic.Main.DB.GetFBIDForIGThread(ctx, threadID, ic.UserLogin.ID); err != nil {
		return nativeThread{}, err
	} else if fbid != 0 {
		if portal, err := ic.Main.Bridge.GetExistingPortalByKey(ctx, ic.makeUncertainPortalKey(fbid)); err != nil {
			return nativeThread{}, err
		} else if portal != nil {
			return nativeThread{portalKey: portal.PortalKey}, nil
		}
	}
	if create == nil {
		return nativeThread{}, nil
	}
	portalKey, err := create()
	return nativeThread{portalKey: portalKey, resynced: true}, err
}

func (ic *IGClient) resyncNativeThread(ctx context.Context, threadID, source string) (networkid.PortalKey, error) {
	thread, err := ic.Client.FetchNativeThread(ctx, threadID)
	if err != nil {
		return networkid.PortalKey{}, fmt.Errorf("failed to fetch thread %s: %w", threadID, err)
	}
	return ic.queueNativeThread(ctx, thread, source)
}

func (ic *IGClient) queueNativeThread(ctx context.Context, thread *directtypes.Thread, source string) (networkid.PortalKey, error) {
	if thread.ThreadV2ID == "" || thread.MessagingThreadKey == 0 {
		zerolog.Ctx(ctx).Warn().Str("thread_id", thread.ThreadID).Msg("Native thread has no thread keys")
		return networkid.PortalKey{}, nil
	}
	info := thread.ToSlide(ctx, ic.nativeViewer())
	if err := ic.saveThreadMappings(ctx, info); err != nil {
		return networkid.PortalKey{}, err
	}
	evt := ic.wrapChatResync(info, false, source)
	bundleNativeThread(evt, info)
	if res := ic.UserLogin.QueueRemoteEvent(evt); !res.Success {
		return evt.PortalKey, res.Error
	}
	return evt.PortalKey, nil
}

func (ic *IGClient) resyncNativeRequests(ctx context.Context) {
	log := zerolog.Ctx(ctx)
	threads, err := ic.Client.FetchNativeRequests(ctx)
	if err != nil {
		log.Err(err).Msg("Failed to fetch message requests")
		return
	}
	var newest *directtypes.Thread
	for _, thread := range threads {
		if thread != nil && (newest == nil || thread.LastActivityAt.After(newest.LastActivityAt.Time)) {
			newest = thread
		}
	}
	if newest == nil {
		log.Debug().Msg("No message requests found")
	} else if _, err = ic.queueNativeThread(ctx, newest, "native request"); err != nil {
		log.Err(err).Msg("Failed to queue message request resync")
	}
}

func (ic *IGClient) handleNativeItem(
	ctx context.Context, thread nativeThread, evt *slidetypes.NativePatchEvent, item *directtypes.Item,
) (bridgev2.EventHandlingResult, error) {
	if item.Ignored() {
		return bridgev2.EventHandlingResultIgnored, nil
	} else if item.ItemType != "action_log" {
		items := []*directtypes.Item{item}
		fbids := map[int64]int64{}
		if err := ic.resolveNativeUsers(ctx, fbids, directtypes.ItemUserPKs(items), directtypes.ItemPollVoterPKs(items)); err != nil {
			return bridgev2.EventHandlingResult{}, err
		}
		if msg := item.ToSlide(fbids, metaid.ParseUserLoginID(ic.UserLogin.ID)); msg != nil && (msg.SenderFBID != 0 || msg.SenderIGID != 0) {
			if item.ItemID != "" {
				ic.recentNativeItems.Push(item.ItemID, msg.ID)
			}
			if poll, ok := msg.Content.Content.(*slidetypes.MessageContentPoll); ok {
				return ic.handleNativePoll(ctx, thread.portalKey, msg, poll)
			}
			wrapped := ic.wrapMessage(thread.portalKey, msg)
			wrapped.TransactionID = networkid.TransactionID(item.ClientContext)
			return ic.UserLogin.QueueRemoteEvent(wrapped), nil
		}
		zerolog.Ctx(ctx).Warn().
			Str("item_type", item.ItemType).
			Int64("ig_user_id", item.UserID).
			Msg("Failed to convert native item, resyncing thread")
	} else if slices.ContainsFunc(evt.Ops, isNativeThreadReplace) || slices.ContainsFunc(evt.Ops, func(op slidetypes.PatchOp) bool {
		return isNativeReactionOp(op, thread.id)
	}) {
		return bridgev2.EventHandlingResultIgnored, nil
	}
	return ic.resyncNativeDeltaThread(ctx, thread)
}

func (ic *IGClient) resyncNativeDeltaThread(ctx context.Context, thread nativeThread) (bridgev2.EventHandlingResult, error) {
	if thread.resynced {
		return bridgev2.EventHandlingResultIgnored, nil
	}
	_, err := ic.resyncNativeThread(ctx, thread.id, "native delta")
	if errors.Is(err, httpclient.ErrRateLimited) {
		go ic.resyncMissingThread(thread.id, ic.resyncNativeThread)
		err = nil
	}
	return bridgev2.EventHandlingResultSuccess, err
}

func isNativeThreadReplace(op slidetypes.PatchOp) bool {
	return op.Op == "replace" && directtypes.ParsePatchPath(op.Path).Kind == directtypes.PatchTargetThread
}

func isNativeReactionOp(op slidetypes.PatchOp, threadID string) bool {
	target := directtypes.ParsePatchPath(op.Path)
	return target.Kind == directtypes.PatchTargetReaction && target.ThreadID == threadID
}

func (ic *IGClient) findNativeItemMessageID(ctx context.Context, portalKey networkid.PortalKey, itemID string) (string, error) {
	if msgID, _ := ic.recentNativeItems.Get(itemID); msgID != "" {
		return msgID, nil
	}
	ts, ok := directtypes.ItemIDTime(itemID)
	if !ok {
		zerolog.Ctx(ctx).Warn().Str("item_id", itemID).Msg("Invalid native item ID")
		return "", nil
	}
	ts = ts.Truncate(time.Millisecond)
	parts, err := ic.Main.Bridge.DB.Message.GetMessagesBetweenTimeQuery(ctx, portalKey, ts.Add(-time.Millisecond), ts)
	if err != nil {
		return "", err
	}
	var candidates []string
	for _, part := range parts {
		id, ok := metaid.ParseMessageID(part.ID).(metaid.ParsedFBMessageID)
		if !ok {
			continue
		}
		meta := part.Metadata.(*metaid.MessageMetadata)
		if meta.IGItemID == itemID {
			return id.ID, nil
		} else if meta.IGItemID == "" {
			candidates = append(candidates, id.ID)
		}
	}
	candidates = exslices.DeduplicateUnsorted(candidates)
	if len(candidates) != 1 {
		zerolog.Ctx(ctx).Warn().Str("item_id", itemID).Int("candidates", len(candidates)).Msg("Couldn't find message for native item")
		return "", nil
	}
	return candidates[0], nil
}

func (ic *IGClient) handleNativeItemDelete(ctx context.Context, thread nativeThread, itemID string) (bridgev2.EventHandlingResult, error) {
	msgID, err := ic.findNativeItemMessageID(ctx, thread.portalKey, itemID)
	if err != nil || msgID == "" {
		return bridgev2.EventHandlingResultIgnored, err
	}
	return ic.handleMessageDelete(thread.portalKey, msgID), nil
}

func (ic *IGClient) handleNativeEdit(ctx context.Context, thread nativeThread, itemID string, value json.RawMessage) (bridgev2.EventHandlingResult, error) {
	var item directtypes.Item
	if err := json.Unmarshal(value, &item); err != nil {
		return ignoreInvalidNativeOp(ctx, err)
	} else if (item.ItemType != "text" && item.ItemType != "link") || item.EditCount == 0 {
		zerolog.Ctx(ctx).Debug().Str("item_type", item.ItemType).Msg("Ignoring native item replace")
		return bridgev2.EventHandlingResultIgnored, nil
	}
	msgID, err := ic.findNativeItemMessageID(ctx, thread.portalKey, itemID)
	if err != nil || msgID == "" {
		return bridgev2.EventHandlingResultIgnored, err
	}
	item.MessageID = msgID
	msg := item.ToSlide(nil, 0)
	if msg == nil {
		return bridgev2.EventHandlingResultIgnored, nil
	}
	edit := &slidetypes.EditMessageEvent{MessageID: msgID, EditCount: item.EditCount}
	switch content := msg.Content.Content.(type) {
	case *slidetypes.MessageContentText:
		edit.TextBody = content.TextBody
	case *slidetypes.MessageContentXMA:
		edit.TextBody = content.XMATextBody
	}
	return ic.handleEdit(thread.portalKey, edit), nil
}

func (ic *IGClient) handleNativeReaction(
	ctx context.Context, thread nativeThread, itemID string, senderPK int64, remove bool, value json.RawMessage,
) (bridgev2.EventHandlingResult, error) {
	sender, err := ic.resolveNativeUser(ctx, senderPK)
	if err != nil || sender == 0 {
		return bridgev2.EventHandlingResultIgnored, err
	}
	msgID, err := ic.findNativeItemMessageID(ctx, thread.portalKey, itemID)
	if err != nil || msgID == "" {
		return bridgev2.EventHandlingResultIgnored, err
	}
	if remove {
		return ic.handleReactionDelete(ctx, thread.portalKey, &slidetypes.DeleteReactionEvent{
			MessageID: msgID,
			Reaction:  slidetypes.Reaction{SenderFBID: sender},
		}), nil
	}
	var reaction struct {
		Emoji     string             `json:"emoji"`
		Timestamp jsontime.UnixMicro `json:"timestamp"`
	}
	if err = json.Unmarshal(value, &reaction); err != nil {
		return ignoreInvalidNativeOp(ctx, err)
	}
	return ic.handleReaction(ctx, thread.portalKey, &slidetypes.CreateReactionEvent{
		MessageID: msgID,
		Reaction: slidetypes.Reaction{
			Reaction:            reaction.Emoji,
			ReactionTimestampMS: jsontime.UnixMilliString{Time: reaction.Timestamp.Truncate(time.Millisecond)},
			SenderFBID:          sender,
		},
	}), nil
}

func (ic *IGClient) handleNativeDMSettings(ctx context.Context, thread nativeThread, value json.RawMessage) (bridgev2.EventHandlingResult, error) {
	var settings *slidetypes.DMSettings
	if err := json.Unmarshal(value, &settings); err != nil {
		return ignoreInvalidNativeOp(ctx, err)
	} else if settings == nil {
		return bridgev2.EventHandlingResultIgnored, nil
	}
	var sender bridgev2.EventSender
	if actorPK, _ := strconv.ParseInt(string(settings.LastSetActorID), 10, 64); actorPK != 0 {
		if fbid, err := ic.resolveNativeUser(ctx, actorPK); err != nil {
			return bridgev2.EventHandlingResult{}, err
		} else if fbid != 0 {
			sender = ic.makeEventSender(fbid)
		}
	}
	return ic.handleDisappearingSetting(thread.portalKey, sender, settings), nil
}

func (ic *IGClient) handleNativeSeen(ctx context.Context, thread nativeThread, userPK int64, value json.RawMessage) (bridgev2.EventHandlingResult, error) {
	var seen struct {
		CreatedAt                     jsontime.UnixMicro `json:"created_at"`
		DisappearingMessagesSeenState struct {
			CreatedAt types.StringOrInt `json:"created_at"`
		} `json:"disappearing_messages_seen_state"`
	}
	if err := json.Unmarshal(value, &seen); err != nil {
		return ignoreInvalidNativeOp(ctx, err)
	}
	if seen.DisappearingMessagesSeenState.CreatedAt > 0 {
		if dmTime := time.UnixMicro(int64(seen.DisappearingMessagesSeenState.CreatedAt)); dmTime.After(seen.CreatedAt.Time) {
			seen.CreatedAt = jsontime.UMicro(dmTime)
		}
	}
	if seen.CreatedAt.IsZero() {
		zerolog.Ctx(ctx).Debug().Msg("Ignoring native seen marker without a timestamp")
		return bridgev2.EventHandlingResultIgnored, nil
	}
	sender, err := ic.resolveNativeUser(ctx, userPK)
	if err != nil || sender == 0 {
		return bridgev2.EventHandlingResultIgnored, err
	}
	return ic.dispatchRead(thread.portalKey, ic.makeEventSender(sender), seen.CreatedAt.Truncate(time.Millisecond)), nil
}

func (ic *IGClient) handleNativeThreadUpdate(
	ctx context.Context, thread nativeThread, evt *slidetypes.NativePatchEvent, update *directtypes.Thread,
) (bridgev2.EventHandlingResult, error) {
	switch evt.DeltaType {
	case slidetypes.NativeDeltaMarkThreadUnread:
		return ic.dispatchUnread(thread.portalKey, update.MarkedAsUnread), nil
	case slidetypes.NativeDeltaThreadName:
		var msg *slidetypes.Message
		if item := findNativeActionLog(evt.Ops); item != nil {
			if sender, err := ic.resolveNativeUser(ctx, item.UserID); err != nil {
				return bridgev2.EventHandlingResult{}, err
			} else if sender != 0 {
				msg = &slidetypes.Message{SenderFBID: sender, TimestampMS: jsontime.UnixMilliString{Time: item.Timestamp.Truncate(time.Millisecond)}}
			}
		}
		return ic.handleThreadName(thread.portalKey, &slidetypes.UpdateThreadNameEvent{Message: msg, ThreadName: update.ThreadTitle}), nil
	case slidetypes.NativeDeltaThreadMute:
		if update.Muted == nil {
			return bridgev2.EventHandlingResultIgnored, nil
		}
		return ic.handleMuteThread(thread.portalKey, *update.Muted), nil
	case slidetypes.NativeDeltaNonPersisted:
		if update.IsPin == nil {
			return bridgev2.EventHandlingResultIgnored, nil
		}
		return ic.handleThreadPin(thread.portalKey, *update.IsPin), nil
	default:
		return ic.resyncNativeDeltaThread(ctx, thread)
	}
}

func findNativeActionLog(ops []slidetypes.PatchOp) *directtypes.Item {
	for _, op := range ops {
		var item directtypes.Item
		if op.Op == "add" && directtypes.ParsePatchPath(op.Path).Kind == directtypes.PatchTargetItem &&
			json.Unmarshal(op.Value, &item) == nil && item.ItemType == "action_log" {
			return &item
		}
	}
	return nil
}

func (ic *IGClient) resolveNativeUser(ctx context.Context, pk int64) (int64, error) {
	fbids := map[int64]int64{}
	err := ic.resolveNativeUsers(ctx, fbids, []int64{pk}, nil)
	return fbids[pk], err
}
