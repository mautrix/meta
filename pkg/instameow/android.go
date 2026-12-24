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
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"image"
	imgjpeg "image/jpeg"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

const maxAvatarDimension = 4096

func (c *Client) EditGroupAvatar(ctx context.Context, threadID string, avatar []byte) error {
	detectedType := http.DetectContentType(avatar)
	if detectedType != "image/jpeg" && detectedType != "image/png" {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(avatar))
		if err != nil {
			return fmt.Errorf("failed to decode avatar image config: %w", err)
		} else if cfg.Width > maxAvatarDimension || cfg.Height > maxAvatarDimension {
			return fmt.Errorf("avatar image is too large (%dx%d)", cfg.Width, cfg.Height)
		}
		img, _, err := image.Decode(bytes.NewReader(avatar))
		if err != nil {
			return fmt.Errorf("failed to decode avatar image: %w", err)
		}
		var buf bytes.Buffer
		if err = imgjpeg.Encode(&buf, img, nil); err != nil {
			return fmt.Errorf("failed to encode avatar image as jpeg: %w", err)
		}
		avatar = buf.Bytes()
		detectedType = "image/jpeg"
	}

	h := c.buildAndroidHeaders()
	h.Set("priority", "u=6, i")
	mediaID, err := c.uploadNativeMedia(ctx, strconv.FormatInt(c.cookies.GetUserID(), 10), "messenger_image", avatar, detectedType, h)
	if err != nil {
		return fmt.Errorf("failed to upload group avatar: %w", err)
	}

	igVariables := &graphql.IGEditGroupAvatarGraphQLRequestPayload{
		ThreadID:           threadID,
		OfflineThreadingID: strconv.FormatInt(methods.GenerateEpochID(), 10),
		AttachmentFBID:     strconv.FormatInt(mediaID, 10),
	}

	_, err = c.makeIGraphQLRequest(ctx, "IGDirectUpdateThreadImageMutation", "xig_direct_update_thread_image", igVariables)
	if err != nil {
		return fmt.Errorf("failed to set group avatar: %w", err)
	}

	return nil
}

func (c *Client) uploadNativeMedia(ctx context.Context, entityPrefix, namespace string, data []byte, mimeType string, h http.Header) (int64, error) {
	entityName := fmt.Sprintf("%s_0_%d", entityPrefix, methods.GenerateEpochID())
	h.Set("content-type", "application/octet-stream")
	h.Set(strings.TrimPrefix(namespace, "messenger_")+"_type", "FILE_ATTACHMENT")
	h.Set("x-entity-name", cmp.Or(h.Get("x-entity-name"), entityName))
	h.Set("x-entity-length", strconv.Itoa(len(data)))
	h.Set("x-entity-type", mimeType)
	h.Set("offset", "0")
	resp, mediaID, err := c.http.SendInstagramAppRUploadRequest(ctx, c.GetEndpoint("rupload_ig")+namespace+"/"+entityName, h, data)
	if err != nil {
		c.checkResponseError(err)
		return 0, err
	}
	c.updateNativeSession(ctx, resp)
	return mediaID, nil
}

func (c *Client) RemoveGroupAvatar(ctx context.Context, threadID string) error {
	igVariables := &graphql.IGEditGroupAvatarGraphQLRequestPayload{
		ThreadID:           threadID,
		OfflineThreadingID: strconv.FormatInt(methods.GenerateEpochID(), 10),
	}

	_, err := c.makeIGraphQLRequest(ctx, "IGDirectRemoveThreadImageMutation", "xig_direct_remove_thread_image", igVariables)
	if err != nil {
		return fmt.Errorf("failed to remove group avatar: %w", err)
	}

	return nil
}

func (c *Client) buildAndroidHeaders() http.Header {
	if c.mobileSession.Load() != nil {
		return c.instagramAccountManagerHeaders()
	}
	h := http.Header{}
	h.Set("authorization", c.http.GetRUploadToken())
	h.Set("user-agent", useragent.IGAndroidUserAgent)
	h.Set("ig-intended-user-id", strconv.FormatInt(c.cookies.GetUserID(), 10))
	h.Set("ig-u-ds-user-id", strconv.FormatInt(c.cookies.GetUserID(), 10))
	h.Set("x-mid", c.cookies.Get(cookies.IGCookieMachineID))
	h.Set("x-ig-app-id", useragent.IGAndroidAppID)
	return h
}

const pandoAnalyticsTags = `{"network_tags":{"product":"` + useragent.IGAndroidAppID + `","request_category":"graphql","purpose":"none","retry_attempt":"0"}}`

func (c *Client) makeIGraphQLRequest(ctx context.Context, docName, rootFieldName string, variables interface{}) ([]byte, error) {
	graphQLDoc, ok := graphql.GraphQLDocs[docName]
	if !ok {
		return nil, fmt.Errorf("graphql doc %s not found", docName)
	}
	native := c.mobileSession.Load() != nil
	h := c.buildAndroidHeaders()
	h.Del("x-ig-www-claim")
	h.Set("x-fb-friendly-name", graphQLDoc.FriendlyName)
	if rootFieldName != "" {
		h.Set("x-root-field-name", rootFieldName)
	}
	h.Set("x-graphql-client-library", "pando")
	h.Set("x-client-doc-id", graphQLDoc.ClientDocID)
	h.Set("x-fb-http-engine", "Tigon/MNS/TCP")
	h.Set("priority", "u=3, i")
	h.Set("x-tigon-is-retry", "False")
	if native {
		h.Set("x-fb-request-analytics-tags", pandoAnalyticsTags)
		h.Set("x-ig-validate-null-in-legacy-dict", "true")
	}

	graphQLUrl := c.GetEndpoint("i_graphql")

	vBytes, err := json.Marshal(variables)
	if err != nil {
		return nil, err
	}
	payloadBytes := []byte(orderedQuery(
		"method", "post",
		"format", "json",
		"server_timestamps", "true",
		"locale", "user",
		"fb_api_req_friendly_name", graphQLDoc.FriendlyName,
		"client_doc_id", graphQLDoc.ClientDocID,
		"variables", string(vBytes),
	))
	if native {
		payloadBytes, err = gzipPayload(payloadBytes)
		if err != nil {
			return nil, fmt.Errorf("failed to compress graphql request: %w", err)
		}
		h.Set("content-encoding", "gzip")
	}

	resp, respBody, err := c.http.MakeRequest(ctx, graphQLUrl, http.MethodPost, h, payloadBytes, types.FORM)
	if err != nil {
		c.checkResponseError(err)
		return nil, err
	}
	c.updateNativeSession(ctx, resp)

	return respBody, nil
}

func gzipPayload(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func orderedQuery(pairs ...string) string {
	var buf strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			buf.WriteByte('&')
		}
		buf.WriteString(url.QueryEscape(pairs[i]))
		buf.WriteByte('=')
		buf.WriteString(url.QueryEscape(pairs[i+1]))
	}
	return buf.String()
}
