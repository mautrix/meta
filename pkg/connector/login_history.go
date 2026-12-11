package connector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"go.mau.fi/util/l10n"
	"go.mau.fi/whatsmeow/store"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

type MessengerHistoryLogin struct {
	historyComplete *bridgev2.LoginStep
	historyBackup   *securehistory.Backup
	historyRestored bool
	historyRelogin  bool
}

const historyOptionRestore = "restore"
const historyOptionRecoveryCode = "recovery_code"
const historyOptionSkip = "skip"
const historyPINStepID = "fi.mau.meta.history_pin"
const historyRecoveryCodeStepID = "fi.mau.meta.history_recovery_code"

var historyPINPattern = regexp.MustCompile(`^[0-9]{6}$`)
var historyRecoveryCodePattern = regexp.MustCompile(fmt.Sprintf(`^[0-9A-Za-z \-]{%d,60}$`, securehistory.RecoveryCodeLength))
var historyRecoveryCodeValuePattern = regexp.MustCompile(fmt.Sprintf(`^[0-9A-Za-z]{%d}$`, securehistory.RecoveryCodeLength))
var historyRecoveryCodeCleaner = strings.NewReplacer(" ", "", "-", "")

var errHistoryRestoreBusy = errors.New("encrypted history is already being restored")

func historyRestoreStep(instructions l10n.Message) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       "fi.mau.meta.history_restore",
		Instructions: instructions,
		UserInputParams: &bridgev2.LoginUserInputParams{
			Fields: []bridgev2.LoginInputDataField{{
				Type: bridgev2.LoginInputFieldTypeSelect,
				ID:   "history",
				Name: msgFieldHistoryName.Message(),
				Options: []bridgev2.LoginInputOption{
					{Value: historyOptionRestore, Label: msgFieldHistoryOptionRestore.Message()},
					{Value: historyOptionRecoveryCode, Label: msgFieldHistoryOptionRecoveryCode.Message()},
					{Value: historyOptionSkip, Label: msgFieldHistoryOptionSkip.Message()},
				},
			}},
		},
	}
}

func historyPINStep(instructions l10n.Message) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       historyPINStepID,
		Instructions: instructions,
		UserInputParams: &bridgev2.LoginUserInputParams{
			Fields: []bridgev2.LoginInputDataField{{
				Type:      bridgev2.LoginInputFieldTypePassword,
				ID:        "pin",
				Name:      msgFieldPINName.Message(),
				Optional:  true,
				Pattern:   historyPINPattern.String(),
				MinLength: 6,
				MaxLength: 6,
			}},
		},
	}
}

func historyRecoveryCodeStep(instructions l10n.Message) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       historyRecoveryCodeStepID,
		Instructions: instructions,
		UserInputParams: &bridgev2.LoginUserInputParams{
			Fields: []bridgev2.LoginInputDataField{{
				Type:      bridgev2.LoginInputFieldTypeToken,
				ID:        "recovery_code",
				Name:      msgFieldRecoveryCodeName.Message(),
				Optional:  true,
				Pattern:   historyRecoveryCodePattern.String(),
				MinLength: securehistory.RecoveryCodeLength,
			}},
		},
	}
}

func (m *MessengerHistoryLogin) historySecretStep(recoveryCode bool) *bridgev2.LoginStep {
	if recoveryCode {
		return historyRecoveryCodeStep(msgStepHistoryRecoveryCodeInstructions.Message())
	} else if !m.historyBackup.HasPIN() {
		return historyRecoveryCodeStep(msgStepHistoryRecoveryCodeOnlyInstructions.Message())
	}
	return historyPINStep(msgStepHistoryPINInstructions.Message())
}

func (m *MessengerHistoryLogin) startHistory(ctx context.Context, complete *bridgev2.LoginStep) (*bridgev2.LoginStep, error) {
	client := complete.CompleteParams.UserLogin.Client.(*MetaClient)
	if client.encryptedHistoryState() == encryptedHistorySkipped {
		m.historyComplete = complete
		return complete, nil
	}
	return m.offerHistory(complete), nil
}

