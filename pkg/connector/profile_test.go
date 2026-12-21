package connector

import (
	"context"
	"errors"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func TestUpdateProfileRejectsUnsupported(t *testing.T) {
	ptr := func(s string) *string { return &s }
	avatar := func(s id.ContentURIString) *id.ContentURIString { return &s }
	messengerClient := messagix.NewClient(&cookies.Cookies{Platform: types.Messenger}, zerolog.Nop(), &messagix.Config{})
	for name, tc := range map[string]struct {
		client *messagix.Client
		params bridgev2.ProfileUpdateParams
	}{
		"name":          {nil, bridgev2.ProfileUpdateParams{Name: ptr("New Name")}},
		"remove avatar": {nil, bridgev2.ProfileUpdateParams{Avatar: avatar("")}},
		"messenger.com": {messengerClient, bridgev2.ProfileUpdateParams{Avatar: avatar("mxc://example.com/abc")}},
	} {
		t.Run(name, func(t *testing.T) {
			m := &MetaClient{Client: tc.client}
			err := m.UpdateProfile(context.Background(), &tc.params)
			var respErr bridgev2.RespError
			if !errors.As(err, &respErr) || respErr.ErrCode != mautrix.MUnrecognized.ErrCode {
				t.Fatalf("expected M_UNRECOGNIZED, got %v", err)
			}
		})
	}
}

func TestCapabilitiesAdvertiseProfileUpdate(t *testing.T) {
	if !metaGeneralCaps.Provisioning.ProfileUpdate {
		t.Fatal("profile_update capability isn't advertised")
	}
}
