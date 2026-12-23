package connector

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.mau.fi/util/ptr"
	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

func (m *MetaClient) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	meta := portal.Metadata.(*metaid.PortalMetadata)
	if !meta.ThreadType.IsWhatsApp() {
		return nil, fmt.Errorf("getting chat info for non-whatsapp threads is not supported")
	}
	jid := meta.JID(portal.ID)
	switch jid.Server {
	case types.GroupServer:
		if m.E2EEClient == nil {
			return nil, ErrNotConnected
		}
		groupInfo, err := m.E2EEClient.GetGroupInfo(ctx, jid)
		if err != nil {
			log.Err(err).Msg("Failed to fetch WhatsApp group info")
			return nil, nil
		}
		return m.wrapWAGroupInfo(groupInfo), nil
	case types.MessengerServer, types.DefaultUserServer:
		return m.makeWADirectChatInfo(ctx, jid), nil
	default:
		return nil, fmt.Errorf("unknown WhatsApp server %s", jid.Server)
	}
}

const (
	powerDefault    = 0
	powerAdmin      = 50
	powerSuperAdmin = 75

	powerGroupDefault    = 0
	powerGroupModerator  = 50
	powerGroupAdmin      = 75
	powerGroupSuperAdmin = 95

	contactAuthorityAuthoritative = 80
	contactTypePage               = 2
	contactCapMessageAndReply     = 1<<0 | 1<<1
)

var dmReadOnlyAllowedEvents = []event.Type{
	event.EventEncrypted,
	event.EventReaction,
	event.EventRedaction,
	event.BeeperDeleteChat,
	event.BeeperBlockUser,
}

func contactDMReadOnly(contact *table.LSDeleteThenInsertContact) (readOnly, known bool) {
	if contact == nil ||
		contact.AuthorityLevel < contactAuthorityAuthoritative ||
		contact.ContactType == contactTypePage ||
		contact.BlockedByViewerStatus != 0 ||
		contact.BlockedSinceTimestampMs != 0 ||
		contact.RestrictionType == int64(table.RestrictionTypeEncryptedThread) {
		return false, false
	}
	return contact.Capabilities&contactCapMessageAndReply != contactCapMessageAndReply, true
}

func collectContactDMReadOnly(contacts []*table.LSDeleteThenInsertContact) map[int64]bool {
	dmReadOnly := make(map[int64]bool)
	for _, contact := range contacts {
		if contact == nil || contact.AuthorityLevel < contactAuthorityAuthoritative {
			continue
		}
		if readOnly, known := contactDMReadOnly(contact); known {
			dmReadOnly[contact.GetFBID()] = readOnly
		} else {
			delete(dmReadOnly, contact.GetFBID())
		}
	}
	return dmReadOnly
}

func latestAuthoritativeContact(contacts []*table.LSDeleteThenInsertContact, contactID int64) *table.LSDeleteThenInsertContact {
	var latest *table.LSDeleteThenInsertContact
	for _, contact := range contacts {
		if contact != nil && contact.Id == contactID && contact.AuthorityLevel >= contactAuthorityAuthoritative {
			latest = contact
		}
	}
	return latest
}

func (m *MetaClient) dmReadOnlyForThread(threadKey int64, threadType table.ThreadType, folderName, cannotReplyReason string, userBlocked bool, dmReadOnly map[int64]bool) *bool {
	switch folderName {
	case folderBlocked, folderE2EECutover, folderE2EECutoverArchived, folderE2EECutoverPending, folderE2EECutoverOther:
		return nil
	}
	if !m.LoginMeta.Platform.IsMessenger() ||
		!threadType.IsOneToOne() ||
		threadType.IsWhatsApp() ||
		metaid.MakeUserLoginID(threadKey) == m.UserLogin.ID ||
		cannotReplyReason == "broadcast_chat_read_only" ||
		cannotReplyReason == "blocked" ||
		userBlocked {
		return nil
	}
	readOnly, ok := dmReadOnly[threadKey]
	if !ok {
		return nil
	}
	return ptr.Ptr(readOnly)
}

