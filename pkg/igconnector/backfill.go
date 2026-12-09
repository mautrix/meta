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
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/metadb"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
)

var _ bridgev2.BackfillingNetworkAPI = (*IGClient)(nil)

func (ic *IGClient) FetchMessages(ctx context.Context, params bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	meta, err := ic.ensureIGID(ctx, params.Portal)
	if err != nil {
		return nil, err
	}
	if params.Forward {
		return ic.fetchForwardBackfill(ctx, params, meta)
	}
	return ic.fetchBackwardBackfill(ctx, params, meta)
}

type nativeThreadBundle struct {
	Thread *slidetypes.ThreadInfo
}

func (ic *IGClient) fetchForwardBackfill(ctx context.Context, params bridgev2.FetchMessagesParams, meta *metaid.PortalMetadata) (*bridgev2.FetchMessagesResponse, error) {
	native := ic.Client.HasNativeSession()
	var thread *slidetypes.ThreadInfo
	switch bundle := params.BundledData.(type) {
	case *nativeThreadBundle:
		if native {
			thread = bundle.Thread
		}
	case *slidetypes.ThreadInfo:
		thread, native = bundle, false
	}
	resp, err := ic.fetchForwardBackfillFrom(ctx, params, meta, thread, native)
	if native && errors.Is(err, errNativePageNeedsWeb) {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Native thread page has unconverted item types, retrying through the web path")
		resp, err = ic.fetchForwardBackfillFrom(ctx, params, meta, nil, false)
	}
	return resp, err
}

func (ic *IGClient) fetchForwardBackfillFrom(
	ctx context.Context, params bridgev2.FetchMessagesParams, meta *metaid.PortalMetadata, thread *slidetypes.ThreadInfo, native bool,
) (*bridgev2.FetchMessagesResponse, error) {
	if thread == nil && native {
		var err error
		if thread, err = ic.fetchNativeThread(ctx, meta); err != nil {
			return nil, err
		}
		params.Portal.UpdateInfo(ctx, ic.wrapChatInfo(thread), ic.UserLogin, nil, time.Time{})
	} else if thread == nil {
		zerolog.Ctx(ctx).Debug().Msg("Fetching thread for forward backfill request...")
		resp, err := ic.Client.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(meta.IGID))
		if err != nil {
			return nil, fmt.Errorf("failed to get thread info: %w", err)
		}
		zerolog.Ctx(ctx).Trace().
			Any("thread_response", resp.ThreadInfo.AsIGDirectThread).
			Msg("Response for initial thread fetch")
		thread = resp.ThreadInfo.AsIGDirectThread
		if thread == nil {
			zerolog.Ctx(ctx).Debug().Msg("No thread info received for forward backfill")
			return &bridgev2.FetchMessagesResponse{}, nil
		}
		params.Portal.UpdateInfo(ctx, ic.wrapChatInfo(thread), ic.UserLogin, nil, time.Time{})
	}
	canBackwardsBackfill := params.AnchorMessage == nil && ic.Main.Bridge.Config.Backfill.Queue.AnyEnabled()
	needsMore := len(thread.SlideMessages.Edges) < params.Count &&
		thread.SlideMessages.PageInfo.HasNextPage && !canBackwardsBackfill
	cursor := thread.SlideMessages.PageInfo.EndCursor
	var anchorID string
	var anchorTS time.Time
	if params.AnchorMessage != nil {
		rawParsed := metaid.ParseMessageID(params.AnchorMessage.ID)
		parsed, ok := rawParsed.(metaid.ParsedFBMessageID)
		if !ok {
			return nil, fmt.Errorf("unexpected message ID type %T", rawParsed)
		}
		anchorID = parsed.ID
		anchorTS = params.AnchorMessage.Timestamp
	}
	foundAnchor := false
	var messages []slidetypes.Node[*slidetypes.Message]
	appendMessages := func(t *slidetypes.SlideMessages) {
		if anchorID != "" {
			for i, msg := range t.Edges {
				if msg.Node.ID == anchorID || msg.Node.TimestampMS.Before(anchorTS) {
					foundAnchor = true
					t.Edges = t.Edges[:i]
					break
				}
			}
		}
		messages = append(messages, t.Edges...)
		cursor = t.PageInfo.EndCursor
		needsMore = len(messages) < params.Count && t.PageInfo.HasNextPage
	}
	appendMessages(thread.SlideMessages)
	for needsMore && !foundAnchor && !canBackwardsBackfill {
		zerolog.Ctx(ctx).Debug().
			Int("collected_count", len(messages)).
			Int("limit", params.Count).
			Str("cursor", cursor).
			Msg("Fetching additional batch of messages for forward backfill")
		if native {
			page, err := ic.fetchNativeThreadPage(ctx, meta, cursor)
			if err != nil {
				return nil, err
			}
			appendMessages(page)
			continue
		}
		resp, err := ic.Client.PaginateMessages(ctx, &slidetypes.PaginateMessagesRequest{
			AfterCursor: &cursor,
			ThreadID:    meta.IGID,
			FirstN:      20,

			InitialMessagePageCount: 20,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to paginate messages: %w", err)
		}
		zerolog.Ctx(ctx).Trace().
			Any("paginate_response", resp.ThreadInfo.AsIGDirectThread.Messages).
			Msg("Response for pagination")
		appendMessages(resp.ThreadInfo.AsIGDirectThread.Messages)
	}
	var markRead bool
	var readUpTo time.Time
	for _, rr := range thread.SlideReadReceipts {
		if metaid.MakeUserLoginID(rr.ParticipantFBID) == ic.UserLogin.ID {
			readUpTo = rr.WatermarkTimestampMS.Time
			markRead = !readUpTo.Before(thread.LastActivityTimestampMS.Time)
			break
		}
	}
	if thread.MarkedAsUnread {
		markRead = false
		readUpTo = time.Time{}
	}
	wrapped, complete := ic.wrapBackfillMessages(ctx, params.Portal, messages)
	return &bridgev2.FetchMessagesResponse{
		Messages:         wrapped,
		Forward:          true,
		MarkRead:         markRead,
		ReadUpTo:         readUpTo,
		CompleteCallback: complete,
	}, ctx.Err()
}

