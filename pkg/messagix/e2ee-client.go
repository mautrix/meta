// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2024 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package messagix

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waWa6"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

var messengerLiteAndroidAppID, _ = strconv.ParseUint(useragent.MessengerLiteAndroidAppID, 10, 64)

func (c *Client) useNativeE2EE() bool {
	if c == nil || c.Platform != types.MessengerLiteAndroid || c.MessengerLite == nil {
		return false
	}
	session := c.MessengerLite.GetNativeSession()
	return session != nil && session.AccessToken != ""
}

func (c *Client) getCryptoAuthToken() types.CryptoAuthToken {
	if c == nil {
		return types.CryptoAuthToken{}
	}
	c.catLock.RLock()
	defer c.catLock.RUnlock()
	if c.useNativeE2EE() {
		return c.nativeCAT
	}
	if c.configs == nil || c.configs.BrowserConfigTable == nil {
		return types.CryptoAuthToken{}
	}
	return c.configs.BrowserConfigTable.MessengerWebInitData.CryptoAuthToken
}

func (c *Client) setCryptoAuthToken(cat types.CryptoAuthToken) {
	if c == nil {
		return
	}
	c.catLock.Lock()
	defer c.catLock.Unlock()
	if c.useNativeE2EE() {
		c.nativeCAT = cat
		return
	}
	if c.configs == nil || c.configs.BrowserConfigTable == nil {
		return
	}
	c.configs.BrowserConfigTable.MessengerWebInitData.CryptoAuthToken = cat
}

func (c *Client) EnsureCAT(ctx context.Context) error {
	if !c.useNativeE2EE() {
		return nil
	}
	cat := c.getCryptoAuthToken()
	if cat.EncryptedSerializedCat != "" && (cat.ExpirationTimeInSeconds == 0 || time.Now().Unix() < cat.ExpirationTimeInSeconds-60) {
		return nil
	}
	return c.refreshCAT(ctx)
}

func (c *Client) PrepareE2EEClient() (*whatsmeow.Client, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if c.device == nil {
		return nil, fmt.Errorf("PrepareE2EEClient called without device")
	}
	e2eeClient := whatsmeow.NewClient(c.device, waLog.Zerolog(c.Logger.With().Str("component", "whatsmeow").Logger()))
	e2eeClient.GetClientPayload = c.getClientPayload
	cfg := &whatsmeow.MessengerConfig{
		UserAgent:    useragent.UserAgent,
		BaseURL:      c.GetEndpoint("base_url"),
		WebsocketURL: c.GetEndpoint("e2ee_ws_url"),
	}
	if c.useNativeE2EE() {
		cfg.UserAgent = useragent.MessengerLiteAndroidUserAgent
		cfg.BaseURL = c.GetEndpoint("mobile_base_url")
	}
	e2eeClient.MessengerConfig = cfg
	e2eeClient.RefreshCAT = c.refreshCAT
	e2eeClient.EnableAutoReconnect = true
	e2eeClient.InitialAutoReconnect = true
	return e2eeClient, nil
}

type refreshCATResponseGraphQL struct {
	types.ErrorResponse
	Ar  int    `json:"__ar,omitempty"`
	LID string `json:"lid,omitempty"`

	Data struct {
		SecureMessageOverWACATQuery types.CryptoAuthToken `json:"secure_message_over_wa_cat_query"`
	} `json:"data"`
	Extensions struct {
		IsFinal bool `json:"is_final"`
	} `json:"extensions"`
}

type refreshCATResponseNative struct {
	EncryptedSerializedCat       string          `json:"encrypted_serialized_cat"`
	ExpirationTimestampInSeconds int64           `json:"expiration_timestamp_in_seconds"`
	Error                        json.RawMessage `json:"error"`
	ErrorSummary                 string          `json:"errorSummary"`
	ErrorDescription             string          `json:"errorDescription"`
}