func (m *MetaClient) applyDMReadOnlyPowerLevels(members *bridgev2.ChatMemberList, otherUserID networkid.UserID, readOnly bool) {
	if members == nil || otherUserID == "" {
		return
	}
	ghostMXID := m.Main.Bridge.Matrix.FormatGhostMXID(otherUserID)
	if members.PowerLevels == nil {
		members.PowerLevels = &bridgev2.PowerLevelOverrides{}
	}
	if readOnly {
		members.PowerLevels.EventsDefault = ptr.Ptr(powerAdmin)
		for _, evtType := range dmReadOnlyAllowedEvents {
			members.PowerLevels.SetEvent(evtType, powerDefault)
		}
		members.PowerLevels.SetExtraUser(ghostMXID, powerAdmin)
		return
	}
	botMXID := m.Main.Bridge.Bot.GetMXID()
	members.PowerLevels.AddCustom(func(content *event.PowerLevelsEventContent) bool {
		if content.EventsDefault != powerAdmin || content.GetUserLevel(ghostMXID) != powerAdmin {
			return false
		}
		if botMXID != "" && content.GetUserLevel(botMXID) < powerAdmin {
			return false
		}
		content.EventsDefault = powerDefault
		content.SetUserLevel(ghostMXID, powerDefault)
		for _, evtType := range dmReadOnlyAllowedEvents {
			content.SetEventLevel(evtType, powerDefault)
		}
		return true
	})
}

func (m *MetaClient) applyDMReadOnlyToPortalChatInfo(portal *bridgev2.Portal, info *bridgev2.ChatInfo, readOnly *bool) *bridgev2.ChatInfo {
	if readOnly == nil || info == nil || info.Members == nil || info.Members.OtherUserID == "" {
		return info
	}
	userBlocked := false
	if portal != nil && portal.Portal != nil {
		if meta, ok := portal.Metadata.(*metaid.PortalMetadata); ok && meta != nil && meta.ThreadType.IsWhatsApp() {
			return info
		}
		userBlocked = portal.UserBlocked
	}
	if info.UserBlocked != nil {
		userBlocked = *info.UserBlocked
	}
	if userBlocked {
		return info
	}
	clonedInfo := *info
	clonedMembers := *info.Members
	if info.Members.PowerLevels != nil {
		clonedPL := *info.Members.PowerLevels
		clonedPL.Events = maps.Clone(info.Members.PowerLevels.Events)
		clonedPL.ExtraUsers = maps.Clone(info.Members.PowerLevels.ExtraUsers)
		clonedMembers.PowerLevels = &clonedPL
	}
	m.applyDMReadOnlyPowerLevels(&clonedMembers, clonedMembers.OtherUserID, *readOnly)
	clonedInfo.Members = &clonedMembers
	return &clonedInfo
}

type dmReadOnlyChangeEvent struct {
	simplevent.EventMeta
	otherUserID networkid.UserID
	contact     *table.LSDeleteThenInsertContact
	readOnly    bool
	m           *MetaClient
}

var _ bridgev2.RemoteChatInfoChange = (*dmReadOnlyChangeEvent)(nil)

func (evt *dmReadOnlyChangeEvent) GetChatInfoChange(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfoChange, error) {
	if portal == nil || portal.Portal == nil || portal.MXID == "" || portal.RoomType != database.RoomTypeDM || portal.UserBlocked {
		return nil, nil
	}
	meta, ok := portal.Metadata.(*metaid.PortalMetadata)
	if !ok || meta == nil || !meta.ThreadType.IsOneToOne() || meta.ThreadType.IsWhatsApp() {
		return nil, nil
	}
	if evt.contact != nil && evt.contact.GetName() != "" {
		evt.m.syncGhost(ctx, evt.contact)
	}
	members := &bridgev2.ChatMemberList{
		OtherUserID: evt.otherUserID,
	}
	evt.m.applyDMReadOnlyPowerLevels(members, evt.otherUserID, evt.readOnly)
	return &bridgev2.ChatInfoChange{MemberChanges: members}, nil
}

func (m *MetaClient) makeDMReadOnlyChangeEvent(
	portalKey networkid.PortalKey,
	contactID int64,
	contact *table.LSDeleteThenInsertContact,
	readOnly bool,
	changeType string,
) *dmReadOnlyChangeEvent {
	return &dmReadOnlyChangeEvent{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventChatInfoChange,
			PortalKey: portalKey,
			LogContext: func(c zerolog.Context) zerolog.Context {
				return c.Int64("thread_id", contactID).Str("change_type", changeType)
			},
		},
		otherUserID: metaid.MakeUserID(contactID),
		contact:     contact,
		readOnly:    readOnly,
		m:           m,
	}
}

