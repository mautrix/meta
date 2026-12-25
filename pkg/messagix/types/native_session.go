package types

import (
	"cmp"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

type NativeSession struct {
	AccessToken    string    `json:"access_token"`
	AppID          string    `json:"app_id"`
	DeviceID       uuid.UUID `json:"device_id"`
	FamilyDeviceID uuid.UUID `json:"family_device_id"`
	MachineID      string    `json:"machine_id,omitempty"`
	UserAgent      string    `json:"user_agent,omitempty"`
}

func (s *NativeSession) MessengerLiteIOSUserAgent() string {
	if s == nil {
		return useragent.MessengerLiteIOSUserAgent
	}
	return cmp.Or(s.UserAgent, useragent.MessengerLiteIOSLegacyUserAgent)
}

type MessengerLoginDevice struct {
	DeviceID       uuid.UUID
	FamilyDeviceID uuid.UUID
	MachineID      string
	AttestationKey string
	USDID          string
}
