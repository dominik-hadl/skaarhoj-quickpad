package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/service"
)

func TestMakeView(t *testing.T) {
	for name, tc := range map[string]struct {
		state  service.State
		err    error
		reaper reaperState
		want   appView
	}{
		"starting": {
			want: appView{Panel: "Panel: starting…"},
		},
		"searching": {
			state: service.State{Phase: service.Searching, Searched: 1},
			want:  appView{Panel: "Panel: looking for it…"},
		},
		"connecting, REAPER to set up": {
			state:  service.State{Phase: service.Connecting, Panel: "192.168.2.219:9923"},
			reaper: reaperNeedsSetup,
			want:   appView{Panel: "Panel: connecting to 192.168.2.219…", Reaper: "REAPER: not set up yet", NeedSetup: true},
		},
		"all there": {
			state: service.State{Phase: service.Connected, Panel: "192.168.2.219:9923",
				PanelInfo: panel.Info{Model: "SK_QUICKPAD"}, Page: "record", Reporting: true},
			reaper: reaperConnected,
			want: appView{Panel: "Panel: SK_QUICKPAD at 192.168.2.219", Reaper: "REAPER: connected",
				Page: "Page: record", Connected: true},
		},
	} {
		if got := makeView(tc.state, tc.err, tc.reaper); got != tc.want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, tc.want)
		}
	}

	v := makeView(service.State{Phase: service.Connected}, errors.New("quickpad.yaml: line 3: oops"), reaperNotRunning)
	if v.Connected || v.Problem == "" || !strings.Contains(v.Detail, "line 3") {
		t.Errorf("with an error: %+v", v)
	}
	v = makeView(service.State{Phase: service.Searching, Searched: 2}, nil, reaperNotUsed)
	if v.Problem == "" || !strings.Contains(v.Detail, "Local Network") || v.Reaper != "" {
		t.Errorf("panel not found: %+v", v)
	}
}

func TestMakeViewSaysWhenTheNetworkIsBlocked(t *testing.T) {
	v := makeView(service.State{Phase: service.Searching, Searched: 1, Blocked: true}, nil, reaperNotRunning)
	if !strings.Contains(v.Panel, "blocking") || !strings.Contains(v.Detail, "Local Network") {
		t.Errorf("blocked: %+v", v)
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
