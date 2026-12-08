package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/direct"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/service"
)

func TestMakeView(t *testing.T) {
	connected := service.State{Phase: service.Connected, Panel: "192.168.2.219:9923",
		PanelInfo: panel.Info{Model: "SK_QUICKPAD"}, Page: "record"}
	there := statusLine{Title: "Quick Pad: connected", Detail: "SK_QUICKPAD at 192.168.2.219 · page “record”", Level: levelGood}
	for name, tc := range map[string]struct {
		state  service.State
		err    error
		reaper reaperState
		want   appView
	}{
		"starting": {
			want: appView{Panel: statusLine{Title: "Quick Pad: starting…", Level: levelWaiting}},
		},
		"searching": {
			state: service.State{Phase: service.Searching, Searched: 1},
			want:  appView{Panel: statusLine{Title: "Quick Pad: looking for it…", Level: levelWaiting}},
		},
		"connecting, REAPER to set up": {
			state:  service.State{Phase: service.Connecting, Panel: "192.168.2.219:9923"},
			reaper: reaperNeedsSetup,
			want: appView{Panel: statusLine{Title: "Quick Pad: connecting…", Detail: "at 192.168.2.219", Level: levelWaiting},
				Reaper:    statusLine{Title: "REAPER: not set up yet", Detail: "choose this to set it up", Level: levelWaiting},
				NeedSetup: true},
		},
		"connected, REAPER set up by an older version": {
			state:  connected,
			reaper: reaperNeedsUpdate,
			want: appView{Panel: there,
				Reaper:    statusLine{Title: "REAPER: its setup needs an update", Detail: "choose this to update it", Level: levelWaiting},
				Connected: true, NeedSetup: true},
		},
		"all there": {
			state:  connected,
			reaper: reaperConnected,
			want:   appView{Panel: there, Reaper: statusLine{Title: "REAPER: connected", Level: levelGood}, Connected: true},
		},
		"REAPER not running": {
			state:  connected,
			reaper: reaperNotRunning,
			want:   appView{Panel: there, Reaper: statusLine{Title: "REAPER: not running"}, Connected: true},
		},
	} {
		if got := makeView(tc.state, tc.err, tc.reaper, direct.State{}); got != tc.want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, tc.want)
		}
	}

	v := makeView(service.State{Phase: service.Connected}, errors.New("quickpad.yaml: line 3: oops"), reaperNotRunning, direct.State{})
	if v.Connected || v.Problem == "" || !strings.Contains(v.Detail, "line 3") || v.Panel.Level != levelBad {
		t.Errorf("with an error: %+v", v)
	}
	v = makeView(service.State{Phase: service.Searching, Searched: 2}, nil, reaperNotUsed, direct.State{})
	if v.Problem == "" || !strings.Contains(v.Detail, "Local Network") || v.Reaper.Title != "" || v.Cable.Title != "" {
		t.Errorf("panel not found: %+v", v)
	}
}

func TestMakeViewSaysWhenTheNetworkIsBlocked(t *testing.T) {
	v := makeView(service.State{Phase: service.Searching, Searched: 1, Blocked: true}, nil, reaperNotRunning, direct.State{})
	if !strings.Contains(v.Panel.Title, "blocked") || v.Panel.Level != levelBad || !strings.Contains(v.Detail, "Local Network") {
		t.Errorf("blocked: %+v", v)
	}
}

