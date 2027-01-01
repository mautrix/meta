package cookies

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type MetaCookieName string

const (
	// MetaCookieDatr seems to be a session ID that's displayed in security settings
	MetaCookieDatr             MetaCookieName = "datr"
	MetaCookieDevicePixelRatio MetaCookieName = "dpr"
	MetaCookiePSL              MetaCookieName = "ps_l"
	MetaCookiePSN              MetaCookieName = "ps_n"

	// FBCookieXS is the main session cookie for Facebook
	FBCookieXS MetaCookieName = "xs"
	// FBCookieCUser contains the user ID for Facebook
	FBCookieCUser MetaCookieName = "c_user"

	FBCookieSB               MetaCookieName = "sb"
	FBCookieFR               MetaCookieName = "fr"
	FBCookieWindowDimensions MetaCookieName = "wd"
	FBCookiePresence         MetaCookieName = "presence"
	FBCookieOO               MetaCookieName = "oo"

	// IGCookieSessionID is the main session cookie for Instagram
	IGCookieSessionID MetaCookieName = "sessionid"
	// IGCookieCSRFToken is the CSRF token for Instagram which must match the one in request headers
	IGCookieCSRFToken MetaCookieName = "csrftoken"
	// IGCookieDSUserID contains the user ID for Instagram
	IGCookieDSUserID MetaCookieName = "ds_user_id"

	IGCookieMachineID MetaCookieName = "mid"
	IGCookieDeviceID  MetaCookieName = "ig_did"
	IGCookieRUR       MetaCookieName = "rur"
	IGCookieSHBID     MetaCookieName = "shbid"
	IGCookieSHBTS     MetaCookieName = "shbts"
)

var FBRequiredCookies = []MetaCookieName{FBCookieXS, FBCookieCUser, MetaCookieDatr}
var IGRequiredCookies = []MetaCookieName{IGCookieSessionID, IGCookieCSRFToken, IGCookieDSUserID}
var IGOptionalCookies = []MetaCookieName{
	MetaCookieDatr,
	IGCookieRUR,
	IGCookieSHBID,
	IGCookieSHBTS,
	IGCookieMachineID,
	IGCookieDeviceID,
	MetaCookiePSL,
	MetaCookiePSN,
}
var igRawRoutingCookies = []MetaCookieName{IGCookieRUR, IGCookieSHBID, IGCookieSHBTS}

type Cookies struct {
	Platform types.Platform
	values   map[MetaCookieName]string
	lock     sync.RWMutex

	igWWWClaim string
}

func (c *Cookies) UpdateValues(newValues map[MetaCookieName]string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.values = make(map[MetaCookieName]string)
	for k, v := range newValues {
		c.values[MetaCookieName(k)] = v
	}
}

func (c *Cookies) MarshalJSON() ([]byte, error) {
	c.lock.RLock()
	defer c.lock.RUnlock()
	return json.Marshal(c.values)
}

func (c *Cookies) UnmarshalJSON(data []byte) error {
	c.lock.Lock()
	defer c.lock.Unlock()
	return json.Unmarshal(data, &c.values)
}

func (c *Cookies) String() string {
	c.lock.RLock()
	defer c.lock.RUnlock()
	var out []string
	for k, v := range c.values {
		if v != "" {
			out = append(out, fmt.Sprintf("%s=%s", k, v))
		}
	}
	return strings.Join(out, "; ")
}

func (c *Cookies) GetViewports() (width, height string) {
	c.lock.RLock()
	defer c.lock.RUnlock()
	pxs := strings.Split(c.values[FBCookieWindowDimensions], "x")
	if len(pxs) != 2 {
		return "1920", "1003"
	}
	return pxs[0], pxs[1]
}

func (c *Cookies) GetMissingCookieNames() []MetaCookieName {
	c.lock.RLock()
	defer c.lock.RUnlock()
	var missingCookies []MetaCookieName
	if c.Platform.IsMessenger() {
		missingCookies = slices.Clone(FBRequiredCookies)
	} else {
		missingCookies = slices.Clone(IGRequiredCookies)
	}
	return slices.DeleteFunc(missingCookies, func(name MetaCookieName) bool {
		return c.values[name] != ""
	})
}

