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
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/mediaproxy"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

var _ bridgev2.DirectMediableNetwork = (*IGConnector)(nil)

func (ic *IGConnector) SetUseDirectMedia() {
	ic.MsgConv.DirectMedia = true
}

var ErrXMAReloadNeeded = mautrix.RespError{
	ErrCode:    "COM.BEEPER.MEDIA_RELOAD_NEEDED",
	Err:        "Story or reel must be refetched from Instagram",
	StatusCode: http.StatusNotFound,
}

var ErrMediaGone = mautrix.MNotFound.WithMessage("Media no longer exists")

var errTargetUnavailable = errors.New("target message is now an unavailable placeholder")

func (ic *IGClient) ResolveMedia(ctx context.Context, portal *bridgev2.Portal, msg *database.Message, unresolvedMedia json.RawMessage) (*bridgev2.ResolvedMedia, error) {
	edit, err := ic.Main.MsgConv.FetchUnresolvedXMA(ctx, ic.Client, ic.UserLogin, portal, msg, unresolvedMedia)
	if err != nil {
		return nil, err
	}
	return &bridgev2.ResolvedMedia{Edit: edit}, nil
}

func (ic *IGConnector) Download(ctx context.Context, mediaID networkid.MediaID, params map[string]string) (mediaproxy.GetMediaResponse, error) {
	mediaInfo, err := metaid.ParseMediaID(mediaID)
	if err != nil {
		return nil, err
	}

	switch mediaInfo.Type {
	case metaid.DirectMediaTypeMetaV1, metaid.DirectMediaTypeMetaV2, metaid.DirectMediaTypeMetaXMA:
		// ok
	default:
		return nil, fmt.Errorf("unknown media type: %v", mediaInfo.Type)
	}

	var msg *database.Message
	if mediaInfo.Type.IncludesPartID() {
		msg, err = ic.Bridge.DB.Message.GetPartByID(ctx, mediaInfo.UserID, mediaInfo.MessageID, mediaInfo.PartID)
	} else {
		msg, err = ic.Bridge.DB.Message.GetFirstPartByID(ctx, mediaInfo.UserID, mediaInfo.MessageID)
	}
	if err != nil {
		return nil, err
	} else if msg == nil {
		zerolog.Ctx(ctx).Trace().Any("media_info", mediaInfo).Msg("Message not found in database")
		return nil, bridgev2.ErrDirectMediaMessageNotFound
	}

	msgMeta := msg.Metadata.(*metaid.MessageMetadata)
	var dmm json.RawMessage
	if mediaInfo.Type == metaid.DirectMediaTypeMetaXMA {
		dmm = msgMeta.XMADirectMediaMeta
	} else {
		dmm = msgMeta.DirectMediaMeta
	}
	if dmm == nil {
		return nil, fmt.Errorf("message does not have direct media metadata")
	}

	var info *mediadl.DirectMediaMeta
	err = json.Unmarshal(dmm, &info)
	if err != nil {
		return nil, err
	}

	if info.Gone {
		return nil, ErrMediaGone
	}

	log := zerolog.Ctx(ctx)

	needsRefresh := !info.ExpiresAt.IsZero() && time.Now().After(info.ExpiresAt.Add(-5*time.Minute))
	size, reader, err := mediadl.DownloadMedia(ctx, info.MimeType, info.URL, ic.MsgConv.MaxFileSize)
	if err != nil && (errors.Is(err, mediadl.ErrForbidden) || needsRefresh) {
		allowXMARefresh := params["com.beeper.interactive_download_request"] != "false"
		if !allowXMARefresh && info.IsXMA() {
			return nil, ErrXMAReloadNeeded
		}

		log.Debug().
			Bool("needs_refresh", needsRefresh).
			AnErr("original_error", err).
			Msg("Attempting to refresh expired media URL")

		refreshedURL, refreshErr := ic.refreshMediaURL(ctx, mediaInfo, msg, info)
		if refreshErr != nil {
			log.Warn().Err(refreshErr).Msg("Failed to refresh media URL")
			if errors.Is(refreshErr, errTargetUnavailable) {
				ic.markMediaGone(ctx, mediaInfo, msg, info)
				return nil, ErrMediaGone
			} else if errors.Is(refreshErr, instameow.ErrMediaNotFound) {
				if info.StoryMediaID != "" {
					return nil, igconv.ErrStoryUnavailable
				}
				return nil, igconv.ErrPostUnavailable
			}
			// Return the original error if refresh failed
			return nil, mediadl.WrapDirectMediaError(err)
		}

		log.Debug().Str("refreshed_url", refreshedURL).Msg("Successfully refreshed media URL")
		size, reader, err = mediadl.DownloadMedia(ctx, info.MimeType, refreshedURL, ic.MsgConv.MaxFileSize)
	}

	if err != nil {
		if statusErr, ok := errors.AsType[mediadl.HTTPStatusError](err); ok && statusErr.IsUnexpected() {
			log.Warn().
				Int("status_code", statusErr.StatusCode).
				Str("host_kind", statusErr.HostKind).
				Bool("is_safe_image", statusErr.SafeImage).
				Str("content_type", statusErr.ContentType).
				Int("body_bytes", statusErr.BodyBytes).
				Bool("has_oe", statusErr.HasOE).
				Bool("oe_expired", statusErr.OEExpired).
				Int("media_type", int(mediaInfo.Type)).
				Bool("has_part_id", mediaInfo.PartID != "").
				Bool("has_attachment_fbid", info.AttachmentFBID != "").
				Bool("is_xma", info.IsXMA()).
				Bool("has_expires_at", !info.ExpiresAt.IsZero()).
				Bool("needs_refresh", needsRefresh).
				Msg("Direct media download returned unexpected HTTP status")
		}
		return nil, mediadl.WrapDirectMediaError(err)
	}

	return &mediaproxy.GetMediaResponseData{
		Reader:        reader,
		ContentType:   info.MimeType,
		ContentLength: size,
	}, nil
}

