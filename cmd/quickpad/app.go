package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/reaper"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/service"
)

// This file is the part of the menu bar app that is not about the menu bar:
// it keeps the service running and says what there is to show.

const (
	appName = "Quickpad"
	// appID names the app to macOS.
	appID = "com.github.dominik-hadl.quickpad"
	// How often to look at REAPER and at the controls file.
	appPoll = 2 * time.Second
)

// reaperState is how things stand with REAPER on this computer.
type reaperState int

const (
	reaperNotUsed    reaperState = iota // the configuration has no REAPER on this computer
	reaperAbsent                        // REAPER's settings were not found
	reaperNeedsSetup                    // REAPER does not know the panel yet
	reaperNotRunning
	reaperWaiting // running, but it has not reported anything
	reaperConnected
)

// appModel runs the service for the app.
type appModel struct {
	log *slog.Logger
	// userConfig is the controls file of the user. It need not exist.
	userConfig string
	// changed is called, from any goroutine, when there is something new to
	// show.
	changed func()

	restart chan struct{}

	mu     sync.Mutex
	cfg    *config.Config
	state  service.State
	err    error // why the service is not running
	reaper reaperState
}

// appView is what the menu shows.
type appView struct {
	Panel     string
	Reaper    string // "" for no line
	Page      string // "" for no line
	Problem   string // "" for no line: the title of something to look at
	Detail    string // the explanation that goes with Problem
	Connected bool   // the panel is there
	NeedSetup bool   // REAPER is waiting to be set up
}

func newAppModel(userConfig string, logger *slog.Logger) *appModel {
	return &appModel{log: logger, userConfig: userConfig, changed: func() {}, restart: make(chan struct{}, 1)}
}

// supervise keeps the service running until ctx ends: it starts it again
// when the controls file changes, and waits for that when the file is broken.
func (m *appModel) supervise(ctx context.Context) {
	for ctx.Err() == nil {
		stamp := m.configStamp()
		cfg, _, err := service.LoadConfig([]string{m.userConfig})
		m.set(func() { m.cfg, m.err, m.state = cfg, err, service.State{} })

		runCtx, cancel := context.WithCancel(ctx)
		ended := make(chan error, 1)
		if err != nil {
			ended = nil // nothing to run until the file changes
		} else {
			go func() {
				ended <- service.Run(runCtx, service.Options{
					ConfigFiles: []string{m.userConfig},
					Logger:      m.log,
					OnState:     func(s service.State) { m.set(func() { m.state = s }) },
				})
			}()
		}

		poll := time.NewTicker(appPoll)
		for again := false; !again; {
			m.lookAtReaper()
			select {
			case err := <-ended:
				// It only ends by itself when it cannot run.
				m.log.Error("stopped", "err", err)
				m.set(func() { m.err = err })
				ended = nil // wait for a change
			case <-poll.C:
				again = m.configStamp() != stamp
			case <-m.restart:
				again = true
			case <-ctx.Done():
				again = true
			}
		}
		poll.Stop()
		cancel()
		if ended != nil {
			<-ended // the panel is blanked on the way out
		}
	}
}

func (m *appModel) set(change func()) {
	m.mu.Lock()
	change()
	m.mu.Unlock()
	m.changed()
}

// configStamp changes when the controls file does.
func (m *appModel) configStamp() string {
	info, err := os.Stat(m.userConfig)
	if err != nil {
		return ""
	}
	return fmt.Sprint(info.ModTime().UnixNano(), info.Size())
}

func (m *appModel) lookAtReaper() {
	m.mu.Lock()
	cfg, reporting, before := m.cfg, m.state.Reporting, m.reaper
	m.mu.Unlock()

	now := reaperNotUsed
	if cfg != nil {
		rs, err := checkReaper(cfg)
		switch {
		case len(rs.devices) == 0:
		case err != nil:
			now = reaperAbsent
		case rs.missing:
			now = reaperNeedsSetup
		case !reaper.Running():
			now = reaperNotRunning
		case reporting:
			now = reaperConnected
		default:
			now = reaperWaiting
		}
	}
	if now != before {
		m.set(func() { m.reaper = now })
	}
}