func (m *MessengerHistoryLogin) offerHistory(complete *bridgev2.LoginStep) *bridgev2.LoginStep {
	m.historyComplete = complete
	client := complete.CompleteParams.UserLogin.Client.(*MetaClient)
	if client.canBackfillEncrypted() || !client.Main.Config.E2EEBackfill {
		return complete
	} else if client.historyDevice() != nil {
		return historyRestoreStep(msgStepHistoryUnconfirmedInstructions.Message())
	}
	return historyRestoreStep(msgStepHistoryRestoreInstructions.Message())
}

type MessengerHistoryRestore struct {
	MessengerHistoryLogin
}

var _ bridgev2.LoginProcessWithOverride = (*MessengerHistoryRestore)(nil)
var _ bridgev2.LoginProcessUserInput = (*MessengerHistoryRestore)(nil)

var (
	errHistoryRestoreNoLogin      = bridgev2.RespError{ErrCode: "FI.MAU.META_HISTORY_RESTORE_NO_LOGIN", Err: "Choose the Messenger account to restore encrypted chat history for", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUnsupported}
	errHistoryRestoreUnsupported  = bridgev2.RespError{ErrCode: "FI.MAU.META_HISTORY_RESTORE_UNSUPPORTED", Err: "Encrypted chat history can only be restored for Messenger accounts", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUnsupported}
	errHistoryRestoreDisconnected = bridgev2.RespError{ErrCode: "FI.MAU.META_HISTORY_RESTORE_DISCONNECTED", Err: "Reconnect this Messenger account before restoring encrypted chat history", StatusCode: http.StatusBadRequest, LoginErrorKind: mautrix.LoginErrorKindUserAccount}
)

func (m *MessengerHistoryRestore) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return nil, errHistoryRestoreNoLogin
}

func (m *MessengerHistoryRestore) StartWithOverride(ctx context.Context, override *bridgev2.UserLogin) (*bridgev2.LoginStep, error) {
	client, ok := override.Client.(*MetaClient)
	if !ok || !client.LoginMeta.Platform.IsMessenger() {
		return nil, errHistoryRestoreUnsupported
	} else if !client.IsLoggedIn() {
		return nil, errHistoryRestoreDisconnected
	}
	m.historyRelogin = true
	return m.offerHistory(&bridgev2.LoginStep{
		Type:           bridgev2.LoginStepTypeComplete,
		StepID:         LoginStepIDComplete,
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: override.ID, UserLogin: override},
	}), nil
}

func (m *MessengerHistoryRestore) Cancel() {}

func (m *MessengerHistoryLogin) confirmHistory(ctx context.Context, client *MetaClient, device *securehistory.Device) (*bridgev2.LoginStep, error) {
	if !client.restoringHistory.CompareAndSwap(false, true) {
		return historyRestoreStep(msgStepHistoryRestoreBusyInstructions.Message()), nil
	}
	defer client.restoringHistory.Store(false)
	if client.canBackfillEncrypted() {
		return m.finishHistory(ctx)
	}
	cli, _, err := waitForHistoryE2EE(ctx, client)
	if err == nil {
		err = m.addHistoryDevice(ctx, client, cli, &securehistory.Enrollment{Device: device, Info: device.Enrollment})
	}
	if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to confirm Messenger encrypted history enrollment")
		if respErr := m.abortLogin(ctx, client, err); respErr != nil {
			return nil, respErr
		} else if client.historyDevice() == nil {
			return historyRestoreStep(msgStepHistoryRestoreInstructions.Message()), nil
		}
		return historyRestoreStep(msgStepHistoryUnconfirmedInstructions.Message()), nil
	}
	return m.finishHistory(ctx)
}

