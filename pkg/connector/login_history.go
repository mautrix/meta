package connector

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"go.mau.fi/util/l10n"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"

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

const historyOptionRestore = "Restore encrypted chat history"
const historyOptionSkip = "Skip"

var historyPINPattern = regexp.MustCompile(`^[0-9]{6}$`)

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
					{Value: historyOptionSkip, Label: msgFieldHistoryOptionSkip.Message()},
				},
			}},
		},
	}
}

func historyPINStep(instructions l10n.Message) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       "fi.mau.meta.history_pin",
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

func (m *MessengerHistoryLogin) startHistory(ctx context.Context, complete *bridgev2.LoginStep) (*bridgev2.LoginStep, error) {
	m.historyComplete = complete
	client := complete.CompleteParams.UserLogin.Client.(*MetaClient)
	if client.canBackfillEncrypted() || !client.Main.Config.E2EEBackfill {
		return complete, nil
	} else if client.historyDevice() != nil {
		return historyRestoreStep(msgStepHistoryUnconfirmedInstructions.Message()), nil
	} else if client.LoginMeta.HistorySkipped {
		return complete, nil
	}
	return historyRestoreStep(msgStepHistoryRestoreInstructions.Message()), nil
}

func (m *MessengerHistoryLogin) confirmHistory(ctx context.Context, client *MetaClient, device *securehistory.Device) (*bridgev2.LoginStep, error) {
	err := waitForHistoryE2EE(ctx, client)
	if err == nil {
		err = m.addHistoryDevice(ctx, client, &securehistory.Enrollment{Device: device, Info: device.Enrollment})
	}
	if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to confirm Messenger encrypted history enrollment")
		if errors.Is(err, types.ErrPleaseLogIn) || errors.Is(err, httpclient.ErrTokenInvalidated) {
			m.abortLogin(ctx, client)
			return nil, loginerrors.TokenInvalidated
		} else if client.historyDevice() == nil {
			return historyRestoreStep(msgStepHistoryRestoreInstructions.Message()), nil
		}
		return historyRestoreStep(msgStepHistoryUnconfirmedInstructions.Message()), nil
	}
	return m.finishHistory(ctx)
}

func (m *MessengerHistoryLogin) lookupHistory(ctx context.Context, client *MetaClient) (*bridgev2.LoginStep, error) {
	err := waitForHistoryE2EE(ctx, client)
	if err == nil {
		m.historyBackup, err = client.Client.GetSecureHistoryClient().GetBackup(ctx)
	}
	if errors.Is(err, securehistory.ErrNoPINBackup) {
		client.UserLogin.Log.Info().Msg("Messenger account has no encrypted history backup")
		return m.skipHistory(ctx, client)
	} else if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to check Messenger encrypted history")
		if errors.Is(err, types.ErrPleaseLogIn) || errors.Is(err, httpclient.ErrTokenInvalidated) {
			m.abortLogin(ctx, client)
			return nil, loginerrors.TokenInvalidated
		}
		return historyRestoreStep(msgStepHistoryCheckFailedInstructions.Message()), nil
	}
	client.UserLogin.Log.Info().Msg("Found Messenger encrypted history backup, asking for PIN")
	return historyPINStep(msgStepHistoryPINInstructions.Message()), nil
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
	return m.historyComplete, nil
}

func (m *MessengerHistoryLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if m.historyComplete == nil {
		return nil, errors.New("sign in before restoring Messenger history")
	}
	client := m.historyComplete.CompleteParams.UserLogin.Client.(*MetaClient)
	if choice, ok := input["history"]; ok {
		delete(input, "history")
		switch {
		case choice == historyOptionSkip:
			return m.skipHistory(ctx, client)
		case choice != historyOptionRestore:
			return historyRestoreStep(msgStepHistoryRestoreInstructions.Message()), nil
		case client.historyDevice() != nil:
			return m.confirmHistory(ctx, client, client.historyDevice())
		case m.historyBackup != nil:
			return historyPINStep(msgStepHistoryPINInstructions.Message()), nil
		default:
			return m.lookupHistory(ctx, client)
		}
	} else if input["pin"] == "" {
		return m.finishHistory(ctx)
	} else if m.historyBackup == nil {
		delete(input, "pin")
		return historyRestoreStep(msgStepHistoryRestoreInstructions.Message()), nil
	} else if !historyPINPattern.MatchString(input["pin"]) {
		delete(input, "pin")
		return historyPINStep(msgStepHistoryPINInvalidInstructions.Message()), nil
	}
	pin := []byte(input["pin"])
	delete(input, "pin")
	if err := m.restoreHistory(ctx, client, pin); err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to restore Messenger encrypted history")
		if errors.Is(err, types.ErrPleaseLogIn) || errors.Is(err, httpclient.ErrTokenInvalidated) {
			m.abortLogin(ctx, client)
			return nil, loginerrors.TokenInvalidated
		} else if errors.Is(err, securehistory.ErrRecoveryUnavailable) {
			step := *m.historyComplete
			step.Instructions = msgStepHistoryRestoreUnavailableInstructions.Message()
			m.historyComplete = &step
			return m.finishHistory(ctx)
		}
		var recoveryErr *securehistory.RecoveryError
		if errors.As(err, &recoveryErr) && recoveryErr.AttemptsRemaining != nil {
			if *recoveryErr.AttemptsRemaining == 0 {
				return nil, loginerrors.HistoryPINLimit
			}
			return historyPINStep(msgStepHistoryPINWrongInstructions.Render(l10n.Params{"attempts": *recoveryErr.AttemptsRemaining})), nil
		} else if device := client.historyDevice(); device != nil {
			return historyRestoreStep(msgStepHistoryUnconfirmedInstructions.Message()), nil
		}
		return historyPINStep(msgStepHistoryPINRestoreFailedInstructions.Message()), nil
	}
	return m.finishHistory(ctx)
}

