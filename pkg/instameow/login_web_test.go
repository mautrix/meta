package instameow

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestInstagramWebTwoFactorSendCodeVariables(t *testing.T) {
	state := &instagramWebTwoFactorState{
		method:            TwoFactorMethodSMS,
		encryptedContext:  "ctx",
		maskedPhoneNumber: "+1 ***-***-**30",
	}
	got, err := json.Marshal(instagramWebTwoFactorSendCodeVariables{
		Challenge:          state.method,
		EncryptedContext:   state.encryptedContext,
		MaskedContactPoint: state.maskedContactPoint(),
	})
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(map[string]string{
		"challenge":          string(state.method),
		"encryptedContext":   state.encryptedContext,
		"maskedContactPoint": state.maskedContactPoint(),
	})
	if string(got) != string(want) {
		t.Fatalf("variables = %s, want %s", got, want)
	}
}

func TestParseInstagramWebTwoFactorSendCodeResponse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		wantErr bool
		message string
	}{
		{name: "success", body: `{"data":{"xfb_two_step_verification_send_notification":{"is_success":true}}}`},
		{name: "anti js prefix", body: "for (;;);{\"data\":{\"xfb_two_step_verification_send_notification\":{\"is_success\":true}}}"},
		{name: "refused with message", body: `{"data":{"xfb_two_step_verification_send_notification":{"is_success":false,"error_message":"Try again later."}}}`, wantErr: true, message: "Try again later."},
		{name: "refused without message", body: `{"data":{"xfb_two_step_verification_send_notification":{"is_success":false}}}`, wantErr: true},
		{name: "null data", body: `{"data":null,"errors":[{"message":"oops"}]}`, wantErr: true},
		{name: "not json", body: `<html>`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := parseInstagramWebTwoFactorSendCodeResponse([]byte(tc.body))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			igErr, ok := errors.AsType[*InstagramWebTwoFactorError](err)
			if tc.message == "" && ok {
				t.Fatalf("unexpected user-facing message %q", igErr.Message)
			} else if tc.message != "" && (!ok || igErr.Message != tc.message) {
				t.Fatalf("err = %v, want message %q", err, tc.message)
			}
		})
	}
}
