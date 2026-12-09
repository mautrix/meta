# Messenger Android (com.facebook.orca): realtime, sync and login

Interoperability notes for mautrix-meta. Static analysis of the publicly downloadable APK only. No account was used and no request was sent to Meta.

The hashed procedure IDs in native db 1 pushes, and how their arguments are encoded, are covered separately in [`messenger-native-procedures/`](messenger-native-procedures/README.md).

## Subject

| Item | Value |
|---|---|
| Package | `com.facebook.orca` |
| Version | `589.0.0.118.98` (`versionCode` 347826170, `FBBV` build number 1127916458, `targetSdk` 37, arm64-v8a only) |
| Source | APKPure (`d.apkpure.com/b/APK/com.facebook.orca?version=latest`), 102,185,409 bytes |
| sha256 | `a94a8ed1b887434a90c6cb364cbd2d267415e6883f3df73986c9258a354a1e02` |
| Date analysed | 2026-12-09 |
| Tools | jadx 1.5.7 (Java), `llvm-strings` on native libs |

Native libraries are not shipped as `lib/*.so`. They live in a Superpack archive (`assets/lib/libs.spo`, 93 libs). They were unpacked by running the APK's own arm64 `libsuperpack-jni.so` under `qemu-aarch64`. All 93 outputs match the sha256 in `assets/lib/metadata.txt`. `libmsysdgw-jni`, `libchatddgw-jni`, `libmqttbypass-jni` and the MDCore sync engine are linked into `libstartup.so` (51 MB), not shipped as separate files.

Evidence labels used below:

- **[V-java]** read directly in decompiled Java. Class names are Meta's obfuscated names (`X.*`) where no real name exists.
- **[V-native]** a literal found in the unpacked native libs. Strings only, no disassembly.
- **[I]** inferred. The reasoning is stated.
- **[?]** not recovered.

jadx replaced some integer literals with unrelated constant names from `com.oculus.settings.SettingsSyncData`. Where that matters the numeric value was resolved from that class (for example `SettingsSyncData.LENS_TINT_TOGGLE_MODE_FIELD_NUMBER = 237`).

## 1. Realtime transport

The app has three realtime paths. All of them use app ID `256002347743983` and the same device identifiers.

### 1.1 MQTT (the "mqtt-mini" path, now implemented natively)

- [V-java] Entry point: `com.facebook.push.mqtt.service.xplat.MqttXplatServiceDelegate` builds a `com.facebook.mqtt.service.ConnectionConfig` for a native xplat client (`libmqtt*`, in `libstartup.so`).
- [V-java] Endpoint config class `X.02330By` parses a server-provided JSON blob. Defaults: `host_name_v6` = `mqtt-mini.facebook.com`, `default_port` = 443, `backup_port` = 443, `foreground_keepalive_interval_sec` = 60, `background_keepalive_interval_persistent_sec` = 900, `socket_timeout_sec` = 60, `mqtt_connect_timeout_sec` = 60, `analytics_endpoint` = `https://graph.facebook.com/logging_client_events`.
- [V-java] Fallback hosts in code: `edge-mqtt-fallback.facebook.com` (`X.53922nw`), `edge-mqtt-merge.facebook.com` (`X.O4A`). The plain `edge-mqtt.facebook.com` literal is not in the Java. [I] it is server-provided through the config JSON above.
- [V-java] `ConnectionConfig` fields set by `MqttXplatServiceDelegate`:
  - `userId` and `password` come from the viewer-context credentials pair (`userId`, access token). The access token is passed as the MQTT `password`.
  - `userAgent` is the FBAN string from `X.0CW.A02()` (see 1.4).
  - `deviceId` is the app device ID (see 1.5).
  - `appId` = `"256002347743983"` (literal).
  - `capabilities` = 23 or 535 depending on a flag, OR'd with 32768 if a second flag is set. The flag IDs are MobileConfig numeric IDs, no names in the APK.
  - `subscribeTopics` come from a topic provider (`X.54722pa`). The bypass config adds `/t_thread_typing`.
  - `clientType` is taken from the credentials provider (`device_auth` in the device-auth provider `X.07500aX`).