// refreshMediaURL routes to the appropriate refresh method based on attachment type
func (ic *IGConnector) refreshMediaURL(
	ctx context.Context,
	mediaInfo *metaid.MediaInfo,
	msg *database.Message,
	info *mediadl.DirectMediaMeta,
) (string, error) {
	ul := ic.Bridge.GetCachedUserLoginByID(mediaInfo.UserID)
	if ul == nil || !ul.Client.IsLoggedIn() {
		return "", fmt.Errorf("login %s not found for refresh", mediaInfo.UserID)
	}
	client := ul.Client.(*IGClient)

	// Route to appropriate refresh method based on attachment type
	if info.IsXMA() {
		refreshedURL, err := ic.refreshXMAMedia(ctx, client, info)
		if err != nil {
			return "", err
		}
		info.URL = refreshedURL
		ic.saveRefreshedMedia(ctx, mediaInfo, msg, info)
		return refreshedURL, nil
	} else if mediaInfo.Type == metaid.DirectMediaTypeMetaXMA {
		return "", fmt.Errorf("can't refresh blob media for XMA type")
	} else if info.FallbackURL != "" && client.Client.HasNativeSession() {
		refreshedURL, err := client.Client.FetchMediaFallback(ctx, info.FallbackURL)
		if err == nil {
			info.URL = refreshedURL
			info.ExpiresAt = jsontime.UM(mediadl.ParseExpiryFromURL(refreshedURL))
			ic.saveRefreshedMedia(ctx, mediaInfo, msg, info)
			return refreshedURL, nil
		}
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to refresh media through its fallback URL, re-fetching messages")
	}
	return ic.refreshBlobMedia(ctx, client, msg, info)
}

