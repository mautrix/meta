package instameow

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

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
	form := orderedQuery(
		"device_type", "android_fcm",
		"os_settings", `{"notificationEnabled":true}`,
		"is_main_push_channel", "true",
		"hpke_pubkey", base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()),
		"device_sub_type", "0",
		"hpke_ciphersuite", "1001000010000",
		"device_token", token,
		"guid", session.Device.DeviceID,
		"request_id", uuid.NewString(),
		"_uuid", session.Device.DeviceID,
		"users", session.UserID,
		"android_id", strings.TrimPrefix(session.Device.AndroidDeviceID, "android-"),
		"family_device_id", session.Device.PhoneID,
		"hpke_keystore_id", keys.HPKEKeyID,
	)
	headers := c.nativeAPIHeaders("push/register/")
	headers.Set("content-type", "application/x-www-form-urlencoded; charset=UTF-8")
	headers.Set("priority", "u=3")
	response, body, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+"push/register/", http.MethodPost, headers, []byte(form), types.NONE)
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
	if response == nil {
		return
	}
	c.nativeSessionLock.Lock()
	defer c.nativeSessionLock.Unlock()
	session := c.GetInstagramNativeSession()
	if session == nil {
		return
	}
	previous := *session
	if authorization := response.Header.Get("ig-set-authorization"); authorization != "" {
		session.Authorization = authorization
	}
	if rur := response.Header.Get("ig-set-ig-u-rur"); rur != "" {
		session.RUR = rur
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