func (m *MetaClient) wrapWAGroupInfo(chatInfo *types.GroupInfo) *bridgev2.ChatInfo {
	var disappear database.DisappearingSetting
	if chatInfo.IsEphemeral {
		disappear.Type = event.DisappearingTypeAfterSend
		disappear.Timer = time.Duration(chatInfo.DisappearingTimer) * time.Second
	}
	// TODO avatar
	var avatar *bridgev2.Avatar
	ml := &bridgev2.ChatMemberList{
		IsFull:           true,
		TotalMemberCount: len(chatInfo.Participants),
		MemberMap:        make(map[networkid.UserID]bridgev2.ChatMember, len(chatInfo.Participants)),
		PowerLevels: &bridgev2.PowerLevelOverrides{
			Events: map[event.Type]int{
				event.StateRoomName:   powerDefault,
				event.StateRoomAvatar: powerDefault,
				event.StateTopic:      powerDefault,
				event.EventReaction:   powerDefault,
				event.EventRedaction:  powerDefault,

				event.StateBeeperDisappearingTimer: powerDefault,
			},
			EventsDefault: ptr.Ptr(powerDefault),
			StateDefault:  ptr.Ptr(powerAdmin),
		},
	}
	if chatInfo.IsLocked {
		ml.PowerLevels.Events[event.StateRoomName] = powerAdmin
		ml.PowerLevels.Events[event.StateRoomAvatar] = powerAdmin
		ml.PowerLevels.Events[event.StateTopic] = powerAdmin
		ml.PowerLevels.Events[event.StateBeeperDisappearingTimer] = powerAdmin
	}
	if chatInfo.IsAnnounce {
		ml.PowerLevels.EventsDefault = ptr.Ptr(powerAdmin)
	}
	for _, member := range chatInfo.Participants {
		pl := powerDefault
		if member.IsAdmin {
			pl = powerAdmin
		}
		if member.IsSuperAdmin {
			pl = powerSuperAdmin
		}
		evtSender := m.makeWAEventSender(member.JID)
		ml.MemberMap[evtSender.Sender] = bridgev2.ChatMember{
			EventSender: evtSender,
			Membership:  event.MembershipJoin,
			PowerLevel:  &pl,
		}
	}
	return &bridgev2.ChatInfo{
		Name:         ptr.Ptr(chatInfo.Name),
		Topic:        ptr.Ptr(chatInfo.Topic),
		Avatar:       avatar,
		Members:      ml,
		Type:         ptr.Ptr(database.RoomTypeDefault),
		Disappear:    &disappear,
		CanBackfill:  m.canBackfillEncrypted(),
		ExtraUpdates: updateServerAndThreadType(chatInfo.JID, table.ENCRYPTED_OVER_WA_GROUP),
	}
}

func updateServerAndThreadType(jid types.JID, threadType table.ThreadType) func(context.Context, *bridgev2.Portal) bool {
	return func(ctx context.Context, portal *bridgev2.Portal) (changed bool) {
		meta := portal.Metadata.(*metaid.PortalMetadata)
		if meta.WhatsAppServer != jid.Server {
			meta.WhatsAppServer = jid.Server
			changed = true
		}
		if meta.ThreadType != threadType {
			meta.ThreadType = threadType
			changed = true
		}
		return
	}
}