func (ic *IGConnector) saveRefreshedMedia(ctx context.Context, mediaInfo *metaid.MediaInfo, msg *database.Message, info *mediadl.DirectMediaMeta) {
	updated, err := json.Marshal(info)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to marshal updated direct media metadata")
		return
	}
	if mediaInfo.Type == metaid.DirectMediaTypeMetaXMA {
		msg.Metadata.(*metaid.MessageMetadata).XMADirectMediaMeta = updated
	} else {
		msg.Metadata.(*metaid.MessageMetadata).DirectMediaMeta = updated
	}
	if err = ic.Bridge.DB.Message.Update(ctx, msg); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to update message in database after refreshing media")
	} else {
		zerolog.Ctx(ctx).Debug().Msg("Updated message in database with refreshed media URL")
	}
}

// refreshBlobMedia re-fetches messages to get fresh attachment URLs.
// It updates all fetched messages in the database, not just the one we need.
func (ic *IGConnector) refreshBlobMedia(
	ctx context.Context,
	client *IGClient,
	msg *database.Message,
	info *mediadl.DirectMediaMeta,
) (string, error) {
	log := zerolog.Ctx(ctx)

	// Parse thread key from portal ID
	threadKey := metaid.ParseFBPortalID(msg.Room.ID)
	if threadKey == 0 {
		return "", fmt.Errorf("invalid thread key")
	}
	portal, err := ic.Bridge.GetExistingPortalByKey(ctx, msg.Room)
	if err != nil {
		return "", fmt.Errorf("failed to get portal: %w", err)
	} else if portal == nil {
		return "", fmt.Errorf("portal not found for room")
	}
	meta, err := client.ensureIGID(ctx, portal)
	if err != nil {
		return "", err
	}

	// Parse message ID for the target message
	parsedMsgID := metaid.ParseMessageID(msg.ID)
	fbMsgID, ok := parsedMsgID.(metaid.ParsedFBMessageID)
	if !ok {
		return "", fmt.Errorf("not a FB message ID: %s", msg.ID)
	}

	var messages *slidetypes.SlideMessages
	if client.Client.HasNativeSession() {
		log.Debug().
			Int64("thread_key", threadKey).
			Str("message_id", fbMsgID.ID).
			Str("attachment_fbid", info.AttachmentFBID).
			Int("part_index", info.PartIndex).
			Msg("Refreshing blob media by re-fetching the native item")
		item, err := client.Client.FetchNativeItem(ctx, meta.IGThreadID, fbMsgID.ID, msg.Timestamp)
		if err != nil {
			return "", fmt.Errorf("failed to fetch native item: %w", err)
		}
		itemMsg := item.ToSlide(nil, 0)
		if itemMsg == nil {
			return "", fmt.Errorf("unsupported native item type %s", item.ItemType)
		}
		messages = &slidetypes.SlideMessages{Edges: []slidetypes.Node[*slidetypes.Message]{{Node: itemMsg}}}
	} else if nextMsg, err := ic.Bridge.DB.Message.GetFirstNonFakePartAfterTime(ctx, msg.Room, msg.Timestamp.Add(1*time.Second)); err != nil {
		return "", fmt.Errorf("failed to get first message after time: %w", err)
	} else if nextMsg != nil {
		nextMsgID, ok := metaid.ParseMessageID(nextMsg.ID).(metaid.ParsedFBMessageID)
		if !ok {
			return "", fmt.Errorf("next message is not a FB message ID: %s", nextMsg.ID)
		}
		log.Debug().
			Int64("thread_key", threadKey).
			Str("message_id", fbMsgID.ID).
			Str("attachment_fbid", info.AttachmentFBID).
			Int("part_index", info.PartIndex).
			Str("before_message_id", nextMsgID.ID).
			Msg("Refreshing blob media by re-fetching messages before next message")
		resp, err := client.Client.PaginateMessages(ctx, &slidetypes.PaginateMessagesRequest{
			FirstN:                  20,
			OlderThanMessageID:      &nextMsgID.ID,
			ThreadID:                meta.IGID,
			InitialMessagePageCount: 20,
		})
		if err != nil {
			return "", fmt.Errorf("failed to paginate messages: %w", err)
		}
		messages = resp.ThreadInfo.AsIGDirectThread.Messages
	} else {
		log.Debug().
			Int64("thread_key", threadKey).
			Str("message_id", fbMsgID.ID).
			Str("attachment_fbid", info.AttachmentFBID).
			Int("part_index", info.PartIndex).
			Msg("Refreshing blob media by re-fetching recent thread messages")
		resp, err := client.Client.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(meta.IGID))
		if err != nil {
			return "", fmt.Errorf("failed to get thread: %w", err)
		}
		messages = resp.ThreadInfo.AsIGDirectThread.SlideMessages
	}

	var resultURL string
	var updatedCount int
	var targetInPage bool
	var targetTypeName string
	var targetAttachmentKeys []string
	var targetXMA *slidetypes.XMAContent

	// Process ALL fetched messages, updating their URLs in the database
	for _, edge := range messages.Edges {
		isTarget := edge.Node.ID == fbMsgID.ID
		if isTarget {
			targetInPage = true
			targetTypeName = edge.Node.Content.TypeName
		}
		// Build attachment URL map: AttachmentFbid -> fresh URL
		attachmentURLs := make(map[string]string)
		switch content := edge.Node.Content.Content.(type) {
		case *slidetypes.MessageContentImage:
			for _, att := range content.Attachments {
				attachmentURLs[att.AttachmentFBID] = cmp.Or(att.AttachmentCDNURL, att.PreviewCDNURL)
			}
		case *slidetypes.MessageContentVideo:
			for _, att := range content.Videos {
				attachmentURLs[att.AttachmentFBID] = cmp.Or(att.AttachmentCDNURL, att.PreviewCDNURL)
			}
		case *slidetypes.MessageContentAudio:
			for _, att := range content.AudioAttachments {
				attachmentURLs[att.AttachmentFBID] = att.AttachmentCDNURL
			}
		case *slidetypes.MessageContentFile:
			if att := content.Attachment; att != nil {
				attachmentURLs[att.AttachmentFBID] = att.AttachmentCDNURL
			}
		case *slidetypes.MessageContentMultiMedia:
			for _, att := range content.Attachments {
				attachmentURLs[att.AttachmentFBID] = cmp.Or(att.AttachmentCDNURL, att.PreviewCDNURL)
			}
		case *slidetypes.MessageContentAnimatedMedia:
			for i, att := range content.AnimatedMedia {
				if att.AttachmentWebpURL != "" && (att.IsSticker || att.AttachmentMP4URL == "") {
					attachmentURLs[strconv.Itoa(i)] = att.AttachmentWebpURL
				} else if att.AttachmentMP4URL != "" {
					attachmentURLs[strconv.Itoa(i)] = att.AttachmentMP4URL
				} else if att.PreviewCDNURL != "" {
					attachmentURLs[strconv.Itoa(i)] = att.PreviewCDNURL
				}
			}
		case *slidetypes.MessageContentRavenImage:
			if att := content.Attachment; att != nil {
				attachmentURLs[att.AttachmentFBID] = cmp.Or(att.AttachmentCDNURL, att.PreviewCDNURL)
			}
		case *slidetypes.MessageContentRavenVideo:
			if att := content.Attachment; att != nil {
				attachmentURLs[att.AttachmentFBID] = cmp.Or(att.AttachmentCDNURL, att.PreviewCDNURL)
			}
		case *slidetypes.MessageContentSticker:
			attachmentURLs["0"] = content.PreviewURL
		case *slidetypes.MessageContentMusicSticker:
			attachmentURLs["0"] = content.AudioTrack.Web30SPreviewDownloadURL
		case *slidetypes.MessageContentXMA:
			if att := cmp.Or(content.XMA.PreviewImage, content.XMA.XMAPreviewImage); att != nil {
				attachmentURLs["0"] = att.URL
			}
		default:
			continue
		}
		if isTarget {
			targetAttachmentKeys = slices.Sorted(maps.Keys(attachmentURLs))
			if xmaContent, ok := edge.Node.Content.Content.(*slidetypes.MessageContentXMA); ok {
				targetXMA = xmaContent.XMA
			}
		}

		if len(attachmentURLs) == 0 {
			continue
		}

		// Look up all message parts in the database for this message
		networkMsgID := metaid.MakeFBMessageID(edge.Node.ID)
		dbMessages, err := ic.Bridge.DB.Message.GetAllPartsByID(ctx, msg.Room.Receiver, networkMsgID)
		if err != nil {
			log.Warn().Err(err).Str("message_id", edge.Node.ID).Msg("Failed to get message parts from database")
			continue
		}

		for _, dbMsg := range dbMessages {
			meta, ok := dbMsg.Metadata.(*metaid.MessageMetadata)
			if !ok || meta.DirectMediaMeta == nil {
				continue
			}

			var dmm mediadl.DirectMediaMeta
			if err := json.Unmarshal(meta.DirectMediaMeta, &dmm); err != nil {
				continue
			}
			// Don't update old XMA attachments here
			if dmm.IsXMA() {
				continue
			}

			freshURL := attachmentURLs[dmm.AttachmentFBID]
			if freshURL == "" {
				freshURL = attachmentURLs[strconv.Itoa(dmm.PartIndex)]
			}
			if freshURL == "" {
				continue
			}

			// Update the stored URL and expiry
			dmm.URL = freshURL
			dmm.ExpiresAt = jsontime.UM(mediadl.ParseExpiryFromURL(freshURL))
			dmm.Gone = false

			updatedMeta, err := json.Marshal(dmm)
			if err != nil {
				log.Warn().Err(err).Msg("Failed to marshal updated DirectMediaMeta")
				continue
			}

			meta.DirectMediaMeta = updatedMeta
			if err := ic.Bridge.DB.Message.Update(ctx, dbMsg); err != nil {
				log.Warn().Err(err).Str("message_id", string(dbMsg.ID)).Msg("Failed to update message in database")
				continue
			}

			updatedCount++
			log.Debug().
				Str("message_id", edge.Node.ID).
				Str("attachment_fbid", dmm.AttachmentFBID).
				Int("part_index", dmm.PartIndex).
				Msg("Updated attachment URL in database")

			// Check if this is the attachment we're looking for
			if edge.Node.ID == fbMsgID.ID && (dmm.AttachmentFBID == info.AttachmentFBID || dmm.PartIndex == info.PartIndex) {
				resultURL = freshURL
			}
		}
	}

	logEvt := log.Debug().
		Int("updated_count", updatedCount).
		Int("fetched_count", len(messages.Edges)).
		Bool("target_in_page", targetInPage).
		Str("target_typename", targetTypeName).
		Strs("target_attachment_keys", targetAttachmentKeys)
	if targetXMA != nil {
		logEvt = logEvt.
			Str("target_xma_typename", targetXMA.Typename).
			Strs("target_xma_set_fields", nonEmptyJSONFields(targetXMA))
	}
	if msgMeta, ok := msg.Metadata.(*metaid.MessageMetadata); ok {
		logEvt = logEvt.Bool("stored_xma_fetched", msgMeta.XMAFetched)
		if msgMeta.XMAFetchMeta != nil {
			logEvt = logEvt.Bool("stored_xma_is_story", msgMeta.XMAFetchMeta.IsStory)
		}
	}
	logEvt.Msg("Finished refreshing blob media URLs")

	if resultURL != "" {
		return resultURL, nil
	} else if targetXMA != nil && len(targetAttachmentKeys) == 0 && strings.HasSuffix(targetXMA.Typename, "PlaceholderXMA") {
		return "", fmt.Errorf("%w (%s)", errTargetUnavailable, targetXMA.Typename)
	}

	return "", fmt.Errorf("target attachment not found in re-fetched messages")
}

