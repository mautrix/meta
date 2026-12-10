package instameow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"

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
	if nonceType != instagramVettedDeviceNonceType || userID == "" {
		return
	}
	delete(c.vettedDeviceNonces, userID)
	if c.deleteVettedDeviceNonces != nil {
		if err := c.deleteVettedDeviceNonces(ctx, userID); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to delete Instagram vetted device nonce")
		}
	}
}

type instagramVettedDeviceNoncesRequest struct {
	UserID            string  `json:"user_id"`
	DeviceID          string  `json:"device_id"`
	FirstFactorNonce  *string `json:"first_factor_nonce"`
	SecondFactorNonce *string `json:"second_factor_nonce"`
}

type instagramVettedDeviceNoncesVariables struct {
	Request instagramVettedDeviceNoncesRequest `json:"request"`
}

type instagramVettedDeviceNoncesResponse struct {
	Data struct {
		Nonces *struct {
			FirstFactorNonce  string `json:"first_factor_nonce"`
			SecondFactorNonce string `json:"second_factor_nonce"`
			Timestamp         int64  `json:"timestamp"`
		} `json:"xdt_get_vetted_device_nonces"`
	} `json:"data"`
}

func (c *Client) FetchInstagramVettedDeviceNonces(ctx context.Context, stored *types.InstagramVettedDeviceNonces) (*types.InstagramVettedDeviceNonces, error) {
	session := c.mobileSession.Load()
	if session == nil || session.UserID == "" {
		return nil, errors.New("instagram vetted device nonce fetch requires a native session")
	}
	request := instagramVettedDeviceNoncesRequest{
		UserID:   session.UserID,
		DeviceID: session.Device.AndroidDeviceID,
	}
	if stored != nil && stored.FirstFactorNonce != "" && stored.SecondFactorNonce != "" {
		request.FirstFactorNonce, request.SecondFactorNonce = &stored.FirstFactorNonce, &stored.SecondFactorNonce
	}
	body, err := c.makeIGraphQLRequest(ctx, "IGVettedDeviceNonces", "xdt_get_vetted_device_nonces", &instagramVettedDeviceNoncesVariables{Request: request})
	if err != nil {
		return nil, err
	}
	var resp instagramVettedDeviceNoncesResponse
	if err = json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse Instagram vetted device nonces: %w", err)
	} else if resp.Data.Nonces == nil {
		return nil, errors.New("instagram vetted device nonce response is missing its result")
	} else if resp.Data.Nonces.FirstFactorNonce == "" || resp.Data.Nonces.SecondFactorNonce == "" {
		return nil, nil
	}
	nonces := &types.InstagramVettedDeviceNonces{
		FirstFactorNonce:  resp.Data.Nonces.FirstFactorNonce,
		SecondFactorNonce: resp.Data.Nonces.SecondFactorNonce,
		Timestamp:         resp.Data.Nonces.Timestamp,
	}
	if nonces.Timestamp == 0 {
		nonces.Timestamp = time.Now().Unix()
	}
	return nonces, nil
}
