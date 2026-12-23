package messagix

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// The request and response shapes below follow the public fca-unofficial / fb-chat-api
// changeAvatar implementations; they aren't recorded live traffic.

type profileRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn profileRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func newProfileTestClient(t *testing.T, platform types.Platform, handler func(*http.Request) (int, string)) *Client {
	t.Helper()
	c := &cookies.Cookies{Platform: platform}
	c.UpdateValues(map[cookies.MetaCookieName]string{
		cookies.FBCookieCUser: "100001",
		"xs":                  "xs-value",
	})
	client := NewClient(c, zerolog.Nop(), &Config{})
	client.http.HTTP.Transport = profileRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		status, body := handler(req)
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {"text/javascript"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})
	return client
}

func TestSetProfilePictureFacebook(t *testing.T) {
	jpegData := []byte("\xff\xd8\xff fake jpeg")
	var calls []string
	client := newProfileTestClient(t, types.Facebook, func(req *http.Request) (int, string) {
		calls = append(calls, req.URL.Path)
		switch req.URL.Path {
		case "/profile/picture/upload/":
			q := req.URL.Query()
			if req.URL.Host != "www.facebook.com" || q.Get("profile_id") != "100001" || q.Get("photo_source") != "57" || q.Get("av") != "100001" {
				t.Errorf("unexpected upload URL %s", req.URL)
			}
			if err := req.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			files := req.MultipartForm.File["file"]
			if len(files) != 1 {
				t.Fatalf("missing file part")
			}
			f, _ := files[0].Open()
			data, _ := io.ReadAll(f)
			if string(data) != string(jpegData) {
				t.Errorf("upload body mismatch")
			}
			return 200, `for (;;);{"__ar":1,"payload":{"fbid":"987654321","imageSrc":"https://scontent/x.jpg"},"lid":"1"}`
		case "/api/graphql/":
			if err := req.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if req.PostForm.Get("doc_id") != "5066134240065849" || req.PostForm.Get("fb_api_req_friendly_name") != "ProfileCometProfilePictureSetMutation" {
				t.Errorf("unexpected graphql doc: %v", req.PostForm)
			}
			var vars ProfilePictureSetVariables
			if err := json.Unmarshal([]byte(req.PostForm.Get("variables")), &vars); err != nil {
				t.Fatal(err)
			}
			in := vars.Input
			if in.ExistingPhotoID != "987654321" || in.ProfileID != "100001" || in.ActorID != "100001" ||
				in.ProfilePicMethod != "EXISTING" || in.ProfilePicSource != "TIMELINE" || !in.SkipCropping ||
				in.ScaledCropRect != (ProfilePictureRect{Height: 1, Width: 1}) || !vars.IsProfile || vars.IsPage {
				t.Errorf("unexpected variables %+v", vars)
			}
			return 200, `{"data":{"profile_picture_set":{"client_mutation_id":"1","profile":{"id":"100001"}}},"extensions":{"is_final":true}}`
		}
		t.Errorf("unexpected request %s", req.URL)
		return 404, `{}`
	})
	if err := client.Facebook.SetProfilePicture(context.Background(), jpegData); err != nil {
		t.Fatal(err)
	} else if len(calls) != 2 {
		t.Fatalf("expected 2 requests, got %v", calls)
	}
}

func TestSetProfilePictureFacebookErrors(t *testing.T) {
	for name, resp := range map[string]string{
		"upload error":  `for (;;);{"__ar":1,"error":1357001,"errorSummary":"Not logged in","errorDescription":"Please log in"}`,
		"graphql error": `{"errors":[{"message":"A server error field_exception occured.","severity":"CRITICAL","code":1675030}],"data":{"profile_picture_set":null}}`,
		"no data":       `{"data":{"profile_picture_set":null}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := newProfileTestClient(t, types.Facebook, func(req *http.Request) (int, string) {
				if req.URL.Path == "/profile/picture/upload/" && name != "upload error" {
					return 200, `for (;;);{"__ar":1,"payload":{"fbid":"1"}}`
				}
				return 200, resp
			})
			if err := client.Facebook.SetProfilePicture(context.Background(), []byte("x")); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestSetProfilePictureMessengerUnsupported(t *testing.T) {
	client := newProfileTestClient(t, types.Messenger, func(req *http.Request) (int, string) {
		t.Errorf("unexpected request %s", req.URL)
		return 500, `{}`
	})
	if err := client.Facebook.SetProfilePicture(context.Background(), []byte("x")); err == nil {
		t.Fatal("expected error for messenger.com login")
	}
}
