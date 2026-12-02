package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/whatsmeow"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/mediaproxy"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

var _ bridgev2.DirectMediableNetwork = (*MetaConnector)(nil)

func (m *MetaConnector) SetUseDirectMedia() {
	m.MsgConv.DirectMedia = true
}

func (m *MetaConnector) Download(ctx context.Context, mediaID networkid.MediaID, params map[string]string) (mediaproxy.GetMediaResponse, error) {
	mediaInfo, err := metaid.ParseMediaID(mediaID)
	if err != nil {
		return nil, err
	}
	zerolog.Ctx(ctx).Trace().Any("mediaInfo", mediaInfo).Any("err", err).Msg("download direct media")

	var msg *database.Message
	if mediaInfo.PartID == "" {
		msg, err = m.Bridge.DB.Message.GetFirstPartByID(ctx, mediaInfo.UserID, mediaInfo.MessageID)
	} else {
		msg, err = m.Bridge.DB.Message.GetPartByID(ctx, mediaInfo.UserID, mediaInfo.MessageID, mediaInfo.PartID)
	}
	if err != nil {
		return nil, err
	} else if msg == nil {
		return nil, mautrix.MNotFound.WithMessage("Message not found")
	}

	dmm := msg.Metadata.(*metaid.MessageMetadata).DirectMediaMeta
	if dmm == nil {
		return nil, fmt.Errorf("message does not have direct media metadata")
	}

	switch mediaInfo.Type {
	case metaid.DirectMediaTypeMetaV1, metaid.DirectMediaTypeMetaV2:
		var info *mediadl.DirectMediaMeta
		err = json.Unmarshal(dmm, &info)
		if err != nil {
			return nil, err
		}

		log := zerolog.Ctx(ctx)
		url := info.URL

		// Check if URL is expired or about to expire (5 minute buffer)
		needsRefresh := !info.ExpiresAt.IsZero() && time.Now().After(info.ExpiresAt.Add(-5*time.Minute))

		// Try download first
		size, reader, err := mediadl.DownloadMedia(ctx, info.MimeType, url, m.MsgConv.MaxFileSize)

		// If download failed with 403 or we know URL is expired, try to refresh
		if err != nil && (errors.Is(err, mediadl.ErrForbidden) || needsRefresh) {
			log.Debug().
				Bool("needs_refresh", needsRefresh).
				AnErr("original_error", err).
				Msg("Attempting to refresh expired media URL")

			refreshedURL, refreshErr := m.refreshMediaURL(ctx, mediaInfo, msg, info)
			if refreshErr != nil {
				log.Warn().Err(refreshErr).Msg("Failed to refresh media URL")
				// Return the original error if refresh failed
				return nil, mediadl.WrapDirectMediaError(err)
			}

			log.Debug().Str("refreshed_url", refreshedURL).Msg("Successfully refreshed media URL")
			size, reader, err = mediadl.DownloadMedia(ctx, info.MimeType, refreshedURL, m.MsgConv.MaxFileSize)
		}

		if err != nil {
			return nil, mediadl.WrapDirectMediaError(err)
		}

		return &mediaproxy.GetMediaResponseData{
			Reader:        reader,
			ContentType:   info.MimeType,
			ContentLength: size,
		}, nil
	case metaid.DirectMediaTypeWhatsAppV1, metaid.DirectMediaTypeWhatsAppV2:
		var info *msgconv.DirectMediaWhatsApp
		err = json.Unmarshal(dmm, &info)
		if err != nil {
			return nil, err
		}

		ul := m.Bridge.GetCachedUserLoginByID(mediaInfo.UserID)
		if ul == nil || !ul.Client.IsLoggedIn() {
			return nil, fmt.Errorf("%w: login %s not found for download", bridgev2.ErrNotLoggedIn, mediaInfo.UserID)
		}
		client := ul.Client.(*MetaClient)
		e2eeClient := client.E2EEClient
		if e2eeClient == nil {
			return nil, fmt.Errorf("%w: e2ee client of %s not connected", bridgev2.ErrNotLoggedIn, mediaInfo.UserID)
		}
		return &mediaproxy.GetMediaResponseFile{
			Callback: func(f *os.File) (*mediaproxy.FileMeta, error) {
				err := e2eeClient.DownloadToFile(ctx, info, f)
				if errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) && client.canBackfillEncrypted() {
					path, refreshErr := m.refreshArchiveMediaPath(ctx, client, msg, info)
					if refreshErr != nil {
						zerolog.Ctx(ctx).Warn().Err(refreshErr).AnErr("original_error", err).Msg("Failed to refresh encrypted media path from secure history")
					} else {
						info.DirectPath = path
						if _, err = f.Seek(0, io.SeekStart); err != nil {
							return nil, fmt.Errorf("failed to seek to start of media file: %w", err)
						} else if err = f.Truncate(0); err != nil {
							return nil, fmt.Errorf("failed to truncate media file: %w", err)
						}
						err = e2eeClient.DownloadToFile(ctx, info, f)
					}
				}
				if errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) ||
					errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) ||
					errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410) {
					err = fmt.Errorf("%w: %w", mautrix.MNotFound.WithMessage("Media no longer exists"), err)
				}
				return &mediaproxy.FileMeta{}, err
			},
		}, nil
	default:
		return nil, fmt.Errorf("unknown media type: %v", mediaInfo.Type)
	}
}

