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

package weburl

import (
	"regexp"
	"strings"

	"go.mau.fi/util/emojirunes"
)

// TODO replace this package with xurls? (unless it's too different from what native instagram android does)

const (
	urlUCSChar = `\x{A1}-\x{1FFF}\x{200B}-\x{2027}\x{202A}-\x{202E}\x{2030}-\x{2FFF}\x{3001}-\x{D7FF}` +
		`\x{F900}-\x{FDCF}\x{FDF0}-\x{FFEF}\x{10000}-\x{DFFFD}\x{E1000}-\x{EFFFD}`
	urlLabelChar    = `a-zA-Z0-9` + urlUCSChar
	urlIRILabel     = `[` + urlLabelChar + `](?:[` + urlLabelChar + `_\-]{0,61}[` + urlLabelChar + `])?`
	urlHostName     = `(?:` + urlIRILabel + `\.)+(?:xn\-\-[\w\-]{0,58}\w|[a-zA-Z` + urlUCSChar + `]{2,63})`
	urlIPOctet      = `(?:25[0-5]|2[0-4][0-9]|[0-1][0-9]{2}|[1-9][0-9]|[1-9]|0)`
	urlIPAddress    = `(?:25[0-5]|2[0-4][0-9]|[0-1][0-9]{2}|[1-9][0-9]|[1-9])\.` + urlIPOctet + `\.` + urlIPOctet + `\.(?:25[0-5]|2[0-4][0-9]|[0-1][0-9]{2}|[1-9][0-9]|[0-9])`
	urlUserInfoChar = `(?:[a-zA-Z0-9$\-_.+!*'(),;?&=]|%[a-fA-F0-9]{2})`
	urlUserInfo     = urlUserInfoChar + `{1,64}(?::` + urlUserInfoChar + `{1,25})?@`
	urlPathAndQuery = `[/?](?:[` + urlLabelChar + `;/?:@&=#~\-.+!*'(),_$]|%[a-fA-F0-9]{2})*`
)

var (
	webURLRegex  = regexp.MustCompile(`(?:(?i:http|https|rtsp|ftp)://(?:` + urlUserInfo + `)?)?(?:` + urlHostName + `|` + urlIPAddress + `)(?::\d{1,5})?(?:` + urlPathAndQuery + `)?(?:\b|$|^)`)
	emailRegex   = regexp.MustCompile(`[a-zA-Z0-9+._%\-]{1,256}@[a-zA-Z0-9][a-zA-Z0-9\-]{0,64}(?:\.[a-zA-Z0-9][a-zA-Z0-9\-]{0,25})+`)
	atNameRegex  = regexp.MustCompile(`(?i)(?:^|\W)(?:@meta ai|@[a-z0-9_]+(?:\.[a-z0-9_]+)*)`)
	postURLRegex = regexp.MustCompile(`(?i)^https?://www\.(?:threads\.(?:com|net)/@[\w\-.]+/post/[\w\-]+/.*|meta\.ai/@[\w\-.]+(?:/post/[\w\-]+)?/?.*|meta\.ai/media-share/[\w\-]+/?.*)$`)
)

func IsLinkText(text string) bool {
	if url := webURLRegex.FindString(text); url == "" || strings.ContainsFunc(url, emojirunes.Is) {
		return false
	} else if atNameRegex.MatchString(text) && !postURLRegex.MatchString(text) {
		return false
	}
	return !emailRegex.MatchString(text)
}

func FindLinks(text string) []string {
	var links []string
	for _, url := range webURLRegex.FindAllString(text, -1) {
		if !strings.ContainsFunc(url, emojirunes.Is) {
			links = append(links, url)
		}
	}
	return links
}
