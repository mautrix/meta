package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exmaps"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

var (
	_ bridgev2.IdentifierResolvingNetworkAPI = (*MetaClient)(nil)
	_ bridgev2.UserSearchingNetworkAPI       = (*MetaClient)(nil)
	_ bridgev2.GroupCreatingNetworkAPI       = (*MetaClient)(nil)
	_ bridgev2.IdentifierValidatingNetwork   = (*MetaConnector)(nil)
)

func (m *MetaConnector) ValidateUserID(id networkid.UserID) bool {
	parsed := metaid.ParseUserID(id)
	return parsed > 0
}

func (m *MetaClient) ResolveIdentifier(ctx context.Context, identifier string, createChat bool) (*bridgev2.ResolveIdentifierResponse, error) {
	if m.LoginMeta.Cookies == nil {
		return nil, bridgev2.ErrNotLoggedIn
	} else if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
		return nil, ErrNotConnected
	}
	log := zerolog.Ctx(ctx)

	id, err := metaid.ParseIDFromString(identifier)
	if err != nil {
		return nil, fmt.Errorf("failed to parse identifier: %w", err)
	}

	var chat *bridgev2.CreateChatResponse
	if createChat {
		tableType := table.ENCRYPTED_OVER_WA_ONE_TO_ONE
		resp, err := m.Client.ExecuteTasks(ctx, &socket.CreateThreadTask{
			ThreadFBID:                id,
			ForceUpsert:               0,
			UseOpenMessengerTransport: 0,
			SyncGroup:                 1,
			MetadataOnly:              0,
			PreviewOnly:               0,
		})
		log.Debug().Any("response_data", resp).Err(err).Msg("Create chat response")
		_, err = m.CreateWhatsAppDM(ctx, id, time.Now())
		if err != nil {
			log.Warn().Err(err).Msg("Failed to create WhatsApp DM")
		}
		chat = &bridgev2.CreateChatResponse{
			PortalKey:  m.makeFBPortalKey(id, tableType),
			PortalInfo: m.makeMinimalChatInfo(id, tableType, 0),
		}
	}
	ghost, _ := m.Main.Bridge.GetGhostByID(ctx, metaid.MakeUserID(id))
	return &bridgev2.ResolveIdentifierResponse{
		UserID: metaid.MakeUserID(id),
		Ghost:  ghost,
		Chat:   chat,
	}, nil
}

func (m *MetaClient) CreateGroup(ctx context.Context, params *bridgev2.GroupCreateParams) (*bridgev2.CreateChatResponse, error) {
	threadID := methods.GenerateEpochID()
	otid := methods.GenerateEpochID()
	participants := make([]int64, len(params.Participants))
	for i, pcp := range params.Participants {
		participants[i] = metaid.ParseUserID(pcp)
	}
	resp, err := m.Client.ExecuteTasks(ctx, &socket.CreateGroupTask{
		Participants: participants,
		SendPayload: socket.CreateGroupPayload{
			ThreadID: threadID,
			OTID:     strconv.FormatInt(otid, 10),
			Source:   0,
			SendType: 8,
		},
	})
	if err != nil {
		return nil, wrapMetaRespError(err)
	} else if len(resp.LSIssueNewError) > 0 {
		zerolog.Ctx(ctx).Warn().Any("data", resp).Msg("Server rejected group creation")
		issueErr := resp.LSIssueNewError[0]
		msg := issueErr.ErrorMessage
		if msg == "" {
			msg = issueErr.ErrorTitle
		}
		if msg == "" {
			msg = "unknown error creating group"
		}
		return nil, bridgev2.RespError(mautrix.MForbidden.WithMessage(msg))
	} else if len(resp.LSReplaceOptimisticThread) == 0 {
		zerolog.Ctx(ctx).Debug().Any("data", resp).Msg("Unexpected create group response")
		return nil, fmt.Errorf("no optimistic replace thread in response")
	}
	repl := resp.LSReplaceOptimisticThread[0]
	if repl.ThreadKey1 != threadID {
		zerolog.Ctx(ctx).Debug().Any("data", resp).Msg("Unexpected create group response")
		return nil, fmt.Errorf("unexpected thread key in response: %d != %d", repl.ThreadKey1, threadID)
	}
	realThreadID := repl.ThreadKey2
	zerolog.Ctx(ctx).Debug().
		Int64("thread_id", realThreadID).
		Int64("req_thread_id", repl.ThreadKey1).
		Msg("Created group")
	portal, err := m.Main.Bridge.GetPortalByKey(ctx, m.makeFBPortalKey(realThreadID, table.GROUP_THREAD))
	if err != nil {
		return nil, fmt.Errorf("failed to get portal: %w", err)
	}
	var portalInfo *bridgev2.ChatInfo
	if params.RoomID != "" {
		err = portal.UpdateMatrixRoomID(ctx, params.RoomID, bridgev2.UpdateMatrixRoomIDParams{
			OverwriteOldPortal: true,
			TombstoneOldRoom:   true,
			DeleteOldRoom:      true,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to update room ID after creating group: %w", err)
		}
	} else {
		err = portal.RoomCreated.WaitTimeoutCtx(ctx, 5*time.Second)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("New group chat portal wasn't created automatically")
			portalInfo = m.makeMinimalChatInfo(realThreadID, table.GROUP_THREAD, 0)
			portalInfo.Members = &bridgev2.ChatMemberList{
				ExcludeChangesFromTimeline: true,
				MemberMap:                  bridgev2.ChatMemberMap{},
			}
			for _, pcp := range participants {
				portalInfo.Members.MemberMap.Set(bridgev2.ChatMember{
					EventSender: m.makeEventSender(pcp),
				})
			}
			portalInfo.Members.MemberMap.Set(bridgev2.ChatMember{
				EventSender: m.selfEventSender(),
			})
		}
	}
	return &bridgev2.CreateChatResponse{
		PortalKey:  portal.PortalKey,
		Portal:     portal,
		PortalInfo: portalInfo,
	}, nil
}

