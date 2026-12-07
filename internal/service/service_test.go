package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel/paneltest"
)

const testConfig = `
targets:
  app: {type: osc, send: "127.0.0.1:1", listen: "127.0.0.1:0"}
pages:
  - name: main
    controls:
      1: {title: Play, text: PLAY, press: {send: /play}}
`

func TestRun(t *testing.T) {
	fake, err := paneltest.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	file := filepath.Join(t.TempDir(), "quickpad.yaml")
	if err := os.WriteFile(file, []byte(testConfig), 0o644); err != nil {
		t.Fatal(err)
	}

	states := make(chan State, 64)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{
			ConfigFiles: []string{filepath.Join(t.TempDir(), "missing.yaml"), file},
			Panel:       fake.Addr(),
			OnState:     func(s State) { states <- s },
		})
	}()

	deadline := time.After(10 * time.Second)
	for connected := false; !connected; {
		select {
		case s := <-states:
			if s.Config != file {
				t.Fatalf("config = %q, want %q", s.Config, file)
			}
			if s.Phase == Connected {
				if s.Panel != fake.Addr() || s.PanelInfo.Model != "SK_QUICKPAD" || s.Page != "main" {
					t.Fatalf("connected state = %+v", s)
				}
				connected = true
			}
		case err := <-done:
			t.Fatalf("Run ended early: %v", err)
		case <-deadline:
			t.Fatal("never connected")
		}
	}
	if !fake.WaitFor(5*time.Second, "HWCt#1=|||Play|1|PLAY") {
		t.Error("the panel never showed the first control")
	}

	// On the way out the panel is blanked.
	fake.Reset()
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v", err)
	}
	if !fake.WaitFor(time.Second, "HWCt#1=") {
		t.Error("the panel was not blanked")
	}
}

func TestRunReportsABrokenConfiguration(t *testing.T) {
	file := filepath.Join(t.TempDir(), "quickpad.yaml")
	if err := os.WriteFile(file, []byte("pages: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), Options{ConfigFiles: []string{file}})
	if err == nil || !strings.Contains(err.Error(), "quickpad.yaml") {
		t.Errorf("Run = %v, want an error that names the file", err)
	}
}

func TestLoadConfigFallsBackToTheBuiltIn(t *testing.T) {
	cfg, from, err := LoadConfig([]string{filepath.Join(t.TempDir(), "missing.yaml")})
	if err != nil || from != BuiltIn || len(cfg.Pages) == 0 {
		t.Errorf("LoadConfig = %v pages from %q, %v", cfg, from, err)
	}
}
