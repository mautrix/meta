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

package httpclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	"golang.org/x/net/html"

	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// var jsDatrPattern = regexp.MustCompile(`"_js_datr","([^"]+)"`)
var versionPattern = regexp.MustCompile(`__d\("LSVersion"[^)]+\)\{\w\.exports="(\d+)"\}`)

type BBoxContainer struct {
	BBox *BBox `json:"__bbox,omitempty"`
}

type BBox struct {
	Require []*ModuleEntry `json:"require"`
	Define  []*ModuleEntry `json:"define"`
	// Might also contain instances, markup, elements, contexts
}

type ModuleEntry struct {
	Name string
	Data []json.RawMessage
}

func (me *ModuleEntry) UnmarshalJSON(data []byte) error {
	var fullData []json.RawMessage
	err := json.Unmarshal(data, &fullData)
	if err != nil {
		return err
	}
	err = json.Unmarshal(fullData[0], &me.Name)
	if err != nil {
		return fmt.Errorf("failed to unmarshal ssjs entry name: %w", err)
	}
	me.Data = fullData[1:]
	return nil
}

type AttributeMap map[string]string
type ScriptTag struct {
	Attributes AttributeMap
	Content    string
}

type LinkTag struct {
	Attributes AttributeMap
}

type InputTag struct {
	Attributes AttributeMap
}

type ModuleParser struct {
	log     *zerolog.Logger
	client  Client
	configs *Configs
	http    *HTTPClient

	LS *table.LSTable

	// InspectPage reads login-specific bootstrap data without fetching the page again.
	InspectPage func([]byte) error
}

func NewModuleParser(client Client, http *HTTPClient, configs *Configs) *ModuleParser {
	return &ModuleParser{
		log:     client.GetLogger(),
		client:  client,
		configs: configs,
		http:    http,
		LS:      &table.LSTable{},
	}
}

func (m *ModuleParser) Load(ctx context.Context, page string) error {
	htmlData, err := m.http.fetchPageData(ctx, page)
	if err != nil {
		return err
	}
	if m.InspectPage != nil {
		if err = m.InspectPage(htmlData); err != nil {
			return err
		}
	}
	if m.client.GetPlatform().IsMessenger() && !strings.Contains(page, "login") && bytes.Contains(htmlData, []byte(`"USER_ID":"0"`)) {
		return ErrUserIDIsZero
	}

	captureOffMsysFlags(*m.log, page, htmlData)

	doc, err := html.Parse(bytes.NewReader(htmlData))
	if err != nil {
		return fmt.Errorf("messagix-moduleparser: failed to parse doc string: %w", err)
	}

	scriptTags := m.findScriptTags(doc)
	for _, tag := range scriptTags {
		id := tag.Attributes["id"]
		switch id {
		case "envjson", "__eqmc":
			err = m.HandleRawJSON([]byte(tag.Content), id)
			if err != nil {
				return fmt.Errorf("failed to handle raw JSON: %w", err)
			}
		default:
			if tag.Content == "" {
				continue
			}
			var data *BBox
			err = json.Unmarshal([]byte(tag.Content), &data)
			if err != nil {
				if strings.HasPrefix(tag.Content, "requireLazy") {
					err = m.requireLazyModule(tag.Content)
					if err != nil {
						return err
					}
					continue
				}
				m.log.Trace().
					Str("script_tag_content", base64.StdEncoding.EncodeToString([]byte(tag.Content))).
					Msg("Errored script tag data")
				m.log.Warn().Err(err).Msg("Failed to parse script tag into bbox")
				continue
			}

			for _, mod := range data.Require {
				err = m.handleModule(mod)
				if err != nil {
					return err
				}
			}
		}
	}

	authenticated := m.client.IsAuthenticated()
	// on certain occasions, the server does not return the lightspeed data or version
	// when this is the case, the server "preloads" the js files in the link tags, so we need to loop through them until we can find the "LSVersion" module and extract the exported version string
	if m.configs.VersionID == 0 && authenticated && m.client.GetPlatform().IsMessenger() {
		m.log.Warn().Msg("Version ID not found in index page")
		var doneCrawling bool
		linkTags := m.findLinkTags(doc)
		for _, tag := range linkTags {
			as := tag.Attributes["as"]
			href := tag.Attributes["href"]
			if as != "script" || href == "" {
				continue
			}

			doneCrawling, err = m.crawlJavascriptFile(ctx, href)
			if err != nil {
				return fmt.Errorf("messagix-moduleparser: failed to crawl js file %s (%w)", href, err)
			}
			if doneCrawling {
				break
			}
		}
		if !doneCrawling {
			for _, tag := range scriptTags {
				href := tag.Attributes["src"]
				if href == "" || !strings.HasPrefix(href, "https://") {
					continue
				}
				doneCrawling, err = m.crawlJavascriptFile(ctx, href)
				if err != nil {
					return fmt.Errorf("messagix-moduleparser: failed to crawl js file %s (%w)", href, err)
				}
				if doneCrawling {
					break
				}
			}
		}
		if !doneCrawling {
			return ErrVersionIDNotFound
		}
	}

	return nil
}