func (m *MessengerHistoryLogin) lookupHistory(ctx context.Context, client *MetaClient, recoveryCode bool) (*bridgev2.LoginStep, error) {
	cli, _, err := waitForHistoryE2EE(ctx, client)
	if err == nil {
		m.historyBackup, err = cli.GetSecureHistoryClient().GetBackup(ctx)
	}
	if errors.Is(err, securehistory.ErrNoBackup) {
		client.UserLogin.Log.Info().Msg("Messenger account has no encrypted history backup")
		step := *m.historyComplete
		step.Instructions = msgStepHistoryNoBackupInstructions.Message()
		m.historyComplete = &step
		return m.skipHistory(ctx, client)
	} else if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to check Messenger encrypted history")
		if respErr := m.abortLogin(ctx, client, err); respErr != nil {
			return nil, respErr
		}
		return historyRestoreStep(msgStepHistoryCheckFailedInstructions.Message()), nil
	}
	client.UserLogin.Log.Info().Bool("has_pin", m.historyBackup.HasPIN()).Msg("Found Messenger encrypted history backup")
	return m.historySecretStep(recoveryCode), nil
}

func (m *MessengerHistoryLogin) skipHistory(ctx context.Context, client *MetaClient) (*bridgev2.LoginStep, error) {
	client.backfillLock.Lock()
	client.LoginMeta.HistorySkipped = true
	client.LoginMeta.HistoryDevice = nil
	err := client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to save skipped Messenger history")
	}
	client.sendEncryptedHistoryState()
	return m.historyComplete, nil
}

func (m *MessengerHistoryLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if m.historyComplete == nil {
		return nil, errors.New("sign in before restoring Messenger history")
	}
	client := m.historyComplete.CompleteParams.UserLogin.Client.(*MetaClient)
	if client.canBackfillEncrypted() {
		return m.finishHistory(ctx)
	}
	if choice, ok := input["history"]; ok {
		recoveryCode := choice == historyOptionRecoveryCode
		switch {
		case choice == historyOptionSkip:
			return m.skipHistory(ctx, client)
		case choice != historyOptionRestore && !recoveryCode:
			return historyRestoreStep(msgStepHistoryRestoreInstructions.Message()), nil
		case client.historyDevice() != nil:
			return m.confirmHistory(ctx, client, client.historyDevice())
		case m.historyBackup != nil:
			return m.historySecretStep(recoveryCode), nil
		default:
			return m.lookupHistory(ctx, client, recoveryCode)
		}
	}
	secret, recoveryCode := input["pin"], false
	if code, ok := input["recovery_code"]; ok {
		secret, recoveryCode = historyRecoveryCodeCleaner.Replace(code), true
	}
	if secret == "" {
		return m.finishHistory(ctx)
	} else if m.historyBackup == nil {
		return historyRestoreStep(msgStepHistoryRestoreInstructions.Message()), nil
	} else if !recoveryCode && !m.historyBackup.HasPIN() {
		return m.historySecretStep(false), nil
	} else if recoveryCode && !historyRecoveryCodeValuePattern.MatchString(secret) {
		return historyRecoveryCodeStep(msgStepHistoryRecoveryCodeInvalidInstructions.Message()), nil
	} else if !recoveryCode && !historyPINPattern.MatchString(secret) {
		return historyPINStep(msgStepHistoryPINInvalidInstructions.Message()), nil
	}
	if err := m.restoreHistory(ctx, client, secret, recoveryCode); err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to restore Messenger encrypted history")
		if respErr := m.abortLogin(ctx, client, err); respErr != nil {
			return nil, respErr
		} else if errors.Is(err, errHistoryRestoreBusy) && recoveryCode {
			return historyRecoveryCodeStep(msgStepHistoryRestoreBusyInstructions.Message()), nil
		} else if errors.Is(err, errHistoryRestoreBusy) {
			return historyPINStep(msgStepHistoryRestoreBusyInstructions.Message()), nil
		} else if errors.Is(err, securehistory.ErrRecoveryUnavailable) {
			return m.finishHistoryWithNotice(ctx, msgStepHistoryRestoreUnavailableInstructions.Message())
		}
		var recoveryErr *securehistory.RecoveryError
		if errors.As(err, &recoveryErr) && recoveryErr.AttemptsRemaining != nil {
			if *recoveryErr.AttemptsRemaining == 0 {
				return m.finishHistoryWithNotice(ctx, msgStepHistoryPINLimitInstructions.Message())
			}
			return historyPINStep(msgStepHistoryPINWrongInstructions.Render(l10n.Params{"attempts": *recoveryErr.AttemptsRemaining})), nil
		} else if device := client.historyDevice(); device != nil {
			return historyRestoreStep(msgStepHistoryUnconfirmedInstructions.Message()), nil
		} else if recoveryCode {
			return historyRecoveryCodeStep(msgStepHistoryRecoveryCodeFailedInstructions.Message()), nil
		}
		return historyPINStep(msgStepHistoryPINRestoreFailedInstructions.Message()), nil
	}
	return m.finishHistory(ctx)
}

