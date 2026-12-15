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
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
)

func (ic *IGClient) handleNativePoll(
	ctx context.Context, portalKey networkid.PortalKey, msg *slidetypes.Message, poll *slidetypes.MessageContentPoll,
) (bridgev2.EventHandlingResult, error) {
	targetID, err := ic.Main.DB.GetPollMessageID(ctx, portalKey, poll.PollID)
	if err != nil {
		return bridgev2.EventHandlingResult{}, fmt.Errorf("failed to find poll %d: %w", poll.PollID, err)
	} else if targetID == "" {
		targetID, _ = ic.recentNativePolls.Get(poll.PollID)
	}
	if targetID != "" {
		res := ic.UserLogin.QueueRemoteEvent(ic.wrapNativePollSnapshot(portalKey, targetID, msg, msg.TimestampMS.UnixMilli()))
		if res.Success {
			ic.fetchNativePoll(ctx, portalKey, targetID, msg)
		}
		return res, nil
	}
	evt := ic.wrapMessage(portalKey, msg)
	ic.recentNativePolls.Push(poll.PollID, evt.ID)
	evt.PostHandleFunc = func(ctx context.Context, portal *bridgev2.Portal) {
		ic.saveNativePoll(ctx, portal, evt.ID, poll.PollID)
	}
	res := ic.UserLogin.QueueRemoteEvent(evt)
	if res.Success && slices.ContainsFunc(poll.Options, func(option slidetypes.PollOption) bool { return len(option.VoterFBIDs) > 0 }) {
		res = ic.UserLogin.QueueRemoteEvent(ic.wrapNativePollSnapshot(portalKey, evt.ID, msg, msg.TimestampMS.UnixMilli()))
	}
	if res.Success {
		ic.fetchNativePoll(ctx, portalKey, evt.ID, msg)
	}
	return res, nil
}

func (ic *IGClient) fetchNativePoll(ctx context.Context, portalKey networkid.PortalKey, targetID networkid.MessageID, msg *slidetypes.Message) {
	poll := msg.Content.Content.(*slidetypes.MessageContentPoll)
	if len(poll.Options) < 3 && !slices.ContainsFunc(poll.Options, func(option slidetypes.PollOption) bool { return option.Truncated }) {
		return
	}
	ctx = zerolog.Ctx(ctx).WithContext(ic.Main.Bridge.BackgroundCtx)
	go func() {
		requestedMS := time.Now().UnixMilli()
		groupPoll, err := ic.Client.FetchNativeGroupPoll(ctx, poll.PollID)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Int64("poll_id", poll.PollID).Msg("Failed to fetch poll details")
			return
		}
		fbids := map[int64]int64{}
		if err = ic.resolveNativeUsers(ctx, fbids, nil, groupPoll.VoterPKs()); err != nil {
			zerolog.Ctx(ctx).Err(err).Int64("poll_id", poll.PollID).Msg("Failed to resolve poll voters")
			return
		}
		fetched := *msg
		if content := groupPoll.ToSlide(fbids); content != nil {
			fetched.Content.Content = content
			ic.UserLogin.QueueRemoteEvent(ic.wrapNativePollSnapshot(portalKey, targetID, &fetched, requestedMS))
		}
	}()
}

func (ic *IGClient) wrapNativePollSnapshot(
	portalKey networkid.PortalKey, targetID networkid.MessageID, msg *slidetypes.Message, requestedMS int64,
) *simplevent.Message[*slidetypes.Message] {
	return &simplevent.Message[*slidetypes.Message]{
		EventMeta: ic.makeMessageEventMeta(portalKey, msg, bridgev2.RemoteEventMessageUpsert),
		ID:        targetID,
		Data:      msg,
		ConvertMessageFunc: func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, *slidetypes.Message) (*bridgev2.ConvertedMessage, error) {
			return nil, bridgev2.ErrIgnoringRemoteEvent
		},
		HandleExistingFunc: func(
			ctx context.Context, portal *bridgev2.Portal, _ bridgev2.MatrixAPI, existing []*database.Message, msg *slidetypes.Message,
		) (bridgev2.UpsertResult, error) {
			return ic.reconcileNativePoll(ctx, portal, existing, msg.Content.Content.(*slidetypes.MessageContentPoll), msg.TimestampMS.UnixMilli(), requestedMS)
		},
	}
}

