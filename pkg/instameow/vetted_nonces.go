package instameow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/tidwall/gjson"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

const instagramVettedDeviceNonceType = "vetted_device_nonce_type"

func (c *Client) getSecureNonces(nonceType string) any {
	if nonceType != instagramVettedDeviceNonceType || len(c.vettedDeviceNonces) == 0 {
		return nil
	}
	userMap := make(map[string]string, len(c.vettedDeviceNonces))
	for userID, nonces := range c.vettedDeviceNonces {
		data, err := json.Marshal(nonces)
		if err != nil {
			return nil
		}
		userMap[userID] = string(data)
	}
	data, err := json.Marshal(userMap)
	if err != nil {
		return nil
	}
	return string(data)
}

func (c *Client) writeSecureNonce(ctx context.Context, nonceType, userID, nonce string) {
	if nonceType != instagramVettedDeviceNonceType || userID == "" {
		return
	}
	log := zerolog.Ctx(ctx)
	var nonces types.InstagramVettedDeviceNonces
	if err := json.Unmarshal([]byte(nonce), &nonces); err != nil {
		log.Warn().Err(err).Msg("Failed to parse Instagram vetted device nonce")
		return
	}
	if c.vettedDeviceNonces == nil {
		c.vettedDeviceNonces = make(map[string]types.InstagramVettedDeviceNonces)
	}
	c.vettedDeviceNonces[userID] = nonces
	if c.saveVettedDeviceNonces != nil {
		if err := c.saveVettedDeviceNonces(ctx, userID, nonces); err != nil {
			log.Err(err).Msg("Failed to save Instagram vetted device nonce")
		}
	}
}

func (c *Client) deleteSecureNonce(ctx context.Context, nonceType, userID string) {
	if nonceType != instagramVettedDeviceNonceType {
		return
	} else if _, ok := c.vettedDeviceNonces[userID]; !ok {
		return
	}
	delete(c.vettedDeviceNonces, userID)
	if c.deleteVettedDeviceNonces != nil {
		if err := c.deleteVettedDeviceNonces(ctx, userID); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to delete Instagram vetted device nonce")
		}
	}
}

func (c *Client) FetchInstagramVettedDeviceNonces(ctx context.Context, stored *types.InstagramVettedDeviceNonces) (*types.InstagramVettedDeviceNonces, error) {
	session := c.mobileSession.Load()
	if session == nil || session.UserID == "" {
		return nil, errors.New("instagram vetted device nonce fetch requires a native session")
	}
	var firstFactorNonce, secondFactorNonce *string
	if stored != nil && stored.FirstFactorNonce != "" && stored.SecondFactorNonce != "" {
		firstFactorNonce, secondFactorNonce = &stored.FirstFactorNonce, &stored.SecondFactorNonce
	}
	body, err := c.makeIGraphQLRequest(ctx, "IGVettedDeviceNonces", "xdt_get_vetted_device_nonces", map[string]any{
		"request": map[string]any{
			"user_id":             session.UserID,
			"device_id":           session.Device.AndroidDeviceID,
			"first_factor_nonce":  firstFactorNonce,
			"second_factor_nonce": secondFactorNonce,
		},
	})
	if err != nil {
		return nil, err
	}
	var result gjson.Result
	gjson.GetBytes(body, "data").ForEach(func(key, value gjson.Result) bool {
		if strings.Contains(key.String(), "xdt_get_vetted_device_nonces") {
			result = value
			return false
		}
		return true
	})
	if !result.IsObject() {
		return nil, errors.New("instagram vetted device nonce response is missing its result")
	}
	nonces := &types.InstagramVettedDeviceNonces{
		FirstFactorNonce:  result.Get("first_factor_nonce").String(),
		SecondFactorNonce: result.Get("second_factor_nonce").String(),
		Timestamp:         result.Get("timestamp").Int(),
	}
	if nonces.FirstFactorNonce == "" || nonces.SecondFactorNonce == "" {
		return nil, nil
	}
	if nonces.Timestamp == 0 {
		nonces.Timestamp = time.Now().Unix()
	}
	return nonces, nil
}