var historyAccountLoginErrors = map[status.BridgeStateErrorCode]bridgev2.RespError{
	FBChallengeRequired:  loginerrors.Challenge,
	FBCheckpointRequired: loginerrors.Checkpoint,
	FBConsentRequired:    loginerrors.Consent,
}

func (m *MessengerHistoryLogin) abortLogin(ctx context.Context, client *MetaClient, err error) error {
	state := status.BridgeState{StateEvent: status.StateBadCredentials, Error: MetaCookieRemoved}
	if prev := client.UserLogin.BridgeState.GetPrevUnsent(); client.permanentErrored.Load() && prev.StateEvent == status.StateBadCredentials {
		state = prev
	} else if accountState, ok := metaAccountErrorState(err); ok && accountState.Error != FBAccountSuspended {
		state = accountState
	} else if !errors.Is(err, types.ErrPleaseLogIn) && !errors.Is(err, httpclient.ErrTokenInvalidated) {
		return nil
	}
	respErr, ok := historyAccountLoginErrors[state.Error]
	if !ok {
		respErr = loginerrors.TokenInvalidated
	}
	if !m.historyRelogin {
		client.UserLogin.Delete(ctx, state, bridgev2.DeleteOpts{})
		return respErr
	}
	client.Disconnect()
	client.backfillLock.Lock()
	if state.Error == MetaCookieRemoved {
		client.Client = nil
		client.LoginMeta.Cookies = nil
		client.LoginMeta.HistorySkipped = true
	} else {
		client.permanentErrored.Store(true)
	}
	err = client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	client.UserLogin.BridgeState.Send(state)
	if err != nil {
		client.UserLogin.Log.Err(err).Msg("Failed to save user login after Meta logged it out")
	}
	return respErr
}

func (m *MessengerHistoryLogin) finishHistoryWithNotice(ctx context.Context, notice l10n.Message) (*bridgev2.LoginStep, error) {
	step := *m.historyComplete
	step.Instructions = notice
	m.historyComplete = &step
	return m.finishHistory(ctx)
}

func (m *MessengerHistoryLogin) finishHistory(ctx context.Context) (*bridgev2.LoginStep, error) {
	client := m.historyComplete.CompleteParams.UserLogin.Client.(*MetaClient)
	if client.canBackfillEncrypted() {
		client.backfillLock.Lock()
		err := client.UserLogin.Save(ctx)
		client.backfillLock.Unlock()
		if err != nil {
			client.UserLogin.Log.Warn().Err(err).Msg("Failed to save Messenger history enrollment")
			return historyPINStep(msgStepHistoryPINSaveFailedInstructions.Message()), nil
		}
		if m.historyRestored {
			if err := client.queueEncryptedBackfill(ctx); err != nil {
				client.UserLogin.Log.Warn().Err(err).Msg("Failed to queue Messenger encrypted history")
				return historyPINStep(msgStepHistoryPINQueueFailedInstructions.Message()), nil
			}
			m.historyRestored = false
		}
	}
	return m.historyComplete, nil
}

