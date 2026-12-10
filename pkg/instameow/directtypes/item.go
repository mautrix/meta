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

package directtypes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
)

type Item struct {
	ItemID            string             `json:"item_id"`
	MessageID         string             `json:"message_id"`
	UserID            int64              `json:"user_id"`
	Timestamp         jsontime.UnixMicro `json:"timestamp"`
	ItemType          string             `json:"item_type"`
	IsSentByViewer    bool               `json:"is_sent_by_viewer"`
	Text              string             `json:"text"`
	MentionedEntities []*MentionedEntity `json:"mentioned_entities"`
	RepliedToMessage  *Item              `json:"replied_to_message"`
	Media             *Media             `json:"media"`
	VisualMedia       *VisualMedia       `json:"visual_media"`
	Reactions         *struct {
		Emojis []*struct {
			Timestamp jsontime.UnixMicro `json:"timestamp"`
			SenderID  int64              `json:"sender_id"`
			Emoji     string             `json:"emoji"`
		} `json:"emojis"`
	} `json:"reactions"`
}

type MentionedEntity struct {
	FBID            string `json:"fbid"`
	InteropUserType int    `json:"interop_user_type"`
	Offset          int    `json:"offset"`
	Length          int    `json:"length"`
}

type Media struct {
	MediaType      int                       `json:"media_type"`
	ImageVersions2 responses.ImageVersions2  `json:"image_versions2"`
	VideoVersions  []responses.VideoVersions `json:"video_versions"`
}

type VisualMedia struct {
	Media    *Media `json:"media"`
	ViewMode string `json:"view_mode"`
}

const EndCursor = "MINCURSOR"

var ErrEmptyItemDict = errors.New("empty item dict")

type PandoMessageList struct {
	Edges []struct {
		Node struct {
			FullItemDict string `json:"full_item_dict"`
		} `json:"node"`
	} `json:"edges"`
	PageInfo struct {
		HasPreviousPage bool   `json:"has_previous_page"`
		StartCursor     string `json:"start_cursor"`
	} `json:"page_info"`
}

func (list *PandoMessageList) Parse() (items []*Item, olderCursor string, err error) {
	items = make([]*Item, 0, len(list.Edges))
	for _, edge := range list.Edges {
		if edge.Node.FullItemDict == "" {
			return nil, "", ErrEmptyItemDict
		}
		var item Item
		if err = json.Unmarshal([]byte(edge.Node.FullItemDict), &item); err != nil {
			return nil, "", fmt.Errorf("failed to parse item: %w", err)
		}
		items = append(items, &item)
	}
	slices.Reverse(items)
	if list.PageInfo.HasPreviousPage && list.PageInfo.StartCursor != EndCursor {
		olderCursor = list.PageInfo.StartCursor
	}
	return items, olderCursor, nil
}

func ItemIDAt(ts time.Time) string {
	return new(big.Int).Lsh(big.NewInt(ts.UnixMilli()*1000), 64).String()
}

func ItemUserPKs(items []*Item) []int64 {
	var pks []int64
	for _, item := range items {
		if !item.IsSentByViewer {
			pks = append(pks, item.UserID)
		}
		if item.RepliedToMessage != nil {
			pks = append(pks, item.RepliedToMessage.UserID)
		}
		if item.Reactions != nil {
			for _, react := range item.Reactions.Emojis {
				pks = append(pks, react.SenderID)
			}
		}
	}
	return pks
}

var (
	ErrNoNativeConversion = errors.New("item type has no native conversion")
	ErrUnresolvedSender   = errors.New("item sender isn't resolved")
)

