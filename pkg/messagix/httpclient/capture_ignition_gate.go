package httpclient

import (
	"encoding/json"
	"net/url"
	"strings"
)

var captureIgnitionModules = map[string]bool{
	"WmiMessengerOpenIgnitionStart": true,
	"WmiMessengerOpenIgnition":      true,
	"WmiMessengerE2EEIgnitionStart": true,
	"WmiMessengerE2EEIgnition":      true,
}

type captureIgnitionGate struct {
	crModules      map[string]string
	ignitionDefine bool
	qex            map[string]string
	gkx            map[string]bool
}

func (m *ModuleParser) captureGate() *captureIgnitionGate {
	if m.gate == nil {
		m.gate = &captureIgnitionGate{crModules: map[string]string{}, qex: map[string]string{}, gkx: map[string]bool{}}
	}
	return m.gate
}

func (m *ModuleParser) captureDefine(entry *ModuleEntry) {
	if entry.Name == "WmiIgnitionDeviceID" {
		m.captureGate().ignitionDefine = true
	}
	if !strings.HasPrefix(entry.Name, "cr:") || len(entry.Data) < 2 {
		return
	}
	var rc struct {
		RC []*string `json:"__rc"`
	}
	if json.Unmarshal(entry.Data[1], &rc) != nil || len(rc.RC) == 0 || rc.RC[0] == nil {
		return
	}
	if captureIgnitionModules[*rc.RC[0]] {
		m.captureGate().crModules[*rc.RC[0]] = entry.Name
	}
}

func (m *ModuleParser) captureHasteSupportData(data json.RawMessage) {
	var entries []struct {
		QEXData map[string]struct {
			Result json.RawMessage `json:"r"`
		} `json:"qexData"`
		GKXData map[string]struct {
			Result bool `json:"result"`
		} `json:"gkxData"`
	}
	if json.Unmarshal(data, &entries) != nil {
		return
	}
	gate := m.captureGate()
	for _, entry := range entries {
		for _, id := range []string{"2933", "2960", "848", "3926"} {
			if qex, ok := entry.QEXData[id]; ok {
				gate.qex[id] = string(qex.Result)
			}
		}
		if gk, ok := entry.GKXData["9575"]; ok {
			gate.gkx["9575"] = gk.Result
		}
	}
}

func (m *ModuleParser) logCaptureGate(page string) {
	gate := m.captureGate()
	host := page
	if parsed, err := url.Parse(page); err == nil {
		host = parsed.Host
	}
	_, openStart := gate.crModules["WmiMessengerOpenIgnitionStart"]
	_, open := gate.crModules["WmiMessengerOpenIgnition"]
	_, e2eeStart := gate.crModules["WmiMessengerE2EEIgnitionStart"]
	_, e2ee := gate.crModules["WmiMessengerE2EEIgnition"]
	m.log.Info().
		Str("page_host", host).
		Str("platform", m.client.GetPlatform().String()).
		Bool("authenticated", m.client.IsAuthenticated()).
		Bool("open_ignition_start", openStart).
		Bool("open_ignition", open).
		Bool("e2ee_ignition_start", e2eeStart).
		Bool("e2ee_ignition", e2ee).
		Any("ignition_cr", gate.crModules).
		Bool("ignition_device_id_define", gate.ignitionDefine).
		Any("qex", gate.qex).
		Any("gkx", gate.gkx).
		Msg("Capture: ignition gate")
}
