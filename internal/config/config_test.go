package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfilesAreValid(t *testing.T) {
	files, err := filepath.Glob("../../profiles/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no profiles found: %v", err)
	}
	for _, file := range files {
		if _, err := Load(file); err != nil {
			t.Errorf("%v", err)
		}
	}
}

const minimal = `
panel: 10.0.0.5
targets:
  reaper: {type: osc, send: "127.0.0.1:8000", listen: ":9000"}
pages:
  - name: main
    controls:
      1: {title: Play, press: {send: /play}}
`

func TestDefaults(t *testing.T) {
	cfg, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultTarget != "reaper" {
		t.Errorf("default target = %q, want the only target", cfg.DefaultTarget)
	}
	if got := cfg.TargetOf(cfg.Pages[0].Controls[1]); got != "reaper" {
		t.Errorf("target of control = %q", got)
	}
}

func TestProblemsAreReported(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"misspelt key":       {"title: Play", "titel: Play", "titel"},
		"unknown type":       {"type: osc", "type: midi", `"midi" is not known`},
		"unknown app":        {"type: osc", "type: osc, app: live", `"live" is not known`},
		"missing listen":     {`, listen: ":9000"`, "", "send and listen are both needed"},
		"address no slash":   {"send: /play", "send: play", "must start with /"},
		"unknown page":       {"send: /play", "page: mixer", `there is no page "mixer"`},
		"unknown colour":     {"title: Play", "led: {color: teal}", `"teal" is not known`},
		"empty action":       {"{send: /play}", "{}", "needs send, toggle or page"},
		"two actions in one": {"{send: /play}", "{send: /play, toggle: /x}", "only one of"},
		"args on a toggle":   {"{send: /play}", "{toggle: /x, args: [1]}", "only a send takes args"},
		"turn without what":  {"press: {send: /play}", "turn: {step: 0.1}", "needs adjust, or cw and ccw"},
		"unknown target":     {"title: Play", "target: resolume", `there is no target "resolume"`},
		"reserved page":      {"name: main", "name: next", `"next" is reserved`},
		"text twice":         {"title: Play", "title: Play, title_from: /x", "cannot both be set"},
		"meter without from": {"title: Play", "meter: {mark: 0.5}", "needs from"},
		"meter mark":         {"title: Play", "meter: {from: /vu, mark: 2}", "is not a level"},
		"level with colour":  {"title: Play", "led: {level: /vu, color: red}", "cannot be combined"},
		"level thresholds":   {"title: Play", "led: {level: /vu, yellow: 0.95}", "yellow below red"},
		"red without level":  {"title: Play", "led: {color: red, red: 0.5}", "only go with level"},
		"layout twice":       {"pages:", "layout: [[1, 2], [2]]\npages:", "control 2 is there twice"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(minimal, tc.old) {
				t.Fatalf("test is out of date: %q is not in the configuration", tc.old)
			}
			_, err := Parse([]byte(strings.Replace(minimal, tc.old, tc.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestTargetName(t *testing.T) {
	cfg, err := Parse([]byte(strings.Replace(minimal, "pages:", `  daw: {type: osc, app: reaper, send: "127.0.0.1:8001", listen: ":9001"}
  td: {name: TouchDesigner, type: osc, send: "127.0.0.1:7000", listen: ":7001"}
default_target: reaper
pages:`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{"reaper": "reaper", "daw": "REAPER", "td": "TouchDesigner"} {
		if got := cfg.TargetName(target); got != want {
			t.Errorf("TargetName(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestReportedAndLevels(t *testing.T) {
	cfg, err := Parse([]byte(strings.Replace(minimal, "title: Play",
		"title_from: /name, meter: {from: /vu}, led: {level: /peak, yellow: 0.5}", 1)))
	if err != nil {
		t.Fatal(err)
	}
	ctl := cfg.Pages[0].Controls[1]
	if got := strings.Join(ctl.Reported(), " "); got != "/name /peak /vu" {
		t.Errorf("Reported = %q", got)
	}
	if got := strings.Join(ctl.Levels(), " "); got != "/vu /peak" {
		t.Errorf("Levels = %q", got)
	}
	if yellow, red := ctl.LED.Thresholds(); yellow != 0.5 || red != DefaultRed {
		t.Errorf("Thresholds = %v, %v", yellow, red)
	}
}

func TestSeveralTargetsNeedADefault(t *testing.T) {
	two := strings.Replace(minimal, "pages:", `  resolume: {type: osc, send: "127.0.0.1:7000", listen: ":7001"}
pages:`, 1)
	if _, err := Parse([]byte(two)); err == nil || !strings.Contains(err.Error(), "target is needed") {
		t.Errorf("error = %v, want it to ask for a target", err)
	}
	if _, err := Parse([]byte("default_target: reaper\n" + two)); err != nil {
		t.Errorf("with default_target: %v", err)
	}
}

func TestLoadNamesTheFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "broken.yaml")
	if err := os.WriteFile(file, []byte("pages: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file); err == nil || !strings.Contains(err.Error(), "broken.yaml") {
		t.Errorf("error = %v, want it to name the file", err)
	}
}
