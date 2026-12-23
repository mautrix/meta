package graphql

type GraphQLDoc struct {
	DocID        string
	ClientDocID  string
	CallerClass  string
	FriendlyName string
	NoRetry      bool
	SlowQuery    bool
	EndpointName string

	Jsessw string
}

const IGDSlideDeltaProcessorQuery = "27931342966497053"
const IGDirectRealtimeDeltasQuery = "282349697915770536482741491576"
const IGDTypingIndicatorClientSubscription = "27563068933278040"

var GraphQLDocs = map[string]GraphQLDoc{
	"EBAddDeviceGraphQLEBFetchVirtualDeviceInfoQuery": {
		DocID:        "27078903168382564",
		FriendlyName: "EBAddDeviceGraphQLEBFetchVirtualDeviceInfoQuery",
	},
	"EBAddDeviceMutation": {
		DocID:        "26934669346130743",
		FriendlyName: "EBAddDeviceMutation",
		NoRetry:      true,
	},
	"EBBatchRequestResignCdnUrlQuery": {
		DocID:        "24784488421147370",
		FriendlyName: "EBBatchRequestResignCdnUrlQuery",
	},
	"EBMessageRangeQueryForThreadsQuery": {
		DocID:        "28543107645309813",
		FriendlyName: "EBMessageRangeQueryForThreadsQuery",
	},
	"EBMinosFetchContactKeysQuery": {
		DocID:        "26531892553066563",
		FriendlyName: "EBMinosFetchContactKeysQuery",
	},
	"EBMinosUploadMessagesMutation": {
		DocID:        "39866297732983438",
		FriendlyName: "EBMinosUploadMessagesMutation",
	},
	"useMWEncryptedBackupsFetchBackupIdsV2Query": {
		DocID:        "25220416984279164",
		FriendlyName: "useMWEncryptedBackupsFetchBackupIdsV2Query",
	},
	"VestaServerGraphQLLoginProviderInitQuery": {
		DocID:        "28587565877599806",
		FriendlyName: "VestaServerGraphQLLoginProviderInitQuery",
	},
	"VestaServerGraphQLLoginProviderBeginLoginMutation": {
		DocID:        "28781838094734033",
		FriendlyName: "VestaServerGraphQLLoginProviderBeginLoginMutation",
		NoRetry:      true,
	},
	"VestaServerGraphQLLoginProviderFinishLoginMutation": {
		DocID:        "28557176640587196",
		FriendlyName: "VestaServerGraphQLLoginProviderFinishLoginMutation",
		NoRetry:      true,
	},
	"LSPlatformGraphQLLightspeedRequestQuery": {
		DocID:        "9697184873702141",
		FriendlyName: "LSPlatformGraphQLLightspeedRequestQuery",
		SlowQuery:    true,
	},
	"LSPlatformGraphQLLightspeedRequestForIGDQuery": {
		DocID:        "6195354443842040",
		FriendlyName: "LSPlatformGraphQLLightspeedRequestForIGDQuery",
		SlowQuery:    true,
	},
	"MAWCatQuery": {
		DocID:        "29559957360285299",
		FriendlyName: "MAWCatQuery",
		Jsessw:       "1",
	},
	"OhaiWebPublicKeyConfigQuery": {
		DocID:        "26996952523264441",
		FriendlyName: "OhaiWebPublicKeyConfigQuery",
	},
	"MessagingWebACSGraphQLServerProviderConfigQuery": {
		DocID:        "34400859499527881",
		FriendlyName: "MessagingWebACSGraphQLServerProviderConfigQuery",
	},
	"MessagingWebACSGraphQLServerProviderTokenIssuanceQuery": {
		DocID:        "26193605830337898",
		FriendlyName: "MessagingWebACSGraphQLServerProviderTokenIssuanceQuery",
	},
	"MSGRMediaReceiverFetchDeidentifiedQuery": {
		DocID:        "27636200009321630",
		CallerClass:  "MpsReceiverFetchCache",
		FriendlyName: "MSGRMediaReceiverFetchDeidentifiedQuery",
	},
	"CometStickerPickerCardQuery": {
		DocID:        "28475074195489368",
		FriendlyName: "CometStickerPickerCardQuery",
	},
	"useCometStickerPickerTrayPacksPaginationQuery": {
		DocID:        "28388851920775024",
		FriendlyName: "useCometStickerPickerTrayPacksPaginationQuery",
	},
	"CometStickerPickerPackContentRootQuery": {
		DocID:        "25236323532672635",
		FriendlyName: "CometStickerPickerPackContentRootQuery",
	},
	"CometStickerPickerPackContentPaginationQuery": {
		DocID:        "32176334508681942",
		FriendlyName: "CometStickerPickerPackContentPaginationQuery",
	},
	"GetLoggedInUserQuery": {
		ClientDocID:  "56206677013470054380106576231",
		FriendlyName: "GetLoggedInUserQuery",
	},
	"FBMessagingOHAIConfigsQuery": {
		ClientDocID:  "20185506793607246983834657637",
		FriendlyName: "FBMessagingOHAIConfigsQuery",
	},
	"ACSConfigQuery": {
		ClientDocID:  "31618759014846140028174704980",
		FriendlyName: "ACSConfigQuery",
	},
	"FBMessagingACSIssueQuery": {
		ClientDocID:  "23909153317170058150351133450",
		FriendlyName: "FBMessagingACSIssueQuery",
	},
	"MSGRMediaReceiverFetchDeidentifiedQueryAndroid": {
		ClientDocID:  "45639531111805445742975326747",
		CallerClass:  "graphservice",
		FriendlyName: "MSGRMediaReceiverFetchDeidentifiedQuery",
	},
	"FetchDownloadedStickerPacksQuery": {
		ClientDocID:  "39081551901102973282773403235",
		FriendlyName: "FetchDownloadedStickerPacksQuery",
	},
	"FetchStickerPacksQuery": {
		ClientDocID:  "19843234085320864217551503396",
		FriendlyName: "FetchStickerPacksQuery",
	},
	"FetchStickersWithPreviewsQuery": {
		ClientDocID:  "40199961512437976217552211468",
		FriendlyName: "FetchStickersWithPreviewsQuery",
	},
	"EncryptedBackupsFetchBackupQuery": {
		ClientDocID:  "216983612018341535260133093953",
		FriendlyName: "EncryptedBackupsFetchBackupQuery",
	},
	"VPMServerLoginBeginMutation": {
		ClientDocID:  "380664185114819211660150483635",
		FriendlyName: "VPMServerLoginBeginMutation",
		NoRetry:      true,
	},
	"VPMServerLoginFinishMutation": {
		ClientDocID:  "230020102817153406223050823487",
		FriendlyName: "VPMServerLoginFinishMutation",
		NoRetry:      true,
	},
	"EBFetchVirtualDeviceInfoForDeviceAdditionV2Query": {
		ClientDocID:  "7628604410203676119412218357",
		FriendlyName: "EBFetchVirtualDeviceInfoForDeviceAdditionV2Query",
	},
	"EncryptedBackupsAddDevice": {
		ClientDocID:  "102831364217836090486262298667",
		FriendlyName: "EncryptedBackupsAddDevice",
		NoRetry:      true,
	},
	"MinosFetchMailboxPublicKeysQuery": {
		ClientDocID:  "3891420270772014610790664550",
		FriendlyName: "MinosFetchMailboxPublicKeysQuery",
	},
	"LabyrinthSenderBackupUploadMutation": {
		ClientDocID:  "24132977409949837451899652301",
		FriendlyName: "LabyrinthSenderBackupUploadMutation",
	},
	"IGDEditThreadNameDialogOffMsysMutation": {
		DocID:        "26508340268868683",
		FriendlyName: "IGDEditThreadNameDialogOffMsysMutation",
	},
	"useIGDirectAcceptMessageRequestMutation": {
		DocID:        "36571001125823973",
		FriendlyName: "useIGDirectAcceptMessageRequestMutation",
	},
	"PolarisDirectMessageRequestQuery": {
		DocID:        "27512223021750545",
		FriendlyName: "PolarisDirectMessageRequestQuery",
	},
	"IGDirectUpdateThreadImageMutation": {
		ClientDocID:  "55765673517595645442718111522",
		FriendlyName: "IGDirectUpdateThreadImageMutation",
	},
	"IGVettedDeviceNonces": {
		ClientDocID:  "342079645311071320684241591031",
		FriendlyName: "IGVettedDeviceNonces",
	},
	"IGDirectRemoveThreadImageMutation": {
		ClientDocID:  "50027745113490480796280284264",
		FriendlyName: "IGDirectRemoveThreadImageMutation",
	},
	"IGDirectGetInboxQuery": {
		ClientDocID:  "342229998415342029751635190159",
		FriendlyName: "IGDirectGetInboxQuery",
	},
	"IGDirectGetThreadAndPaginatedMessageListQuery": {
		ClientDocID:  "415714540813850839888087885558",
		FriendlyName: "IGDirectGetThreadAndPaginatedMessageListQuery",
	},
	"IGDirectEditMessageMutationPando": {
		ClientDocID:  "230942130613574727333027324333",
		FriendlyName: "IGDirectEditMessageMutation",
	},
	"IGDirectStoreStickerSendMutationPando": {
		ClientDocID:  "39628187887122850888307863755",
		FriendlyName: "IGDirectStoreStickerSendMutation",
	},
	"IGDirectItemSeenMutation": {
		ClientDocID:  "421890028716509129940137474254",
		FriendlyName: "IGDirectItemSeenMutation",
	},
	"IGDirectMuteThread": {
		ClientDocID:  "327424623113876385440784900803",
		FriendlyName: "IGDirectMuteThread",
	},
	"IGPinThreadMutation": {
		ClientDocID:  "14536838318695625646166582129",
		FriendlyName: "IGPinThreadMutation",
	},
	"IGRealtimeRegionHintQuery": {
		ClientDocID:  "52232106014967282544118369806",
		FriendlyName: "IGRealtimeRegionHintQuery",
	},
	"IGStickerConsolidatedQuery": {
		ClientDocID:  "33864784116382645727617285904",
		FriendlyName: "IGStickerConsolidatedQuery",
	},
	"PolarisDirectInboxQuery": {
		DocID:        "27262915580045003",
		FriendlyName: "PolarisDirectInboxQuery",
	},
	"useIGDSystemFolderUnreadThreadCountQuery": {
		DocID:        "26619714737686638",
		FriendlyName: "useIGDSystemFolderUnreadThreadCountQuery",
	},
	"IGDThreadDetailQuery": {
		DocID:        "37117700834487428",
		FriendlyName: "IGDThreadDetailQuery",
	},
	"IGDSlideAsyncFetchAndInsertIGDViewerThreadQuery": {
		DocID:        "27257464393915989",
		FriendlyName: "IGDSlideAsyncFetchAndInsertIGDViewerThreadQuery",
	},
	"IGDirectReactionSendMutation": {
		DocID:        "24374451552236906",
		FriendlyName: "IGDirectReactionSendMutation",
	},
	"IGDirectTextSendMutation": {
		DocID:        "26911679871773184",
		FriendlyName: "IGDirectTextSendMutation",
	},
	"IGDirectMediaSendMutation": {
		DocID:        "25766288509716264",
		FriendlyName: "IGDirectMediaSendMutation",
	},
	"IGDirectEditMessageMutation": {
		DocID:        "32480262318254796",
		FriendlyName: "IGDirectEditMessageMutation",
	},
	"IGDMessageListOffMsysQuery": {
		DocID:        "27502152406082940",
		FriendlyName: "IGDMessageListOffMsysQuery",
	},
	"IGDMessageUnsendDialogOffMsysMutation": {
		DocID:        "26948700068153789",
		FriendlyName: "IGDMessageUnsendDialogOffMsysMutation",
	},
	"IGDRemoveFromGroupDialogItemOffMsysMutation": {
		DocID:        "27974649738797533",
		FriendlyName: "IGDRemoveFromGroupDialogItemOffMsysMutation",
	},
	"IGDAddParticipantSubmitBarMutation": {
		DocID:        "27335198219492328",
		FriendlyName: "IGDAddParticipantSubmitBarMutation",
	},
	"IGDAddAdminDialogItemOffMsysMutation": {
		DocID:        "35563011113312213",
		FriendlyName: "IGDAddAdminDialogItemOffMsysMutation",
	},
	"IGDRemoveAdminDialogItemOffMsysMutation": {
		DocID:        "26688907887428172",
		FriendlyName: "IGDRemoveAdminDialogItemOffMsysMutation",
	},
	"IGDInboxInfoDeleteThreadDialogOffMsysMutation": {
		DocID:        "35352443081068612",
		FriendlyName: "IGDInboxInfoDeleteThreadDialogOffMsysMutation",
	},
	"useIGDMarkThreadAsReadMutation": {
		DocID:        "27356881703909995",
		FriendlyName: "useIGDMarkThreadAsReadMutation",
	},
	"useIGDMarkThreadAsReadValidationMutation": {
		DocID:        "35211594988486314",
		FriendlyName: "useIGDMarkThreadAsReadValidationMutation",
	},
	"PolarisProfilePageContentQuery": {
		DocID:        "26672929172408668",
		FriendlyName: "PolarisProfilePageContentQuery",
	},
	"IGDInboxInfoMuteToggleOffMsysMutation": {
		DocID:        "26360506043651125",
		FriendlyName: "IGDInboxInfoMuteToggleOffMsysMutation",
	},
	"useIGDPinThreadMutation": {
		DocID:        "26491513390471063",
		FriendlyName: "useIGDPinThreadMutation",
	},
	"useIGDPinMessageOffMsysMutation": {
		DocID:        "27027218840244998",
		FriendlyName: "useIGDPinMessageOffMsysMutation",
	},
	"useIGDUnpinMessageOffMsysMutation": {
		DocID:        "26919110827778778",
		FriendlyName: "useIGDUnpinMessageOffMsysMutation",
	},
	"IGDThreadListOffMsysPaginationQuery": {
		DocID:        "27712934271665380",
		FriendlyName: "IGDThreadListOffMsysPaginationQuery",
	},
	"IGDOmniPickerSearchResultsListQuery": {
		DocID:        "27248216181454285",
		FriendlyName: "IGDOmniPickerSearchResultsListQuery",
	},
	"IGDirectStoreStickerSendMutation": {
		DocID:        "29499963042934119",
		FriendlyName: "IGDirectStoreStickerSendMutation",
	},
	"IGDComposerRichContentStickersV2Query": {
		DocID:        "27793508156903587",
		FriendlyName: "IGDComposerRichContentStickersV2Query",
	},
	"useCreateOpenGroupThreadOffMsysMutation": {
		DocID:        "27529949946640544",
		FriendlyName: "useCreateOpenGroupThreadOffMsysMutation",
	},
	"useIGDCreateOptimisticThreadUserQuery": {
		DocID:        "35274961328786258",
		FriendlyName: "useIGDCreateOptimisticThreadUserQuery",
	},
	"useIGDLeaveChatMutation": {
		DocID:        "27243106098639056",
		FriendlyName: "useIGDLeaveChatMutation",
	},
	"IGDBlockUserDialogOffMsysMutation": {
		DocID:        "28875204315418002",
		FriendlyName: "IGDBlockUserDialogOffMsysMutation",
		EndpointName: "graphql_query",
	},
	"IGDBlockUserDialogOffMsysUnblockMutation": {
		DocID:        "28615617751365746",
		FriendlyName: "IGDBlockUserDialogOffMsysUnblockMutation",
		EndpointName: "graphql_query",
	},
}

