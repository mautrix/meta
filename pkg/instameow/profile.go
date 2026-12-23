// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Tulir Asokan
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

package instameow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// ErrProfilePictureRemoveUnsupported is returned when removing the profile picture
// isn't available for the kind of login.
var ErrProfilePictureRemoveUnsupported = errors.New("removing the profile picture is only supported for app logins")

const instagramRUploadPhotoBase = "https://i.instagram.com/rupload_igphoto/"

// ProfilePictureResult is the part of the account response that matters after a change.
type ProfilePictureResult struct {
	ProfilePicURL string
}

// ChangeProfilePicture sets the logged-in user's own profile picture. jpegData must be a
// square JPEG (see mediadl.PrepareProfilePicture).
func (c *Client) ChangeProfilePicture(ctx context.Context, jpegData []byte) (*ProfilePictureResult, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if c.HasNativeSession() {
		return c.changeNativeProfilePicture(ctx, c.GetInstagramNativeSession(), jpegData)
	}
	return c.changeWebProfilePicture(ctx, jpegData)
}

// RemoveProfilePicture removes the logged-in user's own profile picture.
func (c *Client) RemoveProfilePicture(ctx context.Context) error {
	if c == nil {
		return ErrClientIsNil
	}
	if !c.HasNativeSession() {
		return ErrProfilePictureRemoveUnsupported
	}
	session := c.GetInstagramNativeSession()
	body, err := c.makeNativeSignedRequest(ctx, "accounts/remove_profile_picture/", map[string]string{
		"_uid":  session.UserID,
		"_uuid": session.Device.DeviceID,
	})
	if err != nil {
		return fmt.Errorf("failed to remove profile picture: %w", err)
	}
	_, err = parseProfilePictureUser(body)
	return err
}

