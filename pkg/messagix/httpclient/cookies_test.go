package httpclient

import (
	"context"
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

func TestPageLoadReportsCookieUpdates(t *testing.T) {
	setCookie := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if setCookie != "" {
			w.Header().Add("Set-Cookie", setCookie)
		}
		_, _ = w.Write([]byte("<html></html>"))
	}))
	defer srv.Close()

	c := &cookies.Cookies{Platform: types.Facebook}
	c.UpdateValues(map[cookies.MetaCookieName]string{cookies.FBCookieXS: "session", cookies.FBCookieFR: "old"})
	parent := &testParent{cookies: c, log: zerolog.Nop()}
	cli := NewHTTPClient(parent, NewConfigs(parent), exhttp.ClientSettings{})
	updates := 0
	cli.OnCookiesUpdated = func(ctx context.Context) {
		updates++
	}
	ctx := context.Background()

	steps := []struct {
		setCookie string
		want      int
	}{
		{"", 0},
		{"fr=deleted; Max-Age=0; Path=/", 1},
		{"oo=v1; Path=/", 2},
		{"oo=v1; Path=/", 2},
	}
	for i, step := range steps {
		setCookie = step.setCookie
		if _, err := cli.fetchPageData(ctx, srv.URL); err != nil {
			t.Fatalf("step %d: fetchPageData() error = %v", i, err)
		}
		if updates != step.want {
			t.Errorf("step %d: updates = %d, want %d", i, updates, step.want)
		}
	}
	if got := c.Get(cookies.FBCookieFR); got != "" {
		t.Errorf("fr = %q, want removed", got)
	}
	if got := c.Get(cookies.FBCookieOO); got != "v1" {
		t.Errorf("oo = %q, want v1", got)
	}
}