// refreshMediaURL routes to the appropriate refresh method based on attachment type
func (m *MetaConnector) refreshMediaURL(
	ctx context.Context,
	mediaInfo *metaid.MediaInfo,
	msg *database.Message,
	info *mediadl.DirectMediaMeta,
) (string, error) {
	ul := m.Bridge.GetCachedUserLoginByID(mediaInfo.UserID)
	if ul == nil || !ul.Client.IsLoggedIn() {
		return "", fmt.Errorf("login %s not found for refresh", mediaInfo.UserID)
	}
	client := ul.Client.(*MetaClient)

	if info.AttachmentFBID != "" {
		return m.refreshBlobMedia(ctx, client, msg, info)
	}

	return "", fmt.Errorf("no refresh identifiers available")
}

func (m *MetaConnector) getAlreadyRefreshedURL(ctx context.Context, msg *database.Message, info *mediadl.DirectMediaMeta) string {
	current, err := m.Bridge.DB.Message.GetPartByID(ctx, msg.Room.Receiver, msg.ID, msg.PartID)
	if err != nil || current == nil {
		return ""
	}
	meta, ok := current.Metadata.(*metaid.MessageMetadata)
	if !ok || meta.DirectMediaMeta == nil {
		return ""
	}
	var dmm mediadl.DirectMediaMeta
	if json.Unmarshal(meta.DirectMediaMeta, &dmm) != nil ||
		dmm.AttachmentFBID != info.AttachmentFBID ||
		dmm.URL == info.URL ||
		time.Now().After(dmm.ExpiresAt.Add(-5*time.Minute)) {
		return ""
	}
	return dmm.URL
}

