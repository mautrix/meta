package connector

import (
	"slices"
	"strings"
	"time"

	"go.mau.fi/util/l10n"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

var cmdToggleEncryption = &commands.FullHandler{
	Func: fnToggleEncryption,
	Name: "toggle-encryption",
	Help: commands.HelpMeta{
		Section:     commands.HelpSectionChats,
		Description: "Toggle Messenger-side encryption for the current room",
	},
	RequiresPortal: true,
	RequiresLogin:  true,
}

func fnToggleEncryption(ce *commands.Event) {
	if ce.Portal.RoomType != database.RoomTypeDM {
		ce.Reply("Only private chats can be toggled between encrypted and unencrypted")
		return
	}
	login, _, err := ce.Portal.FindPreferredLogin(ce.Ctx, ce.User, false)
	if err != nil {
		ce.Reply("Failed to find login for room")
		ce.Log.Err(err).Msg("Failed to find login for room")
		return
	}
	cli := login.Client.(*MetaClient)
	meta := ce.Portal.Metadata.(*metaid.PortalMetadata)
	if meta.ThreadType.IsWhatsApp() {
		meta.ThreadType = table.ONE_TO_ONE
		ce.Reply("Messages in this room will now be sent unencrypted over Messenger")
	} else {
		if len(ce.Args) == 0 || ce.Args[0] != "--force" {
			threadID := metaid.ParseFBPortalID(ce.Portal.ID)
			_, err = cli.CreateWhatsAppDM(ce.Ctx, threadID, time.Now())
			if err != nil {
				ce.Log.Err(err).Msg("Failed to create WhatsApp thread")
				ce.Reply("Failed to create WhatsApp thread")
			}
		}
		meta.ThreadType = table.ENCRYPTED_OVER_WA_ONE_TO_ONE
		ce.Reply("Messages in this room will now be sent encrypted over WhatsApp")
	}
	err = ce.Portal.Save(ce.Ctx)
	if err != nil {
		ce.Log.Err(err).Msg("Failed to update portal in database")
	}
}

var cmdRestoreHistory = &commands.FullHandler{
	Func: fnRestoreHistory,
	Name: "restore-history",
	Help: commands.HelpMeta{
		Section:     commands.HelpSectionAuth,
		Description: "Restore encrypted Messenger chat history with your secure storage PIN or recovery code",
		Args:        "<_PIN or recovery code_>",
	},
	RequiresLogin: true,
}

var cmdResetHistory = &commands.FullHandler{
	Func: fnResetHistory,
	Name: "reset-history",
	Help: commands.HelpMeta{
		Section:     commands.HelpSectionAuth,
		Description: "Forget the encrypted Messenger chat history setup so it can be restored again",
		Args:        "[--force]",
	},
	RequiresLogin: true,
}

func getHistoryClient(ce *commands.Event) *MetaClient {
	logins := ce.User.GetUserLogins()
	slices.SortFunc(logins, func(a, b *bridgev2.UserLogin) int {
		return strings.Compare(string(a.ID), string(b.ID))
	})
	if defaultLogin := ce.User.GetDefaultLogin(); defaultLogin != nil {
		logins = append([]*bridgev2.UserLogin{defaultLogin}, logins...)
	}
	for _, login := range logins {
		if client, ok := login.Client.(*MetaClient); ok && client.LoginMeta.Platform.IsMessenger() && client.Main.Config.E2EEBackfill {
			return client
		}
	}
	ce.Reply("Encrypted chat history isn't available for your logins")
	return nil
}

func fnRestoreHistory(ce *commands.Event) {
	if len(ce.Args) == 0 {
		ce.Reply("**Usage:** `$cmdprefix restore-history <PIN or recovery code>`")
		return
	}
	ce.Redact()
	client := getHistoryClient(ce)
	if client == nil {
		return
	} else if client.canBackfillEncrypted() {
		ce.Reply("Encrypted chat history is already restored")
		return
	} else if !client.IsLoggedIn() {
		ce.Reply("Log in to Messenger again before restoring encrypted chat history")
		return
	} else if client.restoringHistory.Load() {
		ce.Reply("Encrypted chat history is already being restored")
		return
	}
	secret := strings.Join(ce.Args, "")
	option := historyOptionRecoveryCode
	if historyPINPattern.MatchString(secret) {
		option = historyOptionRestore
	}
	login := &MessengerHistoryLogin{historyRelogin: true, historyComplete: &bridgev2.LoginStep{
		Type:           bridgev2.LoginStepTypeComplete,
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: client.UserLogin.ID, UserLogin: client.UserLogin},
	}}
	step, err := login.SubmitUserInput(ce.Ctx, map[string]string{"history": option})
	if err == nil && step.StepID == historyPINStepID {
		step, err = login.SubmitUserInput(ce.Ctx, map[string]string{"pin": secret})
	} else if err == nil && step.StepID == historyRecoveryCodeStepID && option == historyOptionRecoveryCode {
		step, err = login.SubmitUserInput(ce.Ctx, map[string]string{"recovery_code": secret})
	}
	switch {
	case err != nil:
		ce.Reply("Failed to restore encrypted chat history: %v", err)
	case step.Type == bridgev2.LoginStepTypeComplete && !step.Instructions.IsZero():
		ce.Reply("%s", step.Instructions.String())
	case step.Type == bridgev2.LoginStepTypeComplete && client.canBackfillEncrypted():
		ce.Reply("Restored encrypted chat history")
	case step.Type == bridgev2.LoginStepTypeComplete:
		ce.Reply("No encrypted chat history backup found")
	case step.StepID == historyRecoveryCodeStepID && option == historyOptionRestore:
		ce.Reply("Your encrypted chat history is protected with a recovery code. Use `$cmdprefix restore-history <recovery code>` instead.")
	case step.Instructions.Key == msgStepHistoryRestoreBusyInstructions.Message().Key:
		ce.Reply("Encrypted chat history is already being restored")
	case step.Instructions.Key == msgStepHistoryUnconfirmedInstructions.Message().Key:
		ce.Reply("Messenger hasn't confirmed the history setup yet. Try again later, or use `$cmdprefix reset-history` to start over.")
	case step.Instructions.Key == msgStepHistoryPINWrongInstructions.Render(l10n.Params{"attempts": 1}).Key:
		message, _, _ := strings.Cut(step.Instructions.String(), "\n\n")
		ce.Reply("%s", message)
	case step.Instructions.Key == msgStepHistoryRecoveryCodeInvalidInstructions.Message().Key:
		ce.Reply("Enter your six-digit PIN or 40-character recovery code")
	case step.Instructions.Key == msgStepHistoryRecoveryCodeFailedInstructions.Message().Key:
		ce.Reply("Couldn't restore encrypted chat history with that recovery code. Check the code and try again.")
	default:
		ce.Reply("Failed to restore encrypted chat history, try again later")
	}
}

func fnResetHistory(ce *commands.Event) {
	client := getHistoryClient(ce)
	if client == nil {
		return
	} else if client.canBackfillEncrypted() && (len(ce.Args) == 0 || ce.Args[0] != "--force") {
		ce.Reply("Encrypted chat history is already restored. Use `$cmdprefix reset-history --force` to forget it anyway. The history device stays on your Messenger account.")
		return
	}
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = nil
	client.LoginMeta.HistorySkipped = false
	err := client.UserLogin.Save(ce.Ctx)
	client.backfillLock.Unlock()
	if err != nil {
		ce.Log.Err(err).Msg("Failed to reset Messenger history setup")
		ce.Reply("Failed to reset encrypted chat history setup")
		return
	}
	ce.Reply("Reset encrypted chat history setup. Use `$cmdprefix restore-history <PIN or recovery code>` to restore it.")
}