- [V-java] MQTT topic ids (numeric topic compression table in `X.AbstractC02360Cb`, values resolved): `/messenger_sync`=21, `/messenger_sync_ack`=22, `/messenger_sync_create_queue`=23, `/messenger_sync_get_diffs`=24, `/pp`=34, `/presence`=49, `/typ`=58, `/t_ms`=59, `/t_p`=65, `/t_sm`=69, `/t_sm_rp`=70, `/t_rtc`=72, `/t_sp`=92, `/t_ms_gd`=97, `/t_tp`=103, `/t_stp`=104, `/t_st`=105, `/t_push`=107, `/t_inbox`=123, `/t_graphql_req`=127, `/t_graphql_resp`=128, `/ig_send_message`=132, `/ig_send_message_response`=133, `/ig_sub_iris`=134, `/ig_sub_iris_response`=135, `/ig_snapshot_response`=136, `/ig_message_sync`=146, `/ig_realtime_sub`=149, `/t_region_hint`=150, `/t_create_group`=156, `/ls_req`=178, `/ls_resp`=179, `/t_aloha_session_req`=188, `/t_thread_typing`=195, `/ls_app_settings`=241, `/messenger_sync_unsubscribe_queue`=248.
- [V-java] "MqttBypass": `com.facebook.mqttbypass.implementation.MqttBypassConfig` (`libmqttbypass-jni`) carries MQTT publish/subscribe over a DGW client. It takes `userId`, `accessToken`, `authType` (the call site passes `1`), `userAgent`, `deviceId`, `familyDeviceId`, `capabilities`, `regionHint`, enabled publish/subscribe topic sets (JSON arrays), and a `DGWClient`. It is gated by MobileConfig and a string value `RS_DGW` (`MqttXplatServiceDelegate`). [V-native] `libstartup.so` contains the metadata tags `MqttBypass,No-RSClient`, the same ones the bridge sends for Instagram (`pkg/instameow/native_socket.go`).

### 1.2 DGW (distribgw, `gateway.facebook.com`)

- [V-java] `com.facebook.distribgw.client.DGWClientConfig.FB_GATEWAY_DOMAIN = "gateway.facebook.com"`. Zero-rating variant: `z-m-gateway.facebook.com` (`X.25491Uo`).
- [V-java] The Java DGW config is built in `X.3D0` (return statement near line 645): `deviceOS` = `"android"`, `appId` = `"256002347743983"`, `appVersion` = `"589.0.0.118.98"`, `deviceId` = app device ID, `familyDeviceId`, `mid` = machine ID, `userAgent` (empty unless a flag is on).
- [V-java] Kotlin DGW client headers (`com.facebook.distribgw.experimental.kotlin.client.impl.interceptor.TerminalInterceptor`):

  | Header | Value |
  |---|---|
  | URL | `https://<gatewayDomain>/<service path>` unless an override URL is set |
  | `Authorization` | for `authType` 6 or 20: the raw token. Otherwise `"OAuth " + token` |
  | `x-dgw-authtype` | `<authType>:0` |
  | `x-dgw-uuid` | user ID |
  | `x-dgw-version` | `8` (Kotlin client) |
  | `x-dgw-streamgrouptraceid` | random UUID |
  | `x-dgw-regionhint` | region hint |
  | `x-dgw-appid` | `256002347743983` |
  | `x-dgw-appversion` | `589.0.0.118.98` |
  | `x-dgw-osversion` | OS version |
  | `x-dgw-deviceid` | device ID |
  | `x-dgw-fdid` | family device ID |
  | `x-dgw-app-<k>` | app metadata map entries |

