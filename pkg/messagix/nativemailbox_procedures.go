package messagix

var nativeMailboxProcedures = map[int64]*nativeMailboxProcedure{
	3023504024173126418: {
		table:   "LSAddParticipantIdToGroupThread",
		params:  "1-nn,1-nn,1-nn,1-nn,1-nn,3-n,0-n,3-n,1-nn,0-nn,3-n,0-nn,0-nn,0-n,1-nn",
		indexes: []int16{0, 1, 2, 3, 4, 5, 6, 7, -1, 9, 10, 11, 12, 13, 14},
	},
	1461194400516639864: {
		table:   "LSDeleteReaction",
		params:  "1-nn,3-nn,1-nn,3-n",
		indexes: []int16{0, 1, 2, -1},
	},
	3069495610480938632: {
		table:   "LSDeleteThenInsertMessage",
		params:  "3-n,3-n,0-nn,1-nn,0-nn,1-nn,1-nn,1-n,3-nn,3-nn,1-nn,1-n,3-n,0-nn,0-nn,0-nn,3-n,0-nn,1-nn,0-nn,0-nn,0-nn,0-nn,1-n,3-n,3-n,3-n,3-n,3-n,0-n,0-n,0-n,3-n,3-n,1-n,3-n,1-n,3-n,1-n,0-n,0-n,3-n,3-n,3-n,3-n,0-n,1-n,3-n,3-n,0-n,0-n,0-n,0-nn,0-n,3-n,3-n,0-n,0-nn,1-nn,1-nn,3-n,3-n,0-nn,0-n,3-n,3-n,3-n,0-nn,3-n,3-n,1-n,0-n,1-n,1-n,1-n,0-n,0-n,0-nn,1-n,0-n,1-n,0-n,1-n,0-nn,1-n,0-nn,3-n,3-n,0-n,0-n,0-nn,0-nn,3-n,3-n,3-n,0-nn,3-n,1-n,0-nn,3-n,3-n,3-n,3-n,0-nn,3-n,1-n,1-n,1-n,0-n,3-n,3-n,0-n,0-n,0-n",
		indexes: []int16{0, 1, 2, 3, -1, 5, 6, 7, 8, 9, 10, 11, -1, 12, -1, -1, -1, 13, -1, 15, 16, -1, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, -1, 30, 31, -1, 33, 34, 35, 36, 37, 38, 39, 40, 41, -1, -1, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, -1, 56, 57, -1, -1, -1, -1, -1, -1, -1, -1, -1, 62, 63, -1, -1, -1, -1, -1, -1, 64, -1, 65, 66, 67, -1, -1, -1, 69, 70, 71, -1, -1, -1, 72, 73, 74, 75, -1, -1, -1, -1, -1, -1, -1, -1, 78, 79, -1, -1},
	},
	2275647257772559518: {
		table:   "LSDeleteThenInsertThread",
		params:  "1-nn,1-nn,3-n,3-n,3-n,0-n,0-nn,1-nn,0-nn,0-nn,3-nn,3-n,1-n,1-nn,1-n,1-nn,1-nn,1-nn,0-nn,0-nn,0-n,0-nn,1-n,3-n,3-n,3-n,1-n,3-n,3-n,1-n,1-n,1-n,1-n,0-n,1-nn,0-nn,3-n,3-n,3-n,1-n,1-n,3-n,3-n,3-n,3-n,0-n,1-n,3-n,1-nn,3-n,0-n,3-n,0-n,3-n,0-n,3-n,0-nn,0-nn,0-nn,0-n,3-n,3-n,1-n,1-nn,0-n,1-n,0-nn,3-n,3-n,3-n,1-n,0-nn,1-n,0-nn,3-n,0-n,3-n,1-n,1-n,1-n,3-n,1-nn,3-n,0-n,3-n,0-n,1-n,1-n,0-n,1-nn,1-nn,2-n,0-n,0-n,0-nn,3-n,0-n,1-n,1-n,1-n,0-nn,0-nn,3-n,3-n,0-n,0-n,1-n,0-n,0-n,1-n,1-n,0-n,1-n,1-n,1-n,1-n,0-n,3-n,1-n,0-n,1-n,1-n,1-n,3-n,0-nn,0-nn,0-n,1-n,1-n,3-n,3-n,3-n,3-n,3-n,3-n,0-n,0-n,1-n,3-n,1-nn,1-n,1-n,0-nn,1-n,0-n,0-n,0-n,1-nn,1-nn,1-n,1-nn,1-n,0-n,0-n,0-n",
		indexes: []int16{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, -1, 14, -1, 15, -1, -1, 16, 17, 18, -1, -1, -1, 21, 22, 23, 24, 25, 26, 27, -1, -1, 29, 30, 31, 32, -1, -1, -1, -1, -1, -1, 33, 34, -1, 35, 36, 37, 38, 39, 40, 41, -1, 42, 43, 44, 45, 46, 47, 48, 49, 50, -1, 52, 53, 54, 55, 56, 57, 58, 59, -1, 61, 62, -1, 63, -1, 64, 65, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 66, 67, 68, -1, 69, 70, -1, -1, 71, -1, -1, 72, -1, 73, -1, -1, 74, 75, 76, 77, -1, 78, -1, -1, -1, 79, 80, -1, 82, -1, -1, -1, 83, 84, -1, -1, -1, -1, -1, -1, -1, -1, -1, 85, -1, 87, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 89, -1, -1},
	},
	3359666221412214536: {
		table:   "LSEditMessage",
		params:  "3-nn,0-nn,3-nn,0-nn",
		indexes: []int16{0, 1, 2, 3},
	},
	2917688784008883606: {
		table:   "LSInsertBlobAttachment",
		params:  "3-n,1-n,0-nn,3-n,3-n,1-n,3-n,3-n,3-n,3-n,1-n,3-n,1-n,3-n,0-n,0-n,1-n,3-n,3-n,3-n,1-n,3-n,1-n,0-nn,3-n,0-n,3-n,0-n,0-nn,1-nn,0-nn,0-nn,3-n,1-nn,3-nn,3-n,3-nn,0-nn,0-n,0-n,3-n,3-n,3-n,3-n,1-n,1-nn,0-n,0-n,3-n,3-n,3-n,1-n,0-n,3-n,3-n,0-n,3-n,3-n,3-n,3-n,3-n,1-n,0-n,0-n,3-n,0-n,3-n,3-n,0-n,2-n,0-nn",
		indexes: []int16{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, -1, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, -1, -1, 27, -1, 29, -1, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41, 42, -1, -1, 44, -1, -1, -1, -1, 46, 47, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 48},
	},
	7082282369694001792: {
		table:   "LSInsertNewMessageRange",
		params:  "1-nn,1-nn,1-nn,3-nn,3-nn,1-nn,1-nn,0-nn,0-nn,3-n",
		indexes: []int16{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
	},
	6463377555038233225: {
		table:   "LSInsertMessage",
		params:  "3-n,3-n,0-nn,1-nn,0-nn,1-nn,1-nn,1-n,3-nn,3-nn,1-nn,1-n,3-n,0-nn,0-nn,0-nn,3-n,0-nn,1-nn,0-nn,0-nn,0-nn,0-nn,1-n,3-n,3-n,3-n,3-n,3-n,0-n,0-n,0-n,3-n,3-n,1-n,3-n,1-n,3-n,1-n,0-n,0-n,3-n,3-n,3-n,3-n,0-n,1-n,3-n,3-n,0-n,0-n,0-n,0-nn,0-n,3-n,3-n,0-n,0-nn,1-nn,1-nn,3-n,3-n,0-nn,0-n,3-n,3-n,3-n,0-nn,3-n,3-n,1-n,0-n,1-n,1-n,1-n,0-n,0-n,0-nn,1-n,0-n,1-n,0-n,1-n,0-nn,1-n,0-nn,3-n,3-n,0-n,0-n,0-nn,0-nn,3-n,3-n,3-n,0-nn,3-n,1-n,0-nn,3-n,3-n,3-n,3-n,0-nn,3-n,1-n,1-n,1-n,0-n,3-n,3-n,0-n,0-n,0-n",
		indexes: []int16{0, 1, 2, 3, -1, 5, 6, 7, 8, 9, 10, 11, -1, 12, -1, -1, -1, 13, -1, 15, 16, -1, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, -1, 30, 31, -1, 33, 34, 35, 36, 37, 38, 39, 40, 41, -1, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, -1, 57, 58, -1, -1, -1, -1, -1, -1, -1, -1, -1, 63, 64, -1, -1, -1, -1, -1, -1, 65, -1, 66, 67, 68, -1, -1, -1, 70, 71, 72, -1, -1, -1, 73, 74, 75, 76, -1, -1, -1, -1, -1, -1, -1, -1, 79, 80, -1, -1},
	},
	5653738655297979203: {
		table:   "LSInsertStickerAttachment",
		params:  "3-n,3-n,1-n,3-n,3-n,3-n,1-n,3-n,1-n,0-n,0-n,3-n,0-nn,3-n,1-nn,0-nn,3-n,1-nn,3-nn,3-nn,3-n,3-n,1-n,1-n,1-nn,0-n,1-n,1-n,1-n,3-n,3-n,0-nn",
		indexes: []int16{0, 1, 2, 3, 4, 5, 6, 7, -1, 9, 10, 11, 12, 13, 14, -1, -1, 17, 18, 19, 20, 21, 22, 23, -1, 25, 26, 27, -1, -1, 30, 31},
	},
	916629532986275010: {
		table:   "LSInsertXmaAttachment",
		params:  "0-n,3-n,1-n,0-nn,3-n,3-n,1-n,3-n,3-n,3-n,1-n,3-n,1-n,0-n,0-n,1-n,3-n,3-n,3-n,1-n,0-nn,3-n,0-n,3-n,0-n,1-nn,0-nn,0-nn,3-n,1-nn,3-nn,3-n,3-nn,0-n,0-n,1-n,1-n,0-n,3-n,3-n,3-n,0-n,3-n,0-n,3-n,3-n,0-n,3-n,0-n,3-n,3-n,0-n,3-n,0-n,3-n,0-n,3-n,3-n,1-n,3-n,3-n,3-n,0-n,0-n,0-n,3-n,3-n,3-n,3-n,1-n,0-n,3-n,3-n,3-n,3-n,1-nn,1-n,3-n,3-n,3-n,0-n,1-n,3-n,3-n,0-n,3-n,3-n,3-n,1-n,1-n,3-n,3-n,0-n,3-n,3-n,3-n,1-n,1-n,3-n,3-n,0-n,3-n,3-n,3-n,1-n,0-n,0-n,0-n,0-n,3-n,3-n,3-n,3-n,3-n,3-n,3-n,1-n,3-n,3-n,3-n,1-n,3-n,3-n,3-n,1-n,1-n,0-n,0-n,0-n,0-n,1-n,3-n,3-n,3-n,3-n,3-n,0-n,3-n,3-n,3-n,1-n,1-n,0-n,3-n,3-n,3-n,0-n,0-n,3-n,0-n,0-n,3-n,3-n,3-n,3-n,3-n,0-n,1-n,3-n,3-n,3-n,3-n,3-n,3-n,3-n,0-n,1-n,1-n,0-n,3-n,3-n,3-n,0-n,0-nn,0-n,0-n,0-n,3-n,3-n,3-n,3-n,3-n,3-n,1-n,0-nn",
		indexes: []int16{-1, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, -1, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, -1, 27, -1, 29, 30, 31, 32, 33, 34, 35, -1, 36, 37, 38, -1, 40, 41, 42, 43, -1, 45, 46, 47, 48, -1, 50, 51, 52, 53, -1, 54, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66, 67, -1, -1, -1, -1, -1, -1, 69, 70, 71, 72, -1, 73, 74, 75, 76, 77, 78, 79, 80, 81, 82, 83, 84, 85, 86, 87, 88, 89, 90, 91, 92, 93, 94, 95, 96, -1, -1, -1, 100, 101, 102, -1, -1, 103, 104, 105, 106, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 107, 108, 109, -1, -1, 112, -1, -1, -1, 115, 116, 117, 118, 119, 120, -1, -1, 121, -1, 122, 123, -1, 124, -1, -1, -1, -1, -1, -1, 125, -1, -1, 127, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, 132},
	},
	6453022648990516789: {
		table:   "LSMarkThreadRead",
		params:  "1-nn,1-nn",
		indexes: []int16{1, 0},
	},
	6481229864284224212: {
		table:   "LSSyncUpdateThreadName",
		params:  "3-nn,1-nn,3-n",
		indexes: []int16{0, 1, 2},
	},
	6102960217929134773: {
		table:   "LSUpdateOrInsertEditMessageHistory",
		params:  "3-nn,1-nn,1-nn,3-n,0-nn",
		indexes: []int16{0, 1, 2, 3, 4},
	},
	5361594616878292729: {
		table:   "LSUpdateReadReceipt",
		params:  "1-nn,1-nn,1-nn,1-nn",
		indexes: []int16{0, 1, 2, 3},
	},
	1480049142559881569: {
		table:   "LSUpdateThreadMuteSetting",
		params:  "1-nn,1-nn",
		indexes: []int16{0, 1},
	},
	7013937780402676578: {
		table:   "LSUpsertMessage",
		params:  "3-n,3-n,0-nn,1-nn,0-nn,1-nn,1-nn,1-n,3-nn,3-nn,1-nn,1-n,3-n,0-nn,0-nn,0-nn,3-n,0-nn,1-nn,0-nn,0-nn,0-nn,0-nn,1-n,3-n,3-n,3-n,3-n,3-n,0-n,0-n,0-n,3-n,3-n,1-n,3-n,1-n,3-n,1-n,0-n,0-n,3-n,3-n,3-n,3-n,0-n,1-n,3-n,3-n,0-n,0-n,0-n,0-nn,0-n,3-n,3-n,0-n,0-nn,1-nn,1-nn,3-n,3-n,0-nn,0-n,3-n,3-n,3-n,0-nn,3-n,3-n,1-n,0-n,1-n,1-n,1-n,0-n,0-n,0-nn,1-n,0-n,1-n,0-n,1-n,0-nn,1-n,0-nn,3-n,3-n,0-n,0-n,0-nn,0-nn,3-n,3-n,3-n,0-nn,3-n,1-n,0-nn,3-n,3-n,3-n,3-n,0-nn,3-n,1-n,1-n,1-n,0-n,3-n,3-n,0-n,0-n,0-n",
		indexes: []int16{0, 1, 2, 3, -1, 5, 6, 7, 8, 9, 10, 11, -1, 12, -1, -1, -1, 13, -1, 15, 16, -1, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, -1, 30, 31, -1, 33, 34, 35, 36, 37, 38, 39, 40, 41, -1, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, -1, 57, 58, -1, -1, -1, -1, -1, -1, -1, -1, -1, 63, 64, -1, -1, -1, -1, -1, -1, 65, -1, 66, 67, 68, -1, -1, 70, 71, 72, 73, -1, -1, -1, 74, 75, 76, 77, -1, -1, -1, -1, -1, -1, -1, -1, 80, 81, -1, -1},
	},
	4772419172153834837: {
		table:   "LSUpsertReaction",
		params:  "1-nn,1-nn,3-nn,1-nn,3-nn,0-nn,0-n,1-n,0-n,3-n,1-n",
		indexes: []int16{0, 1, 2, 3, 4, 5, -1, -1, -1, -1, -1},
	},
	6194368960597285075: {
		table:   "LSVerifyThreadExists",
		params:  "1-nn,0-nn,3-nn,1-nn,0-nn,0-nn,0-nn,0-n",
		indexes: []int16{0, 1, 2, 3, 4, 5, -1, -1},
	},
}

const nativeMailboxUpsertSequenceID = 6334942944517215230

var nativeMailboxSequenceProcedure = &nativeMailboxProcedure{params: "1-nn,1-n,0-n"}

var nativeMailboxIgnoredProcedures = map[int64]string{
	6639924097096004198: "appendDataTraceAddon",
	8287474598008557581: "assertViewerUserID",
	4143676051545072652: "checkAuthoritativeMessageExists",
	7065447627657592675: "clearPinnedMessages",
	3511028596299180620: "deleteEditMessageHistory",
	5510853116101575010: "executeFinallyBlockForSyncTransaction",
	3407628968436602498: "flushDataTrace",
	1000763609098242277: "getViewerUserInfo",
	510817997777814596:  "handleRepliesOnMessageEdit",
	3848476033553634509: "handleRepliesOnUnsend",
	3945359551812163528: "markChildThreadsRead",
	1065208338534746529: "markDataTraceForFlush",
	754568579610419273:  "moveThreadToInboxAndUpdateParent",
	4353365722626635319: "readDataTraceMeta",
	3540559400653706648: "refreshLastActivityTimestamp",
	2243249787865300853: "setForwardScore",
	4580083292976619137: "setMessageMetadataDataclass",
	4861309950486651496: "setTranslatedText",
	6757058538514004957: "updateDeliveryReceipt",
	6761034814830410764: "updateForRollCallMessageDeleted",
	1836812620067630966: "updateNetworkRequestsEpoch",
	4209383929330955544: "updateParticipantLastMessageSendTimestamp",
	7988158856071677875: "updateSharedAlbumOnMessageRecall",
	1317739321153308079: "updateSyncGroupCursor",
	3254635871874617525: "updateSyncGroupForThreadType",
	3582559626671314645: "updateSyncGroupLastSyncCompleted",
	8448475503804945937: "updateThreadCallMuteSetting",
	5856243544631769649: "updateThreadLastMessageCTA",
	6892513976351032430: "updateThreadSnippet",
	5411531839025637662: "updateThreadSnippetFromLastMessage",
	5960486036481213188: "updateThreadSnippetFromLastMessageV2",
	2949666187868456040: "updateThreadsRangesV2",
	1012511946939739268: "updateTypingIndicator",
	2397333489676343539: "updateUnsentMessageCollapsedStatus",
	7025365219790112919: "upsertFolderSeenTimestamp",
	2829991018486986652: "upsertGradientColor",
	2856100410805902558: "upsertInboxThreadsRange",
	6682154511839057487: "upsertPushNotification",
	7308230906304254917: "upsertReactionV2",
	1681164110936102919: "upsertSyncGroupThreadsRange",
	7459024427168903235: "upsertTheme",
	4946207390577242330: "writeThreadCapabilities",
}