func (m *MetaClient) CreateWhatsAppDM(ctx context.Context, threadID int64, bumpTS time.Time) (fbThreadKey int64, err error) {
	log := zerolog.Ctx(ctx)
	resp, err := m.Client.ExecuteTasks(ctx, &socket.CreateWhatsAppThreadTask{
		WAJID:            threadID,
		OfflineThreadKey: methods.GenerateEpochID(),
		ThreadType:       table.ENCRYPTED_OVER_WA_ONE_TO_ONE,
		FolderType:       table.INBOX,
		BumpTimestampMS:  bumpTS.UnixMilli(),
		TAMThreadSubtype: 0,
	})
	if err != nil {
		return 0, err
	}
	log.Trace().Any("create_resp", resp).Msg("Create WhatsApp thread response")
	if len(resp.LSIssueNewTask) > 0 {
		tasks := make([]socket.Task, len(resp.LSIssueNewTask))
		for i, task := range resp.LSIssueNewTask {
			log.Trace().Any("task", task).Msg("Create WhatsApp thread response task")
			if task.GetLabel() == socket.TaskLabels["CreateThreadTask"] {
				var createThread struct {
					ThreadFBID int64 `json:"thread_fbid"`
				}
				if json.Unmarshal([]byte(task.TaskValue), &createThread) == nil {
					fbThreadKey = createThread.ThreadFBID
				}
			}
			tasks[i] = task
		}
		resp, err = m.Client.ExecuteTasks(ctx, tasks...)
		if err != nil {
			return fbThreadKey, fmt.Errorf("failed to run WhatsApp thread create subtasks: %w", err)
		} else {
			log.Trace().Any("create_resp", resp).Msg("Create thread response")
		}
	}
	return fbThreadKey, nil
}

func (m *MetaClient) SearchUsers(ctx context.Context, search string) ([]*bridgev2.ResolveIdentifierResponse, error) {
	if m.LoginMeta.Cookies == nil {
		return nil, bridgev2.ErrNotLoggedIn
	} else if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
		return nil, ErrNotConnected
	}
	log := zerolog.Ctx(ctx)

	task := &socket.SearchUserTask{
		Query: search,
		SupportedTypes: []table.SearchType{
			table.SearchTypeContact, table.SearchTypeGroup, table.SearchTypePage, table.SearchTypeNonContact,
			table.SearchTypeIGContactFollowing, table.SearchTypeIGContactNonFollowing,
			table.SearchTypeIGNonContactFollowing, table.SearchTypeIGNonContactNonFollowing,
			table.SearchTypeCommunityMessagingThread,
		},
		SurfaceType: 5,
		Secondary:   false,
	}
	taskCopy := *task
	taskCopy.Secondary = true
	secondaryTask := &taskCopy

	go func() {
		time.Sleep(10 * time.Millisecond)
		resp, err := m.Client.ExecuteTasks(ctx, secondaryTask)
		log.Trace().Any("response_data", resp).Err(err).Msg("Resolve identifier secondary response")
		// The secondary response doesn't seem to have anything important, so just ignore it
	}()

	resp, err := m.Client.ExecuteTasks(ctx, task)
	log.Trace().Any("response_data", resp).Err(err).Msg("Resolve identifier primary response")
	if err != nil {
		return nil, wrapMetaRespError(fmt.Errorf("failed to search for user: %w", err))
	}

	users := make([]*bridgev2.ResolveIdentifierResponse, 0)
	seen := make(exmaps.Set[networkid.UserID])

	for _, result := range resp.LSInsertSearchResult {
		canMessage := result.CanViewerMessage || (result.OtherUserId != 0 && result.BlockedByViewerStatus == 0)
		if result.ThreadType.IsOneToOne() && canMessage && result.GetFBID() != 0 {
			userID := metaid.MakeUserID(result.GetFBID())
			if !seen.Add(userID) {
				continue
			}
			ghost, _ := m.Main.Bridge.GetGhostByID(ctx, userID)
			users = append(users, &bridgev2.ResolveIdentifierResponse{
				UserID:   userID,
				Ghost:    ghost,
				UserInfo: m.wrapUserInfo(result),
			})
		}
	}

	return users, nil
}