const BackfillCursorPrefix = "ig:"

func (ic *IGClient) fetchBackwardBackfill(ctx context.Context, params bridgev2.FetchMessagesParams, meta *metaid.PortalMetadata) (*bridgev2.FetchMessagesResponse, error) {
	if ic.Client.HasNativeSession() {
		resp, err := ic.fetchNativeBackwardBackfill(ctx, params, meta, nativeBackfillCursor(params))
		if !errors.Is(err, errNativePageNeedsWeb) {
			return resp, err
		} else if params.AnchorMessage == nil {
			return nil, err
		}
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Native thread page has unconverted item types, retrying through the web path")
		params.Cursor = ""
	}
	cursorVal, ok := strings.CutPrefix(string(params.Cursor), BackfillCursorPrefix)
	var beforeMessageID *string
	cursor := &cursorVal
	if !ok || cursorVal == "" {
		cursor = nil
		if params.AnchorMessage == nil {
			// TODO is it possible to hit this for non-empty chats?
			zerolog.Ctx(ctx).Debug().Msg("Returning empty response to backwards backfill request with no cursor nor anchor")
			return &bridgev2.FetchMessagesResponse{}, nil
		}
		rawParsed := metaid.ParseMessageID(params.AnchorMessage.ID)
		parsed, ok := rawParsed.(metaid.ParsedFBMessageID)
		if !ok {
			return nil, fmt.Errorf("unexpected message ID type %T", rawParsed)
		}
		beforeMessageID = &parsed.ID
	}
	hasMore := true
	var messages []slidetypes.Node[*slidetypes.Message]
	for hasMore && len(messages) < params.Count {
		resp, err := ic.Client.PaginateMessages(ctx, &slidetypes.PaginateMessagesRequest{
			AfterCursor:        cursor,
			OlderThanMessageID: beforeMessageID,
			ThreadID:           meta.IGID,
			FirstN:             20,

			InitialMessagePageCount: 20,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to paginate messages: %w", err)
		}
		zerolog.Ctx(ctx).Trace().
			Any("paginate_response", resp.ThreadInfo.AsIGDirectThread.Messages).
			Msg("Response for backwards pagination")
		messages = append(messages, resp.ThreadInfo.AsIGDirectThread.Messages.Edges...)
		beforeMessageID = nil
		cursor = &resp.ThreadInfo.AsIGDirectThread.Messages.PageInfo.EndCursor
		hasMore = resp.ThreadInfo.AsIGDirectThread.Messages.PageInfo.HasNextPage
	}
	if len(messages) == 0 || cursor == nil {
		return &bridgev2.FetchMessagesResponse{}, nil
	}
	wrapped, complete := ic.wrapBackfillMessages(ctx, params.Portal, messages)
	return &bridgev2.FetchMessagesResponse{
		Messages:         wrapped,
		CompleteCallback: complete,
		Cursor:           networkid.PaginationCursor(BackfillCursorPrefix + *cursor),
		HasMore:          hasMore,
	}, ctx.Err()
}

func (ic *IGClient) wrapBackfillMessages(
	ctx context.Context, portal *bridgev2.Portal, messages []slidetypes.Node[*slidetypes.Message],
) ([]*bridgev2.BackfillMessage, func()) {
	// Instagram returns messages newest to oldest, bridgev2 wants oldest to newest
	slices.Reverse(messages)
	for _, msg := range messages {
		if msg.Node.IGItemID != "" {
			ic.recentNativeItems.Push(msg.Node.IGItemID, msg.Node.ID)
		}
	}
	messages, pollStarts, pollUpdates := ic.splitBackfilledPolls(ctx, portal, messages)
	out := make([]*bridgev2.BackfillMessage, len(messages))
	var reactions []*metadb.IGReactionEntry
	for i, msg := range messages {
		if ctx.Err() != nil {
			return nil, nil
		}
		msgID := metaid.MakeFBMessageID(msg.Node.ID)
		sender := ic.makeMessageSender(msg.Node)
		intent, ok := portal.GetIntentFor(ctx, sender, ic.UserLogin, bridgev2.RemoteEventBackfill)
		if !ok {
			intent = ic.Main.Bridge.Bot
		}
		out[i] = &bridgev2.BackfillMessage{
			ConvertedMessage: ic.Main.MsgConv.ToMatrix(
				ctx, portal, ic.Client, ic.UserLogin, intent, msgID, msg.Node,
				ic.Main.Config.DisableXMABackfill || ic.Main.Config.DisableXMAAlways,
			),
			Sender:      sender,
			ID:          msgID,
			Timestamp:   msg.Node.TimestampMS.Time,
			StreamOrder: msg.Node.TimestampMS.UnixMilli(),
			Reactions:   make([]*bridgev2.BackfillReaction, len(msg.Node.Reactions)),
			//TxnID: msg.Node.OfflineThreadingID,
		}
		var reactionTargetPart *networkid.PartID
		for _, part := range out[i].Parts {
			if part.ID == igconv.XMATextBodyPartID {
				reactionTargetPart = &part.ID
				break
			}
		}
		for j, react := range msg.Node.Reactions {
			out[i].Reactions[j] = &bridgev2.BackfillReaction{
				TargetPart: reactionTargetPart,
				Timestamp:  react.ReactionTimestampMS.Time,
				Sender:     ic.makeEventSender(react.SenderFBID),
				Emoji:      react.Reaction,
			}
			if react.LogMessageID != "" {
				reactions = append(reactions, &metadb.IGReactionEntry{
					TargetMsgID:   msg.Node.ID,
					Sender:        react.SenderFBID,
					ReactionMsgID: react.LogMessageID,
				})
			}
		}
	}
	err := ic.Main.DB.PutManyIGReactions(ctx, portal.PortalKey, reactions)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to store IG reaction mappings from backfill")
	}
	return out, ic.completeBackfilledPolls(ctx, portal, pollStarts, pollUpdates)
}

