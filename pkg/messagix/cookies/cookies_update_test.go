package cookies

import (
	"net/http"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func responseWithCookies(setCookies ...string) *http.Response {
	return &http.Response{Header: http.Header{"Set-Cookie": setCookies}}
}

func TestUpdateFromResponseReportsChanges(t *testing.T) {
	c := &Cookies{Platform: types.Facebook}
	c.UpdateValues(map[MetaCookieName]string{
		FBCookieXS:    "session",
		FBCookieCUser: "4",
		FBCookieFR:    "old-fr",
	})

	tests := []struct {
		name       string
		setCookies []string
		want       CookieUpdate
	}{
		{"no cookies", nil, CookieUpdate{}},
		{"same value", []string{"xs=session; Path=/; Domain=.facebook.com; Secure; HttpOnly"}, CookieUpdate{}},
		{"new cookie", []string{"oo=v1; Max-Age=157680000; Path=/; Domain=.facebook.com; Secure; HttpOnly"}, CookieUpdate{Changed: true}},
		{"new cookie again", []string{"oo=v1; Max-Age=157680000; Path=/; Domain=.facebook.com; Secure; HttpOnly"}, CookieUpdate{}},
		{"removed cookie", []string{"fr=deleted; Expires=Thu, 01 Jan 1970 00:00:01 GMT; Max-Age=0; Path=/; Domain=.facebook.com; Secure; HttpOnly"}, CookieUpdate{Changed: true}},
		{"removing missing cookie", []string{"fr=deleted; Expires=Thu, 01 Jan 1970 00:00:01 GMT; Max-Age=0; Path=/; Domain=.facebook.com; Secure; HttpOnly"}, CookieUpdate{}},
		{"changed session value", []string{"xs=rotated; Path=/; Domain=.facebook.com; Secure; HttpOnly"}, CookieUpdate{Changed: true}},
		{"one of several changed", []string{"xs=rotated; Path=/", "datr=new; Path=/"}, CookieUpdate{Changed: true}},
	}
	for _, tt := range tests {
		if got := c.UpdateFromResponse(responseWithCookies(tt.setCookies...)); got != tt.want {
			t.Errorf("%s: UpdateFromResponse() = %+v, want %+v", tt.name, got, tt.want)
		}
	}

	want := map[MetaCookieName]string{
		FBCookieXS:     "rotated",
		FBCookieCUser:  "4",
		FBCookieOO:     "v1",
		MetaCookieDatr: "new",
	}
	got := c.GetAll()
	if len(got) != len(want) {
		t.Fatalf("cookies = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("cookie %s = %q, want %q", k, got[k], v)
		}
	}
}

func TestUpdateFromResponseRemovedSession(t *testing.T) {
	for _, name := range []string{"xs", "c_user"} {
		c := &Cookies{Platform: types.Facebook}
		c.UpdateValues(map[MetaCookieName]string{FBCookieXS: "session", FBCookieCUser: "4"})
		got := c.UpdateFromResponse(responseWithCookies(name + "=deleted; Max-Age=0; Path=/"))
		if want := (CookieUpdate{Changed: true, RemovedSession: true}); got != want {
			t.Errorf("removing %s: UpdateFromResponse() = %+v, want %+v", name, got, want)
		}
		if c.Get(MetaCookieName(name)) != "" {
			t.Errorf("removing %s: cookie still set", name)
		}
	}
}

func TestUpdateFromResponseNil(t *testing.T) {
	var c *Cookies
	if c.UpdateFromResponse(responseWithCookies("xs=1")).Changed {
		t.Error("nil cookies reported a change")
	}
	if (&Cookies{}).UpdateFromResponse(nil).Changed {
		t.Error("nil response reported a change")
	}
}
