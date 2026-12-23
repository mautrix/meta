package igconnector

import (
	"context"
	"errors"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/id"
)

func TestUpdateProfileRejectsName(t *testing.T) {
	name := "New Name"
	err := (&IGClient{}).UpdateProfile(context.Background(), &bridgev2.ProfileUpdateParams{Name: &name})
	var respErr bridgev2.RespError
	if !errors.As(err, &respErr) || respErr.ErrCode != mautrix.MUnrecognized.ErrCode {
		t.Fatalf("expected M_UNRECOGNIZED, got %v", err)
	}
}

func TestUpdateProfileNotLoggedIn(t *testing.T) {
	avatar := id.ContentURIString("mxc://example.com/abc")
	params := &bridgev2.ProfileUpdateParams{Avatar: &avatar}
	if err := (&IGClient{}).UpdateProfile(context.Background(), params); !errors.Is(err, bridgev2.ErrNotLoggedIn) {
		t.Fatalf("expected not logged in, got %v", err)
	}
}

func TestCapabilitiesAdvertiseProfileUpdate(t *testing.T) {
	if !metaGeneralCaps.Provisioning.ProfileUpdate {
		t.Fatal("profile_update capability isn't advertised")
	}
}