func (m *appModel) view() appView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return makeView(m.state, m.err, m.reaper)
}

func makeView(s service.State, err error, r reaperState) appView {
	v := appView{Connected: err == nil && s.Phase == service.Connected, NeedSetup: r == reaperNeedsSetup}
	host := s.Panel
	if h, _, err := net.SplitHostPort(s.Panel); err == nil {
		host = h
	}
	switch {
	case err != nil:
		v.Panel = "Panel: stopped"
		v.Problem = "There Is a Problem…"
		v.Detail = err.Error()
	case s.Phase == service.Connected:
		name := s.PanelInfo.Model
		if name == "" {
			name = "connected"
		}
		v.Panel = "Panel: " + name + " at " + host
		v.Page = "Page: " + s.Page
	case s.Phase == service.Connecting:
		v.Panel = "Panel: connecting to " + host + "…"
	case s.Phase == service.Searching && s.Blocked:
		v.Panel = "Panel: macOS is blocking the local network"
		v.Problem = "Local Network Access Is Blocked…"
		v.Detail = "macOS does not let Quickpad reach the local network, so it cannot find the panel.\n\n" +
			"• Open System Settings > Privacy & Security > Local Network and switch Quickpad on.\n" +
			"• If it is on already, switch it off and on again, then quit Quickpad and open it again.\n" +
			"• If that does not help, restart the Mac: macOS sometimes only applies the switch then."
	case s.Phase == service.Searching && s.Searched >= 2:
		v.Panel = "Panel: not found yet, still looking…"
		v.Problem = "Panel Not Found: What to Check…"
		v.Detail = "Quickpad looks for the panel on the network this Mac is on.\n\n" +
			"• Is the panel switched on and connected to the same network?\n" +
			"• Is it in Blue Pill mode?\n" +
			"• Is Quickpad allowed under System Settings > Privacy & Security > Local Network?\n\n" +
			"It keeps looking, and connects as soon as the panel is there."
	case s.Phase == service.Searching:
		v.Panel = "Panel: looking for it…"
	default:
		v.Panel = "Panel: starting…"
	}
	switch r {
	case reaperAbsent:
		v.Reaper = "REAPER: not found on this Mac"
	case reaperNeedsSetup:
		v.Reaper = "REAPER: not set up yet"
	case reaperNotRunning:
		v.Reaper = "REAPER: not running"
	case reaperWaiting:
		v.Reaper = "REAPER: running, waiting for it…"
	case reaperConnected:
		v.Reaper = "REAPER: connected"
	}
	return v
}

// config returns the configuration in use, or nil if it is broken.
func (m *appModel) config() *config.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// The app starts at login when there is a launch agent for it: a file that
// tells macOS what to start.

func loginItemFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", appID+".plist"), nil
}

func loginItemEnabled() bool {
	file, err := loginItemFile()
	if err != nil {
		return false
	}
	_, err = os.Stat(file)
	return err == nil
}

// loginCommand is what to start at login for the program at exe: the app it
// is in, or else the program itself as the app.
func loginCommand(exe string) []string {
	if i := strings.Index(exe, ".app/Contents/MacOS/"); i >= 0 {
		return []string{"/usr/bin/open", exe[:i+len(".app")]}
	}
	return []string{exe, "app"}
}

func loginItemPlist(command []string) []byte {
	var args strings.Builder
	for _, arg := range command {
		args.WriteString("\t\t<string>" + xmlText(arg) + "</string>\n")
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + appID + `</string>
	<key>ProgramArguments</key>
	<array>
` + args.String() + `	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`)
}

func xmlText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func setLoginItem(on bool, exe string) error {
	file, err := loginItemFile()
	if err != nil {
		return err
	}
	if !on {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if strings.Contains(exe, "/AppTranslocation/") {
		return fmt.Errorf("macOS is running %s from a temporary place. Move it to the Applications folder, open it from there, and try again", appName)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, loginItemPlist(loginCommand(exe)), 0o644)
}

// inAppBundle reports whether the program at exe is inside a macOS app.
func inAppBundle(exe string) bool {
	return strings.Contains(exe, ".app/Contents/MacOS/")
}
