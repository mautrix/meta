package connector

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

const (
	communitySyncMinInterval         = 1 * time.Minute
	communityActivityInterval        = 5 * time.Minute
	communityActivityBumpDebounce    = 30 * time.Second
	communityActivityInitialLookback = 3 * time.Hour
	communityActivityOverlap         = 30 * time.Second
)

var communityActivityServerMode = []string{"JOINED_PUBLIC_CHANNELS", "JOINED_COMMUNITY_CHANNELS"}

type communitySyncState struct {
	SequenceID              int64
	LastSyncTimestampMs     int64
	LastRequested           time.Time
	StaleGeneration         uint64
	LastActivityTimestampMs int64
}

type communityActivityState struct {
	mu                sync.Mutex
	cancel            context.CancelFunc
	loopCtx           context.Context
	session           uint64
	hasPortals        bool
	hasPortalsChecked bool
	runningSession    uint64
	bumpPending       bool
	bumpTimer         *time.Timer
	lastRun           time.Time
	lastCheckMs       int64
	inFlight          map[int64]struct{}
}

func isSelectiveSyncThread(tt table.ThreadType) bool {
	switch tt {
	case table.COMMUNITY_GROUP, table.COMMUNITY_PRIVATE_HIDDEN_JOINED_THREAD, table.COMMUNITY_BROADCAST_JOINED_THREAD,
		table.COMMUNITY_SUB_THREAD, table.COMMUNITY_ANNOUNCEMENT_JOINED_THREAD, table.COMMUNITY_OPEN_CHAT_JOINED_THREAD,
		table.DISCOVERABLE_PUBLIC_BROADCAST_CHAT:
		return true
	default:
		return false
	}
}

func (m *MetaClient) markHasSelectiveSyncPortals() {
	m.communityActivity.mu.Lock()
	m.communityActivity.hasPortals = true
	m.communityActivity.hasPortalsChecked = true
	m.communityActivity.mu.Unlock()
}

func (m *MetaClient) refreshHasSelectiveSyncPortals(ctx context.Context) bool {
	userPortals, err := m.Main.Bridge.DB.UserPortal.GetAllForLogin(ctx, m.UserLogin.UserLogin)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to check selective-sync portals for login")
		return false
	}
	found := false
	for _, up := range userPortals {
		portal, err := m.Main.Bridge.GetExistingPortalByKey(ctx, up.Portal)
		if err != nil || portal == nil || portal.MXID == "" {
			continue
		}
		if isSelectiveSyncThread(portal.Metadata.(*metaid.PortalMetadata).ThreadType) {
			found = true
			break
		}
	}
	m.communityActivity.mu.Lock()
	if found {
		m.communityActivity.hasPortals = true
	}
	m.communityActivity.hasPortalsChecked = true
	has := m.communityActivity.hasPortals
	m.communityActivity.mu.Unlock()
	return has
}

func (m *MetaClient) hasSelectiveSyncPortals(ctx context.Context) bool {
	m.communityActivity.mu.Lock()
	if m.communityActivity.hasPortals {
		m.communityActivity.mu.Unlock()
		return true
	}
	checked := m.communityActivity.hasPortalsChecked
	m.communityActivity.mu.Unlock()
	if checked {
		return false
	}
	return m.refreshHasSelectiveSyncPortals(ctx)
}

func (m *MetaClient) startCommunityActivityLoop() {
	if !m.LoginMeta.Platform.IsMessengerWeb() {
		return
	}
	m.communityActivity.mu.Lock()
	m.stopCommunityActivityLoopLocked()
	m.communityActivity.session++
	session := m.communityActivity.session
	loopCtx, cancel := context.WithCancel(m.UserLogin.Log.WithContext(m.Main.Bridge.BackgroundCtx))
	m.communityActivity.loopCtx = loopCtx
	m.communityActivity.cancel = cancel
	m.communityActivity.mu.Unlock()

	go func() {
		m.hasSelectiveSyncPortals(loopCtx)
		m.runCommunityActivityCheck(loopCtx, session, "connect")
		ticker := time.NewTicker(communityActivityInterval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				m.runCommunityActivityCheck(loopCtx, session, "timer")
			}
		}
	}()
}

func (m *MetaClient) stopCommunityActivityLoop() {
	m.communityActivity.mu.Lock()
	m.stopCommunityActivityLoopLocked()
	m.communityActivity.mu.Unlock()
}

func (m *MetaClient) stopCommunityActivityLoopLocked() {
	m.communityActivity.session++
	if m.communityActivity.cancel != nil {
		m.communityActivity.cancel()
		m.communityActivity.cancel = nil
	}
	m.communityActivity.loopCtx = nil
	m.communityActivity.bumpPending = false
	if m.communityActivity.bumpTimer != nil {
		m.communityActivity.bumpTimer.Stop()
		m.communityActivity.bumpTimer = nil
	}
}

