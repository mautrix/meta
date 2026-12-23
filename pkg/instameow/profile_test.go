package instameow

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// The request and response shapes below follow the public instagrapi and instagram-private-api
// clients (native) and instagram-web-api / Maskbook (web); they aren't recorded live traffic.

func newProfileTestClient(t *testing.T, native bool, handler func(*http.Request) (int, string)) *Client {
	t.Helper()
	c := &cookies.Cookies{Platform: types.Instagram}
	c.UpdateValues(map[cookies.MetaCookieName]string{
		cookies.IGCookieCSRFToken: "csrf-token",
		cookies.IGCookieDSUserID:  "1234",
	})
	client := NewClient(ClientParams{Cookies: c, Log: zerolog.Nop()})
	if native {
		client.SetInstagramNativeSession(&types.InstagramNativeSession{
			Authorization: "Bearer IGT:2:token",
			UserID:        "1234",
			Device:        types.InstagramLoginDevice{DeviceID: "device-uuid"},
		})
	}
	client.http.HTTP.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status, body := handler(req)
		return mobileLoginTestResponse(req, status, http.Header{}, body), nil
	})
	return client
}

func readSignedBody(t *testing.T, req *http.Request) map[string]string {
	t.Helper()
	raw, _ := io.ReadAll(req.Body)
	values, err := url.ParseQuery(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	signed, ok := strings.CutPrefix(values.Get("signed_body"), "SIGNATURE.")
	if !ok {
		t.Fatalf("request body isn't signed: %s", raw)
	}
	var payload map[string]string
	if err = json.Unmarshal([]byte(signed), &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestChangeProfilePictureNative(t *testing.T) {
	jpegData := []byte("\xff\xd8\xff fake jpeg")
	var uploadID string
	var calls []string
	client := newProfileTestClient(t, true, func(req *http.Request) (int, string) {
		calls = append(calls, req.URL.Host+req.URL.Path)
		switch {
		case req.URL.Host == "i.instagram.com" && strings.HasPrefix(req.URL.Path, "/rupload_igphoto/"):
			var params map[string]string
			if err := json.Unmarshal([]byte(req.Header.Get("x-instagram-rupload-params")), &params); err != nil {
				t.Fatal(err)
			}
			uploadID = params["upload_id"]
			if params["media_type"] != "1" || uploadID == "" {
				t.Errorf("unexpected rupload params %v", params)
			}
			if !strings.HasPrefix(req.URL.Path, "/rupload_igphoto/"+uploadID+"_0_") {
				t.Errorf("entity name %q doesn't start with upload ID %s", req.URL.Path, uploadID)
			}
			if req.Header.Get("authorization") != "Bearer IGT:2:token" || req.Header.Get("x-entity-type") != "image/jpeg" {
				t.Errorf("missing upload headers: %v", req.Header)
			}
			body, _ := io.ReadAll(req.Body)
			if string(body) != string(jpegData) {
				t.Errorf("upload body mismatch")
			}
			return 200, `{"upload_id":"` + uploadID + `","xsharing_nonces":{},"status":"ok"}`
		case req.URL.Path == "/api/v1/accounts/change_profile_picture/":
			payload := readSignedBody(t, req)
			if payload["upload_id"] != uploadID || payload["use_fbuploader"] != "true" || payload["_uuid"] != "device-uuid" {
				t.Errorf("unexpected change payload %v", payload)
			}
			return 200, `{"user":{"pk":1234,"profile_pic_url":"https://scontent.cdninstagram.com/v/new_pic.jpg"},"status":"ok"}`
		}
		t.Errorf("unexpected request %s", req.URL)
		return 404, `{}`
	})
	result, err := client.ChangeProfilePicture(context.Background(), jpegData)
	if err != nil {
		t.Fatal(err)
	} else if result.ProfilePicURL != "https://scontent.cdninstagram.com/v/new_pic.jpg" {
		t.Fatalf("unexpected result %+v", result)
	} else if len(calls) != 2 {
		t.Fatalf("expected 2 requests, got %v", calls)
	}
}

func TestChangeProfilePictureNativeFailure(t *testing.T) {
	client := newProfileTestClient(t, true, func(req *http.Request) (int, string) {
		if strings.HasPrefix(req.URL.Path, "/rupload_igphoto/") {
			return 200, `{"status":"ok"}`
		}
		return 400, `{"message":"feedback_required","status":"fail"}`
	})
	if _, err := client.ChangeProfilePicture(context.Background(), []byte("x")); err == nil {
		t.Fatal("expected error")
	}
}

func TestRemoveProfilePictureNative(t *testing.T) {
	called := false
	client := newProfileTestClient(t, true, func(req *http.Request) (int, string) {
		if req.URL.Path != "/api/v1/accounts/remove_profile_picture/" {
			t.Errorf("unexpected request %s", req.URL)
			return 404, `{}`
		}
		called = true
		payload := readSignedBody(t, req)
		if payload["_uid"] != "1234" || payload["_uuid"] != "device-uuid" {
			t.Errorf("unexpected remove payload %v", payload)
		}
		return 200, `{"user":{"pk":1234,"profile_pic_url":"https://scontent.cdninstagram.com/default.jpg"},"status":"ok"}`
	})
	if err := client.RemoveProfilePicture(context.Background()); err != nil {
		t.Fatal(err)
	} else if !called {
		t.Fatal("remove endpoint wasn't called")
	}
}

func TestChangeProfilePictureWeb(t *testing.T) {
	client := newProfileTestClient(t, false, func(req *http.Request) (int, string) {
		if req.URL.String() != "https://www.instagram.com/accounts/web_change_profile_picture/" {
			t.Errorf("unexpected request %s", req.URL)
			return 404, `{}`
		}
		if req.Header.Get("x-csrftoken") != "csrf-token" {
			t.Errorf("missing csrf token header")
		}
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		files := req.MultipartForm.File["profile_pic"]
		if len(files) != 1 || files[0].Header.Get("Content-Type") != "image/jpeg" {
			t.Errorf("missing profile_pic part")
		}
		return 200, `{"changed_profile":true,"id":1234,"has_profile_pic":true,"profile_pic_url":"https://x/s.jpg","profile_pic_url_hd":"https://x/hd.jpg","status":"ok"}`
	})
	result, err := client.ChangeProfilePicture(context.Background(), []byte("\xff\xd8\xff"))
	if err != nil {
		t.Fatal(err)
	} else if result.ProfilePicURL != "https://x/hd.jpg" {
		t.Fatalf("unexpected result %+v", result)
	}
}

func TestChangeProfilePictureWebNotChanged(t *testing.T) {
	client := newProfileTestClient(t, false, func(req *http.Request) (int, string) {
		return 200, `{"changed_profile":false,"status":"ok"}`
	})
	if _, err := client.ChangeProfilePicture(context.Background(), []byte("x")); err == nil {
		t.Fatal("expected error")
	}
}

func TestRemoveProfilePictureWebUnsupported(t *testing.T) {
	client := newProfileTestClient(t, false, func(req *http.Request) (int, string) {
		t.Errorf("unexpected request %s", req.URL)
		return 500, `{}`
	})
	if err := client.RemoveProfilePicture(context.Background()); !errors.Is(err, ErrProfilePictureRemoveUnsupported) {
		t.Fatalf("expected unsupported error, got %v", err)
	}
}