- [V-java] `AuthCredentials` constants: `AUTH_TYPE_TEST`=0, `AUTH_TYPE_FACEBOOK`=1, `AUTH_TYPE_INSTAGRAM`=6, `AUTH_TYPE_ANONYMOUS_CREDENTIAL`=20. So a Messenger/Facebook login uses auth type 1, giving `x-dgw-authtype: 1:0` and `Authorization: OAuth <access_token>`. The bridge's Instagram socket sends `6:0` and the version `9` (`nativeStreamHeaders`).
- [V-native] `libstartup.so` contains a Rust DGW client (`rust_dgw_client::*`) with its own header set: `x-dgw-authtype`, `x-dgw-uuid`, `x-dgw-regionhint`, `x-dgw-deviceid`, `x-dgw-appid`, `x-dgw-fdid`, `x-dgw-version`, `x-dgw-loggingid`, `x-dgw-app-`, `x-dgw-appversion`, `x-dgw-metadatatags`, `x-dgw-server-region`, `x-dgw-issampledfortracing`, `x-dgw-streamtraceid`, `x-dgw-tier`, `x-dgw-osversion`, `x-dgw-mid`, plus `OAuth `, `https://gateway.facebook.com`, `StreamGroup:establishStream`, `Tunnel:establishStream`. The native client adds `x-dgw-mid` (machine ID) and `x-dgw-tier`, which the Kotlin client does not. The native header values and the `x-dgw-version` it sends were not recovered. [?]
- [V-java] DGW also carries FBNS push (`NotifGatewayDGWClientConfig`, `X.C14640rY`), presence (`DgwPresenceClientImpl`), chatd (`DGWPluginSessionImpl`, `libchatddgw-jni`, flag `enableDGWForChatd`) and GraphQL request streams (`com.facebook.realtime.requeststream.*`, stream group chosen by `StreamGroupSelector`, default group name `default_streamgroup`).
- [V-java] MSYS (Lightspeed) over DGW: `com.facebook.distribgw.client.msys.DgwNetworkSessionPluginImpl` (`libmsysdgw-jni`) exposes `startConnectionForFbUserImpl(userId, token, …)`. The call site is `X.1MV`, where `userId` and `token` come from `UserTokenCredentials(viewerContext.mUserId, viewerContext.mAuthToken)`. [V-native] `libstartup.so` registers a DGW stream group named `lightspeed` (`_DgwMsysResolveGroup`, `_DgwMsysFindGroup`, `DgwNetworkSessionPlugin`), the same group name the bridge uses for Instagram.

### 1.3 Lightspeed over MQTT

[V-java] `/ls_req` (178) and `/ls_resp` (179) are in the topic table, the same topics the web client uses. [V-native] The sync table schema in `libstartup.so` has a `use_dgw` flag and `use_dgw_db_id_task_labels` per task. [I] Messenger can run Lightspeed sync over either MQTT `/ls_req` or the DGW `lightspeed` group, chosen per task or database id.

### 1.4 User agent

`X.0CW.A02()` builds the string. It has the form `[FBAN/Orca-Android;FBAV/589.0.0.118.98;FBBV/1127916458;FBDM/{density=…,width=…,height=…};FBLC/<locale>;FBCR/<carrier>;FBMF/<manufacturer>;FBBD/<brand>;FBPN/com.facebook.orca;FBDV/<model>;FBSV/<android release>;FBLR/<0|1>;…]`. [V-java] `FBAN` is `Orca-Android` (`AbstractC57798SQp`, `SQj`). `FBBV` is `AbstractC11770kh.A01` = 1127916458, while `versionCode` is `A00` = 347826170.

### 1.5 Identifiers

- [V-java] `device_id` is a random UUID (`X.C06I.A00().toString()`), generated by `X.C1N0` on first use and stored in shared prefs under `device_id` and `device_id_generate_timestamp`.
- [V-java] `family_device_id` comes from `X.C1RZ.A03(…)`, whose call is logged as `getUniquePhoneIdApi`. [I] It is the shared family device ID (`sfdid`) maintained by the device-ID library (`com.facebook.device_id`), which holds `sfdid`, `sfdid_generated_timestamp`, `sfdid_generator_pkg`. It is a UUID shared across Meta apps on the same device.
- [V-java] `machine_id` is read from the pref key `auth_machine_id` (`X.C1MH`), passed as `mid` to DGW config and as the integrity machine ID header. [V-native] `x-dgw-mid`.

## 2. The "Open Messenger" subscription on native

### 2.1 What the app calls these things

