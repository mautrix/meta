package datascript

// procedures maps the native app's stored procedure IDs to the LS table each one fills and the
// procedure's parameter signature. Arguments go to fields by their dsindex tag. The IDs and
// signatures come from the procedure definitions bundled in the Messenger Android APK
// (assets/dsp/p<ID>.p).
var procedures = map[int64]procedure{
	3023504024173126418: {"LSAddParticipantIdToGroupThread", "LLLLLsisLIsIIiL"},
	3956355437963515130: {"LSAddPollForThread", "LLSLIi"},
	2783075892626142474: {"LSAddPollOption", "LLSLLl"},
	4857479583405294769: {"LSAddPollVoteV2", "LLLLILSI"},
	1461194400516639864: {"LSDeleteReaction", "LSLs"},
	3069495610480938632: {"LSDeleteThenInsertMessage", "ssILILLlSSLlsIIIsILIIIIlsssssiiisslslsliissssilssiiiIissiILLssIisssIsslillliiIlililIlIssiiIIsssIslIssssIslllissiii"},
	2275647257772559518: {"LSDeleteThenInsertThread", "LLsssiILIISslLlLLLIIiIlssslsslllliLIsssllssssilsLsisisisIIIisslLilIssslIlIsislllsLsisilliLLdiiIsilllIIssiiliillillllislilllsIIillssssssiilsLllIliiiLLlLliii"},
	3359666221412214536: {"LSEditMessage", "SISI"},
	4147255676518826227: {"LSInsertAttachmentCta", "ISLLISSSsssisiill"},
	1644608294437972198: {"LSUpdateExtraAttachmentColumns", "LISSssssssssssssssslllsssssilsssssssssiiiisssiiississssiilsssl"},
	5028623972416022208: {"LSInsertAttachmentItem", "iSLLISsilssiissslsssslsiisisssisISisisilissisissisissslsss"},
	2917688784008883606: {"LSInsertBlobAttachment", "slIsslsssslslsiilssslslIsisiILIIsLSsSIiisssslLiissslississsssliisissidI"},
	6463377555038233225: {"LSInsertMessage", "ssILILLlSSLlsIIIsILIIIIlsssssiiisslslsliissssilssiiiIissiILLssIisssIsslillliiIlililIlIssiiIIsssIslIssssIslllissiii"},
	7082282369694001792: {"LSInsertNewMessageRange", "LLLSSLLIIs"},
	5653738655297979203: {"LSInsertStickerAttachment", "sslssslsliisIsLIsLSSssllLilllssI"},
	916629532986275010:  {"LSInsertXmaAttachment", "islIsslssslsliilssslIsisiLIIsLSsSiillisssisissisissisisisslsssiiisssslissssLlsssilssisssllssisssllssisssliiiissssssslssslssslliiiilsssssisssllisssiisiisssssilsssssssillisssiIiiisssssslI"},
	6453022648990516789: {"LSMarkThreadRead", "LL"},
	5090402288599111008: {"LSRemovePollVoteV2", "LLLLILSI"},
	6481229864284224212: {"LSSyncUpdateThreadName", "SLs"},
	6102960217929134773: {"LSUpdateOrInsertEditMessageHistory", "SLLsI"},
	1280134780369209123: {"LSUpdatePollAdminMessageSummary", "LLSLIS"},
	5361594616878292729: {"LSUpdateReadReceipt", "LLLL"},
	1480049142559881569: {"LSUpdateThreadMuteSetting", "LL"},
	7013937780402676578: {"LSUpsertMessage", "ssILILLlSSLlsIIIsILIIIIlsssssiiisslslsliissssilssiiiIissiILLssIisssIsslillliiIlililIlIssiiIIsssIslIssssIslllissiii"},
	4772419172153834837: {"LSUpsertReaction", "LLSLSIilisl"},
	6194368960597285075: {"LSVerifyThreadExists", "LISLIIIi"},
}

// upsertSequenceID is upsertSequenceId(last_applied_mailbox_sequence_id, ...), the native
// counterpart of web's LSUpsertSequenceId. Its first argument is the shared mailbox sequence ID.
const upsertSequenceID = 6334942944517215230

var sequenceProcedure = procedure{params: "Lli"}

// ignoredProcedures are calls that only update client bookkeeping the bridge never reads. A push
// with any other unmapped procedure isn't complete.
var ignoredProcedures = map[int64]string{
	6639924097096004198: "appendDataTraceAddon",
	8287474598008557581: "assertViewerUserID",
	4382383019900726566: "blobAttachmentNativeCallback",
	4143676051545072652: "checkAuthoritativeMessageExists",
	7065447627657592675: "clearPinnedMessages",
	2474792486067453424: "countRecentAttachmentsWithFbid",
	3511028596299180620: "deleteEditMessageHistory",
	488885118981581764:  "deletePollAttachment",
	5510853116101575010: "executeFinallyBlockForSyncTransaction",
	3407628968436602498: "flushDataTrace",
	162410568533288207:  "getFirstAvailableAdminMessageCTAID",
	8157946021023158124: "getFirstAvailableAttachmentCTAID",
	1000763609098242277: "getViewerUserInfo",
	510817997777814596:  "handleRepliesOnMessageEdit",
	3848476033553634509: "handleRepliesOnUnsend",
	4118295599609731763: "hasMatchingAttachmentCTA",
	3945359551812163528: "markChildThreadsRead",
	1065208338534746529: "markDataTraceForFlush",
	754568579610419273:  "moveThreadToInboxAndUpdateParent",
	4353365722626635319: "readDataTraceMeta",
	3540559400653706648: "refreshLastActivityTimestamp",
	2243249787865300853: "setForwardScore",
	4580083292976619137: "setMessageMetadataDataclass",
	4861309950486651496: "setTranslatedText",
	8240761042977960666: "updateAttachmentCtaAtIndexIgnoringAuthority",
	2732958811751236276: "updateAttachmentItemCtaAtIndex",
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
	3945771238641231375: "verifyContactParticipantExist",
	4946207390577242330: "writeThreadCapabilities",
}