func (m *MetaClient) makeMinimalChatInfo(threadID int64, threadType table.ThreadType, parentThreadKey int64) *bridgev2.ChatInfo {
	selfEvtSender := m.selfEventSender()
	members := &bridgev2.ChatMemberList{
		MemberMap: map[networkid.UserID]bridgev2.ChatMember{selfEvtSender.Sender: {
			EventSender: selfEvtSender,
			Membership:  event.MembershipJoin,
		}},
	}

	if m.LoginMeta.Platform.IsMessenger() && threadType == table.GROUP_THREAD {
		members.PowerLevels = &bridgev2.PowerLevelOverrides{Events: map[event.Type]int{
			event.EventUnstablePollResponse: powerDefault,
			event.StatePowerLevels:          powerGroupAdmin,
		}}
	}
	if threadType == table.ENCRYPTED_OVER_WA_ONE_TO_ONE {
		members.PowerLevels = &bridgev2.PowerLevelOverrides{Events: map[event.Type]int{
			event.StateBeeperDisappearingTimer: powerDefault,
		}}
	}

	roomType := database.RoomTypeDefault
	if threadType == table.FOLDER {
		roomType = database.RoomTypeSpace
	} else if threadType.IsOneToOne() {
		roomType = database.RoomTypeDM
		members.OtherUserID = metaid.MakeUserID(threadID)
		members.IsFull = true
		if metaid.MakeUserLoginID(threadID) != m.UserLogin.ID {
			members.MemberMap[members.OtherUserID] = bridgev2.ChatMember{
				EventSender: m.makeEventSender(threadID),
				Membership:  event.MembershipJoin,
			}
		} else {
			members.MemberMap = makeNoteToSelfMembers(members.OtherUserID, nil)
		}
	}
	var parentIDPtr *networkid.PortalID
	// TODO allow for non-marketplace threads?
	if parentThreadKey != -1 && parentThreadKey != 0 && threadType == table.MARKETPLACE && m.Main.Config.MarketplaceSpace {
		parentIDPtr = ptr.Ptr(metaid.MakeFBPortalID(parentThreadKey))
	}
	return &bridgev2.ChatInfo{
		Members:     members,
		Type:        &roomType,
		CanBackfill: !threadType.IsWhatsApp() || m.canBackfillEncrypted(),
		ParentID:    parentIDPtr,
		ExtraUpdates: func(ctx context.Context, portal *bridgev2.Portal) (changed bool) {
			meta := portal.Metadata.(*metaid.PortalMetadata)
			if threadType == table.GROUP_THREAD && meta.ThreadType >= 5 {
				// Don't trust changing more specific group types into the generic type
				return
			}
			if meta.ThreadType != threadType && !meta.ThreadType.IsWhatsApp() {
				meta.ThreadType = threadType
				changed = true
			}
			return
		},
	}
}

func (m *MetaClient) wrapFolderInfo(folder *table.LSUpsertFolder) *bridgev2.ChatInfo {
	chatInfo := m.makeMinimalChatInfo(folder.ThreadKey, table.FOLDER, -1)
	chatInfo.Name = &folder.ThreadName
	chatInfo.Avatar = wrapAvatar(folder.ThreadPictureURL)
	return chatInfo
}

func makeNoteToSelfMembers(otherUserID networkid.UserID, info *bridgev2.UserInfo) map[networkid.UserID]bridgev2.ChatMember {
	// For note to self chats, force the user's ghost to be present by having two members
	// where one only has FromMe and the other only has Sender.
	return map[networkid.UserID]bridgev2.ChatMember{
		"":          {EventSender: bridgev2.EventSender{IsFromMe: true}},
		otherUserID: {EventSender: bridgev2.EventSender{Sender: otherUserID}, UserInfo: info},
	}
}

func (m *MetaClient) makeWADirectChatInfo(ctx context.Context, recipient types.JID) *bridgev2.ChatInfo {
	members := &bridgev2.ChatMemberList{
		OtherUserID: metaid.MakeWAUserID(recipient),
		IsFull:      true,
		PowerLevels: &bridgev2.PowerLevelOverrides{
			Events: map[event.Type]int{
				event.StateRoomName:                0,
				event.StateRoomAvatar:              0,
				event.StateTopic:                   0,
				event.StateBeeperDisappearingTimer: 0,
			},
		},
	}

	if networkid.UserLoginID(recipient.User) != m.UserLogin.ID {
		selfEvtSender := m.selfEventSender()
		members.MemberMap = map[networkid.UserID]bridgev2.ChatMember{
			selfEvtSender.Sender: {EventSender: selfEvtSender},
			members.OtherUserID:  {EventSender: m.makeWAEventSender(recipient)},
		}
	} else {
		members.MemberMap = makeNoteToSelfMembers(members.OtherUserID, nil)
	}
	info := &bridgev2.ChatInfo{
		Members:      members,
		Type:         ptr.Ptr(database.RoomTypeDM),
		ExtraUpdates: updateServerAndThreadType(recipient, table.ENCRYPTED_OVER_WA_ONE_TO_ONE),
		CanBackfill:  m.canBackfillEncrypted(),
	}
	fbThreadKey, messageRequest, err := m.Main.DB.GetHybridThreadInfoByJID(ctx, m.UserLogin.ID, int64(recipient.UserInt()))
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to restore hybrid thread info")
	} else if fbThreadKey != 0 {
		info.MessageRequest = ptr.Ptr(messageRequest)
		info.ExtraUpdates = bridgev2.MergeExtraUpdaters(info.ExtraUpdates, setFBThreadKey(fbThreadKey))
	}
	return info
}