- [V-java] The sync-group table `com.meta.mdcore.config.MDCoreSyncEngineTarget` (MDCore sync engine) and the Messenger wrapper `X.1it`:

  | Enum name | Identifier | Sync group / database id |
  |---|---|---|
  | `FACEBOOK_OPEN_MESSAGING` (`X.1it` "open") | `facebook_open_messaging` | 1 |
  | `FACEBOOK_E2EE_MESSAGING` ("e2ee") | `facebook_e2ee_messaging` | 95 |
  | `FACEBOOK_COMMUNITY_MESSAGING` ("cm") | `facebook_community_messaging` | 104 |
  | `FACEBOOK_E2EE_MPS` ("e2ee_mps") | `e2ee_mps` | 209 |
  | `INSTAGRAM_NETWORK` | `instagram_network` | 223 |
  | `SLIDE_INSTAGRAM_NETWORK` | `slide_instagram_network` | 230 |
  | `INSTAGRAM_PENDING` | `instagram_pending` | 236 |
  | `FACEBOOK_PAPERPLANE` | `facebook_paperplane` | **237** |
  | `FACEBOOK_PAPERPLANE_E2EE` | `facebook_paperplane_e2ee` | 239 |
  | `WHATSAPP_BIZ_IGNITION` | `whatsapp_biz_ignition` | 240 |
  | `NO_SYNC` | `no_sync` | 242 |

  The Instagram 223 matches the bridge's `database: "223"` in `native_socket.go`. [I] The name `facebook_paperplane` with id 237 is the native counterpart of the web `WmiMessengerOpenIgnition` database 237. Basis: same numeric id, FB-prefixed, sits next to the Instagram ignition ids. The word "open" in `FACEBOOK_OPEN_MESSAGING` means non-E2EE (group 1 is the classic mailbox), not "Open Messenger".
- [V-java] Group 237 is barely wired in this build. The only reference outside the enum is `X.7H5`, a performance logger that fires when a `send_text` task executes for `FACEBOOK_PAPERPLANE`. No Java creates a sync manager for it. The Messenger sync managers (`MessengerMsysBasedMDCoreSyncManagerImpl`, `MessengerE2eeMpsMDCoreSyncManagerImpl`, `MergedOccamMpsSyncManager`, `MpsSyncManager`) cover groups 1, 95, 104 and 209 only. [I] 237 is present in the native engine and enum, but off or not yet rolled out in 589. The flag names that would switch it on were not found. MobileConfig uses numeric ids (for example `36310602710189247L`) and the names are not in the APK. [?]
- [V-java] `MDCoreSyncManagerImpl` (the engine that logs `triggerSyncWithIgnitionSyncManager with sequenceId: …, groupId …`) is constructed with `INSTAGRAM_NETWORK` by default (`createInstance`). [V-native] The string `ignition_sync` and `cha_ignition_plugin` are in `libstartup.so`.

### 2.2 Connect payload