type BigPipe struct {
	JSMods *BBox `json:"jsmods,omitempty"`
}

func (m *ModuleParser) requireLazyModule(data string) error {
	moduleSplit := strings.Split(data[12:], "],")
	var moduleNames []string
	err := json.Unmarshal([]byte(moduleSplit[0]+"]"), &moduleNames)
	if err != nil {
		return fmt.Errorf("messagix-moduleparser: failed to get module names from requireLazy module (%w)", err)
	}

	for _, mName := range moduleNames {
		switch mName {
		case "__bigPipe":
			if len(data) < 5000 {
				continue
			}
			handleData := strings.Split(strings.Split(data, "bigPipe.onPageletArrive(")[1], ");requireLazy")[0]
			handleData = methods.PreprocessJSObject(handleData[:len(handleData)-6])
			var bigPipeData *BigPipe
			err = json.Unmarshal([]byte(handleData), &bigPipeData)
			if err != nil {
				return fmt.Errorf("messagix-moduleparser: failed to unmarshal BigPipe data (%w)", err)
			}

			for _, d := range bigPipeData.JSMods.Define {
				err := m.SSJSHandle(d.Data[2])
				if err != nil {
					return fmt.Errorf("messagix-moduleparser: failed to handle serverjs module (%w)", err)
				}
			}

			/*if m.client.cookies == nil {
				jsDatrMatches := jsDatrPattern.FindStringSubmatch(handleData)
				if len(jsDatrMatches) > 1 {
					m.JSDatr = jsDatrMatches[1]
				}
			}*/
		case "ServerJS":
			handleData := "{" + strings.Split(strings.Split(data, ".handle({")[1], ");requireLazy")[0]
			var moduleData *BBox
			err = json.Unmarshal([]byte(handleData), &moduleData)
			if err != nil {
				return fmt.Errorf("messagix-moduleparser: failed to unmarshal handleData[0] into struct *ModuleData (%w)", err)
			}

			for _, d := range moduleData.Define {
				err := m.SSJSHandle(d.Data[2])
				if err != nil {
					return fmt.Errorf("messagix-moduleparser: failed to handle serverjs module (%w)", err)
				}
			}
		case "HasteSupportData":
			handleSplit := strings.Split(data, ".handle({")
			if len(handleSplit) <= 2 {
				//log.Println("skipping HasteSupportData because it contains irrelevant stuff")
				continue
			}
			handleData := "{" + strings.Split(strings.Split(data, ".handle({")[2], ");requireLazy")[0]
			handleData = handleData[:len(handleData)-5]
			var moduleData *BBox
			err = json.Unmarshal([]byte(handleData), &moduleData)
			if err != nil {
				return fmt.Errorf("messagix-moduleparser: failed to unmarshal handleData[0] into struct *ModuleData (%w)", err)
			}
			for _, d := range moduleData.Define {
				err := m.SSJSHandle(d.Data[2])
				if err != nil {
					return fmt.Errorf("messagix-moduleparser: failed to handle hastesupportdata module (%w)", err)
				}
			}
		case "bootstrapWebSession":
			continue
		default:
			//log.Println(fmt.Sprintf("Skipping requireLazy module with name: %s", mName))
			continue
		}
	}
	return nil
}

func (m *ModuleParser) crawlJavascriptFile(ctx context.Context, href string) (bool, error) {
	_, jsContent, err := m.http.MakeRequest(ctx, href, "GET", http.Header{}, nil, types.NONE)
	if err != nil {
		return false, err
	}

	versionMatches := versionPattern.FindStringSubmatch(string(jsContent))
	if len(versionMatches) > 0 {
		versionInt, err := strconv.ParseInt(versionMatches[1], 10, 64)
		if err != nil {
			return false, err
		}
		m.log.Info().Int64("ls_version", versionInt).Msg("Found LSVersion in JS file")
		m.configs.VersionID = versionInt
		return true, nil
	}
	return false, nil
}