func TestMakeViewWithADirectCable(t *testing.T) {
	link := direct.Link{Name: "en7"}
	panelDevice := direct.Device{Link: link, MAC: "92:a1:da:00:11:22", Panel: true, Allowed: true, Asking: true, IP: net.IPv4(169, 254, 85, 79)}
	other := direct.Device{MAC: "00:1d:c1:00:11:22", Name: "amp", Asking: true}
	searching := service.State{Phase: service.Searching, Searched: 1}
	on := func(d direct.State) direct.State { d.On = true; return d }
	for name, tc := range map[string]struct {
		state service.State
		cable direct.State
		want  statusLine // parts of it
	}{
		"no cable":          {searching, on(direct.State{}), statusLine{Title: "nothing connected"}},
		"cable, no panel":   {searching, on(direct.State{Links: []string{"en7"}}), statusLine{Title: "waiting for the panel", Detail: "en7", Level: levelWaiting}},
		"another device":    {searching, on(direct.State{Links: []string{"en7"}, Devices: []direct.Device{other}}), statusLine{Title: "unknown device", Detail: "tick it", Level: levelWaiting}},
		"gave an address":   {searching, on(direct.State{Links: []string{"en7"}, Devices: []direct.Device{other, panelDevice}}), statusLine{Title: "looking for the panel", Detail: "169.254.85.79", Level: levelWaiting}},
		"cannot":            {searching, on(direct.State{Problem: "another program gives out addresses"}), statusLine{Title: "cannot", Level: levelBad}},
		"panel on it":       {service.State{Phase: service.Connected, Cable: "en7"}, on(direct.State{Links: []string{"en7"}, Devices: []direct.Device{panelDevice}}), statusLine{Title: "in use", Detail: "en7", Level: levelGood}},
		"panel on a router": {service.State{Phase: service.Connected}, on(direct.State{}), statusLine{Title: "not needed"}},
	} {
		got := makeView(tc.state, nil, reaperNotUsed, tc.cable).Cable
		if !strings.HasPrefix(got.Title, "Direct cable: ") || !strings.Contains(got.Title, tc.want.Title) ||
			!strings.Contains(got.Detail, tc.want.Detail) || got.Level != tc.want.Level {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
	if v := makeView(searching, nil, reaperNotUsed, direct.State{}); v.Cable.Title != "" {
		t.Errorf("switched off: %+v", v.Cable)
	}

	// What cannot be done is a problem to show, and so is a panel that is not
	// found, with what to check on a cable.
	notFound := service.State{Phase: service.Searching, Searched: 3}
	v := makeView(notFound, nil, reaperNotUsed, on(direct.State{Problem: "another program gives out addresses"}))
	if !strings.Contains(v.Problem, "Direct Cable") || !strings.Contains(v.Detail, "another program") {
		t.Errorf("with a problem: %+v", v)
	}
	v = makeView(notFound, nil, reaperNotUsed, on(direct.State{Links: []string{"en7"}}))
	if !strings.Contains(v.Problem, "Not Found") || !strings.Contains(v.Detail, "restart it") {
		t.Errorf("not found on a cable: %+v", v)
	}
	if steps := makeSteps(searching, nil, reaperNotUsed, true); !strings.Contains(steps[0].Detail, "network cable") {
		t.Errorf("first step with a direct cable: %q", steps[0].Detail)
	}
}

func TestDeviceLine(t *testing.T) {
	link := direct.Link{Name: "en7"}
	for name, tc := range map[string]struct {
		device direct.Device
		title  string
		detail string
	}{
		"the panel":         {direct.Device{MAC: "92:a1:da:00:11:22", Panel: true, Allowed: true, IP: net.IPv4(169, 254, 85, 79), Link: link}, "SKAARHOJ panel  92:a1:da:00:11:22", "has 169.254.85.79 on en7"},
		"a panel, away":     {direct.Device{MAC: "92:a1:da:00:11:22", Panel: true, Allowed: true}, "SKAARHOJ panel  92:a1:da:00:11:22", "gets an address when it asks"},
		"something asking":  {direct.Device{MAC: "00:1d:c1:00:11:22", Name: "amp", Asking: true}, "amp  00:1d:c1:00:11:22", "asks for an address"},
		"something, ticked": {direct.Device{MAC: "00:1d:c1:00:11:22", Vendor: "udhcp 1.37", Allowed: true}, "Device (udhcp 1.37)  00:1d:c1:00:11:22", "gets an address when it asks"},
		"something, quiet":  {direct.Device{MAC: "00:1d:c1:00:11:22"}, "Device  00:1d:c1:00:11:22", "gets no address"},
	} {
		title, detail := deviceLine(tc.device)
		if title != tc.title || !strings.Contains(detail, tc.detail) {
			t.Errorf("%s: %q / %q, want %q / %q", name, title, detail, tc.title, tc.detail)
		}
	}
}

func TestDirectSetting(t *testing.T) {
	m := newAppModel(filepath.Join(t.TempDir(), "Quickpad", configName), nil)
	if m.direct() {
		t.Fatal("on from the start")
	}
	if err := m.setDirect(true); err != nil || !m.direct() {
		t.Fatalf("switching on: %v, on = %v", err, m.direct())
	}
	select {
	case <-m.restart:
	default:
		t.Error("the service is not started again")
	}
	if err := m.setDirect(false); err != nil || m.direct() {
		t.Fatalf("switching off: %v, on = %v", err, m.direct())
	}
	if err := m.setDirect(false); err != nil {
		t.Errorf("switching off twice: %v", err)
	}
}

func TestMakeSteps(t *testing.T) {
	connected := service.State{Phase: service.Connected, Panel: "192.168.2.219:9923", PanelInfo: panel.Info{Model: "SK_QUICKPAD"}}
	for name, tc := range map[string]struct {
		state  service.State
		err    error
		reaper reaperState
		want   string // per step: + done, ! warning, - to do, with * for a button
	}{
		"just started":           {service.State{}, nil, reaperNeedsSetup, "-* -* -"},
		"network blocked":        {service.State{Phase: service.Searching, Blocked: true}, nil, reaperNeedsSetup, "!* -* -"},
		"panel there, no REAPER": {connected, nil, reaperAbsent, "+ -* -"},
		"set up by an older one": {connected, nil, reaperNeedsUpdate, "+ -* -"},
		"set up, not running":    {connected, nil, reaperNotRunning, "+ + -"},
		"running, silent":        {connected, nil, reaperWaiting, "+ + -*"},
		"all there":              {connected, nil, reaperConnected, "+ + +"},
		"broken controls file":   {service.State{}, errors.New("line 3"), reaperNotRunning, "! + -"},
		"another application":    {connected, nil, reaperNotUsed, "+ -"},
	} {
		var got []string
		for _, step := range makeSteps(tc.state, tc.err, tc.reaper, false) {
			mark := "-"
			if step.Done {
				mark = "+"
			} else if step.Warn {
				mark = "!"
			}
			if step.Action != "" {
				mark += "*"
			}
			if step.Title == "" || (step.Action == "") != (step.Button == "") {
				t.Errorf("%s: incomplete step %+v", name, step)
			}
			got = append(got, mark)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: steps %q, want %q", name, strings.Join(got, " "), tc.want)
		}
	}
	if d := makeSteps(connected, nil, reaperConnected, false)[0].Detail; d != "SK_QUICKPAD at 192.168.2.219" {
		t.Errorf("panel detail = %q", d)
	}
}

func TestSetupOffer(t *testing.T) {
	first, _, firstButton := setupOffer(false)
	update, detail, updateButton := setupOffer(true)
	if first == update || firstButton == updateButton || !strings.Contains(detail, "another version") {
		t.Errorf("an update is offered like a first setup: %q / %q (%s)", first, update, detail)
	}
}

func TestControlsPage(t *testing.T) {
	m := newAppModel(filepath.Join(t.TempDir(), "Quickpad", "quickpad.yaml"), nil)
	if _, err := m.controlsPage(); err == nil {
		t.Error("no error before the controls have been read")
	}
	m.err = errors.New("quickpad.yaml: line 3: oops")
	if _, err := m.controlsPage(); err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("with a broken controls file: %v, want its problem", err)
	}

	cfg, source, err := service.LoadConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	m.cfg, m.source, m.err = cfg, source, nil
	file, err := m.controlsPage()
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Page “setup”", "tap the tempo", service.BuiltIn} {
		if !strings.Contains(string(page), want) {
			t.Errorf("%s lacks %q", file, want)
		}
	}
}