- [V-java] `ServerSyncParams` (JSON serial names in `X.AA3`): `app_id`, `device_id`, `user_agent`, `timestamp`, `subscription_type`, `timezone_offset`, `bloks_versioning_id`, `snapshot_at_ms`, `snapshot_app_version`, optional `is_standalone_test_client`, `graphql_doc_id`, `subscribe_reason`, `graphql_variables`, `is_mdcore_pending_sync_enabled`, `snapshot_graphql_client_doc_id`, `snapshot_graphql_variables`, `mdcore_pending_sync_graphql_doc_id`, `apply_create_one_on_one_thread`. This is the object behind the bridge's `sync_params` (`user_agent`, `snapshot_at_ms`, `snapshot_app_version`, `prevalidated_graphql_doc_id`). The only construction site in Messenger code is JSON deserialization, so the Messenger values (doc ids, `app_id`) are not in Java. [?] `MDCoreSyncManagerImpl.triggerSyncWithSequenceId(seqId, ServerSyncParams, …)` takes the starting sequence ID and these params.
- [V-native] The native Lightspeed request builder in `libstartup.so` has these keys adjacent to `use_dgw`: `format`, `flatbuffer`, `last_applied_cursor`, `failure_count`, `network_epoch_failure_count`, `extras`, `data_trace_id`, `X-MSGR-Region`. The sync-state logging has `sync_params`, `sequence_id`, `initial_sequence_id`, `new_sequence_id`, `seq_id`, `db_id`, `sync_epoch_id`, `next_cursor`, `epoch mismatch`, `cursor mismatch`. The local `sync_groups` table (`group_id`, `current_cursor`, `sync_params`, `send_sync_params`, `region_hint`, `current_seq_id`, `sync_channel`, `failure_count`, …) holds per-database state.
- [I] The native connect payload for a Messenger database matches the bridge's Instagram payload with the database id replaced: `{"database":"<id>","epoch_id":…,"format":"flatbuffer","last_applied_cursor":"{\"seq_id\":N}","sync_params":"…","version":"…"}`, sent as a Lightspeed `Request` flatbuffer (`request_type` 2, `transport` 3 in the bridge) on the DGW `lightspeed` group. The `version` value for Messenger (the bridge sends `-2` for Instagram native, `-3` on web 237) was not recovered. [?] I could not see the literals `database`, `version` and `snapshot_at_ms` as separate strings in the native build. They are compiled into a JSON/flatbuffer builder.
- [?] "device ID derivation" for the Iris subscription: Instagram and web pass `device_id_for_iris_subscription` as a GraphQL variable. In Messenger the same variable is in the Pando schema (2.3). The Messenger device id is the plain app `device_id` UUID (1.5). [I] The Iris subscription device id is that value. Not confirmed from a call site.

### 2.3 How the starting sequence ID is fetched

- [V-java] GraphQL (Pando) schema asset `assets/modularsync-minimal-android_pando_flatbuffer_data.bin` contains these field names:
  - `get_fb_mailbox_for_iris_subscription(device_id_for_iris_subscription:$device_id_for_iris_subscription)`, returning `iris_inactive_subscription_uq_seq_id`.
  - `get_fb_mailbox` with `(device_id_for_iris_subscription:…,e2ee_enabled:true)`, `threads_by_folder(first:$thread_count,folder:$folder)`, `include_community_folders:true`, `system_folders:["MPLACE","JOBS","JOBS_V2","META_AI_THREAD","BUSINESS_SUPPORT","PENDING","CREATOR_AUTOMATED_REPLIES"]`.
  - `FBMailboxSnapshotResponse(params:$params)` with `snapshot_threads_with_messages`, `snapshot_timestamp_ms`, `(min_uq_seq_id:$min_uq_seq_id)`.
  - `mi_realtime_messaging_payloads(serialized_iris_deltas:$serialized_iris_deltas)`, `FBMessagingDefaultPayload`, `MessagingPayloadWithBumpThread`, `FBThreadPointQueryMessagingPayload`, `FBForceFetchMessagingPayload`, `FBLazyForceFetchMessagingPayload`, `FBLazyMessageForceFetchMessagingPayload`.
- [V-java] The one Java caller that names a query is `MessengerMDCoreInboxContactFetcher`: Pando request `MessengerMDCoreContactInboxSnapshotQuery`, root `get_fb_mailbox`, variables `folder`="INBOX", `threads_first`, `e2ee_enabled` (true for the E2EE group), `include_thread_centric_participants`. Other Pando query names in this area: `MPSPointQuery` (`get_e2ee_message_point_query`), `MPSRangeQuery` (`get_e2ee_message_range_query`), `MPSSurroundingQuery` (`get_e2ee_message_surrounding_query`). These are E2EE message-store queries.
- [?] Doc IDs: Pando requests are identified by query name and a hash in the flatbuffer asset, not by numeric doc id literals. No `FBMessengerOpenMailboxQuery` name exists in this build. The doc id values the native engine uses (`graphql_doc_id`, `snapshot_graphql_client_doc_id`) arrive via config.
- [V-java] Classic Iris, still present: `X.AbstractC48903ORp.A02` publishes JSON to `/messenger_sync_create_queue` with keys `queue_type` (`"m"` for messages, `"c"` contacts, `"v"` voip, `"p2p"` payments), `initial_titan_sequence_id`, `delta_batch_size`, `device_params`, `sync_api_version`, optional `entity_fbid`, `queue_params`. Deltas come on `/t_ms`, with `/messenger_sync_get_diffs` for catch-up and `/messenger_sync_ack`. For payments the sequence ID comes from the GraphQL `viewer() { peer_to_peer_payments { iris_sequence_id } }` (`FetchIrisSequenceIdMethod`).
- [V-java] When MDCore sits on top of MSYS, MDCore waits for the MSYS sequence id (`msys_seq_id_ready`, "MDCore was behind msys's sequence id", `RESNAPSHOT_REASON_MDCORE_BEHIND_MSYS`) and compares seq ids (`msysSeqIdComparison`). It logs `[QueueingProxy] Subscribed to Iris subscribedSeqId=… latestSeqId=…`. So for groups 1/95/104 the native MSYS engine does the Iris subscription and MDCore follows it.

