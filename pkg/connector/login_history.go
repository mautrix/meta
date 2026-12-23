package connector

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
	historyStep     string
	historyRestored bool
	historyRelogin  bool
}

const historyOptionRestore = "restore"
const historyOptionRecoveryCode = "recovery_code"
const historyOptionSkip = "skip"
const historyRestoreStepID = "fi.mau.meta.history_restore"
const historyPINStepID = "fi.mau.meta.history_pin"
const historyRecoveryCodeStepID = "fi.mau.meta.history_recovery_code"

var historyPINPattern = regexp.MustCompile(`^[0-9]{6}$`)
var historyRecoveryCodePattern = regexp.MustCompile(fmt.Sprintf(`^[ \t\r\n-]*(?:[0-9A-Za-z][ \t\r\n-]*){%d}$`, securehistory.RecoveryCodeLength))
var historyRecoveryCodeValuePattern = regexp.MustCompile(fmt.Sprintf(`^[0-9A-Za-z]{%d}$`, securehistory.RecoveryCodeLength))
var historyRecoveryCodeCleaner = strings.NewReplacer(" ", "", "-", "", "\t", "", "\n", "", "\r", "")
var historyRecoveryCodeHomoglyphs = strings.NewReplacer("B", "8", "G", "C", "I", "1", "O", "0")

var errHistoryRestoreBusy = errors.New("encrypted history is already being restored")

func cleanRecoveryCode(code string) string {
	code = historyRecoveryCodeCleaner.Replace(code)
	if strings.HasPrefix(code, "2") {
		code = historyRecoveryCodeHomoglyphs.Replace(strings.ToUpper(code))
	}
	return code
}

func historyRestoreStep(instructions l10n.Message) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       historyRestoreStepID,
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

func (m *MessengerHistoryLogin) restoreStep(instructions l10n.Message) *bridgev2.LoginStep {
	m.historyStep = historyRestoreStepID
	return historyRestoreStep(instructions)
}

func (m *MessengerHistoryLogin) pinStep(instructions l10n.Message) *bridgev2.LoginStep {
	m.historyStep = historyPINStepID
	return historyPINStep(instructions)
}

func (m *MessengerHistoryLogin) recoveryCodeStep(instructions l10n.Message) *bridgev2.LoginStep {
	m.historyStep = historyRecoveryCodeStepID
	return historyRecoveryCodeStep(instructions)
}

func (m *MessengerHistoryLogin) retryFinishStep(saveFailed bool) *bridgev2.LoginStep {
	switch m.historyStep {
	case historyRecoveryCodeStepID:
		if saveFailed {
			return m.recoveryCodeStep(msgStepHistoryRecoveryCodeSaveFailedInstructions.Message())
		}
		return m.recoveryCodeStep(msgStepHistoryRecoveryCodeQueueFailedInstructions.Message())
	case historyPINStepID:
		if saveFailed {
			return m.pinStep(msgStepHistoryPINSaveFailedInstructions.Message())
		}
		return m.pinStep(msgStepHistoryPINQueueFailedInstructions.Message())
	default:
		if saveFailed {
			return m.restoreStep(msgStepHistorySaveFailedInstructions.Message())
		}
		return m.restoreStep(msgStepHistoryQueueFailedInstructions.Message())
	}
}

func (m *MessengerHistoryLogin) historySecretStep(recoveryCode bool) *bridgev2.LoginStep {
	if recoveryCode {
		return m.recoveryCodeStep(msgStepHistoryRecoveryCodeInstructions.Message())
	} else if !m.historyBackup.HasPIN() {
		return m.recoveryCodeStep(msgStepHistoryRecoveryCodeOnlyInstructions.Message())
	}
	return m.pinStep(msgStepHistoryPINInstructions.Message())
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
		if client.canBackfillEncrypted() && complete.Instructions.IsZero() {
			step := *complete
			step.Instructions = msgStepHistoryAlreadyRestoredInstructions.Message()
			m.historyComplete = &step
			return m.historyComplete
		}
		return complete
	} else if client.historyDevice() != nil {
		return m.restoreStep(msgStepHistoryUnconfirmedInstructions.Message())
	}
	return m.restoreStep(msgStepHistoryRestoreInstructions.Message())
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

