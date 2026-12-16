# v26.12

* Switched Instagram Android logins to use the Android API.
* Added support for polls and view-once media on Instagram Android logins.
* Added support for importing sticker packs.
* Added support for sending `@room` to Instagram groups.
* Added automatic downscaling when sending large GIFs to unencrypted Messenger
  or Instagram chats.
* Added automatic retries for some errors when sending to Instagram.
* Moved proxy URL config to top level config shared with bridgev2.
* Changed chat info event handling to try to associate the events with the
  ghost of the user who made the change.
* Changed broadcast channels to be read-only on Matrix.
* Various fixes to native login on Instagram and Messenger.
* Fixed left groups not being removed from Matrix automatically.
* Fixed registering e2ee device after an API change on the Messenger side.
* Fixed receiving unencrypted group messages for some accounts that Messenger
  has switched to a new API.
* Fixed incorrect image size limits when sending to unencrypted Messenger chats.
* Fixed converted voice messages having an incorrect size in file info.
* Fixed marketplace portals not being created automatically.
* Fixed blocking users on Instagram.
* Fixed refreshing direct media URLs for encrypted historical media.

# v26.11

* Added support for polls on Messenger.
* Added handling for forced resync events from Messenger.
* Added config option for enabling/disabling encrypted Messenger backfill.
* Added support for fetching all encrypted Messenger chats instead of only
  the most recent page that's pushed automatically.
* Added support for uploading sent messages to Messenger's encrypted history
  backup.
* Added timeout for sending read receipts to avoid blocking on them.
* Added streaming sidecar and thumbnail to videos sent to encrypted Messenger
  chats to ensure they render properly on the mobile clients.
* Added trimming of trailing data in PNGs, as Messenger mobile clients refuse
  to render such images.
* Added placeholder bridging for undecryptable messages from Messenger.
* Added bridging for new type of chat delete in encrypted Messenger chats.
* Improved Instagram and Messenger mobile login flows.
* Increased timeout for responses inside the DGW socket.
* Increased request timeout when uploading attachments to Meta.
* Disabled bridging empty admin/server notice messages from Meta.
* Changed Instagram event handling to drop events that repeatedly throw an error.
* Changed Instagram reel/story/etc handling to unwrap `l.facebook.com` links
  in captions.
* Changed GraphQL requests to ignore errors that also include the requested data.
* Changed encrypted chat backfill to ignore messages that fail to parse instead
  of failing the entire backfill.
* Fixed empty portal rooms sometimes being created when Messenger pushes info
  for an unknown group chat.
* Fixed accepting unencrypted (group) message requests from Messenger.
* Fixed media caption edits from Messenger dropping the media.
* Fixed direct media URLs for Facebook media not being refreshed properly.
* Fixed Instagram socket reconnect backoff not being capped properly.
* Fixed potential map write panics in bridge state info and cookie storage.
* Fixed marking encrypted Messenger as read not working for some accounts.
* Fixed encrypted Messenger message conversion dropping file names when direct
  media is enabled.
* Fixed handling member events from Instagram that don't include thread info.
* Fixed Instagram chat deletes being marked as failed if the hide request fails
  after successfully leaving.
* Fixed Instagram chats sometimes reappearing shortly after being deleted.
* Fixed bridging stories, which broke after the API endpoint changed.

# v26.10

* Added support for backfilling encrypted Messenger chat history.
  * Note: older unencrypted history will no longer be backfilled, but may be
    re-added in a future release.
* Added Instagram Android login flow, which can be used via bot commands too.
* Added support for blocking and unblocking users on Instagram and Messenger.
* Added support for leaving Messenger groups.
* Improved Instagram and Messenger mobile login flows.
* Fixed portals being recreated sometimes after leaving a group on Instagram.
* Fixed sending edits of formatted messages to Instagram.
* Fixed backfilling Instagram chats if the bridge is offline for a long time.

# v26.09

* Bumped minimum Go version to 1.26.
* Added support for downloading reels after bridging with the unresolved media
  provisioning API.
* Re-added periodic reconnects for Instagram bridge.
* Changed message send errors on Instagram to only show the error message from
  Instagram servers.
* Added support for password login for Instagram.
  * Note that this may still require a webview and can therefore only be used
    via mautrix-manager, not bot commands.
