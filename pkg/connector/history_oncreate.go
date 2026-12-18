package connector

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/metaid"
)

const defaultHistoryOnCreateBatchSize = 100

// maxEmptyHistoryPages stops the paging loop if the network keeps claiming there is more history
// without returning any messages.
const maxEmptyHistoryPages = 3

// wantsFullHistoryOnCreate reports whether a forward backfill should be extended with older history.
//
// Old messages are normally fetched afterwards by the backfill queue, which needs batch sending to
// insert them before the messages that are already in the room. Standard Matrix homeservers can
// only append events, so there the only moment the whole history can be bridged in the right order
// is the initial backfill of an empty room.
func (m *MetaClient) wantsFullHistoryOnCreate(params bridgev2.FetchMessagesParams) bool {
	return m.Main.Config.HistoryOnCreate.Enabled &&
		params.Forward && params.AnchorMessage == nil && params.ThreadRoot == "" &&
		!m.Main.Bridge.Matrix.GetCapabilities().BatchSending
}

// fetchFullHistoryOnCreate does the normal initial fetch for an empty portal and then walks
// backwards through the same pages the backfill queue would request, up to params.Count messages
// in total. For encrypted Messenger chats that covers the encrypted archive followed by the
// history of the unencrypted thread the chat was migrated from.
func (m *MetaClient) fetchFullHistoryOnCreate(ctx context.Context, params bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	cfg := m.Main.Config.HistoryOnCreate
	batchSize := cfg.BatchSize
	if batchSize <= 0 {
		batchSize = defaultHistoryOnCreateBatchSize
	}
	limit := params.Count
	log := zerolog.Ctx(ctx).With().Str("subaction", "full history on create").Logger()
	ctx = log.WithContext(ctx)

	initial := params
	initial.Count = min(limit, batchSize)
	resp, err := m.fetchMessages(ctx, initial)
	if err != nil {
		return nil, err
	}

	mixed := params.Portal.Metadata.(*metaid.PortalMetadata).ThreadType.IsWhatsApp()
	threadID := metaid.ParseFBPortalID(params.Portal.ID)
	var cursor networkid.PaginationCursor
	var fbCursor *messengerHistoryCursor
	if mixed {
		if !m.canBackfillEncrypted() {
			return resp, nil
		} else if resp != nil {
			// Continue from where the first archive page ended. Even if the archive has nothing
			// more, the next page may switch over to the unencrypted predecessor thread.
			cursor = resp.Cursor
		}
	} else if resp != nil && len(resp.Messages) > 0 {
		if !resp.HasMore {
			return resp, nil
		}
		oldest := resp.Messages[0]
		parsed, ok := metaid.ParseMessageID(oldest.ID).(metaid.ParsedFBMessageID)
		if !ok {
			return resp, nil
		}
		fbCursor = &messengerHistoryCursor{Timestamp: oldest.Timestamp.UnixMilli(), MessageID: parsed.ID}
	} else {
		// Nothing was bundled with the room creation (for example when the room is created by a
		// command instead of a sync event), so start paging from the newest message.
		fbCursor = &messengerHistoryCursor{}
	}
	if resp == nil {
		resp = &bridgev2.FetchMessagesResponse{Forward: true}
	}

	messages := resp.Messages
	callbacks := []func(){resp.CompleteCallback}
	hasMore := true
	emptyPages := 0
	pages := 0
	for len(messages) < limit && hasMore {
		if cfg.BatchDelay > 0 {
			select {
			case <-time.After(cfg.BatchDelay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		page := bridgev2.FetchMessagesParams{
			Portal:         params.Portal,
			Cursor:         cursor,
			Count:          min(limit-len(messages), batchSize),
			AllowSlowFetch: params.AllowSlowFetch,
		}
		var older *bridgev2.FetchMessagesResponse
		if mixed {
			older, err = m.fetchMixedHistory(ctx, page)
		} else {
			older, err = m.fetchFacebookHistory(ctx, page, threadID, fbCursor)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		} else if err != nil {
			// Bridging what was fetched so far is better than an empty room.
			log.Warn().Err(err).
				Int("fetched_messages", len(messages)).
				Msg("Failed to fetch older history, continuing with what was fetched")
			break
		} else if older == nil || older.Pending {
			break
		}
		pages++
		hasMore = older.HasMore
		cursor = older.Cursor
		if len(older.Messages) == 0 {
			emptyPages++
			if emptyPages >= maxEmptyHistoryPages {
				log.Warn().Msg("Stopping history fetch after repeated empty pages")
				break
			}
			continue
		}
		emptyPages = 0
		messages = append(messages, older.Messages...)
		callbacks = append(callbacks, older.CompleteCallback)
	}

	resp.Messages = sortAndDedupHistory(messages)
	resp.HasMore = hasMore
	resp.Forward = true
	resp.CompleteCallback = func() {
		for _, callback := range callbacks {
			if callback != nil {
				callback()
			}
		}
	}
	log.Info().
		Int("message_count", len(resp.Messages)).
		Int("older_pages", pages).
		Bool("has_more", hasMore).
		Msg("Fetched history for new portal")
	return resp, nil
}

// sortAndDedupHistory puts messages collected from several pages (and possibly two threads) into
// chronological order and drops messages that were returned more than once.
func sortAndDedupHistory(messages []*bridgev2.BackfillMessage) []*bridgev2.BackfillMessage {
	slices.SortStableFunc(messages, func(a, b *bridgev2.BackfillMessage) int {
		return cmp.Or(a.Timestamp.Compare(b.Timestamp), cmp.Compare(a.StreamOrder, b.StreamOrder))
	})
	seen := make(map[networkid.MessageID]struct{}, len(messages))
	return slices.DeleteFunc(messages, func(msg *bridgev2.BackfillMessage) bool {
		if _, duplicate := seen[msg.ID]; duplicate {
			return true
		}
		seen[msg.ID] = struct{}{}
		return false
	})
}

// acquireHistoryOnCreateSlot waits until fewer than history_on_create.max_parallel rooms are
// fetching their history. When a login first syncs its whole chat list, every chat gets a room at
// once, and paging through all of their histories in parallel is a quick way to get rate limited.
func (m *MetaConnector) acquireHistoryOnCreateSlot(ctx context.Context) (func(), error) {
	limit := m.Config.HistoryOnCreate.MaxParallel
	if limit <= 0 {
		return func() {}, nil
	}
	m.historyOnCreateSlotsOnce.Do(func() {
		m.historyOnCreateSlots = make(chan struct{}, limit)
	})
	select {
	case m.historyOnCreateSlots <- struct{}{}:
		return func() { <-m.historyOnCreateSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
