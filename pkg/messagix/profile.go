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

package messagix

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

	"github.com/google/go-querystring/query"
	"go.mau.fi/util/random"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// profilePhotoSourceUpload is the photo_source facebook.com uses for a new profile picture upload.
const profilePhotoSourceUpload = "57"

type profilePictureUploadResponse struct {
	types.ErrorResponse
	Payload struct {
		FBID json.Number `json:"fbid"`
	} `json:"payload"`
}

type ProfilePictureSetInput struct {
	Caption          string             `json:"caption"`
	ExistingPhotoID  string             `json:"existing_photo_id"`
	ExpirationTime   *int64             `json:"expiration_time"`
	ProfileID        string             `json:"profile_id"`
	ProfilePicMethod string             `json:"profile_pic_method"`
	ProfilePicSource string             `json:"profile_pic_source"`
	ScaledCropRect   ProfilePictureRect `json:"scaled_crop_rect"`
	SkipCropping     bool               `json:"skip_cropping"`
	ActorID          string             `json:"actor_id"`
	ClientMutationID string             `json:"client_mutation_id"`
}

type ProfilePictureRect struct {
	Height float64 `json:"height"`
	Width  float64 `json:"width"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
}

type ProfilePictureSetVariables struct {
	Input     ProfilePictureSetInput `json:"input"`
	IsPage    bool                   `json:"isPage"`
	IsProfile bool                   `json:"isProfile"`
	Scale     int                    `json:"scale"`
}

// SetProfilePicture uploads jpegData as a photo and makes it the logged-in user's profile
// picture. It only works for facebook.com logins: messenger.com cookies aren't valid for the
// profile endpoints.
func (fb *FacebookMethods) SetProfilePicture(ctx context.Context, jpegData []byte) error {
	c := fb.client
	if !c.GetPlatform().IsViaFacebook() {
		return fmt.Errorf("setting the profile picture isn't supported on %s", c.GetPlatform())
	}
	userID := strconv.FormatInt(c.cookies.GetUserID(), 10)
	photoID, err := fb.uploadProfilePhoto(ctx, userID, jpegData)
	if err != nil {
		return fmt.Errorf("failed to upload profile picture: %w", err)
	}
	var result json.RawMessage
	err = c.makeGraphQLRequest(ctx, "ProfileCometProfilePictureSetMutation", &ProfilePictureSetVariables{
		Input: ProfilePictureSetInput{
			ExistingPhotoID:  photoID,
			ProfileID:        userID,
			ProfilePicMethod: "EXISTING",
			ProfilePicSource: "TIMELINE",
			ScaledCropRect:   ProfilePictureRect{Height: 1, Width: 1},
			SkipCropping:     true,
			ActorID:          userID,
			ClientMutationID: strconv.Itoa(rand.IntN(20)),
		},
		IsProfile: true,
		Scale:     3,
	}, &result)
	if err != nil {
		return fmt.Errorf("failed to set profile picture: %w", err)
	}
	var data struct {
		ProfilePictureSet json.RawMessage `json:"profile_picture_set"`
	}
	if err = json.Unmarshal(result, &data); err != nil {
		return fmt.Errorf("failed to parse profile picture response: %w", err)
	} else if len(data.ProfilePictureSet) == 0 || bytes.Equal(data.ProfilePictureSet, []byte("null")) {
		return errors.New("profile picture response didn't contain profile_picture_set")
	}
	return nil
}

func (fb *FacebookMethods) uploadProfilePhoto(ctx context.Context, userID string, jpegData []byte) (string, error) {
	c := fb.client
	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	if err := writer.SetBoundary("----WebKitFormBoundary" + random.String(16)); err != nil {
		return "", err
	}
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", `form-data; name="file"; filename="profile.jpg"`)
	partHeader.Set("Content-Type", "image/jpeg")
	part, err := writer.CreatePart(partHeader)
	if err != nil {
		return "", err
	} else if _, err = part.Write(jpegData); err != nil {
		return "", err
	} else if err = writer.Close(); err != nil {
		return "", err
	}

	httpQuery := c.http.NewHTTPQuery()
	httpQuery.Av = userID
	queryValues, err := query.Values(httpQuery)
	if err != nil {
		return "", err
	}
	queryValues.Set("profile_id", userID)
	queryValues.Set("photo_source", profilePhotoSourceUpload)
	reqURL := c.GetEndpoint("base_url") + "/profile/picture/upload/?" + queryValues.Encode()

	h := c.http.BuildHeaders(true, false)
	h.Set("accept", "*/*")
	h.Set("content-type", writer.FormDataContentType())
	h.Set("origin", c.GetEndpoint("base_url"))
	h.Set("referer", c.GetEndpoint("base_url")+"/profile.php?id="+userID)
	h.Set("sec-fetch-dest", "empty")
	h.Set("sec-fetch-mode", "cors")
	h.Set("sec-fetch-site", "same-origin")
	_, body, err := c.http.MakeRequestOnce(ctx, reqURL, http.MethodPost, h, payload.Bytes(), types.NONE)
	if err != nil {
		return "", err
	}
	body = bytes.TrimPrefix(body, httpclient.AntiJSPrefix)
	var resp profilePictureUploadResponse
	if err = json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("failed to parse upload response: %w", err)
	} else if err = resp.AsError(); err != nil {
		return "", err
	} else if resp.Payload.FBID == "" || resp.Payload.FBID == "0" {
		return "", errors.New("upload response didn't contain a photo ID")
	}
	return resp.Payload.FBID.String(), nil
}