func (m *MetaClient) isHistoryRestoreConnected() bool {
	if !m.IsLoggedIn() || m.Client == nil {
		return false
	}
	switch m.UserLogin.BridgeState.GetPrevUnsent().StateEvent {
	case status.StateBadCredentials, status.StateUnknownError, status.StateTransientDisconnect, status.StateLoggedOut:
		return false
	default:
		return true
	}
}

func (m *MessengerHistoryRestore) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return nil, errHistoryRestoreNoLogin
}

func (m *MessengerHistoryRestore) StartWithOverride(ctx context.Context, override *bridgev2.UserLogin) (*bridgev2.LoginStep, error) {
	client, ok := override.Client.(*MetaClient)
	if !ok || !client.LoginMeta.Platform.IsMessenger() {
		return nil, errHistoryRestoreUnsupported
	} else if !client.isHistoryRestoreConnected() {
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

func (m *MessengerHistoryLogin) confirmHistory(ctx context.Context, client *MetaClient, recoveryCode bool) (*bridgev2.LoginStep, error) {
	if !client.restoringHistory.CompareAndSwap(false, true) {
		return m.restoreStep(msgStepHistoryRestoreBusyInstructions.Message()), nil
	}
	defer client.restoringHistory.Store(false)
	if client.canBackfillEncrypted() {
		return m.finishHistory(ctx)
	}
	device := client.historyDevice()
	if device == nil {
		if m.historyBackup != nil {
			return m.historySecretStep(recoveryCode), nil
		}
		return m.restoreStep(msgStepHistoryRestoreInstructions.Message()), nil
	}
	cli, _, err := waitForHistoryE2EE(ctx, client)
	if err == nil {
		err = m.addHistoryDevice(ctx, client, cli, &securehistory.Enrollment{Device: device, Info: device.Enrollment})
	}
	if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to confirm Messenger encrypted history enrollment")
		if client.canBackfillEncrypted() {
			return m.retryFinishStep(true), nil
		}
		if respErr := m.abortLogin(ctx, client, err); respErr != nil {
			return nil, respErr
		} else if client.historyDevice() == nil {
			return m.restoreStep(msgStepHistoryRestoreInstructions.Message()), nil
		}
		return m.restoreStep(msgStepHistoryUnconfirmedInstructions.Message()), nil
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
		return m.restoreStep(msgStepHistoryCheckFailedInstructions.Message()), nil
	}
	client.UserLogin.Log.Info().Bool("has_pin", m.historyBackup.HasPIN()).Msg("Found Messenger encrypted history backup")
	return m.historySecretStep(recoveryCode), nil
}

func (m *MessengerHistoryLogin) skipHistory(ctx context.Context, client *MetaClient) (*bridgev2.LoginStep, error) {
	if !client.restoringHistory.CompareAndSwap(false, true) {
		return m.restoreStep(msgStepHistoryRestoreBusyInstructions.Message()), nil
	}
	defer client.restoringHistory.Store(false)
	client.backfillLock.Lock()
	if device := client.LoginMeta.HistoryDevice; device != nil && device.ID != "" {
		client.backfillLock.Unlock()
		return m.finishHistory(ctx)
	}
	client.LoginMeta.HistorySkipped = true
	client.LoginMeta.HistoryDevice = nil
	err := client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to save skipped Messenger history")
	}
	client.sendEncryptedHistoryState()
	if m.historyComplete.Instructions.IsZero() {
		step := *m.historyComplete
		step.Instructions = msgStepHistorySkippedInstructions.Message()
		m.historyComplete = &step
	}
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
			return m.restoreStep(msgStepHistoryRestoreInstructions.Message()), nil
		case client.historyDevice() != nil:
			return m.confirmHistory(ctx, client, recoveryCode)
		case m.historyBackup != nil:
			return m.historySecretStep(recoveryCode), nil
		default:
			return m.lookupHistory(ctx, client, recoveryCode)
		}
	}
	if m.historyStep == historyRestoreStepID {
		return m.restoreStep(msgStepHistoryRestoreInstructions.Message()), nil
	}
	recoveryCode := m.historyStep == historyRecoveryCodeStepID
	if m.historyStep == "" {
		_, recoveryCode = input["recovery_code"]
	}
	var secret string
	if recoveryCode {
		code, ok := input["recovery_code"]
		if !ok && input["pin"] != "" {
			return m.recoveryCodeStep(msgStepHistoryRecoveryCodeInvalidInstructions.Message()), nil
		}
		if strings.TrimSpace(code) == "" {
			return m.finishHistory(ctx)
		}
		secret = cleanRecoveryCode(code)
	} else {
		pin, ok := input["pin"]
		if !ok && input["recovery_code"] != "" {
			return m.pinStep(msgStepHistoryPINInvalidInstructions.Message()), nil
		}
		secret = pin
		if secret == "" {
			return m.finishHistory(ctx)
		}
	}
	if m.historyBackup == nil {
		return m.restoreStep(msgStepHistoryRestoreInstructions.Message()), nil
	} else if !recoveryCode && !m.historyBackup.HasPIN() {
		return m.historySecretStep(false), nil
	} else if recoveryCode && !historyRecoveryCodeValuePattern.MatchString(secret) {
		return m.recoveryCodeStep(msgStepHistoryRecoveryCodeInvalidInstructions.Message()), nil
	} else if !recoveryCode && !historyPINPattern.MatchString(secret) {
		return m.pinStep(msgStepHistoryPINInvalidInstructions.Message()), nil
	}
	if err := m.restoreHistory(ctx, client, secret, recoveryCode); err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to restore Messenger encrypted history")
		if client.canBackfillEncrypted() {
			return m.retryFinishStep(true), nil
		}
		if respErr := m.abortLogin(ctx, client, err); respErr != nil {
			return nil, respErr
		} else if errors.Is(err, errHistoryRestoreBusy) && recoveryCode {
			return m.recoveryCodeStep(msgStepHistoryRestoreBusyInstructions.Message()), nil
		} else if errors.Is(err, errHistoryRestoreBusy) {
			return m.pinStep(msgStepHistoryRestoreBusyInstructions.Message()), nil
		} else if errors.Is(err, securehistory.ErrNoPINBackup) && !recoveryCode {
			return m.recoveryCodeStep(msgStepHistoryRecoveryCodeOnlyInstructions.Message()), nil
		} else if errors.Is(err, securehistory.ErrRecoveryUnavailable) {
			return m.finishHistoryWithNotice(ctx, msgStepHistoryRestoreUnavailableInstructions.Message())
		}
		var recoveryErr *securehistory.RecoveryError
		if errors.As(err, &recoveryErr) && recoveryErr.AttemptsRemaining != nil {
			if *recoveryErr.AttemptsRemaining == 0 {
				return m.finishHistoryWithNotice(ctx, msgStepHistoryPINLimitInstructions.Message())
			}
			return m.pinStep(msgStepHistoryPINWrongInstructions.Render(l10n.Params{"attempts": *recoveryErr.AttemptsRemaining})), nil
		} else if device := client.historyDevice(); device != nil {
			return m.restoreStep(msgStepHistoryUnconfirmedInstructions.Message()), nil
		} else if recoveryCode {
			return m.recoveryCodeStep(msgStepHistoryRecoveryCodeFailedInstructions.Message()), nil
		}
		return m.pinStep(msgStepHistoryPINRestoreFailedInstructions.Message()), nil
	}
	return m.finishHistory(ctx)
}