func (m *MetaClient) onUncoveredMailboxSequenceBump(ctx context.Context) {
	if !m.LoginMeta.Platform.IsMessengerWeb() || !m.hasSelectiveSyncPortals(ctx) {
		return
	}
	m.communityActivity.mu.Lock()
	loopCtx := m.communityActivity.loopCtx
	session := m.communityActivity.session
	if loopCtx == nil || loopCtx.Err() != nil {
		m.communityActivity.mu.Unlock()
		return
	}
	running := m.communityActivity.runningSession == session
	wait := communityActivityBumpDebounce - time.Since(m.communityActivity.lastRun)
	if !running && wait <= 0 {
		m.communityActivity.bumpPending = false
		if m.communityActivity.bumpTimer != nil {
			m.communityActivity.bumpTimer.Stop()
			m.communityActivity.bumpTimer = nil
		}
		m.communityActivity.mu.Unlock()
		go m.runCommunityActivityCheck(loopCtx, session, "bump")
		return
	}
	m.communityActivity.bumpPending = true
	if !running && m.communityActivity.bumpTimer == nil {
		if wait < 0 {
			wait = 0
		}
		m.communityActivity.bumpTimer = time.AfterFunc(wait, func() {
			m.onCommunityActivityBumpTimer(session)
		})
	}
	m.communityActivity.mu.Unlock()
}

func (m *MetaClient) onCommunityActivityBumpTimer(session uint64) {
	m.communityActivity.mu.Lock()
	if m.communityActivity.session != session || m.communityActivity.loopCtx == nil || m.communityActivity.loopCtx.Err() != nil {
		m.communityActivity.mu.Unlock()
		return
	}
	m.communityActivity.bumpTimer = nil
	if !m.communityActivity.bumpPending || m.communityActivity.runningSession == session {
		m.communityActivity.mu.Unlock()
		return
	}
	m.communityActivity.bumpPending = false
	loopCtx := m.communityActivity.loopCtx
	m.communityActivity.mu.Unlock()
	m.runCommunityActivityCheck(loopCtx, session, "bump")
}

func (m *MetaClient) runCommunityActivityCheck(ctx context.Context, session uint64, trigger string) {
	if ctx.Err() != nil {
		return
	}
	m.communityActivity.mu.Lock()
	if m.communityActivity.session != session || m.communityActivity.runningSession == session {
		m.communityActivity.mu.Unlock()
		return
	}
	m.communityActivity.runningSession = session
	m.communityActivity.lastRun = time.Now()
	fromTS := m.communityActivity.lastCheckMs
	if fromTS == 0 {
		fromTS = time.Now().Add(-communityActivityInitialLookback).UnixMilli()
	}
	m.communityActivity.mu.Unlock()

	defer func() {
		m.communityActivity.mu.Lock()
		if m.communityActivity.runningSession == session {
			m.communityActivity.runningSession = 0
		}
		m.communityActivity.lastRun = time.Now()
		if m.communityActivity.bumpPending && m.communityActivity.session == session && m.communityActivity.loopCtx != nil && m.communityActivity.loopCtx.Err() == nil && m.communityActivity.bumpTimer == nil {
			m.communityActivity.bumpTimer = time.AfterFunc(communityActivityBumpDebounce, func() {
				m.onCommunityActivityBumpTimer(session)
			})
		}
		m.communityActivity.mu.Unlock()
	}()

	cli := m.Client
	if cli == nil {
		return
	}
	log := zerolog.Ctx(ctx).With().
		Str("action", "verify community activity").
		Str("trigger", trigger).
		Int64("from_timestamp_ms", fromTS).
		Logger()
	reqCtx := log.WithContext(ctx)
	resp, err := cli.ExecuteTasks(reqCtx, &socket.VerifyThreadsActivityStatusTask{
		ServerMode:      communityActivityServerMode,
		FromTimestampMs: fromTS,
		Threads:         map[string]any{},
	})
	if err != nil {
		if ctx.Err() == nil {
			log.Err(err).Msg("Failed to verify community thread activity status")
		}
		return
	}

	nextCheckMs := time.Now().Add(-communityActivityOverlap).UnixMilli()
	if len(resp.LSUpdateThreadActivityStatus) == 0 {
		m.advanceCommunityActivityCheckMs(nextCheckMs)
		if fields := resp.NonNilFields(); len(fields) > 3 {
			log.Debug().Strs("response_table_fields", fields).Msg("Community activity check returned no activity statuses")
		}
		return
	}
	m.markHasSelectiveSyncPortals()
	log.Debug().
		Int("thread_count", len(resp.LSUpdateThreadActivityStatus)).
		Msg("Verified community thread activity status")
	allOK, minFailedTs := m.handleThreadActivityStatuses(reqCtx, resp.LSUpdateThreadActivityStatus)
	if allOK && ctx.Err() == nil {
		m.advanceCommunityActivityCheckMs(nextCheckMs)
	} else if minFailedTs > 0 {
		m.advanceCommunityActivityCheckMs(min(nextCheckMs, minFailedTs-1))
	}
}

