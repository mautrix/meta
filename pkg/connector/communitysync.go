package connector

import (
	"context"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

const communitySyncMinInterval = 1 * time.Minute

type communitySyncState struct {
	SequenceID          int64
	LastSyncTimestampMs int64
	LastRequested       time.Time
	StaleGeneration     uint64
}

func isSelectiveSyncThread(tt table.ThreadType) bool {
	switch tt {
	case table.COMMUNITY_GROUP, table.COMMUNITY_PRIVATE_HIDDEN_JOINED_THREAD, table.COMMUNITY_BROADCAST_JOINED_THREAD,
		table.COMMUNITY_SUB_THREAD, table.DISCOVERABLE_PUBLIC_BROADCAST_CHAT:
		return true
	default:
		return false
	}
}

func (m *MetaClient) handleCommunitySyncTables(ctx context.Context, tbl *table.LSTable) {
	if !m.LoginMeta.Platform.IsMessenger() {
		return
	}
	stale := make(map[int64]bool)
	m.communitySyncLock.Lock()
	for _, upd := range tbl.LSUpdateSelectiveSyncStateV2 {
		st := m.communitySync[upd.ThreadKey]
		st.SequenceID = upd.ThreadQueueSequenceID
		if upd.LastSelectiveSyncTimestampMs != 0 {
			st.LastSyncTimestampMs = upd.LastSelectiveSyncTimestampMs
		}
		m.communitySync[upd.ThreadKey] = st
	}
	for _, upd := range tbl.LSUpdateSelectiveSyncState {
		st := m.communitySync[upd.ThreadKey]
		st.LastSyncTimestampMs = upd.LastSelectiveSyncTimestampMs
		m.communitySync[upd.ThreadKey] = st
	}
	for _, upd := range tbl.LSVerifyAndUpsertThreadQueueSequenceID {
		st := m.communitySync[upd.ThreadKey]
		if st.SequenceID != 0 && st.SequenceID+1 < upd.ThreadQueueSequenceID {
			stale[upd.ThreadKey] = true
		}
		st.SequenceID = max(st.SequenceID, upd.ThreadQueueSequenceID)
		m.communitySync[upd.ThreadKey] = st
	}
	m.communitySyncLock.Unlock()
	for _, upd := range tbl.LSUpdateCommunityThreadStaleState {
		stale[upd.ThreadKey] = upd.IsStale
	}
	for threadKey, isStale := range stale {
		m.setCommunityPortalStale(ctx, threadKey, isStale)
	}
	if len(tbl.LSMarkJoinedCommunityThreadsStale) > 0 {
		m.markAllCommunityPortalsStale(ctx)
	}
}

func (m *MetaClient) setCommunityPortalStale(ctx context.Context, threadKey int64, isStale bool) {
	portal, err := m.Main.Bridge.GetExistingPortalByKey(ctx, m.makeFBPortalKey(threadKey, table.COMMUNITY_GROUP))
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Int64("thread_id", threadKey).Msg("Failed to get portal to update community sync state")
		return
	} else if portal == nil || portal.MXID == "" {
		return
	}
	m.saveCommunityPortalStale(ctx, portal, isStale)
}

func (m *MetaClient) saveCommunityPortalStale(ctx context.Context, portal *bridgev2.Portal, isStale bool) {
	m.saveCommunityPortalStaleIf(ctx, portal, isStale, nil)
}

func (m *MetaClient) saveCommunityPortalStaleIf(ctx context.Context, portal *bridgev2.Portal, isStale bool, onlyIfGeneration *uint64) {
	threadKey := metaid.ParseFBPortalID(portal.ID)
	m.communityStaleLock.Lock(threadKey)
	defer m.communityStaleLock.Unlock(threadKey)
	m.communitySyncLock.Lock()
	st := m.communitySync[threadKey]
	if isStale {
		st.StaleGeneration++
		m.communitySync[threadKey] = st
	}
	m.communitySyncLock.Unlock()
	if onlyIfGeneration != nil && st.StaleGeneration != *onlyIfGeneration {
		return
	}
	meta := portal.Metadata.(*metaid.PortalMetadata)
	if meta.CommunitySyncStale == isStale || !isSelectiveSyncThread(meta.ThreadType) {
		return
	}
	meta.CommunitySyncStale = isStale
	if err := portal.Save(ctx); err != nil {
		zerolog.Ctx(ctx).Err(err).Str("portal_id", string(portal.ID)).Msg("Failed to save community sync state")
		return
	}
	zerolog.Ctx(ctx).Debug().Str("portal_id", string(portal.ID)).Bool("stale", isStale).Msg("Updated community chat sync state")
}

func (m *MetaClient) markAllCommunityPortalsStale(ctx context.Context) {
	userPortals, err := m.Main.Bridge.DB.UserPortal.GetAllForLogin(ctx, m.UserLogin.UserLogin)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get portals to mark community chats stale")
		return
	}
	for _, up := range userPortals {
		portal, err := m.Main.Bridge.GetExistingPortalByKey(ctx, up.Portal)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to get portal to mark community chat stale")
			continue
		} else if portal != nil && portal.MXID != "" {
			m.saveCommunityPortalStale(ctx, portal, true)
		}
	}
}

func (m *MetaClient) syncStaleCommunityPortal(ctx context.Context, portal *bridgev2.Portal) {
	if portal == nil || !m.LoginMeta.Platform.IsMessenger() || !portal.Metadata.(*metaid.PortalMetadata).CommunitySyncStale {
		return
	}
	threadKey := metaid.ParseFBPortalID(portal.ID)
	m.backfillLock.Lock()
	_, collecting := m.backfillCollectors[threadKey]
	m.backfillLock.Unlock()
	if collecting {
		return
	}
	m.communitySyncLock.Lock()
	st := m.communitySync[threadKey]
	if time.Since(st.LastRequested) < communitySyncMinInterval {
		m.communitySyncLock.Unlock()
		return
	}
	st.LastRequested = time.Now()
	m.communitySync[threadKey] = st
	generation := st.StaleGeneration
	m.communitySyncLock.Unlock()

	log := zerolog.Ctx(ctx).With().
		Str("action", "sync stale community chat").
		Int64("thread_id", threadKey).
		Int64("client_seq_id", st.SequenceID).
		Logger()
	ctx = log.WithContext(ctx)
	task := &socket.ReportThreadViewOpenTask{
		ThreadKey:   threadKey,
		IsStale:     true,
		ClientSeqID: st.SequenceID,
	}
	if st.LastSyncTimestampMs != 0 {
		task.ClientLastSyncTimestampMs = &st.LastSyncTimestampMs
	}
	resp, err := m.Client.ExecuteTasks(ctx, task)
	if err != nil {
		log.Err(err).Msg("Failed to sync stale community chat")
		return
	}
	log.Debug().Strs("response_table_fields", resp.NonNilFields()).Msg("Synced stale community chat")
	resp.LSMarkJoinedCommunityThreadsStale = nil
	staleAgain := false
	for _, upd := range resp.LSUpdateCommunityThreadStaleState {
		if upd.ThreadKey == threadKey {
			staleAgain = upd.IsStale
		}
	}
	resp.LSUpdateCommunityThreadStaleState = nil
	m.parseAndQueueTable(ctx, resp, false)
	m.saveCommunityPortalStaleIf(ctx, portal, staleAgain, &generation)
}