func (ic *IGConnector) markMediaGone(ctx context.Context, mediaInfo *metaid.MediaInfo, msg *database.Message, info *mediadl.DirectMediaMeta) {
	info.Gone = true
	updated, err := json.Marshal(info)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to marshal direct media metadata to mark media as gone")
		return
	}
	msgMeta := msg.Metadata.(*metaid.MessageMetadata)
	if mediaInfo.Type == metaid.DirectMediaTypeMetaXMA {
		msgMeta.XMADirectMediaMeta = updated
	} else {
		msgMeta.DirectMediaMeta = updated
	}
	if err = ic.Bridge.DB.Message.Update(ctx, msg); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to mark media as gone in database")
	}
}

func nonEmptyJSONFields(val any) []string {
	rv := reflect.Indirect(reflect.ValueOf(val))
	var fields []string
	for i := range rv.NumField() {
		name, _, _ := strings.Cut(rv.Type().Field(i).Tag.Get("json"), ",")
		if name != "" && !rv.Field(i).IsZero() {
			fields = append(fields, name)
		}
	}
	return fields
}

// refreshXMAMedia fetches fresh URLs using Instagram API for XMA attachments
func (ic *IGConnector) refreshXMAMedia(
	ctx context.Context,
	client *IGClient,
	info *mediadl.DirectMediaMeta,
) (string, error) {
	ig := client.Client
	if ig == nil {
		return "", fmt.Errorf("instagram client not available")
	}

	log := zerolog.Ctx(ctx)

	// Handle story refresh (type 1: has both StoryMediaID and StoryReelID)
	if info.StoryMediaID != "" && info.StoryReelID != "" {
		log.Debug().
			Str("story_media_id", info.StoryMediaID).
			Str("story_reel_id", info.StoryReelID).
			Msg("Refreshing story media (type 1)")
		resp, err := ig.FetchReel(ctx, []string{info.StoryReelID}, info.StoryMediaID)
		if err != nil {
			return "", fmt.Errorf("failed to fetch reel: %w", err)
		}
		reel, ok := resp.Reels[info.StoryReelID]
		if !ok || len(reel.Items) == 0 {
			return "", fmt.Errorf("reel not found in response")
		}
		// Find the item matching the media ID
		for _, item := range reel.Items {
			if item.Pk.String() == info.StoryMediaID {
				return extractBestURL(&item.Items)
			}
		}
		return "", fmt.Errorf("story not found in reel")
	}

	// Handle story refresh (type 2: has StoryMediaID but not StoryReelID)
	if info.StoryMediaID != "" {
		log.Debug().
			Str("story_media_id", info.StoryMediaID).
			Msg("Refreshing story media (type 2)")
		resp, err := ig.FetchMedia(ctx, info.StoryMediaID, "")
		if err != nil {
			return "", fmt.Errorf("failed to fetch media: %w", err)
		}
		if len(resp.Items) == 0 {
			return "", fmt.Errorf("empty response from FetchMedia")
		}
		return extractBestURL(resp.Items[0])
	}

	// Handle post/reel refresh using TargetId and/or Shortcode
	if info.XMATargetID != 0 || info.XMAShortcode != "" {
		log.Debug().
			Int64("target_id", info.XMATargetID).
			Str("shortcode", info.XMAShortcode).
			Msg("Refreshing XMA media")
		resp, err := ig.FetchMedia(ctx, strconv.FormatInt(info.XMATargetID, 10), info.XMAShortcode)
		if err != nil {
			return "", fmt.Errorf("failed to fetch media: %w", err)
		}
		if len(resp.Items) == 0 {
			return "", fmt.Errorf("empty response from FetchMedia")
		}
		bestURL, err := extractBestURL(resp.Items[0])
		if err == nil && len(resp.Items[0].VideoVersions) > 0 {
			igconv.LogVideoAudioInfo(ctx, resp.Items[0], bestURL)
		}
		return bestURL, err
	}

	return "", fmt.Errorf("no XMA identifiers available for refresh")
}

func extractBestURL(item *responses.Items) (string, error) {
	bestURL, _, _, _ := responses.BestURL(item.VideoVersions, item.ImageVersions2)
	if bestURL == "" {
		return "", fmt.Errorf("no URL found in response")
	}
	return bestURL, nil
}
