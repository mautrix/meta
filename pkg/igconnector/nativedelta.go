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
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exslices"
	"go.mau.fi/util/jsontime"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

type nativeThread struct {
	portalKey networkid.PortalKey
	id        string
	igid      string
	resynced  bool
}

func (ic *IGClient) handleNativeDelta(ctx context.Context, evt *slidetypes.NativePatchEvent) error {
	if evt.DeltaType == slidetypes.NativeDeltaNoOp && evt.PatchDeltaType == slidetypes.NativePatchDeltaNewMessage {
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
	ctx context.Context, evt *slidetypes.NativePatchEvent, op slidetypes.NativePatchOp,
) (bridgev2.EventHandlingResult, error) {
	var threadID string
	var create func() (string, error)
	var handle func(thread nativeThread) (bridgev2.EventHandlingResult, error)
	if id, ok := strings.CutPrefix(op.Path, "/direct_v2/inbox/threads/"); ok && !strings.Contains(id, "/") {
		threadID = id
		switch op.Op {
		case "remove":
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleThreadDelete(thread.portalKey), nil
			}
		case "replace":
			var update directtypes.Thread
			if err := json.Unmarshal(op.Value, &update); err != nil {
				return ignoreInvalidNativeOp(ctx, err)
			} else if update.ThreadID != id || update.ThreadV2ID == "" || update.MessagingThreadKey == 0 {
				zerolog.Ctx(ctx).Debug().Msg("Ignoring native thread replace without a full thread")
				return bridgev2.EventHandlingResultIgnored, nil
			}
			if update.Pending || update.Spam {
				create = func() (string, error) {
					return update.ThreadV2ID, ic.saveNativeThreadMappings(ctx, update)
				}
			}
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeThreadUpdate(ctx, thread, evt, &update)
			}
		}
	} else if path, ok := strings.CutPrefix(op.Path, "/direct_v2/threads/"); ok {
		parts := strings.Split(path, "/")
		threadID = parts[0]
		switch {
		case len(parts) == 3 && parts[1] == "items":
			itemID := parts[2]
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
				create = func() (string, error) {
					return ic.fetchNativeThreadIGID(ctx, threadID, itemID)
				}
				handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
					return ic.handleNativeItem(ctx, thread, evt, &item)
				}
			case "remove":
				handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
					return ic.handleNativeItemDelete(ctx, thread, itemID)
				}
			case "replace":
				handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
					return ic.handleNativeEdit(ctx, thread, itemID, op.Value)
				}
			}
		case len(parts) == 6 && parts[1] == "items" && parts[3] == "reactions" && parts[4] == "likes":
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeReaction(ctx, thread, parts[2], parts[5], op.Op == "remove", op.Value)
			}
		case len(parts) == 4 && parts[1] == "participants" && parts[3] == "has_seen" && op.Op == "replace":
			handle = func(thread nativeThread) (bridgev2.EventHandlingResult, error) {
				return ic.handleNativeSeen(ctx, thread, parts[2], op.Value)
			}
		}
	}
	if handle == nil {
		zerolog.Ctx(ctx).Debug().Msg("Ignoring unhandled native delta op")
		return bridgev2.EventHandlingResultIgnored, nil
	}
	thread, err := ic.getNativeThread(ctx, threadID, create)
	if errors.Is(err, httpclient.ErrRateLimited) && thread.igid != "" {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get info for missing thread, will retry later")
		go ic.resyncMissingThread(thread.igid)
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

func (ic *IGClient) getNativeThread(ctx context.Context, threadID string, create func() (string, error)) (nativeThread, error) {
	fbid, err := ic.Main.DB.GetFBIDForIGThread(ctx, threadID, ic.UserLogin.ID)
	if err != nil {
		return nativeThread{}, err
	}
	var igid string
	if fbid != 0 {
		if igid, err = ic.Main.DB.GetIGChatForFBID(ctx, fbid, ic.UserLogin.ID); err != nil {
			return nativeThread{}, err
		} else if igid == "" {
			portal, err := ic.Main.Bridge.GetExistingPortalByKey(ctx, ic.makeUncertainPortalKey(fbid))
			if err != nil {
				return nativeThread{}, err
			} else if portal != nil {
				return nativeThread{portalKey: portal.PortalKey, igid: portal.Metadata.(*metaid.PortalMetadata).IGID}, nil
			}
		}
	}
	if igid == "" {
		if create == nil {
			return nativeThread{}, nil
		} else if igid, err = create(); err != nil {
			return nativeThread{}, err
		}
	}
	thread := nativeThread{igid: igid}
	thread.portalKey, thread.resynced, err = ic.ensurePortal(ctx, igid, create != nil, "native delta")
	return thread, err
}

func (ic *IGClient) saveNativeThreadMappings(ctx context.Context, thread directtypes.Thread) error {
	thread.Items = nil
	viewer := &directtypes.User{PK: ic.nativeViewerPK(), InteropMessagingUserFBID: metaid.ParseUserLoginID(ic.UserLogin.ID)}
	return ic.saveThreadMappings(ctx, thread.ToSlide(ctx, viewer))
}

func (ic *IGClient) resyncNativeRequests(ctx context.Context) {
	log := zerolog.Ctx(ctx)
	resp, err := ic.Client.PaginateMailbox(ctx, slidetypes.MakePaginateMailboxRequest(metaid.ParseUserLoginID(ic.UserLogin.ID), "", "PENDING", nil))
	if err != nil && resp != nil && resp.Mailbox != nil {
		log.Warn().Err(err).Msg("Message request page contained errors, ignoring")
	} else if err != nil {
		log.Err(err).Msg("Failed to fetch message requests")
		return
	} else if resp.Mailbox == nil {
		log.Warn().Msg("Message request response didn't contain a mailbox")
		return
	}
	var newest *slidetypes.ThreadInfo
	for _, edge := range resp.Mailbox.ThreadsByFolder.Edges {
		thread := edge.Node.AsIGDirectThread
		if thread != nil && (newest == nil || thread.LastActivityTimestampMS.After(newest.LastActivityTimestampMS.Time)) {
			newest = thread
		}
	}
	if newest == nil {
		log.Debug().Msg("No message requests found")
	} else if err = ic.saveThreadMappings(ctx, newest); err != nil {
		log.Err(err).Msg("Failed to save message request thread mappings")
	} else if res := ic.UserLogin.QueueRemoteEvent(ic.wrapChatResync(newest, false, "native request")); !res.Success {
		log.Err(res.Error).Msg("Failed to queue message request resync")
	}
}

func (ic *IGClient) fetchNativeThreadIGID(ctx context.Context, threadID, cursor string) (string, error) {
	thread, err := ic.Client.FetchNativeThread(ctx, threadID, cursor)
	if err != nil {
		return "", fmt.Errorf("failed to fetch unknown thread: %w", err)
	} else if thread.ThreadV2ID == "" || thread.MessagingThreadKey == 0 {
		zerolog.Ctx(ctx).Warn().Msg("Native thread response has no thread keys")
		return "", nil
	}
	return thread.ThreadV2ID, ic.saveNativeThreadMappings(ctx, *thread)
}

func (ic *IGClient) handleNativeItem(
	ctx context.Context, thread nativeThread, evt *slidetypes.NativePatchEvent, item *directtypes.Item,
) (bridgev2.EventHandlingResult, error) {
	if item.ItemType != "action_log" {
		fbids, _, err := ic.resolveNativeUsers(ctx, directtypes.ItemUserPKs([]*directtypes.Item{item}))
		if err != nil {
			return bridgev2.EventHandlingResult{}, err
		}
		if msg := item.ToSlide(fbids, metaid.ParseUserLoginID(ic.UserLogin.ID)); msg != nil && msg.SenderFBID != 0 {
			if item.ItemID != "" {
				ic.recentNativeItems.Push(item.ItemID, msg.ID)
			}
			if _, ok := msg.Content.Content.(*slidetypes.MessageContentPoll); ok {
				return ic.UserLogin.QueueRemoteEvent(ic.wrapNativePoll(thread.portalKey, msg)), nil
			}
			wrapped := ic.wrapMessage(thread.portalKey, msg)
			wrapped.TransactionID = networkid.TransactionID(item.ClientContext)
			return ic.UserLogin.QueueRemoteEvent(wrapped), nil
		}
		zerolog.Ctx(ctx).Warn().
			Str("item_type", item.ItemType).
			Int64("ig_user_id", item.UserID).
			Msg("Failed to convert native item, resyncing thread")
	} else if slices.ContainsFunc(evt.Ops, isNativeThreadReplace) || slices.ContainsFunc(evt.Ops, func(op slidetypes.NativePatchOp) bool {
		return isNativeReactionOp(op, thread.id)
	}) {
		return bridgev2.EventHandlingResultIgnored, nil
	}
	return ic.resyncNativeThread(ctx, thread)
}

func (ic *IGClient) resyncNativeThread(ctx context.Context, thread nativeThread) (bridgev2.EventHandlingResult, error) {
	if thread.resynced || thread.igid == "" {
		return bridgev2.EventHandlingResultIgnored, nil
	}
	_, err := ic.getAndResyncThread(ctx, thread.igid, "native delta")
	if errors.Is(err, httpclient.ErrRateLimited) {
		go ic.resyncMissingThread(thread.igid)
		err = nil
	}
	return bridgev2.EventHandlingResultSuccess, err
}

func isNativeThreadReplace(op slidetypes.NativePatchOp) bool {
	id, ok := strings.CutPrefix(op.Path, "/direct_v2/inbox/threads/")
	return ok && op.Op == "replace" && !strings.Contains(id, "/")
}

func isNativeReactionOp(op slidetypes.NativePatchOp, threadID string) bool {
	return strings.HasPrefix(op.Path, "/direct_v2/threads/"+threadID+"/items/") && strings.Contains(op.Path, "/reactions/")
}

func (ic *IGClient) findNativeItemMessageID(ctx context.Context, portalKey networkid.PortalKey, itemID string) (string, error) {
	if msgID, _ := ic.recentNativeItems.Get(itemID); msgID != "" {
		return msgID, nil
	}
	parsed, ok := new(big.Int).SetString(itemID, 10)
	if !ok {
		zerolog.Ctx(ctx).Warn().Str("item_id", itemID).Msg("Invalid native item ID")
		return "", nil
	}
	ts := time.UnixMicro(parsed.Rsh(parsed, 64).Int64()).Truncate(time.Millisecond)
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
		meta, _ := part.Metadata.(*metaid.MessageMetadata)
		if meta != nil && meta.IGItemID == itemID {
			return id.ID, nil
		} else if meta == nil || meta.IGItemID == "" {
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
	ctx context.Context, thread nativeThread, itemID, rawSenderPK string, remove bool, value json.RawMessage,
) (bridgev2.EventHandlingResult, error) {
	senderPK, _ := strconv.ParseInt(rawSenderPK, 10, 64)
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

func (ic *IGClient) handleNativeSeen(ctx context.Context, thread nativeThread, rawUserPK string, value json.RawMessage) (bridgev2.EventHandlingResult, error) {
	var seen struct {
		CreatedAt jsontime.UnixMicro `json:"created_at"`
	}
	if err := json.Unmarshal(value, &seen); err != nil {
		return ignoreInvalidNativeOp(ctx, err)
	} else if seen.CreatedAt.IsZero() {
		zerolog.Ctx(ctx).Debug().Msg("Ignoring native seen marker without a timestamp")
		return bridgev2.EventHandlingResultIgnored, nil
	}
	userPK, _ := strconv.ParseInt(rawUserPK, 10, 64)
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
		return ic.resyncNativeThread(ctx, thread)
	}
}

func findNativeActionLog(ops []slidetypes.NativePatchOp) *directtypes.Item {
	for _, op := range ops {
		var item directtypes.Item
		if op.Op == "add" && strings.Contains(op.Path, "/items/") &&
			json.Unmarshal(op.Value, &item) == nil && item.ItemType == "action_log" {
			return &item
		}
	}
	return nil
}

func (ic *IGClient) resolveNativeUser(ctx context.Context, pk int64) (int64, error) {
	fbids, _, err := ic.resolveNativeUsers(ctx, []int64{pk})
	if err == nil && fbids[pk] == 0 {
		zerolog.Ctx(ctx).Debug().Int64("ig_user_id", pk).Msg("Ignoring native delta from unknown user")
	}
	return fbids[pk], err
}

func (ic *IGClient) nativeViewerPK() int64 {
	if session := ic.Client.GetInstagramNativeSession(); session != nil {
		pk, _ := strconv.ParseInt(session.UserID, 10, 64)
		return pk
	}
	return 0
}