var errNativePageNeedsWeb = errors.New("native thread page has item types without a native conversion")

func nativeBackfillCursor(params bridgev2.FetchMessagesParams) string {
	if cursor, ok := strings.CutPrefix(string(params.Cursor), instameow.NativeCursorPrefix); ok {
		return cursor
	} else if params.AnchorMessage == nil {
		return ""
	} else if msgMeta, ok := params.AnchorMessage.Metadata.(*metaid.MessageMetadata); ok && msgMeta.IGItemID != "" {
		return msgMeta.IGItemID
	}
	return directtypes.ItemIDAt(params.AnchorMessage.Timestamp)
}

func (ic *IGClient) fetchNativeBackwardBackfill(
	ctx context.Context, params bridgev2.FetchMessagesParams, meta *metaid.PortalMetadata, cursor string,
) (*bridgev2.FetchMessagesResponse, error) {
	var messages []slidetypes.Node[*slidetypes.Message]
	for cursor != "" && len(messages) < params.Count {
		page, err := ic.fetchNativeThreadPage(ctx, meta, cursor)
		if err != nil {
			return nil, err
		}
		messages = append(messages, page.Edges...)
		cursor = page.PageInfo.EndCursor
	}
	wrapped, complete := ic.wrapBackfillMessages(ctx, params.Portal, messages)
	resp := &bridgev2.FetchMessagesResponse{
		Messages:         wrapped,
		HasMore:          cursor != "",
		CompleteCallback: complete,
	}
	if resp.HasMore {
		resp.Cursor = networkid.PaginationCursor(instameow.NativeCursorPrefix + cursor)
	}
	return resp, ctx.Err()
}

func (ic *IGClient) fetchNativeThread(ctx context.Context, meta *metaid.PortalMetadata) (*slidetypes.ThreadInfo, error) {
	nativeThread, err := ic.Client.FetchNativeThread(ctx, meta.IGThreadID)
	if err != nil {
		return nil, err
	}
	thread := nativeThread.ToSlide(ctx, ic.nativeViewer())
	if err = ic.saveThreadMappings(ctx, thread); err != nil {
		return nil, err
	}
	thread.SlideMessages, err = ic.convertNativeItems(ctx, nativeThread.Items, nativeThread.OlderCursor())
	return thread, err
}

