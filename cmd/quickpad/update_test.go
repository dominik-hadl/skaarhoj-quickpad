package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/update"
)

// released makes this program a released version for a test, with a
// stand-in for GitHub that has one release of the app.
func released(t *testing.T, mine, newest string) {
	t.Helper()
	var pkg bytes.Buffer
	w := zip.NewWriter(&pkg)
	for name, content := range map[string]string{
		"Quickpad/README.txt":                           "read me",
		"Quickpad/Quickpad.app/Contents/Info.plist":     "<plist/>",
		"Quickpad/Quickpad.app/Contents/MacOS/Quickpad": "program " + newest,
	} {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0o755)
		f, _ := w.CreateHeader(h)
		f.Write([]byte(content))
	}
	w.Close()

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	mux.HandleFunc("/repos/"+update.Repo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v" + newest, "html_url": "https://example.org/releases/v" + newest, "body": "Better in every way.",
			"assets": []map[string]any{{"name": update.MacPackage, "browser_download_url": server.URL + "/pkg", "size": pkg.Len()}},
		})
	})
	mux.HandleFunc("/pkg", func(w http.ResponseWriter, r *http.Request) { w.Write(pkg.Bytes()) })

	oldVersion, oldAPI := version, updateAPI
	version, updateAPI = mine, server.URL
	t.Cleanup(func() { version, updateAPI = oldVersion, oldAPI; server.Close() })
}

func TestUpdateFoundAndInstalled(t *testing.T) {
	released(t, "0.7.0", "0.8.0")
	ctx := context.Background()
	m := newAppModel(filepath.Join(t.TempDir(), "Quickpad", configName), slog.New(slog.DiscardHandler))
	if v := m.view(); v.Update != "" {
		t.Fatalf("an update is shown before one was looked for: %q", v.Update)
	}
	r, newer, err := m.lookForUpdate(ctx)
	if err != nil || !newer || r.Version != "0.8.0" {
		t.Fatalf("lookForUpdate = %+v, %v, %v", r, newer, err)
	}
	if v := m.view(); v.Update != "Update to Quickpad 0.8.0…" {
		t.Errorf("menu line = %q", v.Update)
	}
	if found, ok := m.newerVersion(); !ok || found.Version != "0.8.0" {
		t.Errorf("newerVersion = %+v, %v", found, ok)
	}
	message, detail, notes := updateOffer(r)
	if message != "Quickpad 0.8.0 is available" || !strings.Contains(detail, "You have Quickpad 0.7.0") ||
		len(notes) != 1 || notes[0].text() != "Better in every way." {
		t.Errorf("offer = %q / %q / %+v", message, detail, notes)
	}

	// Installing puts the new app in the place of the one in use.
	app := filepath.Join(t.TempDir(), "Quickpad.app")
	program := filepath.Join(app, "Contents", "MacOS", "Quickpad")
	os.MkdirAll(filepath.Dir(program), 0o755)
	os.WriteFile(program, []byte("program 0.7.0"), 0o755)
	if err := installUpdate(ctx, r, app); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(program); string(got) != "program 0.8.0" {
		t.Errorf("the program is %q after the update", got)
	}

	// The new version finds nothing newer.
	version = "0.8.0"
	if _, newer, err := m.lookForUpdate(ctx); err != nil || newer || m.view().Update != "" {
		t.Errorf("after the update: newer = %v, %v, menu line %q", newer, err, m.view().Update)
	}
}

func TestUpdateOfferWithoutNotes(t *testing.T) {
	if _, detail, notes := updateOffer(update.Release{Version: "9.0.0"}); len(notes) != 0 || strings.Contains(detail, "new") {
		t.Errorf("offer without notes: %q, %+v", detail, notes)
	}
}

func TestNewerVersionIsOfferedOnceAfterTheStart(t *testing.T) {
	released(t, "0.7.0", "0.8.0")
	ctx := context.Background()
	m := newAppModel(filepath.Join(t.TempDir(), "Quickpad", configName), slog.New(slog.DiscardHandler))
	var offers []string
	offer := func(r update.Release) { offers = append(offers, r.Version) }

	// A later look only puts the line in the menu.
	if wait := m.checkUpdate(ctx, false, offer); wait != updateEvery || len(offers) != 0 || m.view().Update == "" {
		t.Errorf("a later look: wait %v, offers %v, menu line %q", wait, offers, m.view().Update)
	}
	// The look after the start offers the version, once.
	m.checkUpdate(ctx, true, offer)
	m.checkUpdate(ctx, true, offer)
	if len(offers) != 1 || offers[0] != "0.8.0" {
		t.Errorf("offers = %v, want 0.8.0 once", offers)
	}
	// Also after the app has been started again.
	again := newAppModel(m.userConfig, slog.New(slog.DiscardHandler))
	again.checkUpdate(ctx, true, offer)
	if len(offers) != 1 {
		t.Errorf("offered again after a new start: %v", offers)
	}
	if _, ok := again.newerVersion(); !ok {
		t.Error("the menu has no line for the version that was offered before")
	}

	// Switched off, nothing is looked for.
	quiet := newAppModel(filepath.Join(t.TempDir(), "Quickpad", configName), slog.New(slog.DiscardHandler))
	quiet.setAutoUpdate(false)
	if quiet.checkUpdate(ctx, true, offer); len(offers) != 1 || quiet.view().Update != "" {
		t.Errorf("looked although switched off: offers %v, menu line %q", offers, quiet.view().Update)
	}

	// When GitHub cannot be asked, it is tried again soon.
	updateAPI = "http://127.0.0.1:1"
	if wait := m.checkUpdate(ctx, true, offer); wait != updateRetry {
		t.Errorf("wait after a failure = %v, want %v", wait, updateRetry)
	}
}

func TestWhereTheAppCanBeReplaced(t *testing.T) {
	for exe, want := range map[string]string{
		"/Applications/Quickpad.app/Contents/MacOS/Quickpad":                                    "/Applications/Quickpad.app",
		"/Users/x/My Apps/Quickpad.app/Contents/MacOS/Quickpad":                                 "/Users/x/My Apps/Quickpad.app",
		"/usr/local/bin/quickpad":                                                               "",
		"/private/var/folders/ab/T/AppTranslocation/1-2/d/Quickpad.app/Contents/MacOS/Quickpad": "",
	} {
		got := appBundle(exe)
		if replaceable(exe) != nil {
			got = ""
		}
		if got != want {
			t.Errorf("%s: %q, want %q", exe, got, want)
		}
	}
}

func TestReleasedVersionsOnly(t *testing.T) {
	old := version
	defer func() { version = old }()
	for v, want := range map[string]bool{"0.7.0": true, "1.0": true, "dev": false, "": false} {
		if version = v; isRelease() != want {
			t.Errorf("isRelease with version %q = %v", v, !want)
		}
	}
}

func TestAutoUpdateSetting(t *testing.T) {
	m := newAppModel(filepath.Join(t.TempDir(), "Quickpad", configName), nil)
	if !m.autoUpdate() {
		t.Fatal("off from the start")
	}
	if err := m.setAutoUpdate(false); err != nil || m.autoUpdate() {
		t.Fatalf("switching off: %v, on = %v", err, m.autoUpdate())
	}
	if err := m.setAutoUpdate(true); err != nil || !m.autoUpdate() {
		t.Fatalf("switching on: %v, on = %v", err, m.autoUpdate())
	}
	if err := m.setAutoUpdate(true); err != nil {
		t.Errorf("switching on twice: %v", err)
	}
}