func (ic *IGClient) saveNativePoll(ctx context.Context, portal *bridgev2.Portal, msgID networkid.MessageID, pollID int64) {
	if _, err := msgconv.SavePollLookup(ctx, ic.Main.Bridge, ic.Main.DB, portal.Receiver, msgID, pollID); err != nil {
		zerolog.Ctx(ctx).Err(err).Int64("poll_id", pollID).Msg("Failed to save poll lookup")
	}
}

func (ic *IGClient) reconcileNativePoll(
	ctx context.Context, portal *bridgev2.Portal, existing []*database.Message, poll *slidetypes.MessageContentPoll, timestampMS, requestedMS int64,
) (bridgev2.UpsertResult, error) {
	parent := msgconv.PollRoot(existing)
	if parent == nil {
		return bridgev2.UpsertResult{}, nil
	}
	stored := parent.Metadata.(*metaid.MessageMetadata)
	if timestampMS < stored.PollUpdatedMS {
		return bridgev2.UpsertResult{}, nil
	}
	data := igconv.PollSnapshot(poll, timestampMS)
	for actor, previous := range stored.PollVotes {
		selection := slices.Clone(data.Votes[actor])
		for _, optionID := range previous.OptionIDs {
			if !slices.ContainsFunc(poll.Options, func(option slidetypes.PollOption) bool { return option.ID == optionID && !option.Truncated }) {
				selection = append(selection, optionID)
			}
		}
		if len(selection) > len(data.Votes[actor]) {
			slices.Sort(selection)
			data.Votes[actor] = slices.Compact(selection)
		}
	}
	result, _, _, err := msgconv.ApplyPollSnapshot(
		ctx, ic.Main.Bridge, portal.PortalKey, existing, data, timestampMS, requestedMS, false, time.UnixMilli(timestampMS), ic.makeEventSender,
	)
	return result, err
}

func (ic *IGClient) splitBackfilledPolls(
	ctx context.Context, portal *bridgev2.Portal, messages []slidetypes.Node[*slidetypes.Message],
) (kept []slidetypes.Node[*slidetypes.Message], starts, deferred []*slidetypes.Message) {
	seen := make(map[int64]bool)
	kept = slices.DeleteFunc(messages, func(msg slidetypes.Node[*slidetypes.Message]) bool {
		poll, ok := msg.Node.Content.Content.(*slidetypes.MessageContentPoll)
		if !ok {
			return false
		} else if !seen[poll.PollID] {
			seen[poll.PollID] = true
			targetID, err := ic.Main.DB.GetPollMessageID(ctx, portal.PortalKey, poll.PollID)
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Int64("poll_id", poll.PollID).Msg("Failed to find poll")
			} else if targetID == "" {
				starts = append(starts, msg.Node)
				return false
			}
		}
		deferred = append(deferred, msg.Node)
		return true
	})
	return
}

func (ic *IGClient) completeBackfilledPolls(ctx context.Context, portal *bridgev2.Portal, starts, deferred []*slidetypes.Message) func() {
	if len(starts) == 0 && len(deferred) == 0 {
		return nil
	}
	return func() {
		ctx := context.WithoutCancel(ctx)
		for _, msg := range starts {
			pollID := msg.Content.Content.(*slidetypes.MessageContentPoll).PollID
			if targetID, err := ic.Main.DB.GetPollMessageID(ctx, portal.PortalKey, pollID); err != nil {
				zerolog.Ctx(ctx).Err(err).Int64("poll_id", pollID).Msg("Failed to find poll")
			} else if targetID == "" {
				ic.saveNativePoll(ctx, portal, metaid.MakeFBMessageID(msg.ID), pollID)
			}
		}
		go func() {
			latest := make(map[int64]*slidetypes.Message)
			targets := make(map[int64]networkid.MessageID)
			for _, msg := range slices.Concat(starts, deferred) {
				pollID := msg.Content.Content.(*slidetypes.MessageContentPoll).PollID
				if targetID, err := ic.Main.DB.GetPollMessageID(ctx, portal.PortalKey, pollID); err != nil {
					zerolog.Ctx(ctx).Err(err).Int64("poll_id", pollID).Msg("Failed to find poll")
				} else if targetID != "" {
					ic.UserLogin.QueueRemoteEvent(ic.wrapNativePollSnapshot(portal.PortalKey, targetID, msg, msg.TimestampMS.UnixMilli()))
					latest[pollID], targets[pollID] = msg, targetID
				}
			}
			for pollID, msg := range latest {
				ic.fetchNativePoll(ctx, portal.PortalKey, targets[pollID], msg)
			}
		}()
	}
}
