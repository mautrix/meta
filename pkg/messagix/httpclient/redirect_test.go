package httpclient

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRestoreCookieHeader(t *testing.T) {
	cases := []struct {
		name string
		from string
		to   string
		want bool
	}{
		{"regional facebook redirect", "https://www.facebook.com/messages", "https://web.facebook.com/messages?_rdc=1&_rdr", true},
		{"messenger to facebook", "https://www.messenger.com/", "https://www.facebook.com/messages", false},
		{"third party host", "https://www.facebook.com/messages", "https://example.com/", false},
		{"lookalike domain", "https://www.facebook.com/messages", "https://web.evilfacebook.com/", false},
		{"downgrade to http", "https://www.facebook.com/messages", "http://web.facebook.com/messages", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig, _ := http.NewRequest(http.MethodGet, tc.from, nil)
			orig.Header.Set("cookie", "c_user=1; xs=2")
			next, _ := http.NewRequest(http.MethodGet, tc.to, nil)
			restoreCookieHeader(next, []*http.Request{orig})
			if got := next.Header.Get("Cookie") != ""; got != tc.want {
				t.Fatalf("cookie restored = %v, want %v", got, tc.want)
			}
		})
	}
}

type regionalRedirectTransport struct {
	cookieOnWeb string
}

func (rt *regionalRedirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: req}
	if req.URL.Host == "www.facebook.com" {
		resp.StatusCode = http.StatusFound
		resp.Header.Set("Location", "https://web.facebook.com/messages?_rdc=1&_rdr")
	} else {
		rt.cookieOnWeb = req.Header.Get("Cookie")
	}
	return resp, nil
}

func TestRegionalRedirectKeepsCookies(t *testing.T) {
	for _, withFix := range []bool{false, true} {
		rt := &regionalRedirectTransport{}
		cli := &http.Client{Transport: rt, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if withFix {
				restoreCookieHeader(req, via)
			}
			return nil
		}}
		req, _ := http.NewRequest(http.MethodGet, "https://www.facebook.com/messages", nil)
		req.Header.Set("cookie", "c_user=1; xs=2")
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if withFix && rt.cookieOnWeb != "c_user=1; xs=2" {
			t.Fatalf("with fix: web.facebook.com got cookie %q", rt.cookieOnWeb)
		}
		if !withFix && rt.cookieOnWeb != "" {
			t.Fatalf("without fix: expected net/http to drop the cookie, got %q", rt.cookieOnWeb)
		}
	}
}
