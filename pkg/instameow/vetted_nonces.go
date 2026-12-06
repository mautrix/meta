package instameow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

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

func (c *Client) writeSecureNonce(ctx context.Context, nonceType, userID, nonce string) error {
	if nonceType != instagramVettedDeviceNonceType || userID == "" {
		return nil
	}
	var nonces types.InstagramVettedDeviceNonces
	if err := json.Unmarshal([]byte(nonce), &nonces); err != nil {
		return fmt.Errorf("failed to parse Instagram vetted device nonce: %w", err)
	}
	if c.vettedDeviceNonces == nil {
		c.vettedDeviceNonces = make(map[string]types.InstagramVettedDeviceNonces)
	}
	c.vettedDeviceNonces[userID] = nonces
	if c.saveVettedDeviceNonces != nil {
		return c.saveVettedDeviceNonces(ctx, userID, nonces)
	}
	return nil
}

func (c *Client) deleteSecureNonce(ctx context.Context, nonceType, userID string) error {
	if nonceType != instagramVettedDeviceNonceType {
		return nil
	} else if _, ok := c.vettedDeviceNonces[userID]; !ok {
		return nil
	}
	delete(c.vettedDeviceNonces, userID)
	if c.deleteVettedDeviceNonces != nil {
		return c.deleteVettedDeviceNonces(ctx, userID)
	}
	return nil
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
	var result struct {
		Data map[string]*types.InstagramVettedDeviceNonces `json:"data"`
	}
	if err = json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse Instagram vetted device nonces: %w", err)
	}
	for key, nonces := range result.Data {
		if !strings.Contains(key, "xdt_get_vetted_device_nonces") || nonces == nil {
			continue
		}
		if nonces.FirstFactorNonce == "" || nonces.SecondFactorNonce == "" {
			return nil, nil
		}
		if nonces.Timestamp == 0 {
			nonces.Timestamp = time.Now().Unix()
		}
		return nonces, nil
	}
	return nil, errors.New("instagram vetted device nonce response is missing its result")
}
