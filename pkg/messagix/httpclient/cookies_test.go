package httpclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exhttp"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type testParent struct {
	cookies *cookies.Cookies
	log     zerolog.Logger
}

func (p *testParent) GetPlatform() types.Platform    { return types.Facebook }
func (p *testParent) GetLogger() *zerolog.Logger     { return &p.log }
func (p *testParent) GetCookies() *cookies.Cookies   { return p.cookies }
func (p *testParent) GetEndpoint(name string) string { return "" }
func (p *testParent) IsAuthenticated() bool          { return true }

type pageResponse struct {
	setCookie string
	location  string
}

func newTestPageClient(t *testing.T, resp *pageResponse) (*HTTPClient, *cookies.Cookies, *int, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/messages" {
			_, _ = w.Write([]byte("<html></html>"))
			return
		}
		if resp.setCookie != "" {
			w.Header().Add("Set-Cookie", resp.setCookie)
		}
		if resp.location != "" {
			http.Redirect(w, r, resp.location, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("<html></html>"))
	}))
	t.Cleanup(srv.Close)

	c := &cookies.Cookies{Platform: types.Facebook}
	c.UpdateValues(map[cookies.MetaCookieName]string{
		cookies.FBCookieXS:    "session",
		cookies.FBCookieCUser: "4",
		cookies.FBCookieFR:    "old",
	})
	parent := &testParent{cookies: c, log: zerolog.Nop()}
	cli := NewHTTPClient(parent, NewConfigs(parent), exhttp.ClientSettings{})
	updates := new(int)
	cli.OnCookiesUpdated = func(ctx context.Context) {
		*updates++
	}
	return cli, c, updates, srv.URL + "/messages"
}

func TestPageLoadReportsCookieUpdates(t *testing.T) {
	resp := &pageResponse{}
	cli, c, updates, url := newTestPageClient(t, resp)
	ctx := context.Background()

	steps := []struct {
		setCookie string
		want      int
	}{
		{"", 0},
		{"fr=deleted; Max-Age=0; Path=/", 1},
		{"oo=v1; Path=/", 2},
		{"oo=v1; Path=/", 2},
		{"xs=refreshed; Path=/", 3},
	}
	for i, step := range steps {
		resp.setCookie = step.setCookie
		if _, err := cli.fetchPageData(ctx, url); err != nil {
			t.Fatalf("step %d: fetchPageData() error = %v", i, err)
		}
		if *updates != step.want {
			t.Errorf("step %d: updates = %d, want %d", i, *updates, step.want)
		}
	}
	if got := c.Get(cookies.FBCookieFR); got != "" {
		t.Errorf("fr = %q, want removed", got)
	}
	if got := c.Get(cookies.FBCookieOO); got != "v1" {
		t.Errorf("oo = %q, want v1", got)
	}
	if got := c.Get(cookies.FBCookieXS); got != "refreshed" {
		t.Errorf("xs = %q, want refreshed", got)
	}
}

func TestPageLoadDoesNotReportSessionEndingCookieChanges(t *testing.T) {
	tests := []struct {
		name    string
		resp    pageResponse
		wantErr error
	}{
		{"checkpoint redirect", pageResponse{setCookie: "xs=other; Path=/", location: "/checkpoint/123/"}, ErrCheckpointRequired},
		{"challenge redirect", pageResponse{setCookie: "oo=v2; Path=/", location: "/challenge/"}, ErrChallengeRequired},
		{"login redirect", pageResponse{setCookie: "oo=v2; Path=/", location: "/login.php?next=x"}, ErrTokenInvalidated},
		{"xs removed", pageResponse{setCookie: "xs=deleted; Max-Age=0; Path=/"}, nil},
		{"c_user removed", pageResponse{setCookie: "c_user=deleted; Max-Age=0; Path=/"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := tt.resp
			cli, _, updates, url := newTestPageClient(t, &resp)
			_, err := cli.fetchPageData(context.Background(), url)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("fetchPageData() error = %v", err)
			} else if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("fetchPageData() error = %v, want %v", err, tt.wantErr)
			}
			if *updates != 0 {
				t.Errorf("updates = %d, want 0", *updates)
			}
		})
	}
}