func (m *ModuleParser) handleModule(data *ModuleEntry) error {
	if len(data.Data) < 3 {
		return fmt.Errorf("module %s has less than 3 data elements", data.Name)
	}
	switch data.Name {
	case "ScheduledServerJS", "ScheduledServerJSWithCSS":
		if string(data.Data[0]) != `"handle"` {
			return fmt.Errorf("unexpected SSJS command %s", data.Data[0])
		}
		var datas []json.RawMessage
		err := json.Unmarshal(data.Data[2], &datas)
		if err != nil {
			return fmt.Errorf("failed to unmarshal ssjs list: %w", err)
		}
		for _, innerData := range datas {
			err = m.SSJSHandle(innerData)
			if err != nil {
				return fmt.Errorf("failed to handle serverjs module: %w", err)
			}
		}
	case "Bootloader":
		if string(data.Data[0]) != `"handlePayload"` {
			return fmt.Errorf("unexpected Bootloader command %s", data.Data[0])
		}
		err := m.HandleBootloaderPayload(data.Data[2], &m.configs.BrowserConfigTable.BootloaderConfig)
		if err != nil {
			return fmt.Errorf("failed to handle bootloader payload: %w", err)
		}
	case "HasteSupportData":
		//m.log.Debug().Bytes("data", data.Data[2]).Msg("Got haste support data")
	}
	return nil
}

type NodeProcessor func(*html.Node) interface{}

func (m *ModuleParser) processNode(n *html.Node, tag string, processor NodeProcessor) interface{} {
	if n.Type == html.ElementNode && n.Data == tag {
		return processor(n)
	}
	return nil
}

func (m *ModuleParser) recursiveSearch(n *html.Node, tag string, processor NodeProcessor) []interface{} {
	var result []interface{}

	if item := m.processNode(n, tag, processor); item != nil {
		result = append(result, item)
	}

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		result = append(result, m.recursiveSearch(c, tag, processor)...)
	}

	return result
}

func (m *ModuleParser) findTags(tag string, processor NodeProcessor, n *html.Node) []interface{} {
	return m.recursiveSearch(n, tag, processor)
}

func (m *ModuleParser) findScriptTags(n *html.Node) []ScriptTag {
	processor := func(n *html.Node) interface{} {
		attributes := make(AttributeMap)
		for _, a := range n.Attr {
			attributes[a.Key] = a.Val
		}
		content := ""
		if n.FirstChild != nil {
			content = n.FirstChild.Data
		}
		return ScriptTag{Attributes: attributes, Content: strings.Replace(content, ",BootloaderConfig", ",", -1)}
	}

	tags := m.findTags("script", processor, n)
	scriptTags := make([]ScriptTag, len(tags))
	for i, t := range tags {
		scriptTags[i] = t.(ScriptTag)
	}
	return scriptTags
}

func (m *ModuleParser) findLinkTags(n *html.Node) []LinkTag {
	processor := func(n *html.Node) interface{} {
		attributes := make(AttributeMap)
		for _, a := range n.Attr {
			attributes[a.Key] = a.Val
		}
		return LinkTag{Attributes: attributes}
	}

	tags := m.findTags("link", processor, n)
	linkTags := make([]LinkTag, len(tags))
	for i, t := range tags {
		linkTags[i] = t.(LinkTag)
	}
	return linkTags
}

var captureQexRegex = regexp.MustCompile(`"(3926|2933|2960|848|3934|3985|5448)":\{"r":([^,}]*)`)
var captureGkxRegex = regexp.MustCompile(`"(9575|9584|26386|22843)":\{"result":([a-z]+)`)

func captureOffMsysFlags(log zerolog.Logger, page string, htmlData []byte) {
	flags := map[string]string{}
	for _, match := range captureQexRegex.FindAllSubmatch(htmlData, -1) {
		flags["qex_"+string(match[1])] = string(match[2])
	}
	for _, match := range captureGkxRegex.FindAllSubmatch(htmlData, -1) {
		flags["gkx_"+string(match[1])] = string(match[2])
	}
	log.Debug().
		Str("page", page).
		Any("flags", flags).
		Bool("has_open_uqpp_query", bytes.Contains(htmlData, []byte("FBMessengerOpenUQPPDeltasQuery"))).
		Bool("has_open_mailbox_query", bytes.Contains(htmlData, []byte("FBMessengerOpenMailboxQuery"))).
		Bool("has_wmi_ignition", bytes.Contains(htmlData, []byte("WmiMessengerOpenIgnition"))).
		Int("page_len", len(htmlData)).
		Msg("Capture: Messenger off-MSYS flags")
}