func parseNativeCATErrorCode(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var code int
	if json.Unmarshal(raw, &code) == nil {
		return code
	}
	var obj struct {
		Code int `json:"code"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Code
	}
	return 0
}

func (c *Client) refreshNativeCAT(ctx context.Context) (types.CryptoAuthToken, error) {
	session := c.MessengerLite.GetNativeSession()
	if session == nil || session.AccessToken == "" {
		return types.CryptoAuthToken{}, httpclient.ErrTokenInvalidated
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.GetEndpoint("cat"), nil)
	if err != nil {
		return types.CryptoAuthToken{}, fmt.Errorf("failed to build native CAT request: %w", err)
	}
	req.Header.Set("Authorization", "OAuth "+session.AccessToken)
	req.Header.Set("User-Agent", useragent.MessengerLiteAndroidUserAgent)
	if region := c.nativeMailbox.getRegionHint(); region != "" {
		req.Header.Set("X-MSGR-Region", region)
	}
	resp, err := c.http.GetNativeHTTPClient().Do(req)
	if err != nil {
		return types.CryptoAuthToken{}, fmt.Errorf("failed to send native CAT request: %w", err)
	}
	defer resp.Body.Close()
	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.CryptoAuthToken{}, fmt.Errorf("failed to read native CAT response: %w", err)
	}
	trimmed := bytes.TrimPrefix(respData, []byte("for (;;);"))
	var parsedResp refreshCATResponseNative
	unmarshalErr := json.Unmarshal(trimmed, &parsedResp)
	errCode := parseNativeCATErrorCode(parsedResp.Error)
	if resp.StatusCode == http.StatusUnauthorized || errCode == 190 {
		return types.CryptoAuthToken{}, httpclient.ErrTokenInvalidated
	} else if resp.StatusCode == http.StatusTooManyRequests {
		return types.CryptoAuthToken{}, httpclient.ErrRateLimited
	} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return types.CryptoAuthToken{}, fmt.Errorf("%w: native CAT returned %s", httpclient.ErrUnexpectedError, resp.Status)
	} else if unmarshalErr != nil {
		c.Logger.Debug().Str("resp_data", base64.StdEncoding.EncodeToString(respData)).Msg("Response data for failed native CAT query")
		return types.CryptoAuthToken{}, fmt.Errorf("failed to parse native CAT response: %w", unmarshalErr)
	} else if len(parsedResp.EncryptedSerializedCat) == 0 {
		c.Logger.Debug().RawJSON("resp_data", trimmed).Msg("Response data for failed native CAT query")
		if errCode != 0 {
			return types.CryptoAuthToken{}, fmt.Errorf("error in native CAT query: %w", &types.ErrorResponse{
				ErrorCode:        errCode,
				ErrorSummary:     parsedResp.ErrorSummary,
				ErrorDescription: parsedResp.ErrorDescription,
			})
		}
		return types.CryptoAuthToken{}, fmt.Errorf("didn't get CAT in native response")
	}
	return types.CryptoAuthToken{
		EncryptedSerializedCat:  parsedResp.EncryptedSerializedCat,
		ExpirationTimeInSeconds: parsedResp.ExpirationTimestampInSeconds,
	}, nil
}

func (c *Client) refreshCAT(ctx context.Context) error {
	if c == nil {
		return ErrClientIsNil
	}
	c.catRefreshLock.Lock()
	defer c.catRefreshLock.Unlock()
	native := c.useNativeE2EE()
	cat := c.getCryptoAuthToken()
	currentExpiration := time.Unix(cat.ExpirationTimeInSeconds, 0)
	var unnecessary bool
	if native {
		unnecessary = cat.EncryptedSerializedCat != "" &&
			(cat.ExpirationTimeInSeconds == 0 || time.Now().Unix() < cat.ExpirationTimeInSeconds-60) &&
			!c.lastCATRefresh.IsZero() && time.Since(c.lastCATRefresh) < time.Hour
	} else {
		unnecessary = time.Until(currentExpiration) > 23*time.Hour
	}
	if unnecessary {
		c.unnecessaryCATRequests++
		logEvt := c.Logger.Warn().Time("expiration", currentExpiration).Int("unnecessary_requests", c.unnecessaryCATRequests)
		switch c.unnecessaryCATRequests {
		case 1, 3:
			// Don't throw an error if it's just called again times accidentally
			logEvt.Msg("Not refreshing CAT")
			return nil
		case 2:
			// If it's called twice for no reason, there might actually be a reason, so refresh it again to be safe
			logEvt.Msg("Refreshing CAT unnecessarily")
		default:
			logEvt.Msg("Failing CAT refresh call due to repeated requests")
			// If it's called more than 4 times in total, fail
			return fmt.Errorf("repeated unnecessary CAT refreshes")
		}
	} else {
		c.unnecessaryCATRequests = 0
	}
	c.Logger.Info().Time("prev_expiration", currentExpiration).Msg("Refreshing crypto auth token")
	if native {
		newCAT, err := c.refreshNativeCAT(ctx)
		if err != nil {
			return err
		}
		c.Logger.Info().Msg("Successfully refreshed crypto auth token")
		c.setCryptoAuthToken(newCAT)
		c.lastCATRefresh = time.Now()
		return nil
	}
	_, respData, err := c.http.MakeGraphQLRequest(ctx, "MAWCatQuery", struct{}{})
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	var parsedResp refreshCATResponseGraphQL
	err = json.Unmarshal(respData, &parsedResp)
	if err != nil {
		c.Logger.Debug().Str("resp_data", base64.StdEncoding.EncodeToString(respData)).Msg("Response data for failed CAT query")
		return fmt.Errorf("failed to parse response: %w", err)
	} else if len(parsedResp.Data.SecureMessageOverWACATQuery.EncryptedSerializedCat) == 0 {
		c.Logger.Debug().RawJSON("resp_data", respData).Msg("Response data for failed CAT query")
		if parsedResp.ErrorCode != 0 {
			return fmt.Errorf("graphql error in CAT query %w", &parsedResp.ErrorResponse)
		}
		return fmt.Errorf("didn't get CAT in response")
	}
	c.Logger.Info().Msg("Successfully refreshed crypto auth token")
	c.setCryptoAuthToken(parsedResp.Data.SecureMessageOverWACATQuery)
	return nil
}

func (c *Client) getClientPayload() *waWa6.ClientPayload {
	dev := c.device
	if dev == nil || dev.ID == nil {
		return nil
	}
	userID, _ := strconv.ParseUint(dev.ID.User, 10, 64)
	cat := c.getCryptoAuthToken()
	if c.useNativeE2EE() {
		payload := &waWa6.ClientPayload{
			Device:      proto.Uint32(uint32(dev.ID.Device)),
			FbCat:       []byte(cat.EncryptedSerializedCat),
			FbUserAgent: []byte(useragent.MessengerLiteAndroidUserAgent),
			FbAppID:     proto.Uint64(messengerLiteAndroidAppID),
			Product:     waWa6.ClientPayload_MESSENGER.Enum(),
			Username:    proto.Uint64(userID),

			ConnectReason: waWa6.ClientPayload_USER_ACTIVATED.Enum(),
			ConnectType:   waWa6.ClientPayload_WIFI_UNKNOWN.Enum(),
			Passive:       proto.Bool(false),
			Pull:          proto.Bool(true),
			UserAgent: &waWa6.ClientPayload_UserAgent{
				Platform: waWa6.ClientPayload_UserAgent_ANDROID.Enum(),
				AppVersion: &waWa6.ClientPayload_UserAgent_AppVersion{
					Primary:    proto.Uint32(useragent.MessengerLiteAndroidVersionParts[0]),
					Secondary:  proto.Uint32(useragent.MessengerLiteAndroidVersionParts[1]),
					Tertiary:   proto.Uint32(useragent.MessengerLiteAndroidVersionParts[2]),
					Quaternary: proto.Uint32(useragent.MessengerLiteAndroidVersionParts[3]),
					Quinary:    proto.Uint32(useragent.MessengerLiteAndroidVersionParts[4]),
				},
				Mcc:                         proto.String("000"),
				Mnc:                         proto.String("000"),
				OsVersion:                   proto.String(useragent.MessengerLiteAndroidOSVersion),
				Manufacturer:                proto.String(useragent.MessengerLiteAndroidManufacturer),
				Device:                      proto.String(useragent.MessengerLiteAndroidDevice),
				OsBuildNumber:               proto.String(useragent.MessengerLiteAndroidOSBuild),
				LocaleLanguageIso6391:       proto.String("en"),
				LocaleCountryIso31661Alpha2: proto.String("US"),
				ReleaseChannel:              waWa6.ClientPayload_UserAgent_RELEASE.Enum(),
			},
		}
		if dev.FacebookUUID != uuid.Nil {
			payload.FbDeviceID = []byte(dev.FacebookUUID.String())
		}
		return payload
	}
	cfgs := c.configs
	if cfgs == nil {
		return nil
	}
	return &waWa6.ClientPayload{
		Device:      proto.Uint32(uint32(dev.ID.Device)),
		FbCat:       []byte(cat.EncryptedSerializedCat),
		FbUserAgent: []byte(useragent.UserAgent),
		Product:     waWa6.ClientPayload_MESSENGER.Enum(),
		Username:    proto.Uint64(userID),

		ConnectReason: waWa6.ClientPayload_USER_ACTIVATED.Enum(),
		ConnectType:   waWa6.ClientPayload_WIFI_UNKNOWN.Enum(),
		Passive:       proto.Bool(false),
		Pull:          proto.Bool(true),
		UserAgent: &waWa6.ClientPayload_UserAgent{
			Device: proto.String(useragent.BrowserName),
			AppVersion: &waWa6.ClientPayload_UserAgent_AppVersion{
				Primary:   proto.Uint32(302),
				Secondary: proto.Uint32(0),
				Tertiary:  proto.Uint32(uint32(cmp.Or(cfgs.BrowserConfigTable.SiteData.ClientRevision, int64(cfgs.BrowserConfigTable.SiteData.SpinR)))),
			},
			LocaleCountryIso31661Alpha2: proto.String("en"),
			LocaleLanguageIso6391:       proto.String("en"),
			//Hardware:                    proto.String("Linux"),
			Manufacturer:  proto.String(useragent.OSName),
			Mcc:           proto.String("000"),
			Mnc:           proto.String("000"),
			OsBuildNumber: proto.String(""),
			OsVersion:     proto.String(""),
			//SimMcc: proto.String("000"),
			//SimMnc: proto.String("000"),

			Platform:       waWa6.ClientPayload_UserAgent_BLUE_WEB.Enum(),
			ReleaseChannel: waWa6.ClientPayload_UserAgent_RELEASE.Enum(),
		},
	}
}