## 3. Loading message content for threads outside the legacy mailbox

- [V-java] Messenger's MDCore does not fetch content over GraphQL for groups 1, 95 and 104. `MessengerMsysDbNetworkFetcher` (`com.facebook.messaging.modularsync.networkfetcher`) "hydrates" via the MSYS mailbox: `hydrateThreadListPage`, `hydrateMessageListPage`, `hydrateMessageIsland` call a `MailboxCore` API (`C25u`, `MailboxCoreJNI.dispatchVOOOOO(26, accountSession, threadKey, anchor, direction, …)`), then re-read the local CQL tables (`loadMdcoreThreadListPageWithParticipantsAndSyncGroupInfo`, `loadMdcoreThreadPointQueryWithParticipantsAndSyncGroupInfo[AndRecentMessages][V2]`). [I] The mailbox API issues a Lightspeed task over `/ls_req` or the DGW `lightspeed` group, and the response lands as deltas in the sync database. The task label for opcode 26 was not resolved. [?]
- [V-java] Thread-level fetches go through "TPQ" (thread point query), seen in the log strings `onSelectiveSyncTPQ`, `Failed to convert SelectiveSyncTPQ payload to deltas`, `community_container_selective_sync_remediation_*` and the `FBThreadPointQueryMessagingPayload` type. [I] A TPQ response is a payload of `serialized_iris_deltas` converted to deltas, and this is the path for communities (group 104), because the schema also has `FBMessagingViewerGroupCommunityThread` (`community_id`), `FBMsgrCommunityFolder`, `FBMessengerCommunityUserCreatedFolder`, and `community_updates`.
- [I] E2EE content (groups 95 and 209) is fetched with the Pando `MPS*Query` set (2.3). Basis: those queries exist, and `MessengerE2eeMpsNetworkFetcher` is the E2EE implementation of `MDCoreNetworkFetcher`. The query call sites were not traced.
- [V-java] The delta applicators are named `MDCoreAddJoinRequestsDeltaApplicator`, `MDCoreDeltaHandlingOrchestrator`, `MDCoreDeltaProcessor`. The delta containers are the Iris payload types in 2.3.

## 4. Login (high level)

- [V-java] App ID `256002347743983` is mapped to `com.facebook.orca` (`X.AbstractC97073hIp`: `A01.put("com.facebook.orca", "256002347743983")`). The embedded `assets/api_key.txt` is a signed token blob for an Amazon appstore app family, unrelated to Meta login. [V-java] The client token paired with the app ID is not stored as a plaintext literal in the Java.
- [V-java] Login is Bloks CAA: `com.bloks.www.bloks.caa.login.async.send_login_request`, `…auth_login_request`, `…process_client_data_and_redirect`, `com.bloks.www.caa.login.aymh_password_entry`, `com.bloks.www.caa.login.save-credentials`, `com.bloks.www.bloks.caa.passkey.assertion.async`, via `FbBloksActionRootQuery-<bloks app id>` on GraphQL. The REST route `auth/login` (`method/auth.login`) is still used for account-switcher logins (`AuthenticateSpectraMethod`: `credentials_type=spectra_account_switcher_login_access_token`, `format=json`). Password encryption tags in the app: `#PWD_MSGR`, `#PWD_FB4A`, `#PWD_INSTAGRAM`, `#PWD_ENC`, `#PWD_TRANSIENT`, `#PWD_TALK`. The `#PWD_MSGR` tag matches the bridge (`crypto.EncryptPassword`).
- [V-java] Kept identifiers: `device_id` (UUID), the family device id (`sfdid`), `auth_machine_id` (server-issued at login), access token + user id in the viewer context. Persisted as shared prefs (`device_id`, `sfdid`, `auth_machine_id`). Same three the bridge stores (`NativeSession`).
- [V-java] Graph hosts: `b-graph.facebook.com` (`$https://b-graph.facebook.com/graphql`), `graph.facebook.com`, `b-api.facebook.com`.

