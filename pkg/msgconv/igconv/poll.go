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

package igconv

import (
	"slices"

	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
)

func convertPollStart(msg *slidetypes.Message, poll *slidetypes.MessageContentPoll) *bridgev2.ConvertedMessagePart {
	return msgconv.ConvertPollStart(&metaid.MessageMetadata{
		PollID:        poll.PollID,
		PollQuestion:  poll.Question,
		PollAnswers:   pollOptions(poll),
		PollFetched:   true,
		PollUpdatedMS: msg.TimestampMS.UnixMilli(),
	}).Parts[0]
}

func PollSnapshot(poll *slidetypes.MessageContentPoll, timestampMS int64) *table.PollData {
	data := &table.PollData{
		PollID:         poll.PollID,
		Options:        pollOptions(poll),
		Votes:          make(map[int64][]int64),
		VoteTimestamps: make(map[int64]int64),
	}
	for _, option := range poll.Options {
		for _, voter := range option.VoterFBIDs {
			data.Votes[voter] = append(data.Votes[voter], option.ID)
			data.VoteTimestamps[voter] = timestampMS
		}
	}
	for _, selection := range data.Votes {
		slices.Sort(selection)
	}
	return data
}

func pollOptions(poll *slidetypes.MessageContentPoll) []table.PollOption {
	options := make([]table.PollOption, len(poll.Options))
	for i, option := range poll.Options {
		options[i] = table.PollOption{OptionID: option.ID, Text: option.Text}
	}
	return options
}