func (c *Cookies) IsLoggedIn() bool {
	if c == nil {
		return false
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	var cookieKey MetaCookieName
	if c.Platform.IsMessenger() {
		cookieKey = FBCookieXS
	} else {
		cookieKey = IGCookieSessionID
	}
	return c.values[cookieKey] != ""
}

func (c *Cookies) GetUserID() int64 {
	c.lock.RLock()
	defer c.lock.RUnlock()
	var cookieKey MetaCookieName
	if c.Platform.IsMessenger() {
		cookieKey = FBCookieCUser
	} else {
		cookieKey = IGCookieDSUserID
	}
	userID, _ := strconv.ParseInt(c.values[cookieKey], 10, 64)
	return userID
}

func (c *Cookies) Get(key MetaCookieName) string {
	c.lock.RLock()
	defer c.lock.RUnlock()
	return c.values[key]
}

func (c *Cookies) GetAll() map[MetaCookieName]string {
	c.lock.RLock()
	defer c.lock.RUnlock()
	newMap := map[MetaCookieName]string{}
	for key, val := range c.values {
		newMap[key] = val
	}
	return newMap
}

func (c *Cookies) GetNames() []string {
	if c == nil {
		return nil
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	names := make([]string, 0, len(c.values))
	for key, val := range c.values {
		if val != "" {
			names = append(names, string(key))
		}
	}
	slices.Sort(names)
	return names
}

func (c *Cookies) Set(key MetaCookieName, value string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.values[key] = value
}

func (c *Cookies) GetWWWClaim() string {
	if c == nil {
		return ""
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	return c.igWWWClaim
}

func (c *Cookies) SetWWWClaim(claim string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.igWWWClaim = claim
}

// CookieUpdate describes what a response did to the stored cookies.
type CookieUpdate struct {
	// Changed is true if any stored cookie value was added, changed or removed,
	// excluding Instagram's ephemeral rur cookie which rotates on every response.
	Changed bool
	// RemovedSession is true if the response removed a session or user ID cookie
	// (xs, c_user, sessionid or ds_user_id).
	RemovedSession bool
}

var sessionCookies = []MetaCookieName{FBCookieXS, FBCookieCUser, IGCookieSessionID, IGCookieDSUserID}

// UpdateFromResponse applies the Set-Cookie headers of a response and reports
// what changed.
func (c *Cookies) UpdateFromResponse(r *http.Response) (update CookieUpdate) {
	if c == nil || r == nil {
		return
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.values == nil {
		c.values = make(map[MetaCookieName]string)
	}
	now := time.Now()
	for _, cookie := range r.Cookies() {
		name := MetaCookieName(cookie.Name)
		if c.Platform == types.Instagram && slices.Contains(igRawRoutingCookies, name) {
			continue
		}
		oldValue, existed := c.values[name]
		if cookie.MaxAge < 0 || (cookie.MaxAge == 0 && !cookie.Expires.IsZero() && cookie.Expires.Before(now)) {
			delete(c.values, name)
			if existed {
				update.Changed = true
				update.RemovedSession = update.RemovedSession || slices.Contains(sessionCookies, name)
			}
		} else {
			c.values[name] = cookie.Value
			update.Changed = update.Changed || !existed || oldValue != cookie.Value
		}
	}
	if c.Platform == types.Instagram {
		for _, rawCookie := range r.Header.Values("Set-Cookie") {
			if c.updateRawIGRoutingCookie(rawCookie, now) {
				update.Changed = true
			}
		}
	}
	if wwwClaim := r.Header.Get("x-ig-set-www-claim"); wwwClaim != "" {
		c.igWWWClaim = wwwClaim
	}
	return
}

func (c *Cookies) updateRawIGRoutingCookie(rawCookie string, now time.Time) bool {
	pair, attributes, _ := strings.Cut(rawCookie, ";")
	name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
	if !ok {
		return false
	}
	cookieName := MetaCookieName(strings.TrimSpace(name))
	if !slices.Contains(igRawRoutingCookies, cookieName) {
		return false
	}

	var maxAge *int64
	expired := false
	for _, rawAttribute := range strings.Split(attributes, ";") {
		attribute, attributeValue, hasValue := strings.Cut(strings.TrimSpace(rawAttribute), "=")
		if !hasValue {
			continue
		}
		switch strings.ToLower(attribute) {
		case "max-age":
			parsedMaxAge, err := strconv.ParseInt(strings.TrimSpace(attributeValue), 10, 64)
			if err == nil {
				maxAge = &parsedMaxAge
			}
		case "expires":
			expires, err := http.ParseTime(strings.TrimSpace(attributeValue))
			expired = err == nil && expires.Before(now)
		}
	}
	oldValue, existed := c.values[cookieName]
	remove := (maxAge != nil && *maxAge <= 0) || (maxAge == nil && expired)
	if remove {
		delete(c.values, cookieName)
		return existed && cookieName != IGCookieRUR
	}
	trimmed := strings.TrimSpace(value)
	c.values[cookieName] = trimmed
	return cookieName != IGCookieRUR && (!existed || oldValue != trimmed)
}