func ItemsToSlide(
	ctx context.Context, items []*Item, userFBIDs map[int64]int64, viewerFBID int64, olderCursor string,
) (*slidetypes.SlideMessages, error) {
	out := &slidetypes.SlideMessages{}
	for _, item := range items {
		if _, ok := userFBIDs[item.UserID]; !ok && !item.IsSentByViewer {
			return nil, fmt.Errorf("%w (user %d in %s item %s)", ErrUnresolvedSender, item.UserID, item.ItemType, item.MessageID)
		}
		msg := item.ToSlide(userFBIDs, viewerFBID)
		if msg == nil && item.MessageID != "" {
			return nil, fmt.Errorf("%w (%s item %s)", ErrNoNativeConversion, item.ItemType, item.MessageID)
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

func (item *Item) ToSlide(userFBIDs map[int64]int64, viewerFBID int64) *slidetypes.Message {
	if item.MessageID == "" {
		return nil
	}
	msg := &slidetypes.Message{
		ID:          item.MessageID,
		SenderFBID:  userFBIDs[item.UserID],
		SenderIGID:  item.UserID,
		TimestampMS: jsontime.UnixMilliString{Time: item.Timestamp.Truncate(time.Millisecond)},
		IGItemID:    item.ItemID,
	}
	if item.IsSentByViewer {
		msg.SenderFBID = viewerFBID
	}
	msg.Content.Content = item.slideContent()
	if msg.Content.Content == nil {
		return nil
	}
	for _, entity := range item.MentionedEntities {
		if fbid, _ := strconv.ParseInt(entity.FBID, 10, 64); fbid != 0 && entity.InteropUserType == 0 {
			msg.Mentions = append(msg.Mentions, &slidetypes.Mention{
				Offset:           entity.Offset,
				Length:           entity.Length,
				ProfileRangeType: slidetypes.ProfileRangeTypeProfile,
				UserFBID:         fbid,
			})
		}
	}
	if reply := item.RepliedToMessage; reply != nil && reply.MessageID != "" {
		msg.RepliedToMessageID = reply.MessageID
		if fbid := userFBIDs[reply.UserID]; fbid != 0 {
			msg.RepliedToMessage = &slidetypes.Message{SenderFBID: fbid}
		}
	}
	if item.Reactions != nil {
		for _, react := range item.Reactions.Emojis {
			if fbid := userFBIDs[react.SenderID]; fbid != 0 {
				msg.Reactions = append(msg.Reactions, &slidetypes.Reaction{
					Reaction:            react.Emoji,
					ReactionTimestampMS: jsontime.UnixMilliString{Time: react.Timestamp.Truncate(time.Millisecond)},
					SenderFBID:          fbid,
				})
			}
		}
	}
	return msg
}

func (item *Item) slideContent() slidetypes.MessageContent {
	switch item.ItemType {
	case "text":
		return &slidetypes.MessageContentText{TextBody: item.Text}
	case "media":
		att := item.Media.attachment()
		if att == nil {
			return nil
		} else if item.Media.MediaType == 2 {
			return &slidetypes.MessageContentVideo{Videos: []*slidetypes.Attachment{att}}
		}
		return &slidetypes.MessageContentImage{Attachments: []*slidetypes.Attachment{att}}
	case "raven_media":
		if item.VisualMedia == nil {
			return nil
		}
		raven := slidetypes.MessageContentRavenImage{
			ViewMode:   item.VisualMedia.viewMode(),
			Attachment: item.VisualMedia.Media.attachment(),
		}
		if item.VisualMedia.Media != nil && item.VisualMedia.Media.MediaType == 2 {
			return new(slidetypes.MessageContentRavenVideo(raven))
		}
		return &raven
	}
	return nil
}

func (vm *VisualMedia) viewMode() slidetypes.RavenViewMode {
	switch vm.ViewMode {
	case "once", "":
		return slidetypes.RavenViewModeViewOnce
	case "replayable":
		return slidetypes.RavenViewModeViewTwice
	case "permanent":
		return slidetypes.RavenViewModeKeepInChat
	default:
		return slidetypes.RavenViewMode(-1)
	}
}

func (media *Media) attachment() *slidetypes.Attachment {
	if media == nil {
		return nil
	}
	url, width, height := responses.BestURL(media.VideoVersions, media.ImageVersions2)
	if url == "" {
		return nil
	}
	return &slidetypes.Attachment{AttachmentCDNURL: url, PreviewWidth: width, PreviewHeight: height}
}