func (m *MessengerHistoryLogin) abortLogin(ctx context.Context, client *MetaClient) {
	state := status.BridgeState{
		StateEvent: status.StateBadCredentials,
		Error:      MetaCookieRemoved,
	}
	if !m.historyRelogin {
		client.UserLogin.Delete(ctx, state, bridgev2.DeleteOpts{})
		return
	}
	client.Disconnect()
	client.Client = nil
	client.backfillLock.Lock()
	client.LoginMeta.Cookies = nil
	client.LoginMeta.HistorySkipped = true
	err := client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	client.UserLogin.BridgeState.Send(state)
	if err != nil {
		client.UserLogin.Log.Err(err).Msg("Failed to save user login after clearing cookies")
	}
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

func (m *MessengerHistoryLogin) restoreHistory(ctx context.Context, client *MetaClient, pin []byte) error {
	if m.historyBackup == nil {
		return securehistory.ErrNoPINBackup
	} else if err := waitForHistoryE2EE(ctx, client); err != nil {
		return err
	}
	history := client.Client.GetSecureHistoryClient()
	recovery, err := history.RecoverPIN(ctx, m.historyBackup, pin)
	if err != nil {
		return err
	}
	virtual, err := history.GetVirtualDevice(ctx, m.historyBackup, metaid.ParseUserLoginID(client.UserLogin.ID), recovery.Code)
	if err != nil {
		return err
	}
	epochs, err := virtual.DeriveEpochs()
	if err != nil {
		return err
	}
	enrollment, err := virtual.PrepareDevice(m.historyBackup.ID, history.RegistrationID, client.WADevice.IdentityKey, epochs)
	if err != nil {
		return err
	}
	enrollment.Device.Enrollment = enrollment.Info
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = enrollment.Device
	if err = client.UserLogin.Save(ctx); err != nil {
		client.LoginMeta.HistoryDevice = nil
		client.backfillLock.Unlock()
		return err
	}
	client.backfillLock.Unlock()
	return m.addHistoryDevice(ctx, client, enrollment)
}

func (m *MessengerHistoryLogin) addHistoryDevice(ctx context.Context, client *MetaClient, enrollment *securehistory.Enrollment) error {
	if enrollment.Info == nil {
		client.UserLogin.Log.Warn().Msg("Dropping unconfirmed Messenger history enrollment without request info")
		return m.dropHistoryDevice(ctx, client, errors.New("history enrollment is unconfirmed"))
	}
	device, err := client.Client.GetSecureHistoryClient().AddDevice(ctx, enrollment)
	if err != nil {
		var rejected *securehistory.EnrollmentError
		if errors.As(err, &rejected) {
			return m.dropHistoryDevice(ctx, client, err)
		}
		return err
	}
	client.UserLogin.Log.Info().Str("history_device_id", device.ID).Msg("Enrolled Messenger encrypted history device")
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = device
	m.historyRestored = true
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err = client.UserLogin.Save(saveCtx)
	client.backfillLock.Unlock()
	return err
}

func (m *MessengerHistoryLogin) dropHistoryDevice(ctx context.Context, client *MetaClient, err error) error {
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = nil
	saveErr := client.UserLogin.Save(ctx)
	client.backfillLock.Unlock()
	return errors.Join(err, saveErr)
}

func waitForHistoryE2EE(ctx context.Context, client *MetaClient) error {
	deadline := time.Now().Add(ConnectWaitTimeout)
	for {
		if !client.IsLoggedIn() {
			return fmt.Errorf("%w: logged out while waiting for encrypted messaging", httpclient.ErrTokenInvalidated)
		}
		wait := min(time.Until(deadline), time.Second)
		if wait <= 0 {
			return errors.New("timed out waiting for encrypted messaging to connect")
		}
		err := client.e2eeConnectWaiter.WaitTimeoutCtx(ctx, wait)
		if err == nil && client.Client != nil {
			return nil
		} else if err == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		} else if ctx.Err() != nil {
			return err
		}
	}
}