// refreshBlobMedia re-fetches messages to get fresh attachment URLs.
// It updates all fetched messages in the database, not just the one we need.
func (m *MetaConnector) refreshBlobMedia(
	ctx context.Context,
	client *MetaClient,
	msg *database.Message,
	info *mediadl.DirectMediaMeta,
) (string, error) {
	log := zerolog.Ctx(ctx)

	threadKey := msg.Metadata.(*metaid.MessageMetadata).GetFBThreadKey(msg.Room.ID)
	if threadKey == 0 {
		return "", fmt.Errorf("invalid thread key")
	}

	client.mediaRefreshLock.Lock(threadKey)
	defer client.mediaRefreshLock.Unlock(threadKey)
	if freshURL := m.getAlreadyRefreshedURL(ctx, msg, info); freshURL != "" {
		return freshURL, nil
	}

	// Parse message ID for the target message
	parsedMsgID := metaid.ParseMessageID(msg.ID)
	fbMsgID, ok := parsedMsgID.(metaid.ParsedFBMessageID)
	if !ok {
		return "", fmt.Errorf("not a FB message ID: %s", msg.ID)
	}

	log.Debug().
		Int64("thread_key", threadKey).
		Str("message_id", fbMsgID.ID).
		Str("attachment_fbid", info.AttachmentFBID).
		Int("part_index", info.PartIndex).
		Msg("Refreshing blob media by re-fetching messages")

	doneCh := make(chan struct{})
	collector := &BackfillCollector{
		MaxMessages: 1,
		Done: sync.OnceFunc(func() {
			close(doneCh)
		}),
	}
	if !client.addBackfillCollector(threadKey, collector) {
		return "", fmt.Errorf("backfill collector already exists for thread %d", threadKey)
	}
	defer client.removeBackfillCollector(threadKey, collector)

	// Re-fetch messages around the target
	_, err := client.Client.ExecuteTasks(ctx, &socket.FetchMessagesTask{
		ThreadKey:            threadKey,
		Direction:            0,
		ReferenceTimestampMs: msg.Timestamp.UnixMilli() + 1,
		ReferenceMessageId:   fbMsgID.ID,
		SyncGroup:            1,
		Cursor:               client.Client.GetCursor(1),
	})
	if err != nil {
		return "", fmt.Errorf("failed to fetch messages: %w", err)
	}
	select {
	case <-doneCh:
	case <-time.After(BackfillForwardTimeout):
		return "", fmt.Errorf("timed out waiting for re-fetched messages")
	case <-ctx.Done():
		return "", ctx.Err()
	}
	allMessages := collector.UpsertMessages.Messages

	var resultURL string
	var updatedCount int

	// Process ALL fetched messages, updating their URLs in the database
	for _, wrappedMsg := range allMessages {
		// Build attachment URL map: AttachmentFbid -> fresh URL
		attachmentURLs := make(map[string]string)
		attachmentExpiry := make(map[string]time.Time)

		for _, att := range wrappedMsg.BlobAttachments {
			if att.AttachmentFbid == "" {
				continue
			}
			url := att.PlayableUrl
			expiry := att.PlayableUrlExpirationTimestampMs
			if url == "" {
				url = att.PreviewUrl
				expiry = att.PreviewUrlExpirationTimestampMs
			}
			if url != "" {
				attachmentURLs[att.AttachmentFbid] = url
				attachmentExpiry[att.AttachmentFbid] = time.UnixMilli(expiry)
			}
		}

		for _, att := range wrappedMsg.Attachments {
			if att.AttachmentFbid == "" {
				continue
			}
			url := att.PlayableUrl
			expiry := att.PlayableUrlExpirationTimestampMs
			if url == "" {
				url = att.PreviewUrl
				expiry = att.PreviewUrlExpirationTimestampMs
			}
			if url != "" {
				attachmentURLs[att.AttachmentFbid] = url
				attachmentExpiry[att.AttachmentFbid] = time.UnixMilli(expiry)
			}
		}

		for _, att := range wrappedMsg.XMAAttachments {
			if att.AttachmentFbid == "" {
				continue
			}
			url := att.PlayableUrl
			expiry := att.PlayableUrlExpirationTimestampMs
			if url == "" {
				url = att.PreviewUrl
				expiry = att.PreviewUrlExpirationTimestampMs
			}
			if url != "" {
				attachmentURLs[att.AttachmentFbid] = url
				attachmentExpiry[att.AttachmentFbid] = time.UnixMilli(expiry)
			}
		}

		if len(attachmentURLs) == 0 {
			continue
		}

		// Look up all message parts in the database for this message
		networkMsgID := metaid.MakeFBMessageID(wrappedMsg.MessageId)
		dbMessages, err := m.Bridge.DB.Message.GetAllPartsByID(ctx, msg.Room.Receiver, networkMsgID)
		if err != nil {
			log.Warn().Err(err).Str("message_id", wrappedMsg.MessageId).Msg("Failed to get message parts from database")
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

			// Check if this attachment has a fresh URL
			if dmm.AttachmentFBID == "" {
				continue
			}

			freshURL, hasFreshURL := attachmentURLs[dmm.AttachmentFBID]
			freshExpiry := attachmentExpiry[dmm.AttachmentFBID]

			if !hasFreshURL || freshURL == dmm.URL {
				// No update needed
				continue
			}

			// Update the stored URL and expiry
			dmm.URL = freshURL
			dmm.ExpiresAt = jsontime.UM(freshExpiry)

			updatedMeta, err := json.Marshal(dmm)
			if err != nil {
				log.Warn().Err(err).Msg("Failed to marshal updated DirectMediaMeta")
				continue
			}

			meta.DirectMediaMeta = updatedMeta
			if err := m.Bridge.DB.Message.Update(ctx, dbMsg); err != nil {
				log.Warn().Err(err).Str("message_id", string(dbMsg.ID)).Msg("Failed to update message in database")
				continue
			}

			updatedCount++
			log.Debug().
				Str("message_id", wrappedMsg.MessageId).
				Str("attachment_fbid", dmm.AttachmentFBID).
				Msg("Updated attachment URL in database")

			// Check if this is the attachment we're looking for
			if wrappedMsg.MessageId == fbMsgID.ID && dmm.AttachmentFBID == info.AttachmentFBID {
				resultURL = freshURL
			}
		}

		// Also check by part index for the target message if we haven't found our result
		if wrappedMsg.MessageId == fbMsgID.ID && resultURL == "" {
			if info.PartIndex >= 0 && info.PartIndex < len(wrappedMsg.BlobAttachments) {
				att := wrappedMsg.BlobAttachments[info.PartIndex]
				url := att.PlayableUrl
				if url == "" {
					url = att.PreviewUrl
				}
				if url != "" {
					resultURL = url
				}
			}
		}
	}

	log.Debug().Int("updated_count", updatedCount).Msg("Finished refreshing blob media URLs")

	if resultURL != "" {
		return resultURL, nil
	}

	return "", fmt.Errorf("target attachment not found in re-fetched messages")
}