func (m *MetaClient) advanceCommunityActivityCheckMs(ts int64) {
	if ts <= 0 {
		return
	}
	m.communityActivity.mu.Lock()
	if ts > m.communityActivity.lastCheckMs {
		m.communityActivity.lastCheckMs = ts
	}
	m.communityActivity.mu.Unlock()
}

func (m *MetaClient) handleThreadActivityStatuses(ctx context.Context, statuses []*table.LSUpdateThreadActivityStatus) (bool, int64) {
	allOK := true
	var minFailedTs int64
	recordFailure := func(ts int64) {
		allOK = false
		if ts > 0 && (minFailedTs == 0 || ts < minFailedTs) {
			minFailedTs = ts
		}
	}
	for _, upd := range statuses {
		if upd == nil || upd.ThreadKey == 0 {
			continue
		}
		if ctx.Err() != nil {
			recordFailure(upd.LastActivityTimestampMs)
			continue
		}
		if !m.handleThreadActivityStatus(ctx, upd) {
			recordFailure(upd.LastActivityTimestampMs)
		}
	}
	return allOK, minFailedTs
}

func (m *MetaClient) handleThreadActivityStatus(ctx context.Context, upd *table.LSUpdateThreadActivityStatus) bool {
	cli := m.Client
	if cli == nil {
		return false
	}
	threadKey := upd.ThreadKey
	m.communityActivity.mu.Lock()
	if m.communityActivity.inFlight == nil {
		m.communityActivity.inFlight = make(map[int64]struct{})
	}
	if _, busy := m.communityActivity.inFlight[threadKey]; busy {
		m.communityActivity.mu.Unlock()
		return false
	}
	m.communityActivity.inFlight[threadKey] = struct{}{}
	m.communityActivity.mu.Unlock()
	defer func() {
		m.communityActivity.mu.Lock()
		delete(m.communityActivity.inFlight, threadKey)
		m.communityActivity.mu.Unlock()
	}()

	m.communitySyncLock.Lock()
	prevActivity := m.communitySync[threadKey].LastActivityTimestampMs
	m.communitySyncLock.Unlock()
	if upd.LastActivityTimestampMs > 0 && upd.LastActivityTimestampMs <= prevActivity {
		return true
	}

	portal, err := m.Main.Bridge.GetExistingPortalByKey(ctx, m.makeFBPortalKey(threadKey, table.COMMUNITY_GROUP))
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Int64("thread_id", threadKey).Msg("Failed to get portal for community activity status")
		return false
	}
	if portal == nil || portal.MXID == "" {
		log := zerolog.Ctx(ctx).With().
			Str("action", "create community thread from activity status").
			Int64("thread_id", threadKey).
			Int64("activity_ts", upd.LastActivityTimestampMs).
			Logger()
		resp, err := cli.ExecuteTasks(log.WithContext(ctx), &socket.CreateThreadTask{
			ThreadFBID:                threadKey,
			ForceUpsert:               0,
			UseOpenMessengerTransport: 0,
			SyncGroup:                 104,
			MetadataOnly:              0,
			PreviewOnly:               0,
		})
		if err != nil {
			log.Err(err).Msg("Failed to fetch missing community thread")
			return false
		}
		log.Debug().Strs("response_table_fields", resp.NonNilFields()).Msg("Fetched missing community thread")
		m.recordCommunityActivityTs(threadKey, upd.LastActivityTimestampMs)
		if len(resp.LSDeleteThenInsertThread) > 0 || len(resp.LSUpdateOrInsertThread) > 0 || len(resp.LSUpsertMessage) > 0 {
			m.parseAndQueueTable(ctx, resp, false)
		}
		return true
	}

	if upd.LastActivityTimestampMs > 0 {
		msgs, err := m.Main.Bridge.DB.Message.GetLastNInPortal(ctx, portal.PortalKey, 1)
		if err == nil && len(msgs) > 0 && msgs[0].Timestamp.UnixMilli() >= upd.LastActivityTimestampMs {
			m.recordCommunityActivityTs(threadKey, upd.LastActivityTimestampMs)
			return true
		}
	}
	return m.fetchCommunityPortal(ctx, portal, upd.LastActivityTimestampMs)
}