// changeNativeProfilePicture uploads the photo through rupload_igphoto and then points the
// profile at the upload, like the Android app's "change profile photo" flow.
func (c *Client) changeNativeProfilePicture(ctx context.Context, session *types.InstagramNativeSession, jpegData []byte) (*ProfilePictureResult, error) {
	uploadID := strconv.FormatInt(time.Now().UnixMilli(), 10)
	if err := c.uploadNativeProfilePhoto(ctx, uploadID, jpegData); err != nil {
		return nil, fmt.Errorf("failed to upload profile picture: %w", err)
	}
	body, err := c.makeNativeSignedRequest(ctx, "accounts/change_profile_picture/", map[string]string{
		"_uuid":          session.Device.DeviceID,
		"use_fbuploader": "true",
		"upload_id":      uploadID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set profile picture: %w", err)
	}
	return parseProfilePictureUser(body)
}

type rUploadPhotoParams struct {
	RetryContext     string `json:"retry_context"`
	MediaType        string `json:"media_type"`
	XSharingUserIDs  string `json:"xsharing_user_ids"`
	UploadID         string `json:"upload_id"`
	ImageCompression string `json:"image_compression"`
}

func (c *Client) uploadNativeProfilePhoto(ctx context.Context, uploadID string, jpegData []byte) error {
	params, err := json.Marshal(&rUploadPhotoParams{
		RetryContext:     `{"num_step_auto_retry":0,"num_reupload":0,"num_step_manual_retry":0}`,
		MediaType:        "1",
		XSharingUserIDs:  "[]",
		UploadID:         uploadID,
		ImageCompression: `{"lib_name":"moz","lib_version":"3.1.m","quality":"80"}`,
	})
	if err != nil {
		return err
	}
	entityName := fmt.Sprintf("%s_0_%d", uploadID, 1_000_000_000+rand.Int64N(9_000_000_000))
	h := c.instagramAccountManagerHeaders()
	h.Set("x-fb-friendly-name", "undefined:media-upload")
	h.Set("x-instagram-rupload-params", string(params))
	h.Set("x_fb_photo_waterfall_id", uuid.NewString())
	h.Set("x-entity-type", "image/jpeg")
	h.Set("x-entity-name", entityName)
	h.Set("x-entity-length", strconv.Itoa(len(jpegData)))
	h.Set("offset", "0")
	h.Set("content-type", "application/octet-stream")
	resp, body, err := c.http.MakeRequestOnce(ctx, instagramRUploadPhotoBase+entityName, http.MethodPost, h, jpegData, types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return err
	}
	c.updateNativeSession(ctx, resp)
	var uploadResp struct {
		UploadID json.Number `json:"upload_id"`
		Status   string      `json:"status"`
	}
	if err = json.Unmarshal(body, &uploadResp); err != nil {
		return fmt.Errorf("failed to parse upload response: %w", err)
	} else if uploadResp.Status != "ok" {
		return fmt.Errorf("unexpected upload status %q", uploadResp.Status)
	} else if uploadResp.UploadID != "" && uploadResp.UploadID.String() != uploadID {
		return fmt.Errorf("upload response has a different upload ID (%s, expected %s)", uploadResp.UploadID, uploadID)
	}
	return nil
}

// changeWebProfilePicture is the instagram.com flow for cookie logins: a multipart
// profile_pic upload to accounts/web_change_profile_picture.
func (c *Client) changeWebProfilePicture(ctx context.Context, jpegData []byte) (*ProfilePictureResult, error) {
	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", `form-data; name="profile_pic"; filename="profilepic.jpg"`)
	partHeader.Set("Content-Type", "image/jpeg")
	part, err := writer.CreatePart(partHeader)
	if err != nil {
		return nil, err
	} else if _, err = part.Write(jpegData); err != nil {
		return nil, err
	} else if err = writer.Close(); err != nil {
		return nil, err
	}

	baseURL := strings.TrimSuffix(c.GetEndpoint("base_url"), "/")
	h := c.http.BuildHeaders(true, false)
	h.Del("x-fb-lsd")
	h.Set("content-type", writer.FormDataContentType())
	h.Set("x-csrftoken", c.cookies.Get(cookies.IGCookieCSRFToken))
	h.Set("x-requested-with", "XMLHttpRequest")
	h.Set("origin", baseURL)
	h.Set("referer", baseURL+"/accounts/edit/")
	h.Set("sec-fetch-dest", "empty")
	h.Set("sec-fetch-mode", "cors")
	h.Set("sec-fetch-site", "same-origin")
	if h.Get("x-ig-www-claim") == "" {
		h.Set("x-ig-www-claim", "0")
	}
	_, body, err := c.http.MakeRequestOnce(ctx, baseURL+"/accounts/web_change_profile_picture/", http.MethodPost, h, payload.Bytes(), types.NONE)
	if err != nil {
		c.checkResponseError(err)
		return nil, fmt.Errorf("failed to set profile picture: %w", err)
	}
	var resp struct {
		Status          string `json:"status"`
		ChangedProfile  bool   `json:"changed_profile"`
		ProfilePicURLHD string `json:"profile_pic_url_hd"`
		Message         string `json:"message"`
	}
	if err = json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse profile picture response: %w", err)
	} else if !resp.ChangedProfile {
		return nil, fmt.Errorf("profile picture wasn't changed (status %q: %s)", resp.Status, resp.Message)
	}
	return &ProfilePictureResult{ProfilePicURL: resp.ProfilePicURLHD}, nil
}

func parseProfilePictureUser(body []byte) (*ProfilePictureResult, error) {
	var resp struct {
		Status string `json:"status"`
		User   struct {
			ProfilePicURL string `json:"profile_pic_url"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse profile picture response: %w", err)
	} else if resp.Status != "ok" {
		return nil, fmt.Errorf("unexpected response status %q", resp.Status)
	}
	return &ProfilePictureResult{ProfilePicURL: resp.User.ProfilePicURL}, nil
}