func (ic *IGClient) fetchNativeThreadPage(ctx context.Context, meta *metaid.PortalMetadata, beforeItemID string) (*slidetypes.SlideMessages, error) {
	items, olderCursor, err := ic.Client.FetchThreadPage(ctx, meta.IGThreadID, beforeItemID)
	if err != nil {
		return nil, err
	}
	return ic.convertNativeItems(ctx, items, olderCursor)
}

func (ic *IGClient) convertNativeItems(ctx context.Context, items []*directtypes.Item, olderCursor string) (*slidetypes.SlideMessages, error) {
	fbids, err := ic.resolveNativeUsers(ctx, directtypes.ItemUserPKs(items))
	if err != nil {
		return nil, err
	}
	ic.resolveNativePollVoters(ctx, fbids, directtypes.ItemPollVoterPKs(items))
	viewerFBID := metaid.ParseUserLoginID(ic.UserLogin.ID)
	out := &slidetypes.SlideMessages{}
	for _, item := range items {
		msg := item.ToSlide(fbids, viewerFBID)
		if msg == nil && item.MessageID != "" {
			return nil, fmt.Errorf("%w (%s item %s)", errNativePageNeedsWeb, item.ItemType, item.MessageID)
		} else if msg == nil {
			zerolog.Ctx(ctx).Warn().Str("item_type", item.ItemType).Msg("Skipping native item without a message ID")
			continue
		}
		out.Edges = append(out.Edges, slidetypes.Node[*slidetypes.Message]{Node: msg})
	}
	if len(items) > 0 {
		out.PageInfo.EndCursor = olderCursor
		out.PageInfo.HasNextPage = olderCursor != ""
	}
	return out, nil
}

func (ic *IGClient) resolveNativeUsers(ctx context.Context, pks []int64) (map[int64]int64, error) {
	fbids := map[int64]int64{}
	if viewerPK := ic.nativeViewerPK(); viewerPK != 0 {
		fbids[viewerPK] = metaid.ParseUserLoginID(ic.UserLogin.ID)
	}
	for _, pk := range pks {
		if _, ok := fbids[pk]; ok || pk == 0 {
			continue
		}
		igid := strconv.FormatInt(pk, 10)
		fbid, err := ic.Main.DB.GetFBIDForIGUser(ctx, igid)
		if err != nil {
			return nil, fmt.Errorf("failed to get FBID for IG user %d: %w", pk, err)
		} else if fbid == 0 {
			if fbid, err = ic.fetchNativeUserFBID(ctx, igid); err != nil {
				return nil, err
			}
		}
		fbids[pk] = fbid
	}
	return fbids, nil
}

func (ic *IGClient) resolveNativePollVoters(ctx context.Context, fbids map[int64]int64, pks []int64) {
	for _, pk := range pks {
		if _, ok := fbids[pk]; ok {
			continue
		}
		igid := strconv.FormatInt(pk, 10)
		fbid, err := ic.Main.DB.GetFBIDForIGUser(ctx, igid)
		if err == nil && fbid == 0 {
			fbid, err = ic.fetchNativeUserFBID(ctx, igid)
		}
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Int64("ig_user_id", pk).Msg("Failed to resolve native poll voter, marking their options as truncated")
		}
		fbids[pk] = fbid
	}
}

func (ic *IGClient) fetchNativeUserFBID(ctx context.Context, igid string) (int64, error) {
	user, err := ic.Client.FetchNativeUser(ctx, igid)
	if errors.Is(err, instameow.ErrNativeUserNotFound) {
		zerolog.Ctx(ctx).Debug().Str("ig_user_id", igid).Msg("Native user doesn't exist")
		return 0, nil
	} else if err != nil {
		return 0, fmt.Errorf("failed to fetch IG user %s: %w", igid, err)
	} else if user.InteropMessagingUserFBID == 0 {
		zerolog.Ctx(ctx).Debug().Str("ig_user_id", igid).Msg("Native user has no messaging FBID")
		return 0, nil
	} else if err = ic.Main.DB.PutFBIDForIGUser(ctx, igid, user.InteropMessagingUserFBID); err != nil {
		return 0, fmt.Errorf("failed to save FBID for IG user %s: %w", igid, err)
	}
	return user.InteropMessagingUserFBID, nil
}

func (ic *IGClient) nativeViewer() *directtypes.User {
	return &directtypes.User{PK: ic.nativeViewerPK(), InteropMessagingUserFBID: metaid.ParseUserLoginID(ic.UserLogin.ID)}
}

func (ic *IGClient) nativeViewerPK() int64 {
	if session := ic.Client.GetInstagramNativeSession(); session != nil {
		pk, _ := strconv.ParseInt(session.UserID, 10, 64)
		return pk
	}
	return 0
}