func (m *MetaClient) recordCommunityActivityTs(threadKey, ts int64) {
	if ts <= 0 {
		return
	}
	m.communitySyncLock.Lock()
	st := m.communitySync[threadKey]
	if ts > st.LastActivityTimestampMs {
		st.LastActivityTimestampMs = ts
		m.communitySync[threadKey] = st
	}
	m.communitySyncLock.Unlock()
}

func (m *MetaClient) fetchCommunityPortal(ctx context.Context, portal *bridgev2.Portal, activityTs int64) bool {
	cli := m.Client
	if cli == nil || portal == nil {
		return false
	}
	threadKey := metaid.ParseFBPortalID(portal.ID)
	m.backfillLock.Lock()
	_, collecting := m.backfillCollectors[threadKey]
	m.backfillLock.Unlock()
	if collecting {
		return false
	}
	m.communitySyncLock.Lock()
	st := m.communitySync[threadKey]
	generation := st.StaleGeneration
	m.communitySyncLock.Unlock()

	log := zerolog.Ctx(ctx).With().
		Str("action", "sync community chat from activity status").
		Int64("thread_id", threadKey).
		Int64("thread_type", int64(portal.Metadata.(*metaid.PortalMetadata).ThreadType)).
		Int64("activity_ts", activityTs).
		Int64("client_seq_id", st.SequenceID).
		Logger()
	reqCtx := log.WithContext(ctx)
	task := &socket.ReportThreadViewOpenTask{
		ThreadKey:   threadKey,
		IsStale:     true,
		ClientSeqID: st.SequenceID,
	}
	if st.LastSyncTimestampMs != 0 {
		task.ClientLastSyncTimestampMs = &st.LastSyncTimestampMs
	}
	resp, err := cli.ExecuteTasks(reqCtx, task)
	if err != nil {
		log.Err(err).Msg("Failed to sync community chat from activity status")
		return false
	}
	m.recordCommunityActivityTs(threadKey, activityTs)
	log.Debug().Strs("response_table_fields", resp.NonNilFields()).Msg("Synced community chat via activity status")
	resp.LSMarkJoinedCommunityThreadsStale = nil
	staleAgain := false
	for _, upd := range resp.LSUpdateCommunityThreadStaleState {
		if upd.ThreadKey == threadKey {
			staleAgain = upd.IsStale
		}
	}
	resp.LSUpdateCommunityThreadStaleState = nil
	m.parseAndQueueTable(reqCtx, resp, false)
	m.saveCommunityPortalStaleIf(reqCtx, portal, staleAgain, &generation)
	return true
}

func (m *MetaClient) handleCommunitySyncTables(ctx context.Context, tbl *table.LSTable) {
	if !m.LoginMeta.Platform.IsMessenger() {
		return
	}
	stale := make(map[int64]bool)
	hasSelective := len(tbl.LSUpdateSelectiveSyncStateV2) > 0 || len(tbl.LSUpdateSelectiveSyncState) > 0 ||
		len(tbl.LSUpdateCommunityThreadStaleState) > 0 || len(tbl.LSUpdateThreadActivityStatus) > 0
	m.communitySyncLock.Lock()
	for _, t := range tbl.LSDeleteThenInsertThread {
		if isSelectiveSyncThread(t.ThreadType) {
			hasSelective = true
		}
	}
	for _, t := range tbl.LSUpdateOrInsertThread {
		if isSelectiveSyncThread(t.ThreadType) {
			hasSelective = true
		}
	}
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
	if hasSelective {
		m.markHasSelectiveSyncPortals()
	}
	for _, upd := range tbl.LSUpdateCommunityThreadStaleState {
		stale[upd.ThreadKey] = upd.IsStale
	}
	for threadKey, isStale := range stale {
		m.setCommunityPortalStale(ctx, threadKey, isStale)
	}
	if len(tbl.LSMarkJoinedCommunityThreadsStale) > 0 {
		m.markAllCommunityPortalsStale(ctx)
	}
	if len(tbl.LSUpdateThreadActivityStatus) > 0 && m.LoginMeta.Platform.IsMessengerWeb() {
		m.communityActivity.mu.Lock()
		loopCtx := m.communityActivity.loopCtx
		m.communityActivity.mu.Unlock()
		if loopCtx != nil && loopCtx.Err() == nil {
			statuses := tbl.LSUpdateThreadActivityStatus
			go m.handleThreadActivityStatuses(loopCtx, statuses)
		}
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