type IGDeleteThreadGraphQLRequestPayload struct {
	ThreadID                       string `json:"thread_fbid"`
	ShouldMoveFutureRequestsToSpam bool   `json:"should_move_future_requests_to_spam"`
}

type IGEditGroupTitleGraphQLRequestPayload struct {
	ThreadID string `json:"thread_fbid"`
	NewTitle string `json:"new_title"`
}

type IGAcceptMessageRequestGraphQLRequestPayload struct {
	ThreadID           string  `json:"thread_fbid"`
	IGInboxFolder      *string `json:"ig_inbox_folder"`
	OfflineThreadingID string  `json:"offline_threading_id"`
}

type IGListMessageRequestsGraphQLRequestPayload struct {
	DeviceIDForIrisSubscription                  string `json:"device_id_for_iris_subscription"`
	EnablePendingThreadsList                     bool   `json:"enable_pending_threads_list"`
	IGD30DayAgoTimestampMsRelayProvider          string `json:"__relay_internal__pv__IGD30DayAgoTimestampMsrelayprovider"`
	IGDPinnedThreadsRenderEnabledGKRelayProvider bool   `json:"__relay_internal__pv__IGDPinnedThreadsRenderEnabledGKrelayprovider"`
	IGDMaxUnreadMessagesCountRelayProvider       int    `json:"__relay_internal__pv__IGDMaxUnreadMessagesCountrelayprovider"`
	IGDThreadListActionsEnabledGKRelayProvider   bool   `json:"__relay_internal__pv__IGDThreadListActionsEnabledGKrelayprovider"`
}

type IGEditGroupAvatarGraphQLRequestPayload struct {
	ThreadID           string `json:"ig_thread_igid"`
	OfflineThreadingID string `json:"offline_threading_id"`
	AttachmentFBID     string `json:"attachment_fbid,omitempty"`
}

type LSPlatformGraphQLLightspeedRequestPayload struct {
	DeviceID              string `json:"deviceId,omitempty"`
	IncludeChatVisibility bool   `json:"includeChatVisibility"`
	RequestID             int    `json:"requestId"`
	RequestPayload        string `json:"requestPayload,omitempty"`
	RequestType           int    `json:"requestType"`
}

type LSPlatformGraphQLLightspeedVariables struct {
	Database          int         `json:"database,omitempty"`
	EpochID           int64       `json:"epoch_id"`
	SyncParams        interface{} `json:"sync_params,omitempty"`
	LastAppliedCursor any         `json:"last_applied_cursor"`
	Version           int64       `json:"version,omitempty"`
}