var historyAccountLoginErrors = map[status.BridgeStateErrorCode]bridgev2.RespError{
	FBChallengeRequired:  loginerrors.Challenge,
	FBCheckpointRequired: loginerrors.Checkpoint,
	FBConsentRequired:    loginerrors.Consent,
}

func (m *MessengerHistoryLogin) abortLogin(ctx context.Context, client *MetaClient, err error) error {
	accountState, isAccountErr := metaAccountErrorState(err)
	if isAccountErr && accountState.Error == FBAccountSuspended {
		isAccountErr = false
	}
	isAuthErr := errors.Is(err, types.ErrPleaseLogIn) || errors.Is(err, httpclient.ErrTokenInvalidated)
	if !isAccountErr && !isAuthErr {
		return nil
	}
	state := status.BridgeState{StateEvent: status.StateBadCredentials, Error: MetaCookieRemoved}
	if isAccountErr {
		state = accountState
	} else if prev := client.UserLogin.BridgeState.GetPrevUnsent(); client.permanentErrored.Load() && prev.StateEvent == status.StateBadCredentials {
		state = prev
		state.Info = maps.Clone(state.Info)
	}
	respErr, ok := historyAccountLoginErrors[state.Error]
	if !ok {
		respErr = loginerrors.TokenInvalidated
	}
	if !m.historyRelogin {
		client.UserLogin.Delete(ctx, state, bridgev2.DeleteOpts{})
		return respErr
	}
	client.disconnect(false)
	if state.Error != MetaCookieRemoved {
		client.permanentErrored.Store(true)
	}
	if client.Main.DB != nil {
		if delErr := client.Main.DB.DeleteReconnectionState(ctx, client.UserLogin.ID); delErr != nil {
			client.UserLogin.Log.Err(delErr).Msg("Failed to delete cached reconnection state after Meta logged out")
		}
	}
	client.backfillLock.Lock()
	client.cookieLock.Lock()
	if state.Error == MetaCookieRemoved {
		client.LoginMeta.Cookies = nil
		client.LoginMeta.NativeSession = nil
		client.LoginMeta.HistorySkipped = true
	}
	saveErr := client.UserLogin.Save(ctx)
	client.cookieLock.Unlock()
	client.backfillLock.Unlock()
	client.metaState = state
	client.waState = status.BridgeState{}
	client.sendBridgeState(state)
	if saveErr != nil {
		client.UserLogin.Log.Err(saveErr).Msg("Failed to save user login after Meta logged it out")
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
			return m.retryFinishStep(true), nil
		}
		if m.historyRestored {
			client.sendEncryptedHistoryState()
			if err := client.queueEncryptedBackfill(ctx); err != nil {
				client.UserLogin.Log.Warn().Err(err).Msg("Failed to queue Messenger encrypted history")
				return m.retryFinishStep(false), nil
			}
			m.historyRestored = false
			if m.historyComplete.Instructions.IsZero() {
				step := *m.historyComplete
				step.Instructions = msgStepHistoryRestoredInstructions.Message()
				m.historyComplete = &step
			}
		} else if m.historyComplete.Instructions.IsZero() {
			step := *m.historyComplete
			step.Instructions = msgStepHistoryAlreadyRestoredInstructions.Message()
			m.historyComplete = &step
		}
	} else if m.historyComplete.Instructions.IsZero() {
		step := *m.historyComplete
		step.Instructions = msgStepHistoryNotRestoredInstructions.Message()
		m.historyComplete = &step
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
	client.sendEncryptedHistoryState()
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
	if err != nil {
		return err
	}
	client.sendEncryptedHistoryState()
	return nil
}

func (m *MessengerHistoryLogin) dropHistoryDevice(ctx context.Context, client *MetaClient, err error) error {
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = nil
	saveErr := client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	if saveErr == nil {
		client.sendEncryptedHistoryState()
	}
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