func TestFirstRun(t *testing.T) {
	m := newAppModel(filepath.Join(t.TempDir(), "Quickpad", "quickpad.yaml"), nil)
	if !m.firstRun() {
		t.Error("the first run was not taken for one")
	}
	if m.firstRun() {
		t.Error("the second run was taken for the first")
	}
}

func TestLoginItem(t *testing.T) {
	inApp := "/Applications/Quickpad.app/Contents/MacOS/Quickpad"
	if !inAppBundle(inApp) || inAppBundle("/usr/local/bin/quickpad") {
		t.Error("inAppBundle is wrong")
	}
	if got := strings.Join(loginCommand(inApp), " "); got != "/usr/bin/open /Applications/Quickpad.app" {
		t.Errorf("loginCommand in an app = %q", got)
	}
	if got := strings.Join(loginCommand("/usr/local/bin/quickpad"), " "); got != "/usr/local/bin/quickpad app" {
		t.Errorf("loginCommand = %q", got)
	}
	plist := string(loginItemPlist([]string{"/usr/bin/open", "/Applications/Rock & Roll/Quickpad.app"}))
	for _, want := range []string{"<string>" + appID + "</string>", "<string>/usr/bin/open</string>",
		"<string>/Applications/Rock &amp; Roll/Quickpad.app</string>", "<key>RunAtLoad</key>"} {
		if !strings.Contains(plist, want) {
			t.Errorf("the launch agent lacks %s:\n%s", want, plist)
		}
	}

	t.Setenv("HOME", t.TempDir())
	if loginItemEnabled() {
		t.Fatal("enabled before it was set")
	}
	if err := setLoginItem(true, "/private/var/folders/x/AppTranslocation/1/d/Quickpad.app/Contents/MacOS/Quickpad"); err == nil {
		t.Error("no error for an app that macOS runs from a temporary place")
	}
	if err := setLoginItem(true, inApp); err != nil || !loginItemEnabled() {
		t.Fatalf("setLoginItem(true) = %v, enabled = %v", err, loginItemEnabled())
	}
	if err := setLoginItem(false, inApp); err != nil || loginItemEnabled() {
		t.Fatalf("setLoginItem(false) = %v, enabled = %v", err, loginItemEnabled())
	}
	if err := setLoginItem(false, inApp); err != nil {
		t.Errorf("turning it off twice: %v", err)
	}
}
