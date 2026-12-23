package table

type MinimalThreadInfo interface {
	GetThreadKey() int64
	GetThreadType() ThreadType
}

type ThreadInfo interface {
	MinimalThreadInfo
	GetThreadName() string
	GetLastReadWatermarkTimestampMs() int64
	GetThreadDescription() string
	GetThreadPictureUrl() string
	GetFolderName() string
	GetParentThreadKey() int64
	GetCannotReplyReason() string
}

type LSTruncateMetadataThreads struct{}

type LSUpsertInboxThreadsRange struct {
	SyncGroup                  int64 `index:"0" json:",omitempty"`
	MinLastActivityTimestampMs int64 `index:"1" json:",omitempty"`
	HasMoreBefore              bool  `index:"2" json:",omitempty"`
	IsLoadingBefore            bool  `index:"3" json:",omitempty"`
	MinThreadKey               int64 `index:"4" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadsRangesV2 struct {
	FolderName                 string `index:"0" json:",omitempty"`
	ParentThreadKey            int64  `index:"1" json:",omitempty"` /* not sure */
	MinLastActivityTimestampMs int64  `index:"2" json:",omitempty"`
	MinThreadKey               int64  `index:"3" json:",omitempty"`
	IsLoadingBefore            int64  `index:"4" json:",omitempty"` /* not sure */

	Unrecognized map[int]any `json:",omitempty"`
}

type LSDeleteThenInsertThread struct {
	LastActivityTimestampMs               int64      `index:"0" dsindex:"0" json:",omitempty"`
	LastReadWatermarkTimestampMs          int64      `index:"1" dsindex:"1" json:",omitempty"`
	Snippet                               string     `index:"2" dsindex:"2" json:",omitempty"`
	ThreadName                            string     `index:"3" dsindex:"3" json:",omitempty"`
	ThreadPictureUrl                      string     `index:"4" dsindex:"4" json:",omitempty"`
	NeedsAdminApprovalForNewParticipant   bool       `index:"5" dsindex:"5" json:",omitempty"`
	AuthorityLevel                        int64      `index:"6" dsindex:"6" json:",omitempty"`
	ThreadKey                             int64      `index:"7" dsindex:"7" json:",omitempty"`
	MailboxType                           int64      `index:"8" dsindex:"8" json:",omitempty"`
	ThreadType                            ThreadType `index:"9" dsindex:"9" json:",omitempty"`
	FolderName                            string     `index:"10" dsindex:"10" json:",omitempty"`
	ThreadPictureUrlFallback              string     `index:"11" dsindex:"11" json:",omitempty"`
	ThreadPictureUrlExpirationTimestampMs int64      `index:"12" dsindex:"12" json:",omitempty"`
	RemoveWatermarkTimestampMs            int64      `index:"13" dsindex:"13" json:",omitempty"`
	MuteExpireTimeMs                      int64      `index:"14" dsindex:"15" json:",omitempty"`
	MuteCallsExpireTimeMs                 int64      `index:"15" dsindex:"17" json:",omitempty"`
	GroupNotificationSettings             int64      `index:"16" dsindex:"20" json:",omitempty"`
	IsAdminSnippet                        bool       `index:"17" dsindex:"21" json:",omitempty"`
	SnippetSenderContactId                int64      `index:"18" dsindex:"22" json:",omitempty"`
	SnippetStringHash                     int64      `index:"21" dsindex:"26" json:",omitempty"`
	SnippetStringArgument1                int64      `index:"22" dsindex:"27" json:",omitempty"`
	SnippetAttribution                    int64      `index:"23" dsindex:"28" json:",omitempty"`
	SnippetAttributionStringHash          int64      `index:"24" dsindex:"29" json:",omitempty"`
	DisappearingSettingTtl                int64      `index:"25" dsindex:"30" json:",omitempty"`
	DisappearingSettingUpdatedTs          int64      `index:"26" dsindex:"31" json:",omitempty"`
	DisappearingSettingUpdatedBy          int64      `index:"27" dsindex:"32" json:",omitempty"`
	OngoingCallState                      int64      `index:"29" dsindex:"35" json:",omitempty"`
	CannotReplyReason                     string     `index:"30" dsindex:"36" json:",omitempty"`
	CustomEmoji                           string     `index:"31" dsindex:"37" json:",omitempty"`
	CustomEmojiImageUrl                   string     `index:"32" dsindex:"38" json:",omitempty"`
	OutgoingBubbleColor                   int64      `index:"33" dsindex:"45" json:",omitempty"`
	ThemeFbid                             int64      `index:"34" dsindex:"46" json:",omitempty"`
	ParentThreadKey                       int64      `index:"35" dsindex:"48" json:",omitempty"`
	NullstateDescriptionText1             string     `index:"36" dsindex:"49" json:",omitempty"`
	NullstateDescriptionType1             int64      `index:"37" dsindex:"50" json:",omitempty"`
	NullstateDescriptionText2             string     `index:"38" dsindex:"51" json:",omitempty"`
	NullstateDescriptionType2             int64      `index:"39" dsindex:"52" json:",omitempty"`
	NullstateDescriptionText3             string     `index:"40" dsindex:"53" json:",omitempty"`
	NullstateDescriptionType3             int64      `index:"41" dsindex:"54" json:",omitempty"`
	SnippetHasEmoji                       bool       `index:"42" dsindex:"56" json:",omitempty"`
	HasPersistentMenu                     bool       `index:"43" dsindex:"57" json:",omitempty"`
	DisableComposerInput                  bool       `index:"44" dsindex:"58" json:",omitempty"`
	CannotUnsendReason                    int64      `index:"45" dsindex:"59" json:",omitempty"`
	ViewedPluginKey                       int64      `index:"46" dsindex:"60" json:",omitempty"`
	ViewedPluginContext                   int64      `index:"47" dsindex:"61" json:",omitempty"`
	ClientThreadKey                       int64      `index:"48" dsindex:"62" json:",omitempty"`
	Capabilities                          int64      `index:"49" dsindex:"63" json:",omitempty"`
	ShouldRoundThreadPicture              int64      `index:"50" dsindex:"64" json:",omitempty"`
	ProactiveWarningDismissTime           int64      `index:"51" json:",omitempty"`
	IsCustomThreadPicture                 bool       `index:"52" dsindex:"66" json:",omitempty"`
	OtidOfFirstMessage                    int64      `index:"53" dsindex:"67" json:",omitempty"`
	NormalizedSearchTerms                 string     `index:"54" dsindex:"68" json:",omitempty"`
	AdditionalThreadContext               string     `index:"55" dsindex:"69" json:",omitempty"`
	DisappearingThreadKey                 int64      `index:"56" dsindex:"70" json:",omitempty"`
	IsDisappearingMode                    bool       `index:"57" dsindex:"71" json:",omitempty"`
	DisappearingModeInitiator             int64      `index:"58" dsindex:"72" json:",omitempty"`
	UnreadDisappearingMessageCount        int64      `index:"59" dsindex:"73" json:",omitempty"`
	LastMessageCtaId                      int64      `index:"61" dsindex:"75" json:",omitempty"`
	LastMessageCtaType                    string     `index:"62" dsindex:"76" json:",omitempty"`
	ConsistentThreadFbid                  int64      `index:"63" dsindex:"78" json:",omitempty"`
	ThreadDescription                     string     `index:"64" dsindex:"80" json:",omitempty"`
	UnsendLimitMs                         int64      `index:"65" dsindex:"81" json:",omitempty"`
	SyncGroup                             int64      `index:"66" dsindex:"93" json:",omitempty"`
	ThreadInvitesEnabled                  int64      `index:"67" dsindex:"94" json:",omitempty"`
	ThreadInviteLink                      string     `index:"68" dsindex:"95" json:",omitempty"`
	NumUnreadSubthreads                   int64      `index:"69" dsindex:"97" json:",omitempty"`
	SubthreadCount                        int64      `index:"70" dsindex:"98" json:",omitempty"`
	ThreadInvitesEnabledV2                int64      `index:"71" dsindex:"101" json:",omitempty"`
	JoinRequestApprovalSetting            int64      `index:"72" dsindex:"104" json:",omitempty"`
	PendingJoinRequestsCount              int64      `index:"73" dsindex:"106" json:",omitempty"`
	EventStartTimestampMs                 int64      `index:"74" dsindex:"109" json:",omitempty"`
	EventEndTimestampMs                   int64      `index:"75" dsindex:"110" json:",omitempty"`
	TakedownState                         int64      `index:"76" dsindex:"111" json:",omitempty"`
	MemberCount                           int64      `index:"77" dsindex:"112" json:",omitempty"`
	AdmodCount                            int64      `index:"78" dsindex:"114" json:",omitempty"`
	SecondaryParentThreadKey              int64      `index:"79" dsindex:"118" json:",omitempty"`
	IgFolder                              int64      `index:"80" dsindex:"119" json:",omitempty"`
	InviterId                             int64      `index:"81" json:",omitempty"`
	ThreadTags                            int64      `index:"82" dsindex:"121" json:",omitempty"`
	ReadReceiptsDisabledV2                any        `index:"83" dsindex:"125" json:",omitempty"`
	ThreadStatus                          int64      `index:"84" dsindex:"126" json:",omitempty"`
	ThreadSubtype                         int64      `index:"85" dsindex:"136" json:",omitempty"`
	PauseThreadTimestamp                  int64      `index:"86" json:",omitempty"`
	Metadata                              any        `index:"87" dsindex:"138" json:",omitempty"`
	SyncSource                            any        `index:"88" json:",omitempty"`
	UnreadMessageCount                    int64      `index:"89" dsindex:"152" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (lsdt *LSDeleteThenInsertThread) GetThreadKey() int64 {
	return lsdt.ThreadKey
}

func (lsdt *LSDeleteThenInsertThread) GetThreadName() string {
	return lsdt.ThreadName
}

func (lsdt *LSDeleteThenInsertThread) GetThreadPictureUrl() string {
	return lsdt.ThreadPictureUrl
}

func (lsdt *LSDeleteThenInsertThread) GetThreadType() ThreadType {
	return lsdt.ThreadType
}

func (lsdt *LSDeleteThenInsertThread) GetLastReadWatermarkTimestampMs() int64 {
	return lsdt.LastReadWatermarkTimestampMs
}

func (lsdt *LSDeleteThenInsertThread) GetThreadDescription() string {
	return lsdt.ThreadDescription
}

func (lsdt *LSDeleteThenInsertThread) GetFolderName() string {
	return lsdt.FolderName
}

func (lsdt *LSDeleteThenInsertThread) GetParentThreadKey() int64 {
	return lsdt.ParentThreadKey
}

func (lsdt *LSDeleteThenInsertThread) GetCannotReplyReason() string {
	return lsdt.CannotReplyReason
}

type LSAddParticipantIdToGroupThread struct {
	ThreadKey                     int64  `index:"0" dsindex:"0" json:",omitempty"`
	ContactId                     int64  `index:"1" dsindex:"1" json:",omitempty"`
	ReadWatermarkTimestampMs      int64  `index:"2" dsindex:"2" json:",omitempty"`
	ReadActionTimestampMs         int64  `index:"3" dsindex:"3" json:",omitempty"`
	DeliveredWatermarkTimestampMs int64  `index:"4" dsindex:"4" json:",omitempty"`
	Nickname                      string `index:"5" dsindex:"5" json:",omitempty"`
	IsAdmin                       bool   `index:"6" dsindex:"6" json:",omitempty"`
	SubscribeSource               string `index:"7" dsindex:"7" json:",omitempty"`
	AuthorityLevel                int64  `index:"9" dsindex:"9" json:",omitempty"`
	NormalizedSearchTerms         string `index:"10" dsindex:"10" json:",omitempty"`
	GroupParticipantJoinState     int64  `index:"11" dsindex:"11" json:",omitempty"`
	IsModerator                   bool   `index:"12" dsindex:"12" json:",omitempty"`
	IsSuperAdmin                  bool   `index:"13" dsindex:"13" json:",omitempty"`
	ThreadRoles                   int64  `index:"14" dsindex:"14" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSAddParticipantIdToGroupThread) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSWriteThreadCapabilities struct {
	ThreadKey     int64 `index:"0" json:",omitempty"`
	Capabilities  int64 `index:"1" json:",omitempty"`
	Capabilities2 int64 `index:"2" json:",omitempty"`
	Capabilities3 int64 `index:"3" json:",omitempty"`
	Capabilities4 int64 `index:"4" json:",omitempty"`
	Capabilities5 int64 `index:"5" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateReadReceipt struct {
	ReadWatermarkTimestampMs int64 `index:"0" dsindex:"0" json:",omitempty"`
	ThreadKey                int64 `index:"1" dsindex:"1" json:",omitempty"`
	ContactId                int64 `index:"2" dsindex:"2" json:",omitempty"`
	ReadActionTimestampMs    int64 `index:"3" dsindex:"3" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSUpdateReadReceipt) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSThreadsRangesQuery struct {
	ParentThreadKey            int64 `index:"0" json:",omitempty"`
	Unknown1                   bool  `index:"1" json:",omitempty"`
	IsAfter                    bool  `index:"2" json:",omitempty"`
	ReferenceThreadKey         int64 `conditionField:"IsAfter" indexes:"4,3" json:",omitempty"`
	ReferenceActivityTimestamp int64 `conditionField:"IsAfter" indexes:"5,6" json:",omitempty"`
	AdditionalPagesToFetch     int64 `index:"7" json:",omitempty"`
	Unknown8                   bool  `index:"8" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateTypingIndicator struct {
	ThreadKey int64 `index:"0" dsindex:"0" json:",omitempty"`
	SenderId  int64 `index:"1" dsindex:"1" json:",omitempty"`
	IsTyping  bool  `index:"2" dsindex:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSUpdateTypingIndicator) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSMoveThreadToInboxAndUpdateParent struct {
	ThreadKey       int64 `index:"0" json:",omitempty"`
	ParentThreadKey int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadSnippet struct {
	ThreadKey              int64  `index:"0" json:",omitempty"`
	Snippet                string `index:"1" json:",omitempty"`
	IsAdminSnippet         bool   `index:"2" json:",omitempty"`
	SnippetSenderContactId int64  `index:"3" json:",omitempty"`
	SnippetHasEmoji        bool   `index:"4" json:",omitempty"`
	ViewedPluginKey        string `index:"5" json:",omitempty"`
	ViewedPluginContext    string `index:"6" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSVerifyThreadExists struct {
	ThreadKey       int64      `index:"0" dsindex:"0" json:",omitempty"`
	ThreadType      ThreadType `index:"1" dsindex:"1" json:",omitempty"`
	FolderName      string     `index:"2" dsindex:"2" json:",omitempty"`
	ParentThreadKey int64      `index:"3" dsindex:"3" json:",omitempty"`
	AuthorityLevel  int64      `index:"4" dsindex:"4" json:",omitempty"`
	SyncGroup       int64      `index:"5" dsindex:"5" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (lsui *LSVerifyThreadExists) GetThreadKey() int64 {
	return lsui.ThreadKey
}

func (lsui *LSVerifyThreadExists) GetThreadType() ThreadType {
	return lsui.ThreadType
}

func (lsui *LSVerifyThreadExists) GetFolderName() string {
	return lsui.FolderName
}

type LSBumpThread struct {
	LastReadWatermarkTimestampMs int64            `index:"0" json:",omitempty"`
	BumpStatus                   ThreadBumpStatus `index:"1" json:",omitempty"`
	ThreadKey                    int64            `index:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

// Idk which snippet is the correct, there's like 6 (snippet, snippetStringHash, snippetStringArgument1, snippetAttribution, snippetAttributionStringHash)
type LSUpdateThreadSnippetFromLastMessage struct {
	AccountId      int64  `index:"0" json:",omitempty"`
	ThreadKey      int64  `index:"1" json:",omitempty"`
	Snippet1       string `index:"2" json:",omitempty"`
	Snippet2       string `index:"3" json:",omitempty"`
	Snippet3       string `index:"4" json:",omitempty"`
	Snippet4       string `index:"5" json:",omitempty"`
	Snippet5       string `index:"6" json:",omitempty"`
	Snippet6       string `index:"7" json:",omitempty"`
	Snippet7       string `index:"8" json:",omitempty"`
	Snippet8       string `index:"9" json:",omitempty"`
	Snippet9       string `index:"10" json:",omitempty"`
	IsAdminSnippet bool   `index:"11" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadSnippetFromLastMessageV2 struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSDeleteBannersByIds struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateDeliveryReceipt struct {
	DeliveredWatermarkTimestampMs int64 `index:"0" json:",omitempty"`
	ThreadKey                     int64 `index:"1" json:",omitempty"`
	ContactId                     int64 `index:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateOptimisticContextThreadKeys struct {
	ThreadKey1 int64 `index:"0" json:",omitempty"`
	ThreadKey2 int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSReplaceOptimisticThread struct {
	ThreadKey1 int64 `index:"0" dsindex:"0" json:",omitempty"`
	ThreadKey2 int64 `index:"1" dsindex:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSApplyNewGroupThread struct {
	OtidOfFirstMessage           string     `index:"0" json:",omitempty"`
	ThreadKey                    int64      `index:"1" json:",omitempty"`
	ThreadType                   ThreadType `index:"2" json:",omitempty"`
	FolderName                   string     `index:"3" json:",omitempty"`
	ParentThreadKey              int64      `index:"4" json:",omitempty"`
	ThreadPictureUrlFallback     string     `index:"5" json:",omitempty"`
	LastActivityTimestampMs      int64      `index:"6" json:",omitempty"`
	LastReadWatermarkTimestampMs int64      `index:"6" json:",omitempty"`
	NullstateDescriptionText1    string     `index:"8" json:",omitempty"`
	NullstateDescriptionType1    int64      `index:"9" json:",omitempty"`
	NullstateDescriptionText2    string     `index:"10" json:",omitempty"`
	NullstateDescriptionType2    int64      `index:"11" json:",omitempty"`
	CannotUnsendReason           int64      `index:"12" json:",omitempty"`
	Capabilities                 int64      `index:"13" json:",omitempty"`
	InviterId                    int64      `index:"14" json:",omitempty"`
	IgFolder                     int64      `index:"15" json:",omitempty"`
	ThreadSubtype                int64      `index:"16" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSRemoveAllParticipantsForThread struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadInviteLinksInfo struct {
	ThreadKey            int64  `index:"0" json:",omitempty"`
	ThreadInvitesEnabled int64  `index:"1" json:",omitempty"` // 0 or 1
	ThreadInviteLink     string `index:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadParticipantAdminStatus struct {
	ThreadKey int64 `index:"0" dsindex:"0" json:",omitempty"`
	ContactId int64 `index:"1" dsindex:"1" json:",omitempty"`
	IsAdmin   bool  `index:"2" dsindex:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSUpdateThreadParticipantAdminStatus) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSUpdateParticipantSubscribeSourceText struct {
	ThreadKey       int64  `index:"0" json:",omitempty"`
	ContactId       int64  `index:"1" json:",omitempty"`
	SubscribeSource string `index:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSOverwriteAllThreadParticipantsAdminStatus struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	IsAdmin   bool  `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateParticipantCapabilities struct {
	ContactId int64 `index:"0" json:",omitempty"`
	ThreadKey int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSChangeViewerStatus struct {
	ThreadKey         int64  `index:"0" dsindex:"0" json:",omitempty"`
	CannotReplyReason string `index:"1" dsindex:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSSyncUpdateThreadName struct {
	ThreadName  string `index:"0" dsindex:"0" json:",omitempty"`
	ThreadKey   int64  `index:"1" dsindex:"1" json:",omitempty"`
	ThreadName1 string `index:"2" dsindex:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (utn *LSSyncUpdateThreadName) GetThreadKey() int64 {
	return utn.ThreadKey
}

type LSSetThreadImageURL struct {
	ThreadKey                int64  `index:"0" dsindex:"0" json:",omitempty"`
	ImageURL                 string `index:"1" dsindex:"1" json:",omitempty"`
	ImageFallbackURL         string `index:"2" dsindex:"2" json:",omitempty"`
	ImageURLExpiryTimeMS     int64  `index:"3" dsindex:"3" json:",omitempty"`
	IsCustomThreadPicture    bool   `index:"4" json:",omitempty"`
	ShouldRoundThreadPicture bool   `index:"5" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSSetThreadImageURL) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSWriteCTAIdToThreadsTable struct {
	ThreadKey                 int64  `index:"0" json:",omitempty"`
	LastMessageCtaType        string `index:"1" json:",omitempty"`
	LastMessageCtaTimestampMs int64  `index:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSQueryAdditionalGroupThreads struct {
	NumThreads             int64 `index:"0" json:",omitempty"`
	NumMessages            int64 `index:"1" json:",omitempty"`
	AdditionalPagesToFetch int64 `index:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSDeleteThenInsertIgThreadInfo struct {
	ThreadKey  int64  `index:"0" json:",omitempty"`
	IgThreadId string `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSMarkThreadRead struct {
	LastReadWatermarkTimestampMs int64 `index:"0" dsindex:"1" json:",omitempty"`
	ThreadKey                    int64 `index:"1" dsindex:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSMarkThreadRead) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSMarkThreadReadV2 struct {
	ThreadKey                    int64 `index:"0" dsindex:"1" json:",omitempty"`
	LastReadWatermarkTimestampMs int64 `index:"1" dsindex:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSMarkThreadReadV2) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSUpdateParentFolderReadWatermark struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	// ShouldUpdate bool `index:"1" json:",omitempty"` // condition ?

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateOrInsertThread struct {
	LastActivityTimestampMs                int64      `index:"0" dsindex:"0" json:",omitempty"`
	LastReadWatermarkTimestampMs           int64      `index:"1" dsindex:"1" json:",omitempty"`
	Snippet                                string     `index:"2" dsindex:"2" json:",omitempty"`
	ThreadName                             string     `index:"3" dsindex:"3" json:",omitempty"`
	ThreadPictureUrl                       string     `index:"4" dsindex:"4" json:",omitempty"`
	NeedsAdminApprovalForNewParticipant    bool       `index:"5" dsindex:"5" json:",omitempty"`
	AuthorityLevel                         int64      `index:"6" dsindex:"6" json:",omitempty"`
	ThreadKey                              int64      `index:"7" dsindex:"7" json:",omitempty"`
	MailboxType                            int64      `index:"8" dsindex:"8" json:",omitempty"`
	ThreadType                             ThreadType `index:"9" dsindex:"9" json:",omitempty"`
	FolderName                             string     `index:"10" dsindex:"10" json:",omitempty"`
	ThreadPictureUrlFallback               string     `index:"11" dsindex:"11" json:",omitempty"`
	ThreadPictureUrlExpirationTimestampMs  int64      `index:"12" dsindex:"12" json:",omitempty"`
	RemoveWatermarkTimestampMs             int64      `index:"13" dsindex:"13" json:",omitempty"`
	MuteExpireTimeMs                       int64      `index:"14" dsindex:"15" json:",omitempty"`
	MuteMentionExpireTimeMs                int64      `index:"15" dsindex:"16" json:",omitempty"`
	MuteCallsExpireTimeMs                  int64      `index:"16" dsindex:"17" json:",omitempty"`
	GroupNotificationSettings              int64      `index:"19" dsindex:"20" json:",omitempty"`
	IsAdminSnippet                         bool       `index:"20" dsindex:"21" json:",omitempty"`
	SnippetSenderContactId                 int64      `index:"21" dsindex:"22" json:",omitempty"`
	SnippetStringHash                      int64      `index:"25" dsindex:"26" json:",omitempty"`
	SnippetStringArgument1                 int64      `index:"26" json:",omitempty"`
	SnippetAttribution                     int64      `index:"27" json:",omitempty"`
	SnippetAttributionStringHash           int64      `index:"28" dsindex:"29" json:",omitempty"`
	DisappearingSettingTtl                 int64      `index:"29" dsindex:"30" json:",omitempty"`
	DisappearingSettingUpdatedTs           int64      `index:"30" dsindex:"31" json:",omitempty"`
	DisappearingSettingUpdatedBy           int64      `index:"31" dsindex:"32" json:",omitempty"`
	OngoingCallState                       int64      `index:"33" dsindex:"35" json:",omitempty"`
	CannotReplyReason                      string     `index:"34" dsindex:"36" json:",omitempty"`
	CustomEmoji                            string     `index:"35" dsindex:"37" json:",omitempty"`
	CustomEmojiImageUrl                    string     `index:"36" dsindex:"38" json:",omitempty"`
	OutgoingBubbleColor                    int64      `index:"37" dsindex:"45" json:",omitempty"`
	ThemeFbid                              int64      `index:"38" dsindex:"46" json:",omitempty"`
	ParentThreadKey                        int64      `index:"39" dsindex:"48" json:",omitempty"`
	NullstateDescriptionText1              string     `index:"40" dsindex:"49" json:",omitempty"`
	NullstateDescriptionType1              int64      `index:"41" dsindex:"50" json:",omitempty"`
	NullstateDescriptionText2              string     `index:"42" dsindex:"51" json:",omitempty"`
	NullstateDescriptionType2              int64      `index:"43" dsindex:"52" json:",omitempty"`
	NullstateDescriptionText3              string     `index:"44" dsindex:"53" json:",omitempty"`
	NullstateDescriptionType3              int64      `index:"45" dsindex:"54" json:",omitempty"`
	SnippetHasEmoji                        bool       `index:"46" dsindex:"56" json:",omitempty"`
	HasPersistentMenu                      bool       `index:"47" dsindex:"57" json:",omitempty"`
	DisableComposerInput                   bool       `index:"48" dsindex:"58" json:",omitempty"`
	CannotUnsendReason                     int64      `index:"49" dsindex:"59" json:",omitempty"`
	ViewedPluginKey                        int64      `index:"50" json:",omitempty"`
	ViewedPluginContext                    int64      `index:"51" json:",omitempty"`
	ClientThreadKey                        int64      `index:"52" dsindex:"62" json:",omitempty"`
	Capabilities                           int64      `index:"53" dsindex:"63" json:",omitempty"`
	ShouldRoundThreadPicture               int64      `index:"54" dsindex:"64" json:",omitempty"`
	ProactiveWarningDismissTime            int64      `index:"55" json:",omitempty"`
	IsCustomThreadPicture                  bool       `index:"56" dsindex:"66" json:",omitempty"`
	OtidOfFirstMessage                     int64      `index:"57" json:",omitempty"`
	NormalizedSearchTerms                  string     `index:"58" dsindex:"68" json:",omitempty"`
	AdditionalThreadContext                string     `index:"59" dsindex:"69" json:",omitempty"`
	DisappearingThreadKey                  int64      `index:"60" dsindex:"70" json:",omitempty"`
	IsDisappearingMode                     bool       `index:"61" dsindex:"71" json:",omitempty"`
	DisappearingModeInitiator              int64      `index:"62" dsindex:"72" json:",omitempty"`
	UnreadDisappearingMessageCount         int64      `index:"63" dsindex:"73" json:",omitempty"`
	LastMessageCtaId                       int64      `index:"65" dsindex:"75" json:",omitempty"`
	LastMessageCtaType                     string     `index:"66" dsindex:"76" json:",omitempty"`
	LastMessageCtaTimestampMs              int64      `index:"67" dsindex:"77" json:",omitempty"`
	ConsistentThreadFbid                   int64      `index:"68" dsindex:"78" json:",omitempty"`
	ThreadDescription                      string     `index:"70" dsindex:"80" json:",omitempty"`
	UnsendLimitMs                          int64      `index:"71" dsindex:"81" json:",omitempty"`
	Capabilities2                          int64      `index:"79" dsindex:"89" json:",omitempty"`
	Capabilities3                          int64      `index:"80" dsindex:"90" json:",omitempty"`
	SyncGroup                              int64      `index:"83" dsindex:"93" json:",omitempty"`
	ThreadInvitesEnabled                   int64      `index:"84" dsindex:"94" json:",omitempty"`
	ThreadInviteLink                       string     `index:"85" dsindex:"95" json:",omitempty"`
	IsAllUnreadMessageMissedCallXma        bool       `index:"86" dsindex:"96" json:",omitempty"`
	NumUnreadSubthreads                    int64      `index:"87" dsindex:"97" json:",omitempty"`
	SubthreadCount                         int64      `index:"88" dsindex:"98" json:",omitempty"`
	LastNonMissedCallXmaMessageTimestampMs int64      `index:"89" dsindex:"99" json:",omitempty"`
	ThreadInvitesEnabledV2                 int64      `index:"91" dsindex:"101" json:",omitempty"`
	JoinRequestApprovalSetting             int64      `index:"94" dsindex:"104" json:",omitempty"`
	HasPendingInvitation                   int64      `index:"95" dsindex:"107" json:",omitempty"`
	EventStartTimestampMs                  int64      `index:"96" dsindex:"109" json:",omitempty"`
	EventEndTimestampMs                    int64      `index:"97" dsindex:"110" json:",omitempty"`
	TakedownState                          int64      `index:"98" dsindex:"111" json:",omitempty"`
	SecondaryParentThreadKey               int64      `index:"99" dsindex:"118" json:",omitempty"`
	IgFolder                               int64      `index:"100" dsindex:"119" json:",omitempty"`
	InviterId                              int64      `index:"101" json:",omitempty"`
	ThreadTags                             int64      `index:"102" dsindex:"121" json:",omitempty"`
	IsReadReceiptsDisabled                 bool       `index:"103" dsindex:"124" json:",omitempty"`
	ReadReceiptsDisabledV2                 int64      `index:"104" dsindex:"125" json:",omitempty"`
	ThreadStatus                           int64      `index:"105" dsindex:"126" json:",omitempty"`
	ThreadSubtype                          int64      `index:"106" dsindex:"136" json:",omitempty"`
	PauseThreadTimestamp                   int64      `index:"107" json:",omitempty"`
	Metadata                               any        `index:"108" dsindex:"138" json:",omitempty"`
	Capabilities4                          int64      `index:"109" dsindex:"139" json:",omitempty"`
	SyncSource                             any        `index:"110" json:",omitempty"`
	Capabilities5                          int64      `index:"111" dsindex:"147" json:",omitempty"`
	OngoingCallTimestampMS                 int64      `index:"113" dsindex:"149" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (lsui *LSUpdateOrInsertThread) GetThreadKey() int64 {
	return lsui.ThreadKey
}

func (lsui *LSUpdateOrInsertThread) GetThreadName() string {
	return lsui.ThreadName
}

func (lsui *LSUpdateOrInsertThread) GetThreadPictureUrl() string {
	return lsui.ThreadPictureUrl
}

func (lsui *LSUpdateOrInsertThread) GetThreadType() ThreadType {
	return lsui.ThreadType
}

func (lsui *LSUpdateOrInsertThread) GetLastReadWatermarkTimestampMs() int64 {
	return lsui.LastReadWatermarkTimestampMs
}

func (lsui *LSUpdateOrInsertThread) GetThreadDescription() string {
	return lsui.ThreadDescription
}

func (lsui *LSUpdateOrInsertThread) GetFolderName() string {
	return lsui.FolderName
}

func (lsui *LSUpdateOrInsertThread) GetParentThreadKey() int64 {
	return lsui.ParentThreadKey
}

func (lsui *LSUpdateOrInsertThread) GetCannotReplyReason() string {
	return lsui.CannotReplyReason
}

type LSSetThreadCannotUnsendReason struct {
	ThreadKey          int64 `index:"0" json:",omitempty"`
	CannotUnsendReason int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSClearLocalThreadPictureUrl struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateInviterId struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	InviterId int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSAddToMemberCount struct {
	ThreadKey      int64 `index:"0" json:",omitempty"`
	IncrementCount int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSMoveThreadToArchivedFolder struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSMoveThreadToE2EECutoverFolder struct {
	ThreadKey int64 `index:"0" dsindex:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSMoveThreadToE2EECutoverFolder) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSRemoveParticipantFromThread struct {
	ThreadKey     int64 `index:"0" dsindex:"0" json:",omitempty"`
	ParticipantId int64 `index:"1" dsindex:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSRemoveParticipantFromThread) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSDeleteRtcRoomOnThread struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadTheme struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	Unknown1  int64 `index:"1" json:",omitempty"`
	Unknown2  int64 `index:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadApprovalMode struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	Value     bool  `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSRemoveAllRequestsFromAdminApprovalQueue struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSDeleteThread struct {
	ThreadKey    int64 `index:"0" dsindex:"0" json:",omitempty"`
	UnknownBool1 bool  `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSDeleteThread) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSDeletePartialThread struct {
	ThreadKey int64 `index:"0" dsindex:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSDeletePartialThread) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSUpdateThreadMuteSetting struct {
	ThreadKey        int64 `index:"0" dsindex:"0" json:",omitempty"`
	MuteExpireTimeMS int64 `index:"1" dsindex:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSUpdateThreadMuteSetting) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSVerifyHybridThreadExists struct {
	ThreadKey                    int64      `index:"0" dsindex:"0" json:",omitempty"`
	ThreadJID                    int64      `index:"1" dsindex:"1" json:",omitempty"`
	ThreadType                   ThreadType `index:"2" dsindex:"2" json:",omitempty"`
	IsGroupThread                bool       `index:"5" dsindex:"5" json:",omitempty"`
	LastActivityTimestampMS      int64      `index:"6" dsindex:"6" json:",omitempty"`
	LastReadWatermarkTimestampMS int64      `index:"7" dsindex:"7" json:",omitempty"`
	// 8 = unknown bool (true)
	// 9 = unknown int64 (0)
	// 10 = unknown bool (false)

	Unrecognized map[int]any `json:",omitempty"`
}

type LSCreateOpenToE2EEThreadLink struct {
	OpenThreadID           int64 `index:"0" dsindex:"0" json:",omitempty"`
	ArmadilloThreadID      int64 `index:"1" dsindex:"1" json:",omitempty"`
	ShowOpenMessageHistory bool  `index:"2" dsindex:"2" json:",omitempty"`
	TimestampMS            int64 `index:"3" dsindex:"3" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateThreadAuthorityAndMappingWithOTIDFromJID struct {
	ThreadJID int64 `index:"0" dsindex:"0" json:",omitempty"`
	ThreadKey int64 `index:"1" dsindex:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSHybridThreadDelete struct {
	ThreadKey int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSResetGroupInvites struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	InviteeID int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSDeleteMessageRequest struct {
	ThreadKey int64 `index:"0" dsindex:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSDeleteMessageRequest) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSFillDeanonCacheForE2EEThread struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	// field 2 has some value

	Unrecognized map[int]any `json:",omitempty"`
}

type LSDisableSyncForSyncGroup struct {
	SyncGroup int64 `index:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSUpdateSelectiveSyncStateV2 struct {
	ThreadKey                    int64 `index:"0" dsindex:"0" json:",omitempty"`
	ThreadQueueSequenceID        int64 `index:"1" dsindex:"1" json:",omitempty"`
	LastSelectiveSyncTimestampMs int64 `index:"2" dsindex:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSUpdateSelectiveSyncStateV2) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSUpdateSelectiveSyncState struct {
	ThreadKey                    int64 `index:"0" json:",omitempty"`
	LastSelectiveSyncTimestampMs int64 `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSUpdateSelectiveSyncState) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSUpdateCommunityThreadStaleState struct {
	ThreadKey int64 `index:"0" json:",omitempty"`
	IsStale   bool  `index:"1" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSUpdateCommunityThreadStaleState) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSVerifyAndUpsertThreadQueueSequenceID struct {
	ThreadKey             int64 `index:"0" dsindex:"0" json:",omitempty"`
	ThreadQueueSequenceID int64 `index:"1" dsindex:"1" json:",omitempty"`
	DeltaType             int64 `index:"2" dsindex:"2" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (ls *LSVerifyAndUpsertThreadQueueSequenceID) GetThreadKey() int64 {
	return ls.ThreadKey
}

type LSMarkJoinedCommunityThreadsStale struct {
	IssueThreadPointQuery bool `index:"0" dsindex:"0" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}
