package instameow

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/pushcrypto"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func (c *Client) RegisterNativePushNotifications(ctx context.Context, token string, keys *pushcrypto.NativePushKeys) error {
	if c == nil {
		return ErrClientIsNil
	}
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" || session.UserID == "" || session.Device.DeviceID == "" || session.Device.PhoneID == "" {
		return errors.New("missing native Instagram session")
	} else if session.UserID != c.cookies.Get(cookies.IGCookieDSUserID) {
		return errors.New("native Instagram session belongs to a different account")
	} else if token == "" || keys == nil || keys.HPKEKeyID == "" {
		return errors.New("missing native push token or keys")
	}
	private, err := ecdh.P256().NewPrivateKey(keys.HPKEPrivateKey)
	if err != nil {
		return fmt.Errorf("invalid native push private key: %w", err)
	}
	form := url.Values{
		"device_token":         {token},
		"device_type":          {"android_fcm"},
		"device_sub_type":      {"0"},
		"is_main_push_channel": {"true"},
		"guid":                 {session.Device.DeviceID},
		"_uuid":                {session.Device.DeviceID},
		"family_device_id":     {session.Device.PhoneID},
		"android_id":           {strings.TrimPrefix(session.Device.AndroidDeviceID, "android-")},
		"users":                {session.UserID},
		"request_id":           {uuid.NewString()},
		"os_settings":          {`{"notificationEnabled":true}`},
		"hpke_ciphersuite":     {"1001000010000"},
		"hpke_keystore_id":     {keys.HPKEKeyID},
		"hpke_pubkey":          {base64.StdEncoding.EncodeToString(private.PublicKey().Bytes())},
	}
	headers := c.instagramAccountManagerHeaders()
	response, body, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+"push/register/", http.MethodPost, headers, []byte(form.Encode()), types.FORM)
	if err != nil {
		c.checkResponseError(err)
		return fmt.Errorf("failed to register native push: %w", err)
	}
	var result struct {
		Status string `json:"status"`
	}
	if err = json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("failed to decode native push response: %w", err)
	} else if result.Status != "ok" {
		return fmt.Errorf("native push registration rejected: %s", result.Status)
	}
	if userID := response.Header.Get("ig-set-ig-u-ds-user-id"); userID != "" && userID != session.UserID {
		return errors.New("native push response belongs to a different account")
	}
	c.updateNativeSession(ctx, response)
	return nil
}

func (c *Client) updateNativeSession(ctx context.Context, response *http.Response) {
	session := c.GetInstagramNativeSession()
	if session == nil || response == nil {
		return
	}
	previous := *session
	if authorization := response.Header.Get("ig-set-authorization"); authorization != "" {
		session.Authorization = authorization
	}
	if mid := response.Header.Get("ig-set-x-mid"); mid != "" {
		session.Device.MachineID = mid
	}
	if *session == previous {
		return
	}
	c.SetInstagramNativeSession(session)
	if c.saveNativeSession != nil {
		if err := c.saveNativeSession(ctx, session); err != nil {
			c.log.Err(err).Msg("Failed to save updated native Instagram session")
		}
	}
}

const rurSaveInterval = 5 * time.Minute

func (c *Client) HandleResponse(response *http.Response) {
	rur := response.Header.Get("ig-set-ig-u-rur")
	if rur == "" {
		return
	}
	var updated *instagramMobileSession
	for {
		current := c.mobileSession.Load()
		if current == nil || current.RUR == rur {
			return
		}
		session := *current
		session.RUR = rur
		if c.mobileSession.CompareAndSwap(current, &session) {
			updated = &session
			break
		}
	}
	if c.saveNativeSession == nil {
		return
	}
	now := time.Now().UnixMilli()
	last := c.lastRURSave.Load()
	if now-last < rurSaveInterval.Milliseconds() || !c.lastRURSave.CompareAndSwap(last, now) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(c.log.WithContext(context.Background()), 10*time.Second)
		defer cancel()
		if err := c.saveNativeSession(ctx, updated); err != nil {
			c.log.Err(err).Msg("Failed to save updated rur")
			c.lastRURSave.CompareAndSwap(now, last)
		}
	}()
}