func (m *MessengerHistoryLogin) restoreHistory(ctx context.Context, client *MetaClient, secret string, recoveryCode bool) error {
	if m.historyBackup == nil {
		return securehistory.ErrNoBackup
	} else if !client.restoringHistory.CompareAndSwap(false, true) {
		return errHistoryRestoreBusy
	}
	defer client.restoringHistory.Store(false)
	if client.canBackfillEncrypted() {
		return nil
	}
	cli, waDevice, err := waitForHistoryE2EE(ctx, client)
	if err != nil {
		return err
	}
	history := cli.GetSecureHistoryClient()
	code := []byte(secret)
	if recoveryCode {
		client.UserLogin.Log.Info().Msg("Restoring Messenger encrypted history with a recovery code")
	} else if recovery, err := history.RecoverPIN(ctx, m.historyBackup, secret); err != nil {
		return err
	} else {
		code = recovery.Code
	}
	virtual, err := history.GetVirtualDevice(ctx, m.historyBackup, metaid.ParseUserLoginID(client.UserLogin.ID), code)
	if err != nil {
		return err
	}
	epochs, err := virtual.DeriveEpochs()
	if err != nil {
		return err
	}
	enrollment, err := virtual.PrepareDevice(m.historyBackup.ID, history.RegistrationID, waDevice.IdentityKey, epochs)
	if err != nil {
		return err
	}
	enrollment.Device.Enrollment = enrollment.Info
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = enrollment.Device
	err = client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	if err != nil {
		return err
	}
	return m.addHistoryDevice(ctx, client, cli, enrollment)
}

func (m *MessengerHistoryLogin) addHistoryDevice(ctx context.Context, client *MetaClient, cli *messagix.Client, enrollment *securehistory.Enrollment) error {
	if enrollment.Info == nil {
		client.UserLogin.Log.Warn().Msg("Dropping unconfirmed Messenger history enrollment without request info")
		return m.dropHistoryDevice(ctx, client, errors.New("history enrollment is unconfirmed"))
	}
	device, err := cli.GetSecureHistoryClient().AddDevice(ctx, enrollment)
	if err != nil {
		if _, ok := errors.AsType[*securehistory.EnrollmentError](err); ok {
			return m.dropHistoryDevice(ctx, client, err)
		}
		return err
	}
	client.UserLogin.Log.Info().Str("history_device_id", device.ID).Msg("Enrolled Messenger encrypted history device")
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = device
	client.LoginMeta.HistorySkipped = false
	m.historyRestored = true
	err = client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	client.sendEncryptedHistoryState()
	return err
}

func (m *MessengerHistoryLogin) dropHistoryDevice(ctx context.Context, client *MetaClient, err error) error {
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = nil
	saveErr := client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	return errors.Join(err, saveErr)
}

func waitForHistoryE2EE(ctx context.Context, client *MetaClient) (*messagix.Client, *store.Device, error) {
	deadline := time.Now().Add(ConnectWaitTimeout)
	for {
		if !client.IsLoggedIn() {
			return nil, nil, fmt.Errorf("%w: logged out while waiting for encrypted messaging", httpclient.ErrTokenInvalidated)
		}
		wait := min(time.Until(deadline), time.Second)
		if wait <= 0 {
			return nil, nil, errors.New("timed out waiting for encrypted messaging to connect")
		}
		err := client.e2eeConnectWaiter.WaitTimeoutCtx(ctx, wait)
		client.e2eeConnectLock.Lock()
		cli, device := client.Client, client.WADevice
		client.e2eeConnectLock.Unlock()
		if err == nil && cli != nil && device != nil {
			return cli, device, nil
		} else if err == nil {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(wait):
			}
		} else if ctx.Err() != nil {
			return nil, nil, err
		}
	}
}