* Added support for push registrations for encrypted chats when logged in using
  the Messenger Android flow.
* Improved Messenger mobile login modes.

# v26.08.1

* Fixed connecting after a breaking change on the Messenger servers.

# v26.08

* Removed Instagram support from the mautrix-meta bridge.
  Only mautrix-instagram can be used for Instagram now.
* Added notices for calls from Instagram.
* Improved iOS Messenger login mode and added Android Messenger as an option.
* Fixed Instagram ghost profiles not being updated when receiving a message.
* Fixed bridging edits from Instagram.

# v26.07

* Updated Docker image to Alpine 3.24.
* Added new Instagram bridge.
  * Existing bridges configured with `mode: instagram` can seamlessly switch to
    the new bridge by just replacing the binary (`mautrix-meta` →
    `mautrix-instagram`) or Docker image (still `dock.mau.dev/mautrix/meta`, but
    with an `ig-` prefix for the tag, e.g. `:ig-latest` or `:ig-v26.07`).
  * The old bridge can still be used for Instagram, but only on this release.
    After this release, mautrix-meta can only be used for Messenger.
  * More details can be found in the [release post](https://mau.fi/blog/2026-07-mautrix-release/#new-instagram-bridge).
* Added support for bridging text formatting.
* Removed support for bridging typing notifications in legacy Instagram bridge.

# v26.06

* Fixed connecting to Instagram again.
  * Note: a future update may split Facebook and Instagram into separate bridges
    again, as it appears that Meta has abandoned their plans to unify their
    messengers and are now moving to different protocols again.
* Improved iOS Messenger login mode.
* Fixed downloading videos in cases where the FB server doesn't allow `Range`
  requests.
* Fixed handling 400 disconnect code from WhatsApp socket.

# v26.05.1

* Fixed connecting to Instagram after an app ID change broke it.

# v26.05

* Changed connection code 24 to use transient disconnect state instead of
  unknown error when the bridge auto-reconnects.
* Fixed more bugs with iOS Messenger login mode.

# v26.04

* Added support for backfilling missed messages in marketplace chats.
* Added subspace for marketplace chats.
* Added support for more encrypted message types.
* Added support for changing Instagram group avatars from Matrix.
* Changed connection state caching to allow using cached state even if the
  bridge didn't exit cleanly.
* Fixed bridge getting stuck instead of reporting an error for certain sync
  errors returned by Facebook servers.
* Fixed various bugs with iOS Messenger login mode.
* Fixed sending GIFs to encrypted chats.
* Removed option to use encrypted chats on Instagram.

# v26.02

* Bumped minimum Go version to 1.25.
* Added retrying for 5xx responses from Meta.
* Added auto-reconnect for WhatsApp connection used for encrypted chats.
* Added support for refreshing media URLs when using direct media.
* Added experimental iOS Messenger login mode, which doesn't require using a
  browser.
* Added option to backfill all chats instead of only the most recent 20.
* Added support for adding and removing participants in groups.
* Adjusted backfill message fetching and probably added more bugs.
* Changed starting chats to default to encrypted DMs on Messenger.

# v25.12

* Updated Docker image to Alpine 3.23.
* Added support for changing unencrypted group names and avatars.
* Added option to stop view-once media being bridged.
* Changed thumbs-up stickers to be bridged as the emoji even in unencrypted
  chats to be consistent with encrypted ones.
* Fixed false negatives when editing messages if the server lies about the
  result.
* Fixed Instagram logins getting stuck disconnected in some cases after internal
  errors on Meta's servers.
* Fixed duplicate attachments being bridged when the server sends duplicate
  attachments in a message for no apparent reason.

# v25.11

* Added workaround for users who are unable to send videos even on the native
  Instagram website.
* Fixed bridge connection failing with certain FB/IG accounts.
* Fixed bridging animated webp images received in encrypted chats.

# v25.10

* Switched to calendar versioning.
* Removed legacy provisioning API and database legacy migration.
  Upgrading directly from versions prior to v0.4.0 is not supported.
  * If you've been using the bridge since before v0.4.0 and have prevented the
    bridge from writing to the config, you must either update the config
    manually or allow the bridge to update it for you **before** upgrading to
    this release (i.e. run v0.5.3 once with config writing allowed).
* Added support for bridging replies to Facebook stories in encrypted chats.
* Added support for disappearing messages in encrypted chats.
* Added support for typing notifications in all directions.
* Added initial support for creating unencrypted groups.

# v0.5.3 (2025-08-16)

* Deprecated legacy provisioning API. The `/_matrix/provision/v1` endpoints will
  be deleted in the next release.
* Bumped minimum Go version to 1.24.
* Added automatic refresh if sending media fails with please reload page error.
* Added time limit for using cached connection states.

# v0.5.2 (2025-07-16)

* Fixed handling some types of GraphQL errors.
* Fixed LSVersion finding error on some accounts.

# v0.5.1 (2025-06-16)

* Fixed deadlock on websocket disconnect (introduced in v0.5.0).

# v0.5.0 (2025-06-16)

* Added option to reconnect faster after restart by caching connection state.
* Added option to allow both Messenger and Facebook login without allowing
  Instagram.
* Added basic support for direct media.
* Added placeholders for encrypted messages on Instagram.
* Updated Docker image to Alpine 3.22.
* Changed Instagram reel bridging to never include caption.
* Fixed detecting some types of logouts.

# v0.4.6 (2025-04-16)

* Fixed bridging own read status in encrypted chats.
* Fixed proxy not being used during login.

# v0.4.5 (2025-03-16)

* Added experimental fix for fetching missing names in encrypted chats.
* Added fallback for unsupported encrypted messages.

# v0.4.4 (2025-02-16)

* Bumped minimum Go version to 1.23.
* Added support for signaling supported features to clients using the
  `com.beeper.room_features` state event.
* Added auto-reconnect for certain uncommon error cases.
* Fixed replies with images including an extra blank message.

# v0.4.3 (2024-12-16)

* Fixed PNGs with certain color models failing to render on native apps
  (by automatically converting all PNGs to NRGBA).
* Fixed failed message sends not triggering an error message in certain cases.
* Updated Docker image to Alpine 3.21.

# v0.4.2 (2024-11-16)

* No notable changes

# v0.4.1 (2024-10-16)

* Fixed bridging newlines in messages from Meta that include user mentions.
* Added option to apply proxy settings to media downloads.

# v0.4.0 (2024-09-16)

* Bumped minimum Go version to 1.22.
* Rewrote bridge using bridgev2 architecture.
  * It is recommended to check the config file after upgrading. If you have
    prevented the bridge from writing to the config, you should update it
    manually.

# v0.3.2 (2024-07-16)

* Fixed own ghost user's avatar being reset on bridge restart.
* Added automatic reconnect on WhatsApp 415 errors.
* Improved fallback messages for some message types.

# v0.3.1 (2024-05-16)

* Added option to disable fetching XMA media (reels and such) entirely.
  * The URL to the reel will be included in the caption when fetching is
    disabled.
* Added periodic refresh to avoid refresh errors when sending media.
* Fixed many different cases of media uploads failing.
* Fixed sending replies in encrypted chats.

# v0.3.0 (2024-04-16)

* Added mautrix-facebook database migration utility
  (see [docs](https://docs.mau.fi/bridges/go/meta/facebook-migration.html) for more info).
* Added support for automatically detecting when Messenger force-enables
  encryption in a chat (rather than having to wait for the first incoming
  message).
* Added bridging of chat deletes from Meta to Matrix.
* Changed reel handling to include URL in caption in addition to the
  `external_url` field if downloading the full video fails.
* Started ignoring weird sync timeouts from Messenger that don't break anything.
* Fixed uploading media when Meta servers return the media ID as a string.
* Fixed messages being double encrypted in legacy backfill.
* Fixed backfilled messages not having appropriate `fi.mau.double_puppet_source` key.
* Fixed searching for Messenger users.

# v0.2.0 (2024-03-16)

* Added retries if HTTP requests to Meta fail.
* Added link preview bridging from Meta in [MSC4095] format.
* Added proper handling for some errors in CAT refreshing
  and media uploads to Meta.
* Made initial connection less hacky.
* Reduced number of required cookies.
* Fixed handling some types of Instagram reel shares.
* Fixed WhatsApp voice message bridging.
* Fixed handling edits from WhatsApp.

[MSC4095]: https://github.com/matrix-org/matrix-spec-proposals/pull/4095

# v0.1.0 (2024-02-16)

Initial release.