func (m *MetaConnector) refreshArchiveMediaPath(
	ctx context.Context,
	client *MetaClient,
	msg *database.Message,
	info *msgconv.DirectMediaWhatsApp,
) (string, error) {
	waMsgID, ok := metaid.ParseMessageID(msg.ID).(metaid.ParsedWAMessageID)
	if !ok {
		return "", fmt.Errorf("not a WhatsApp message ID: %s", msg.ID)
	}
	threadKey := metaid.ParseFBPortalID(msg.Room.ID)
	client.mediaRefreshLock.Lock(threadKey)
	defer client.mediaRefreshLock.Unlock(threadKey)
	if path := m.getStoredWhatsAppMediaPath(ctx, msg); path != "" && path != info.DirectPath {
		return path, nil
	}
	page, err := client.Client.GetSecureHistoryClient().FetchMessages(ctx, client.historyDevice(), string(msg.Room.ID), true, msg.Timestamp.Add(time.Minute).UnixMilli(), 100)
	if err != nil {
		return "", fmt.Errorf("failed to fetch secure history: %w", err)
	}
	var path string
	for _, archived := range page.Messages {
		if archived == nil {
			continue
		}
		for _, attachment := range archived.Attachments {
			if attachment.URL == "" {
				continue
			} else if info.ObjectID != "" && attachment.ObjectID == info.ObjectID {
				path = attachment.URL
			} else if info.ObjectID == "" && archived.ID == waMsgID.ID && len(archived.Attachments) == 1 {
				path = attachment.URL
			}
		}
	}
	if path == "" {
		return "", fmt.Errorf("attachment not found in secure history")
	} else if path == info.DirectPath || !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("secure history did not return a new media path")
	}
	current, err := m.Bridge.DB.Message.GetPartByID(ctx, msg.Room.Receiver, msg.ID, msg.PartID)
	if err != nil {
		return "", err
	} else if current == nil {
		return "", fmt.Errorf("message not found")
	}
	meta := current.Metadata.(*metaid.MessageMetadata)
	var stored msgconv.DirectMediaWhatsApp
	if err = json.Unmarshal(meta.DirectMediaMeta, &stored); err != nil {
		return "", err
	}
	stored.DirectPath = path
	meta.DirectMediaMeta, err = json.Marshal(&stored)
	if err != nil {
		return "", err
	} else if err = m.Bridge.DB.Message.Update(ctx, current); err != nil {
		return "", fmt.Errorf("failed to save refreshed media path: %w", err)
	}
	return path, nil
}

func (m *MetaConnector) getStoredWhatsAppMediaPath(ctx context.Context, msg *database.Message) string {
	current, err := m.Bridge.DB.Message.GetPartByID(ctx, msg.Room.Receiver, msg.ID, msg.PartID)
	if err != nil || current == nil {
		return ""
	}
	meta, ok := current.Metadata.(*metaid.MessageMetadata)
	if !ok || meta.DirectMediaMeta == nil {
		return ""
	}
	var stored msgconv.DirectMediaWhatsApp
	if json.Unmarshal(meta.DirectMediaMeta, &stored) != nil {
		return ""
	}
	return stored.DirectPath
}