## Comparison with mautrix-meta

Files read: `pkg/instameow/native_socket.go`, `pkg/messagix/messengerlite.go`, `pkg/messagix/types/native_session.go`, `pkg/messagix/useragent/useragent.go`, `pkg/messagix/nativepush.go`, `pkg/messagix/messengerlite_sso.go` (main at `21a442f`).

- Instagram native socket template: Authorization header = base64url(`{"authorization": <token>}`), `X-Dgw-Authtype: 6:0`, `X-Dgw-Uuid`, `X-Dgw-Appid`, `X-Dgw-Appversion`, `X-Dgw-Deviceid`, `X-Dgw-Fdid`, `X-Dgw-Version: 9`, `X-Dgw-App-Stream-Group: lightspeed`, `X-Fb-Friendly-Name: StreamGroup:establishStream`, optional `X-Dgw-Regionhint`. Init payload `{"database":"223","epoch_id":…,"format":"flatbuffer","last_applied_cursor":…,"sync_params":…,"version":"-2"}`, wrapped in a flatbuffer `Request` (`request_type` 2, `transport` 3). Messenger's equivalents are in 1.2 and 2.2. Differences to expect for Messenger (verified in Java where marked): auth type `1` and `OAuth <token>` (Kotlin client), the `x-dgw-mid` header (native strings), and database ids 1/95/104/209 (or 237) in place of 223.
- `NativeSession` holds `AccessToken`, `AppID`, `DeviceID` (uuid), `FamilyDeviceID` (uuid), `MachineID`. These match 1.5 and section 4. It is used today for push registration (`nativepush.go`, `b-graph.facebook.com/me/register_push_tokens`) and media upload (`mediadl`). The bridge has no Messenger native realtime connection yet; `messagix/dgw` is used by the Instagram client.
- **Identity of the "Messenger Lite Android" login:** it is not Messenger Lite. `MessengerLiteAndroidAppID = 256002347743983` is the app ID of `com.facebook.orca` (section 4), and the user agent is `FBAN/Orca-Android;FBPN/com.facebook.orca`. The bridge is pretending to be the full Messenger app, version 587.0.0.54.96 / `FBBV/1111334203` (`MessengerLiteAndroidBuild = 347415355`). The current build is 589.0.0.118.98 / `FBBV` 1127916458 / `versionCode` 347826170. That app is still distributed (downloaded 2026-12-09).
- **Messenger Lite iOS login:** `MessengerLiteIOSAppID = 437626316973788`, `FBAN/MessengerLiteForiOS;FBAV/586.0.0.32.108`. Messenger Lite for iOS was shut down in 2020 and Messenger Lite for Android (`com.facebook.mlite`) on 18 September 2023 (TechCrunch, 2023-08-24; not independently verifiable from the APK). So the iOS flow impersonates an app that is no longer distributed. The version number it sends cannot match any real release of that app.
- Suggested native Messenger direction: reuse the Instagram socket with the Messenger Android identity. Items to confirm by traffic observation, which this analysis cannot do: the `version` field, whether group 1 or 237 is the right database for new chats, the Iris subscription query and its doc id, and the native `x-dgw-version`.

## Not recovered

- Doc ids of the Pando queries (identified by name and hash only).
- MobileConfig flag names behind `enableDGWForChatd`, MqttBypass, the sync-over-DGW decision, group 237 enablement (numeric ids only).
- The literal JSON of the native connect payload and its `version`.
- The task name of `MailboxCore` opcode 26 and the other mailbox hydration tasks.
- The values the native DGW client sends for `x-dgw-version` and `x-dgw-tier`.
