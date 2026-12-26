package connector

import (
	"go.mau.fi/util/l10n"
)

var L = l10n.NewNamespace("mautrix-meta")

var (
	msgFlowFacebookName                    = L.Define("login.flow.facebook.name", "facebook.com")
	msgFlowFacebookDescription             = L.Define("login.flow.facebook.description", "Login using cookies from facebook.com")
	msgFlowMessengerName                   = L.Define("login.flow.messenger.name", "messenger.com")
	msgFlowMessengerDescription            = L.Define("login.flow.messenger.description", "Login using cookies from messenger.com")
	msgFlowMessengerLiteIOSName            = L.Define("login.flow.messenger-lite.name", "Messenger iOS")
	msgFlowMessengerLiteIOSDescription     = L.Define("login.flow.messenger-lite.description", "Login with username/password using Messenger iOS API")
	msgFlowMessengerLiteAndroidName        = L.Define("login.flow.messenger-lite-android.name", "Messenger Android")
	msgFlowMessengerLiteAndroidDescription = L.Define("login.flow.messenger-lite-android.description", "Login with username/password using Messenger Android API")
	msgFlowMessengerHistoryName            = L.Define("login.flow.messenger-history-restore.name", "Restore encrypted history")
	msgFlowMessengerHistoryDescription     = L.Define("login.flow.messenger-history-restore.description", "Restore encrypted Messenger chat history for an existing login")

	msgStepCookiesInstructions           = L.Define("login.step.cookies.instructions", "Enter a JSON object with your cookies, or a cURL command copied from browser devtools.")
	msgStepPhoneCookiesInstructions      = L.Define("login.step.phone_cookies.instructions", "Sign in to Facebook in the browser to continue with your phone number.")
	msgStepCheckpointCookiesInstructions = L.Define("login.step.checkpoint_cookies.instructions", "Facebook needs you to complete a security check in the browser to continue signing in.")
	msgStepCheckpointReloginInstructions = L.Define("login.step.checkpoint_relogin.instructions", "Facebook ended the browser session. Enter your Facebook email or username and password to finish signing in.")
	msgStepInboxCookiesInstructions      = L.Define("login.step.inbox_cookies.instructions", "Facebook couldn't load your messages. Sign in to Messenger in the browser to continue.")
	msgStepCompleteInstructions          = L.Define(
		"login.step.complete.instructions", "Logged in as {name} ({id})",
		l10n.WithComment("name is the Facebook account's display name, id is its numeric user ID"),
	)

	msgStepHistoryRestoreInstructions                 = L.Define("login.step.history_restore.instructions", "Restore your encrypted Messenger chat history? You'll need your Messenger secure storage PIN.")
	msgStepHistoryCheckFailedInstructions             = L.Define("login.step.history_check_failed.instructions", "Couldn't check your saved history. Try again, or skip to continue without restoring history.")
	msgStepHistoryUnconfirmedInstructions             = L.Define("login.step.history_unconfirmed.instructions", "Messenger hasn't confirmed history setup yet. Try again, or skip to continue without restoring history.")
	msgStepHistoryRestoreUnavailableInstructions      = L.Define("login.step.history_restore_unavailable.instructions", "Messenger didn't start restoring history for this session. Sign in again to restore encrypted chat history.")
	msgStepHistoryPINLimitInstructions                = L.Define("login.step.history_pin_limit.instructions", "Your PIN was entered incorrectly too many times. Reset your PIN in Messenger on a device where your chats are available, then restore history again.")
	msgStepHistoryRecoveryCodeInstructions            = L.Define("login.step.history_recovery_code.instructions", "Enter your 40-character Messenger recovery code to restore encrypted chat history. Leave it empty to continue without restoring history.")
	msgStepHistoryRecoveryCodeOnlyInstructions        = L.Define("login.step.history_recovery_code_only.instructions", "Your encrypted chat history is protected with a recovery code instead of a PIN. Enter your 40-character recovery code to restore it, or leave it empty to continue without restoring history.")
	msgStepHistoryRecoveryCodeInvalidInstructions     = L.Define("login.step.history_recovery_code_invalid.instructions", "Enter your 40-character recovery code, or leave it empty to continue without restoring history.")
	msgStepHistoryRecoveryCodeFailedInstructions      = L.Define("login.step.history_recovery_code_failed.instructions", "Couldn't restore encrypted history with that recovery code. Check it and try again, or leave it empty to continue without restoring history.")
	msgStepHistoryRestoreBusyInstructions             = L.Define("login.step.history_restore_busy.instructions", "Encrypted chat history is already being restored. Wait a moment and try again.")
	msgStepHistoryNoBackupInstructions                = L.Define("login.step.history_no_backup.instructions", "Messenger has no encrypted chat history backup for this account.")
	msgStepHistoryRestoredInstructions                = L.Define("login.step.history_restored.instructions", "Restored encrypted chat history.")
	msgStepHistoryAlreadyRestoredInstructions         = L.Define("login.step.history_already_restored.instructions", "Encrypted chat history is already restored.")
	msgStepHistorySkippedInstructions                 = L.Define("login.step.history_skipped.instructions", "Skipped restoring encrypted chat history.")
	msgStepHistoryNotRestoredInstructions             = L.Define("login.step.history_not_restored.instructions", "Continued without restoring encrypted chat history.")
	msgStepHistorySaveFailedInstructions              = L.Define("login.step.history_save_failed.instructions", "Couldn't save history setup. Try again.")
	msgStepHistoryQueueFailedInstructions             = L.Define("login.step.history_queue_failed.instructions", "Couldn't queue your saved history. Try again.")
	msgStepHistoryRecoveryCodeSaveFailedInstructions  = L.Define("login.step.history_recovery_code_save_failed.instructions", "Couldn't save history setup. Leave the recovery code empty to retry saving it.")
	msgStepHistoryRecoveryCodeQueueFailedInstructions = L.Define("login.step.history_recovery_code_queue_failed.instructions", "Couldn't queue your saved history. Leave the recovery code empty to try again.")
	msgFieldHistoryOptionRecoveryCode                 = L.Define("login.field.history.option.recovery_code", "Restore with recovery code")
	msgFieldRecoveryCodeName                          = L.Define("login.field.recovery_code.name", "Recovery code")
	msgFieldHistoryName                               = L.Define("login.field.history.name", "Encrypted chat history")
	msgFieldHistoryOptionRestore                      = L.Define("login.field.history.option.restore", "Restore encrypted chat history")
	msgFieldHistoryOptionSkip                         = L.Define("login.field.history.option.skip", "Skip")

	msgStepHistoryPINInstructions              = L.Define("login.step.history_pin.instructions", "Enter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history.")
	msgStepHistoryPINInvalidInstructions       = L.Define("login.step.history_pin_invalid.instructions", "Enter your six-digit PIN, or leave it empty to continue without restoring history.\n\nEnter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history.")
	msgStepHistoryPINRestoreFailedInstructions = L.Define("login.step.history_pin_restore_failed.instructions", "Couldn't restore encrypted history. You can leave the PIN empty to continue without restoring history.\n\nEnter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history.")
	msgStepHistoryPINWrongInstructions         = L.DefinePlural(
		"login.step.history_pin_wrong.instructions", "attempts",
		"Couldn't verify your PIN. Messenger reports {attempts} attempt remaining.\n\nEnter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history.",
		"Couldn't verify your PIN. Messenger reports {attempts} attempts remaining.\n\nEnter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history.",
	)
	msgStepHistoryPINSaveFailedInstructions  = L.Define("login.step.history_pin_save_failed.instructions", "Couldn't save history setup. Leave the PIN empty to retry saving it.\n\nEnter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history.")
	msgStepHistoryPINQueueFailedInstructions = L.Define("login.step.history_pin_queue_failed.instructions", "Couldn't queue your saved history. Leave the PIN empty to try again.\n\nEnter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history.")
	msgFieldPINName                          = L.Define("login.field.pin.name", "Secure storage PIN")
)
