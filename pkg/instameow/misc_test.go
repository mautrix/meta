package instameow

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func TestFetchMediaOnlyTreatsMediaNotFoundAsNotFound(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		notFound bool
	}{
		{"media not found", http.StatusBadRequest, `{"message":"Media not found or unavailable","status":"fail"}`, true},
		{"rate limit", http.StatusBadRequest, `{"message":"Please wait a few minutes before you try again.","spam":true,"status":"fail"}`, false},
		{"error type only", http.StatusBadRequest, `{"error_type":"consent_required","status":"fail"}`, false},
		{"html", http.StatusBadRequest, `<html>Bad Request</html>`, false},
		{"empty", http.StatusBadRequest, ``, false},
		{"not found message on 404", http.StatusNotFound, `{"message":"Media not found or unavailable","status":"fail"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := NewClient(ClientParams{
				Cookies: &cookies.Cookies{Platform: types.Instagram},
				Log:     zerolog.Nop(),
			})
			requests := 0
			client.http.HTTP.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
				requests++
				if request.URL.Path != "/api/v1/media/123/info/" {
					t.Fatalf("unexpected media info path %q", request.URL.Path)
				}
				return mobileLoginTestResponse(request, tc.status, http.Header{}, tc.body), nil
			})
			_, err := client.FetchMedia(context.Background(), "123", "")
			if err == nil {
				t.Fatal("expected FetchMedia to fail")
			} else if requests != 1 {
				t.Fatalf("expected 1 request, got %d", requests)
			} else if got := errors.Is(err, ErrMediaNotFound); got != tc.notFound {
				t.Fatalf("errors.Is(err, ErrMediaNotFound) = %v, want %v (err: %v)", got, tc.notFound, err)
			}
		})
	}
}
