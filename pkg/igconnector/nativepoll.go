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
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
)

var _ bridgev2.PollHandlingNetworkAPI = (*IGClient)(nil)

var (
	errPollHiddenVotes = bridgev2.WrapErrorInStatus(errors.New("hidden poll votes are not supported by Instagram")).
				WithIsCertain(true).WithErrorAsMessage().WithSendNotice(true).WithErrorReason(event.MessageStatusUnsupported).WithStatus(event.MessageStatusFail)
	errPollDuplicateOption = bridgev2.WrapErrorInStatus(errors.New("duplicate poll options are not supported by Instagram")).
				WithIsCertain(true).WithErrorAsMessage().WithSendNotice(true).WithErrorReason(event.MessageStatusUnsupported).WithStatus(event.MessageStatusFail)
	errPollUnknownOption = bridgev2.WrapErrorInStatus(errors.New("unknown poll option")).
				WithIsCertain(true).WithErrorAsMessage().WithSendNotice(true).WithErrorReason(event.MessageStatusUnsupported).WithStatus(event.MessageStatusFail)
)

func (ic *IGClient) HandleMatrixPollStart(ctx context.Context, msg *bridgev2.MatrixPollStart) (*bridgev2.MatrixMessageResponse, error) {
	if !ic.Client.HasNativeSession() {
		return nil, bridgev2.ErrPollsNotSupported
	}
	content := msg.Content.PollStart
	if content.Kind != "" && content.Kind != "org.matrix.msc3381.poll.disclosed" {
		return nil, errPollHiddenVotes
	}
	options := make([]string, len(content.Answers))
	for i, answer := range content.Answers {
		options[i] = answer.GetText()
		if slices.Contains(options[:i], options[i]) {
			return nil, errPollDuplicateOption
		}
	}
	portalMeta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return nil, err
	}
	otid := strconv.FormatInt(getOTID(msg.InputTransactionID), 10)
	txnID := networkid.TransactionID(otid)
	msg.AddPendingToSave(nil, txnID, func(evt bridgev2.RemoteMessage, dbMsg *database.Message) (bool, error) {
		echo, ok := evt.(*simplevent.Message[*slidetypes.Message])
		if !ok {
			return true, nil
		}
		poll, ok := echo.Data.Content.Content.(*slidetypes.MessageContentPoll)
		if !ok {
			return true, nil
		}
		aliases := make(map[string]int64, len(poll.Options))
		for i, option := range poll.Options[:min(len(poll.Options), len(content.Answers))] {
			aliases[content.Answers[i].ID] = option.ID
		}
		dbMsg.Metadata = &metaid.MessageMetadata{
			IGItemID:        echo.Data.IGItemID,
			IGClientContext: otid,
			IGItemType:      echo.Data.IGItemType,
			IGDisappearing:  echo.Data.IGEphemeral != nil,
			PollID:          poll.PollID,
			PollQuestion:    poll.Question,
			PollAnswers:     igconv.PollSnapshot(poll, 0).Options,
			PollOptions:     aliases,
			PollFetched:     true,
			PollUpdatedMS:   echo.Data.TimestampMS.UnixMilli(),
		}
		return true, nil
	})
	if err = ic.Client.CreateNativeGroupPoll(ctx, portalMeta.IGThreadID, otid, content.Question.GetText(), options, portalMeta.IGDMSettings); err != nil {
		msg.RemovePending(txnID)
		return nil, wrapInstagramError(err)
	}
	return &bridgev2.MatrixMessageResponse{Pending: true}, nil
}

func (ic *IGClient) HandleMatrixPollVote(ctx context.Context, msg *bridgev2.MatrixPollVote) (*bridgev2.MatrixMessageResponse, error) {
	if !ic.Client.HasNativeSession() {
		return nil, bridgev2.ErrPollsNotSupported
	}
	meta := msg.VoteTo.Metadata.(*metaid.MessageMetadata)
	if meta.PollID == 0 {
		return nil, bridgev2.ErrUnknownPoll
	}
	portalMeta, err := ic.ensureIGID(ctx, msg.Portal)
	if err != nil {
		return nil, err
	}
	selection := make([]int64, 0, len(msg.Content.Response.Answers))
	for _, answer := range msg.Content.Response.Answers {
		optionID, ok := meta.PollOptions[answer]
		if !ok {
			optionID, _ = strconv.ParseInt(answer, 10, 64)
		}
		if !slices.ContainsFunc(meta.PollAnswers, func(option table.PollOption) bool { return option.OptionID == optionID }) {
			return nil, fmt.Errorf("%w: %q", errPollUnknownOption, answer)
		}
		selection = append(selection, optionID)
	}
	slices.Sort(selection)
	selection = slices.Compact(selection)
	votes := make([]directtypes.GroupPollVote, len(meta.PollAnswers))
	for i, option := range meta.PollAnswers {
		votes[i] = directtypes.GroupPollVote{ID: option.OptionID, IsVoted: slices.Contains(selection, option.OptionID)}
	}
	if err = ic.Client.VoteNativeGroupPoll(ctx, portalMeta.IGThreadID, meta.PollID, votes); err != nil {
		return nil, wrapInstagramError(err)
	}
	actorID := metaid.ParseUserLoginID(ic.UserLogin.ID)
	ts := time.Now()
	return &bridgev2.MatrixMessageResponse{
		DB: &database.Message{
			ID:        msg.VoteTo.ID,
			PartID:    networkid.PartID(msgconv.PollVotePartPrefix + strconv.FormatInt(actorID, 10) + ":" + strconv.FormatInt(ts.UnixMilli(), 10)),
			SenderID:  networkid.UserID(ic.UserLogin.ID),
			Timestamp: ts,
			Metadata:  &metaid.MessageMetadata{PollResponse: true},
		},
		PostSave: func(ctx context.Context, _ *database.Message) {
			updated := *meta
			updated.PollVotes = maps.Clone(meta.PollVotes)
			if updated.PollVotes == nil {
				updated.PollVotes = make(map[int64]metaid.PollVote)
			}
			updated.PollVotes[actorID] = metaid.PollVote{OptionIDs: selection, TimestampMS: ts.UnixMilli()}
			msg.VoteTo.Metadata = &updated
			if err := ic.Main.Bridge.DB.Message.Update(ctx, msg.VoteTo); err != nil {
				zerolog.Ctx(ctx).Err(err).Msg("Failed to save poll selection")
			}
		},
	}, nil
}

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
