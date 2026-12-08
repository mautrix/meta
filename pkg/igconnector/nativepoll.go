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
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
)

func (ic *IGClient) wrapNativePoll(portalKey networkid.PortalKey, msg *slidetypes.Message) *simplevent.Message[*slidetypes.Message] {
	poll := msg.Content.Content.(*slidetypes.MessageContentPoll)
	evt := ic.wrapMessage(portalKey, msg)
	evt.Type = bridgev2.RemoteEventMessageUpsert
	var isNew bool
	evt.PreHandleFunc = func(ctx context.Context, portal *bridgev2.Portal) {
		if targetID, err := ic.Main.DB.GetPollMessageID(ctx, portal.PortalKey, poll.PollID); err != nil {
			zerolog.Ctx(ctx).Err(err).Int64("poll_id", poll.PollID).Msg("Failed to find poll")
		} else if targetID != "" {
			evt.ID = targetID
		} else {
			isNew = true
		}
	}
	evt.HandleExistingFunc = func(
		ctx context.Context, portal *bridgev2.Portal, _ bridgev2.MatrixAPI, existing []*database.Message, msg *slidetypes.Message,
	) (bridgev2.UpsertResult, error) {
		return ic.reconcileNativePoll(ctx, portal, existing, poll, msg.TimestampMS.UnixMilli())
	}
	evt.PostHandleFunc = func(ctx context.Context, portal *bridgev2.Portal) {
		if !isNew {
			return
		}
		hasVotes := slices.ContainsFunc(poll.Options, func(option slidetypes.PollOption) bool { return len(option.VoterFBIDs) > 0 })
		if ic.saveNativePoll(ctx, portal, evt.ID, poll.PollID) && hasVotes {
			go ic.UserLogin.QueueRemoteEvent(ic.wrapNativePoll(portalKey, msg))
		}
	}
	return evt
}

func (ic *IGClient) saveNativePoll(ctx context.Context, portal *bridgev2.Portal, msgID networkid.MessageID, pollID int64) bool {
	message, err := msgconv.SavePollLookup(ctx, ic.Main.Bridge, ic.Main.DB, portal.Receiver, msgID, pollID)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Int64("poll_id", pollID).Msg("Failed to save poll lookup")
	}
	return message != nil
}

func (ic *IGClient) reconcileNativePoll(
	ctx context.Context, portal *bridgev2.Portal, existing []*database.Message, poll *slidetypes.MessageContentPoll, timestampMS int64,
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
	data.Options = stablePollOptions(stored.PollAnswers, data.Options)
	for actor, previous := range stored.PollVotes {
		selection := slices.Clone(data.Votes[actor])
		for _, optionID := range previous.OptionIDs {
			if slices.ContainsFunc(poll.Options, func(option slidetypes.PollOption) bool { return option.ID == optionID && option.Truncated }) {
				selection = append(selection, optionID)
			}
		}
		if len(selection) > len(data.Votes[actor]) {
			slices.Sort(selection)
			data.Votes[actor] = slices.Compact(selection)
		}
	}
	edit, err := msgconv.ConvertPollSnapshot(parent, data)
	if err != nil && !errors.Is(err, bridgev2.ErrIgnoringRemoteEvent) {
		return bridgev2.UpsertResult{}, err
	}
	var result bridgev2.UpsertResult
	meta := stored
	if edit != nil {
		result.SubEvents = append(result.SubEvents, msgconv.MakePollEdit(portal.PortalKey, parent, edit))
		meta = edit.ModifiedParts[0].Part.Metadata.(*metaid.MessageMetadata)
	}
	updated := meta.PollUpdatedMS != timestampMS
	meta.PollUpdatedMS = timestampMS
	votes := msgconv.ReconcilePollVotes(meta, data, timestampMS)
	if edit == nil && (updated || len(votes) > 0) {
		if err = ic.Main.Bridge.DB.Message.Update(ctx, parent); err != nil {
			return result, err
		}
	}
	for actor, vote := range votes {
		partID := networkid.PartID(msgconv.PollVotePartPrefix + strconv.FormatInt(actor, 10) + ":" + strconv.FormatInt(timestampMS, 10))
		result.SubEvents = append(result.SubEvents, msgconv.MakePollVoteEvent(
			ic.Main.Bridge, portal.PortalKey, parent, meta, ic.makeEventSender(actor), time.UnixMilli(timestampMS), partID, vote.OptionIDs,
		))
	}
	return result, nil
}

func stablePollOptions(stored, current []table.PollOption) []table.PollOption {
	out := make([]table.PollOption, 0, len(current))
	for _, option := range stored {
		if i := slices.IndexFunc(current, func(o table.PollOption) bool { return o.OptionID == option.OptionID }); i >= 0 {
			out = append(out, current[i])
		}
	}
	for _, option := range current {
		if !slices.ContainsFunc(stored, func(o table.PollOption) bool { return o.OptionID == option.OptionID }) {
			out = append(out, option)
		}
	}
	return out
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
			for _, msg := range slices.Concat(starts, deferred) {
				ic.UserLogin.QueueRemoteEvent(ic.wrapNativePoll(portal.PortalKey, msg))
			}
		}()
	}
}