func (m *MetaClient) wrapChatInfo(tbl table.ThreadInfo) *bridgev2.ChatInfo {
	chatInfo := m.makeMinimalChatInfo(tbl.GetThreadKey(), tbl.GetThreadType(), tbl.GetParentThreadKey())
	if *chatInfo.Type != database.RoomTypeDM {
		if tbl.GetThreadName() != "" {
			chatInfo.Name = ptr.Ptr(tbl.GetThreadName())
		}
		if tbl.GetThreadPictureUrl() != "" {
			chatInfo.Avatar = wrapAvatar(tbl.GetThreadPictureUrl())
		}
	}
	if chatInfo.UserLocal == nil {
		chatInfo.UserLocal = &bridgev2.UserLocalPortalInfo{}
	}
	chatInfo.MessageRequest = ptr.Ptr(tbl.GetFolderName() == folderPending)
	if *chatInfo.Type == database.RoomTypeDM && tbl.GetFolderName() == folderBlocked {
		chatInfo.UserBlocked = ptr.Ptr(true)
	}
	if tbl.GetFolderName() == folderE2EECutover {
		chatInfo.ExtraUpdates = bridgev2.MergeExtraUpdaters(chatInfo.ExtraUpdates, markPortalAsEncrypted)
		if m.LoginMeta.Platform.IsMessenger() && *chatInfo.Type == database.RoomTypeDM && chatInfo.Members.OtherUserID != "" {
			m.applyDMReadOnlyPowerLevels(chatInfo.Members, chatInfo.Members.OtherUserID, false)
		}
	}
	if tbl.GetCannotReplyReason() == "broadcast_chat_read_only" {
		chatInfo.Members.PowerLevels = &bridgev2.PowerLevelOverrides{
			EventsDefault: ptr.Ptr(powerAdmin),
			Events: map[event.Type]int{
				event.EventEncrypted:            powerDefault,
				event.EventReaction:             powerDefault,
				event.EventRedaction:            powerDefault,
				event.EventUnstablePollResponse: powerDefault,
				event.BeeperDeleteChat:          powerDefault,
			},
		}
	}
	dtit, ok := tbl.(*table.LSDeleteThenInsertThread)
	if ok {
		chatInfo.Members.TotalMemberCount = int(dtit.MemberCount)
		if dtit.MuteExpireTimeMs < 0 {
			chatInfo.UserLocal.MutedUntil = ptr.Ptr(event.MutedForever)
		} else if dtit.MuteExpireTimeMs > 0 {
			chatInfo.UserLocal.MutedUntil = ptr.Ptr(time.UnixMilli(dtit.MuteExpireTimeMs))
		}
	}
	return chatInfo
}

func (m *MetaClient) wrapChatMember(tbl *table.LSAddParticipantIdToGroupThread) bridgev2.ChatMember {
	var power int
	if tbl.IsSuperAdmin {
		power = powerGroupSuperAdmin
	} else if tbl.IsAdmin {
		power = powerGroupAdmin
	} else if tbl.IsModerator {
		power = powerGroupModerator
	}
	return bridgev2.ChatMember{
		EventSender: m.makeEventSender(tbl.ContactId),
		Nickname:    &tbl.Nickname,
		Membership:  event.MembershipJoin,
		PowerLevel:  &power,
	}
}

func (m *MetaClient) wrapChatInfoChange(
	threadKey, participantID, senderID int64,
	threadType table.ThreadType,
	change *bridgev2.ChatInfoChange,
	changeType string,
) *simplevent.ChatInfoChange {
	evt := &simplevent.ChatInfoChange{
		EventMeta: simplevent.EventMeta{
			Type: bridgev2.RemoteEventChatInfoChange,
			LogContext: func(c zerolog.Context) zerolog.Context {
				if participantID != 0 {
					c = c.Int64("participant_id", participantID)
				}
				return c.Int64("thread_id", threadKey).Str("change_type", changeType)
			},
			PortalKey:         m.makeFBPortalKey(threadKey, threadType),
			UncertainReceiver: threadType == table.UNKNOWN_THREAD_TYPE,
		},
		ChatInfoChange: change,
	}
	if senderID != 0 {
		evt.Sender = m.makeEventSender(senderID)
	}
	return evt
}
