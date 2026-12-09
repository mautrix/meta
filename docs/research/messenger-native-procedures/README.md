# Messenger Android native datascript: procedure IDs

Companion to [`../messenger-android-native.md`](../messenger-android-native.md). It answers what the hashed procedure IDs in native db 1 pushes mean, and how their arguments are encoded.

Source: Messenger Android 589.0.0.118.98 (`com.facebook.orca`, versionCode 347826169), which sends LS version `29333564316281648`. Traffic: native db 1 frames from the `iFixRobots/native-db1-probe` experiment, captured from a local test login and two production users.

## Where the meanings are

The app does not need procedure names. It ships every procedure that native datascript can call as a separate asset:

- `assets/dsp/p<ID>.p` in `base.apk`, 1,945 files. `<ID>` is the decimal i64 that op 86 sends.
- Each file is a zlib stream. The first NUL-terminated string is the parameter signature, one `<type>-<nullability>` entry per parameter, for example `3-n` (nullable string), `1-nn` (non-null i64) or `0-nn` (non-null small int or bool). The rest is DASM bytecode (the app's datascript VM), with each SQL statement embedded as plain text.
- At runtime the app keeps a dictionary from procedure ID to a local procedure index (seen in the heap with Frida). The IDs themselves are not stored as raw integers in any library or mapped file, which is why searching the native libraries for them found nothing.

So each ID maps to its full definition: parameter count, types, the SQL it runs, and the other procedures it calls. Names are not in the bundle. The names below are inferred from that SQL, and from the matching web Lightspeed procedure when one exists.

Coverage: all 58 procedure IDs seen in local frames and all 82 seen in production frames (two users, about 1,100 frames) are present in the bundle.

The IDs are tied to the app version. They are not content hashes (MD5, SHA-1, SHA-256, BLAKE2b and FNV-1a of the asset all fail), and the hash of the procedure names was not recovered. A client that subscribes with a given LS `version` must use the catalog extracted from the APK that sends that version (the version string is in that APK's `classes2.dex`).

## Payload and calling convention

The db 1 payload is thrift compact: `{1: binary, 2: list<block{1: list<op{1: byte opcode, 2: list<arg>}>}>}`, where each arg is a union `{1: i32, 2: i64, 3: string, 5: i32, 6: json}`. A push is a small program. Most of it is sync bookkeeping (inline SQL against `sync_groups` and `network_requests`, register moves, guards). The data changes are op 86 procedure calls.

| Op | Meaning (verified) |
|---|---|
| 86 `[id, ...]` | Call the procedure `id`. |
| 89 `[n, ...]` | Call builtin `n`, for example 51 = `DatascriptExecute_SyncGroup_ServerTrace:1`. |
| 91 `[r, v]` | Set register `r`. Registers 1 and 2 hold the current and next cursor, which is how the probe reads the next cursor. |
| 114 `[k, v1..vm]` | Add arguments to the next call's frame (see below). |
| 10 / 11 / 119 | Prepare a SELECT, execute a statement, bind parameters (sync bookkeeping SQL). |

Arguments are passed in reverse:

- Literal arguments: op 86 `[id, x(n-1), ..., x0]`. One extra trailing literal is a return register, used by helpers such as `getFirstAvailableAttachmentCTAID`.
- Argument frames: op 114 `[k, v1..vm]` appends `vm..v1` and then `k` nulls. Consecutive 114 ops build one frame, and the next op 86 consumes it. A call with both a frame and literals takes the frame first.
- Some calls read values from DASM registers, for example a CTA ID returned by a previous call, or thread capability bitmasks set with op 91 and op 118. Decoding these needs a small register model.

Check against every procedure's signature: across 16 distinct frames (two resnapshots of about 290 KB plus live pushes), 900 of 1,228 calls (73%) resolve with the two rules above to exactly the procedure's parameter count, with no null in a non-null slot. All 336 calls on the message path resolve (upsertMessage, insertMessage, receipts, snippets, participants, threads, reactions, XMA and blob attachments). The unresolved calls are the register-based ones: CTA updates, `writeThreadCapabilities`, `verifyContactRowExists`, `updateSyncGroupForThreadType`, `issueNewTask` and `upsertFolder`.

A decoded `insertMessage` from an open write group push matches the web `LSInsertMessage` for the same message on text, authority level, thread key, timestamps, message ID, offline threading ID, sender and send status. The argument positions differ from the web procedure: the native `insertMessage` and `upsertMessage` take 114 parameters with newer columns inserted (sticker alt text, admin message expansion, `send_status_v3`, ...), so the web `index` tags in `pkg/messagix/table` do not apply to them as is. Smaller procedures such as `updateReadReceipt` keep the web order.

## What an open write message push does

A new message in an open write group arrives on native db 1 as one push. Web db 1 gets only a sequence bump for incoming messages in these threads. This example is a message the account sent from another device. In call order:

1. `checkAuthoritativeMessageExists(thread_key, otid)`
2. `verifyThreadExists(thread_key, thread_type, folder, ...)` (issues a thread fetch task if the thread is missing)
3. `refreshLastActivityTimestamp(...)`
4. `moveThreadToInboxAndUpdateParent(thread_key, parent)`
5. `writeThreadCapabilities(thread_key, capabilities...)`
6. `updateThreadSnippet(thread_key, "You: <text>", ...)`
7. `insertMessage(text, ..., authority, thread_key, ..., timestamp, ..., message_id, otid, sender_id, ...)` (114 parameters)
8. `updateReadReceipt`, `updateParticipantLastMessageSendTimestamp`, `updateDeliveryReceipt`, `upsertSequenceId`, then `executeFinallyBlockForSyncTransaction`

The eight IDs used earlier as the "new message signature" are steps 1 to 7 plus `updateParticipantLastMessageSendTimestamp`.

## Procedure table

Confidence: high means the SQL leaves one reading (or the name is embedded); medium means the SQL fits a web procedure but a sibling could also fit; low means only a rough description.

| Procedure ID | Inferred name | Confidence | Params | Evidence (from the bundled definition) |
|---|---|---|---|---|
| `3023504024173126418` | addParticipantIdToGroupThread | high | 15 | INSERT OR REPLACE INTO participants(thread_key, contact_id, read/delivered watermarks, nickname, is_admin, ...) |
| `6639924097096004198` | appendDataTraceAddon | high | 5 | INSERT INTO data_trace_addon |
| `8287474598008557581` | assert viewer user ID | high | 6 | native-only guard: 'userid mismatch' / 'Sent DASM to incorrect user's database instance' |
| `4143676051545072652` | checkAuthoritativeMessageExists | high | 2 | (thread_key, offline_threading_id); SELECT messages by thread_key, OTID, authority_level |
| `7065447627657592675` | clearPinnedMessages | high | 1 | (thread_key); DELETE FROM msg_pinned_messages_v2 |
| `3560004697461918282` | deleteMessageRequest | high | 1 | (thread_key); DELETE FROM message_requests |
| `1461194400516639864` | deleteReaction | high | 4 | DELETE FROM reactions |
| `2275647257772559518` | deleteThenInsertThread | high | 155 | 155 params; INSERT INTO threads(...) |
| `3359666221412214536` | editMessage | high | 4 | (message_id, ..., text, ...); UPDATE messages SET text, edit_count, authority_level |
| `1000763609098242277` | get viewer user info | high | 0 | no params; SELECT * FROM _user_info |
| `8157946021023158124` | getFirstAvailableAttachmentCTAID | high | 0 | no params; SELECT * FROM attachment_ctas ORDER BY cta_id DESC |
| `4147255676518826227` | insertAttachmentCta | high | 17 | 17 params; INSERT OR IGNORE INTO attachment_ctas |
| `5028623972416022208` | insertAttachmentItem | high | 58 | 58 params; INSERT INTO attachment_items |
| `2917688784008883606` | insertBlobAttachment | high | 71 | 71 params; attachments with filename, filesize, playable_url, dash_manifest |
| `6463377555038233225` | insertMessage | high | 114 | 114 params; DELETE optimistic row by offline_threading_id, INSERT OR IGNORE INTO messages(...) |
| `916629532986275010` | insertXmaAttachment | high | 185 | 185 params; DELETE + INSERT OR IGNORE INTO attachments with xma columns |
| `2749937017649665000` | issueNewTask | high | 12 | INSERT INTO pending_tasks(task_id, queue_name, context, task_value, ...) |
| `754568579610419273` | moveThreadToInboxAndUpdateParent | high | 2 | UPDATE threads SET folder_name='inbox', parent_thread_key |
| `2243249787865300853` | setForwardScore | high | 4 | UPDATE messages SET forward_score |
| `5328755025171307950` | setHMPSStatus | high | 3 | INSERT INTO hmps_status |
| `8240761042977960666` | updateAttachmentCtaAtIndexIgnoringAuthority | high | 8 | UPDATE attachments SET attachment_cta*_id, cta*_title, ... |
| `2732958811751236276` | updateAttachmentItemCtaAtIndex | high | 7 | UPDATE attachment_items SET attachment_cta*_id, cta*_title, ... |
| `6757058538514004957` | updateDeliveryReceipt | high | 3 | UPDATE participants SET delivered_watermark_timestamp_ms |
| `6102960217929134773` | updateOrInsertEditMessageHistory | high | 5 | INSERT INTO edit_message_history |
| `4209383929330955544` | updateParticipantLastMessageSendTimestamp | high | 3 | UPDATE participants SET last_message_send_timestamp_ms |
| `5361594616878292729` | updateReadReceipt | high | 4 | UPDATE participants SET read_watermark_timestamp_ms, read_action_timestamp_ms |
| `3254635871874617525` | updateSyncGroupForThreadType | high | 5 | name is embedded as a callsite string; UPDATE threads SET sync_group |
| `6892513976351032430` | updateThreadSnippet | high | 8 | UPDATE threads SET snippet, snippet_sender_contact_id, unread_message_count, ... |
| `1012511946939739268` | updateTypingIndicator | high | 6 | INSERT/DELETE typing_indicator and thread_has_typer |
| `7025365219790112919` | upsertFolderSeenTimestamp | high | 2 | folder_metadata.last_seen_request_timestamp_ms |
| `2829991018486986652` | upsertGradientColor | high | 4 | INSERT INTO gradient_colors |
| `2856100410805902558` | upsertInboxThreadsRange | high | 5 | INSERT INTO inbox_threads_ranges |
| `7013937780402676578` | upsertMessage | high | 114 | 114 params; INSERT OR REPLACE INTO messages(...) |
| `1681164110936102919` | upsertSyncGroupThreadsRange | high | 6 | INSERT INTO sync_group_threads_ranges |
| `4946207390577242330` | writeThreadCapabilities | high | 7 | (thread_key, capabilities..capabilities_6); UPDATE threads SET capabilities* |
| `2474792486067453424` | count recent attachments by fbid | medium | 2 | SELECT COUNT(*) FROM attachments WHERE attachment_fbid=? AND timestamp_ms>? |
| `3511028596299180620` | delete edit history for a message | medium | 1 | (message_id); DELETE FROM edit_message_history |
| `6761034814830410764` | delete roll call contribution | medium | 2 | DELETE FROM roll_call_contributions_v2 |
| `7988158856071677875` | delete shared album contribution | medium | 2 | DELETE FROM shared_album_contributions |
| `799454392466565508` | deleteThread | medium | 1 | DELETE FROM threads and threads_ranges__generated |
| `5510853116101575010` | executeFinallyBlockForSyncTransaction | medium | 8 | (should_flush, database_id, epoch_id, ...); UPDATE network_requests epoch/failure_count |
| `162410568533288207` | getFirstAvailableAdminMessageCTAID | medium | 0 | no params; SELECT * FROM admin_message_ctas ORDER BY cta_id DESC |
| `4118295599609731763` | hasMatchingAttachmentCTA | medium | 2 | 2 params; reads attachment_ctas |
| `8129839336132753531` | insert attachment_conversion row | medium | 5 | INSERT INTO attachment_conversion |
| `6682154511839057487` | insert push notification row | medium | 24 | DELETE/INSERT push_notifications |
| `7082282369694001792` | insertNewMessageRange | medium | 10 | DELETE/INSERT messages_ranges_v2__generated |
| `5653738655297979203` | insertStickerAttachment | medium | 32 | 32 params; attachments with preview/playable urls, no filename |
| `1065208338534746529` | mark data trace for flush | medium | 2 | UPDATE data_trace_meta SET should_flush |
| `6453022648990516789` | markThreadRead | medium | 2 | UPDATE threads SET last_read_watermark_timestamp_ms |
| `3540559400653706648` | refreshLastActivityTimestamp | medium | 3 | UPDATE threads SET last_read_watermark_timestamp_ms, last_activity_timestamp_ms |
| `2397333489676343539` | set attachment collapsible id | medium | 3 | UPDATE attachments SET collapsible_id |
| `2778037900333217338` | set attachment intervention type | medium | 4 | UPDATE attachments SET intervention_type |
| `7090994811038369675` | set magic words | medium | 5 | DELETE/INSERT magic_words |
| `3329041002196950810` | set message collapsed state | medium | 2 | UPDATE messages SET is_collapsed |
| `4580083292976619137` | set message metadata dataclass | medium | 4 | UPDATE messages SET metadata_dataclass |
| `1252025502211030458` | set quick replies | medium | 4 | DELETE/INSERT quick_reply_ctas, UPDATE messages SET has_quick_replies |
| `4861309950486651496` | set translated text | medium | 4 | UPDATE messages SET translated_text, translated_text_dialect |
| `7290966648976876012` | update attachment preview | medium | 6 | UPDATE attachments SET preview_url, preview_width, preview_height, preview_url_mime_type |
| `8761623106906211655` | update poll last message | medium | 6 | UPDATE/INSERT polls and community_chat_polls last_update_message_* |
| `1317739321153308079` | update sync group cursor | medium | 2 | UPDATE sync_groups SET current_cursor, sync_status; DELETE network_requests |
| `5856243544631769649` | update thread last message CTA | medium | 3 | UPDATE threads SET last_message_cta_id, last_message_cta_type |
| `1644608294437972198` | updateExtraAttachmentColumns | medium | 62 | 62 params; UPDATE attachments SET list_item_*, subtitle_icon_url, ... |
| `5960486036481213188` | updateThreadSnippetFromLastMessageV2 | medium | 13 | 13 params; UPDATE threads SET snippet, snippet_text, ... |
| `2949666187868456040` | updateThreadsRangesV2 | medium | 7 | DELETE/INSERT threads_ranges_v2__generated |
| `8847407525884962299` | upsertFolder | medium | 10 | INSERT/UPDATE threads row for a folder (seen with 'Marketplace', thread key -12) |
| `3069495610480938632` | upsertMessage variant (114 params) | medium | 114 | same 114-parameter signature as upsertMessage; INSERT INTO messages |
| `4772419172153834837` | upsertReaction (legacy reactions table) | medium | 11 | INSERT INTO reactions(thread_key, message_id, actor_id, reaction, ...) |
| `7308230906304254917` | upsertReaction (reactions_v2) | medium | 9 | INSERT/DELETE reactions_v2(thread_key, message_id, reaction_fbid, count, viewer_is_reactor, ...) |
| `6334942944517215230` | upsertSequenceId | medium | 3 | INSERT INTO mailbox_metadata |
| `7459024427168903235` | upsertTheme | medium | 78 | 78 params; DELETE/INSERT thread_themes |
| `1566194943954235326` | verifyAndUpsertThreadQueueSequenceID | medium | 3 | UPDATE/INSERT community_thread_sync_info(thread_queue_sequence_id, last_selective_sync_timestamp_ms) |
| `3945771238641231375` | verifyContactParticipantExist | medium | 3 | (contact_id, thread_key, ...); INSERT OR IGNORE INTO contacts, reads participants |
| `4305924047199510536` | verifyContactRowExists | medium | 89 | 89 params; contacts, client_contacts, fb_transport_contacts (same SQL as 7983596881536034188) |
| `6194368960597285075` | verifyThreadExists | medium | 8 | (thread_key, thread_type, folder_name, ...); calls a helper that issues a thread fetch task when the thread is missing |
| `1305809735428042806` | clear attachment intervention result | low | 4 | DELETE FROM attachments_pending_intervention_results |
| `5242507186587984485` | delete mi_act_mapping_table row | low | 1 | DELETE FROM mi_act_mapping_table |
| `488885118981581764` | delete poll attachment | low | 4 | reads community_chat_polls/polls, DELETE FROM attachments |
| `510817997777814596` | delete thread and refetch | low | 2 | (thread_key, string); DELETE FROM threads, issues tasks |
| `6096434476258305798` | fetch attachment | low | 4 | reads attachments, issues a task |
| `1223628911184935787` | fetch custom thread commands | low | 1 | reads custom_thread_commands, issues a task |
| `3848476033553634509` | fetch message if missing | low | 2 | (thread_key, message_id); reads messages, issues a task |
| `3611607798939250569` | issue task (1 param) | low | 1 | calls issueNewTask |
| `7638769234205966025` | issue task (1 param) | low | 1 | calls issueNewTask |
| `2889308142080977499` | legacy threads range (threads_ranges__generated) | low | 3 | INSERT OR REPLACE INTO threads_ranges__generated |
| `4353365722626635319` | read data trace meta | low | 3 | reads data_trace_meta |
| `2418460260303465463` | reset sync group | low | 1 | DELETE network_requests, UPDATE sync_groups SET current_cursor |
| `635067592923229932` | set thread null-state CTAs | low | 2 | INSERT INTO thread_nullstate_ctas |
| `557592101632725813` | threadsRangesQuery | low | 8 | updates _is_loading_* on thread range tables and calls the range upserts |
| `4382383019900726566` | unidentified (no SQL) | low | 16 | 16 params, no SQL and no nested calls |
| `676995646148619313` | unidentified (no SQL) | low | 3 | 3 params, no SQL and no nested calls |
| `1836812620067630966` | update network_requests epoch | low | 2 | UPDATE network_requests SET epoch_id, failure_count |
| `5411531839025637662` | updateThreadSnippetFromLastMessage | low | 1 | (thread_key); reads messages/attachments, calls snippet helpers |
| `7983596881536034188` | verifyContactRowExists (variant) | low | 89 | 89 params; identical SQL to 4305924047199510536 |

## Tools

- `dsp_catalog.py base.apk > catalog.json` extracts every procedure's parameter signature, SQL and nested calls. The catalog is derived from Meta's APK, so it is not checked in.
- `datascript_calls.py frame.bin catalog.json procedure-names.json` prints the procedure calls in a dumped frame (`NATIVE_PROBE_DUMP_DIR` in the probe) with decoded arguments.

## Not recovered

- The hash from procedure name to ID.
- The full DASM register semantics (ops 90, 118 and returns), needed for the 27% of calls that read registers.
- A per-parameter column map for the 114-parameter message procedures. The INSERT column list in each definition, together with its bind order, gives it, and it is the next piece a native transport needs.
