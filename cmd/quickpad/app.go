package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/direct"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/reaper"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/service"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/sheet"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/update"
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
	reaperNotUsed     reaperState = iota // the configuration has no REAPER on this computer
	reaperAbsent                         // REAPER's settings were not found
	reaperNeedsSetup                     // REAPER does not know the panel yet
	reaperNeedsUpdate                    // REAPER was set up by another version of the program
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
	source string // where cfg is from: the controls file, or the built-in one
	state  service.State
	err    error // why the service is not running
	reaper reaperState
	// cable gives the panel its address on a cable without a router, while
	// that is switched on. It outlives the service, so that a change of the
	// controls does not interrupt it.
	cable     *direct.Service
	stopCable context.CancelFunc
	// newer is a version that is newer than this one, once one was found.
	newer *update.Release
}

// level is how something is doing: the colour of the dot in front of its
// line in the menu.
type level int

const (
	levelOff     level = iota // nothing going on
	levelGood                 // there and working
	levelWaiting              // on its way, or something to do
	levelBad                  // needs attention
)

// statusLine is a line of the menu that says how something is doing.
type statusLine struct {
	Title  string // "" for no line
	Detail string // a second, smaller line, if any
	Level  level
}

// appView is what the menu shows.
type appView struct {
	Panel     statusLine
	Reaper    statusLine
	Cable     statusLine // giving the panel its address on a direct cable
	Update    string     // "" for no line: a newer version to install
	Problem   string     // "" for no line: the title of something to look at
	Detail    string     // the explanation that goes with Problem
	Connected bool       // the panel is there
	NeedSetup bool       // REAPER is waiting to be set up
}

func newAppModel(userConfig string, logger *slog.Logger) *appModel {
	return &appModel{log: logger, userConfig: userConfig, changed: func() {}, restart: make(chan struct{}, 1)}
}

// supervise keeps the service running until ctx ends: it starts it again
// when the controls file changes, and waits for that when the file is broken.
func (m *appModel) supervise(ctx context.Context) {
	for ctx.Err() == nil {
		cable := m.ensureCable(ctx)
		stamp := m.configStamp()
		cfg, source, err := service.LoadConfig([]string{m.userConfig})
		m.set(func() { m.cfg, m.source, m.err, m.state = cfg, source, err, service.State{} })

		runCtx, cancel := context.WithCancel(ctx)
		ended := make(chan error, 1)
		if err != nil {
			ended = nil // nothing to run until the file changes
		} else {
			go func() {
				ended <- service.Run(runCtx, service.Options{
					ConfigFiles: []string{m.userConfig},
					Cable:       cable,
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
		case rs.outdated:
			now = reaperNeedsUpdate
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

// ensureCable starts and stops giving the panel its address, as it is
// switched on or off, and returns what does it, or nil.
func (m *appModel) ensureCable(ctx context.Context) *direct.Service {
	on := m.direct()
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case on && m.cable == nil:
		m.cable = direct.New(m.log, filepath.Join(filepath.Dir(m.userConfig), directFile))
		m.cable.OnChange = func() { m.changed() }
		var cableCtx context.Context
		cableCtx, m.stopCable = context.WithCancel(ctx)
		go m.cable.Run(cableCtx)
	case !on && m.cable != nil:
		m.stopCable()
		m.cable, m.stopCable = nil, nil
	}
	return m.cable
}

// cableState says how giving the panel its address goes. m.mu must be held.
func (m *appModel) cableState() direct.State {
	if m.cable == nil {
		return direct.State{}
	}
	return m.cable.State()
}

// devices are the devices that asked for an address on a cable without a
// router, and on says whether that is switched on at all.
func (m *appModel) devices() (devices []direct.Device, on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.cableState()
	return st.Devices, st.On
}

// chooseDevice says whether a device gets an address.
func (m *appModel) chooseDevice(mac string, yes bool) {
	m.mu.Lock()
	cable := m.cable
	m.mu.Unlock()
	if cable != nil {
		cable.Choose(mac, yes)
	}
}

func (m *appModel) view() appView {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := makeView(m.state, m.err, m.reaper, m.cableState())
	if m.newer != nil {
		v.Update = "Update to " + appName + " " + m.newer.Version + "…"
	}
	return v
}

// How often to look for a newer version, how long after the start for the
// first time, and how long after a time when GitHub could not be asked.
const (
	updateEvery = 24 * time.Hour
	updateFirst = 5 * time.Second
	updateRetry = 10 * time.Minute
)

// The app looks for newer versions by itself unless there is a file that
// says not to, next to the controls file.

func (m *appModel) updateFile() string {
	return filepath.Join(filepath.Dir(m.userConfig), "no-update-check")
}

func (m *appModel) autoUpdate() bool {
	_, err := os.Stat(m.updateFile())
	return err != nil
}

func (m *appModel) setAutoUpdate(on bool) error {
	file := m.updateFile()
	if on {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte("Quickpad does not look for newer versions by itself.\n"), 0o644)
}

// lookForUpdate asks for the newest version, and remembers it if it is newer
// than this one. It returns it, and whether it is newer.
func (m *appModel) lookForUpdate(ctx context.Context) (update.Release, bool, error) {
	r, err := updateClient().Latest(ctx)
	if err != nil {
		return update.Release{}, false, err
	}
	newer := update.Newer(version, r.Version)
	m.set(func() {
		m.newer = nil
		if newer {
			m.newer = &r
		}
	})
	return r, newer, nil
}

// newerVersion returns the newer version that was found, if one was.
func (m *appModel) newerVersion() (update.Release, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.newer == nil {
		return update.Release{}, false
	}
	return *m.newer, true
}

// A newer version is offered once by itself. Which one was is in a file next
// to the controls file.

func (m *appModel) offeredFile() string {
	return filepath.Join(filepath.Dir(m.userConfig), "update-offered")
}

// offered reports whether this version has been offered before.
func (m *appModel) offered(v string) bool {
	was, err := os.ReadFile(m.offeredFile())
	return err == nil && strings.TrimSpace(string(was)) == v
}

func (m *appModel) setOffered(v string) {
	file := m.offeredFile()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err == nil {
		os.WriteFile(file, []byte(v+"\n"), 0o644)
	}
}

// watchUpdates looks for a newer version shortly after the start and then
// now and then, until ctx ends. What it finds shows in the menu, and nothing
// is installed without being asked for. offer is called with a newer version
// that the look after the start found, once for each version.
func (m *appModel) watchUpdates(ctx context.Context, offer func(update.Release)) {
	if !isRelease() {
		m.log.Info("not looking for newer versions: this is not a released version", "version", version)
		return
	}
	wait, first := updateFirst, true
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = m.checkUpdate(ctx, first, offer)
		first = false
	}
}

// checkUpdate looks for a newer version once, if that is wanted, and returns
// how long to wait until the next time. first says that it is the look after
// the start, which is the one that offers what it finds.
func (m *appModel) checkUpdate(ctx context.Context, first bool, offer func(update.Release)) time.Duration {
	if !m.autoUpdate() {
		return updateEvery
	}
	r, newer, err := m.lookForUpdate(ctx)
	switch {
	case err != nil:
		m.log.Info("could not look for a newer version", "err", err)
		return updateRetry
	case !newer:
		m.log.Info("looked for a newer version: this is the newest", "version", version)
	default:
		m.log.Info("a newer version is available", "version", r.Version)
		// Not later than at the start: a question in the middle of a show
		// is not welcome. The menu has the line for it.
		if first && offer != nil && !m.offered(r.Version) {
			m.setOffered(r.Version)
			offer(r)
		}
	}
	return updateEvery
}

// The explanations for a panel that is not found.
const (
	notFoundHelp = "Quickpad looks for the panel on the network this Mac is on.\n\n" +
		"• Is the panel switched on and connected to the same network?\n" +
		"• Is it in Blue Pill mode?\n" +
		"• Is Quickpad allowed under System Settings > Privacy & Security > Local Network?\n\n" +
		"It keeps looking, and connects as soon as the panel is there."
	notFoundCableHelp = "Quickpad looks for the panel on the network this Mac is on, and on a cable straight to this Mac.\n\n" +
		"• Is the panel switched on and connected?\n" +
		"• Is it in Blue Pill mode?\n" +
		"• On a direct cable, macOS takes up to a minute to notice that there is no router. Only then can Quickpad " +
		"give the panel its address. A panel that was switched on before that may have given up asking: " +
		"restart it by unplugging its power for a moment.\n" +
		"• Is Quickpad allowed under System Settings > Privacy & Security > Local Network?\n\n" +
		"It keeps looking, and connects as soon as the panel is there."
	directHelp = "The Quick Pad takes its address from a router. On a cable straight from the panel to this Mac, " +
		"or on a switch without a router, there is none, so Quickpad gives the panel its address instead.\n\n" +
		"It only does that on a network connection where this Mac got no address from a router itself " +
		"(macOS calls that a self-assigned address), so a normal network is not disturbed. And it only gives " +
		"addresses to SKAARHOJ panels: other devices on the same cable or switch are left alone. They are listed " +
		"under Settings > Direct Cable, where you can tick one that is a panel after all.\n\n" +
		"After the cable is connected, macOS takes up to a minute to notice that there is no router. If the panel " +
		"does not show up after that, restart it: unplug its power for a moment.\n\n" +
		"If macOS asks whether Quickpad may accept incoming network connections, allow it."
)

func makeView(s service.State, err error, r reaperState, d direct.State) appView {
	v := appView{Connected: err == nil && s.Phase == service.Connected,
		NeedSetup: r == reaperNeedsSetup || r == reaperNeedsUpdate}
	host := s.Panel
	if h, _, err := net.SplitHostPort(s.Panel); err == nil {
		host = h
	}
	switch {
	case err != nil:
		v.Panel = statusLine{Title: "Quickpad has stopped", Level: levelBad}
		v.Problem = "There Is a Problem…"
		v.Detail = err.Error()
	case s.Phase == service.Connected:
		detail := strings.TrimSpace(s.PanelInfo.Model + " at " + host)
		if s.Page != "" {
			detail += " · page “" + s.Page + "”"
		}
		v.Panel = statusLine{Title: "Quick Pad: connected", Detail: detail, Level: levelGood}
	case s.Phase == service.Connecting:
		v.Panel = statusLine{Title: "Quick Pad: connecting…", Detail: "at " + host, Level: levelWaiting}
	case s.Phase == service.Searching && s.Blocked:
		v.Panel = statusLine{Title: "Quick Pad: the local network is blocked", Level: levelBad}
		v.Problem = "Local Network Access Is Blocked…"
		v.Detail = "macOS does not let Quickpad reach the local network, so it cannot find the panel.\n\n" +
			"• Open System Settings > Privacy & Security > Local Network and switch Quickpad on.\n" +
			"• If it is on already, switch it off and on again, then quit Quickpad and open it again.\n" +
			"• If that does not help, restart the Mac: macOS sometimes only applies the switch then."
	case s.Phase == service.Searching && s.Searched >= 2:
		v.Panel = statusLine{Title: "Quick Pad: not found yet", Detail: "still looking…", Level: levelWaiting}
		v.Problem = "Panel Not Found: What to Check…"
		v.Detail = notFoundHelp
		if d.On {
			v.Detail = notFoundCableHelp
		}
	case s.Phase == service.Searching:
		v.Panel = statusLine{Title: "Quick Pad: looking for it…", Level: levelWaiting}
	default:
		v.Panel = statusLine{Title: "Quick Pad: starting…", Level: levelWaiting}
	}

	switch r {
	case reaperAbsent:
		v.Reaper = statusLine{Title: "REAPER: not found on this Mac"}
	case reaperNeedsSetup:
		v.Reaper = statusLine{Title: "REAPER: not set up yet", Detail: "choose this to set it up", Level: levelWaiting}
	case reaperNeedsUpdate:
		v.Reaper = statusLine{Title: "REAPER: its setup needs an update", Detail: "choose this to update it", Level: levelWaiting}
	case reaperNotRunning:
		v.Reaper = statusLine{Title: "REAPER: not running"}
	case reaperWaiting:
		v.Reaper = statusLine{Title: "REAPER: waiting for it…", Detail: "it runs, but has not answered yet", Level: levelWaiting}
	case reaperConnected:
		v.Reaper = statusLine{Title: "REAPER: connected", Level: levelGood}
	}

	if d.On && err == nil {
		links := strings.Join(d.Links, ", ")
		// A device that has an address, and one that wants one and gets none.
		var has, asks *direct.Device
		for i := range d.Devices {
			switch dev := &d.Devices[i]; {
			case dev.IP != nil:
				has = dev
			case dev.Asking && !dev.Allowed:
				asks = dev
			}
		}
		switch {
		case d.Problem != "":
			v.Cable = statusLine{Title: "Direct cable: cannot give the panel an address", Level: levelBad}
			if v.Problem == "" || s.Phase == service.Searching && !s.Blocked {
				v.Problem = "Direct Cable: There Is a Problem…"
				v.Detail = "Quickpad cannot give the panel an address: " + d.Problem + "."
			}
		case s.Phase == service.Connected && s.Cable != "":
			v.Cable = statusLine{Title: "Direct cable: in use", Detail: "the panel is on " + s.Cable, Level: levelGood}
		case s.Phase == service.Connected:
			v.Cable = statusLine{Title: "Direct cable: not needed", Detail: "the panel is on the network"}
		case has != nil:
			v.Cable = statusLine{Title: "Direct cable: looking for the panel…",
				Detail: fmt.Sprintf("gave %s to a device on %s", has.IP, has.Link.Name), Level: levelWaiting}
		case links != "" && asks != nil:
			v.Cable = statusLine{Title: "Direct cable: an unknown device asks for an address",
				Detail: "if it is the panel, tick it under Settings > Direct Cable", Level: levelWaiting}
		case links != "":
			v.Cable = statusLine{Title: "Direct cable: waiting for the panel…", Detail: "no router on " + links, Level: levelWaiting}
		default:
			v.Cable = statusLine{Title: "Direct cable: nothing connected", Detail: "no network without a router"}
		}
	}
	return v
}

// deviceLine is the line of the menu for a device that asked for an address,
// and the smaller line below it.
func deviceLine(d direct.Device) (title, detail string) {
	switch {
	case d.Panel:
		title = "SKAARHOJ panel"
	case d.Name != "":
		title = d.Name
	case d.Vendor != "":
		title = "Device (" + d.Vendor + ")"
	default:
		title = "Device"
	}
	title += "  " + d.MAC
	switch {
	case d.IP != nil:
		detail = "has " + d.IP.String() + " on " + d.Link.Name
	case d.Allowed:
		detail = "gets an address when it asks"
	case d.Asking:
		detail = "asks for an address: tick it if it is the panel"
	default:
		detail = "gets no address"
	}
	return title, detail
}

// appStep is one line of the "Getting Started" list: something that has to
// be in place for the panel to work.
type appStep struct {
	Done   bool
	Warn   bool // needs the user's attention
	Title  string
	Detail string
	Action string // what its button does: "", "setup" or "network"
	Button string // the title of that button
}

func (m *appModel) steps() []appStep {
	m.mu.Lock()
	defer m.mu.Unlock()
	return makeSteps(m.state, m.err, m.reaper, m.cableState().On)
}

// makeSteps says what has to be in place. cable says that the panel is given
// its address on a cable without a router.
func makeSteps(s service.State, err error, r reaperState, cable bool) []appStep {
	host := s.Panel
	if h, _, err := net.SplitHostPort(s.Panel); err == nil {
		host = h
	}
	var panel appStep
	switch {
	case err != nil:
		panel = appStep{Warn: true, Title: "Quickpad cannot start", Detail: err.Error()}
	case s.Phase == service.Connected:
		panel = appStep{Done: true, Title: "The Quick Pad is connected", Detail: strings.TrimSpace(s.PanelInfo.Model + " at " + host)}
	case s.Phase == service.Searching && s.Blocked:
		panel = appStep{Warn: true, Title: "macOS is blocking the local network",
			Detail: "Switch Quickpad on under System Settings > Privacy & Security > Local Network. " +
				"If it is on already, switch it off and on again.",
			Action: "network", Button: "Open Settings"}
	case s.Phase == service.Connecting:
		panel = appStep{Title: "Connecting to the Quick Pad at " + host + "…", Detail: "Is it switched on?"}
	default:
		where := "Switch it on and connect it to the same network as this Mac. (No router, only a cable from the panel " +
			"to this Mac? Choose Settings > Direct Cable in Quickpad's menu.) "
		if cable {
			where = "Switch it on and connect it to this Mac with a network cable, or to the same network. On a direct " +
				"cable it takes up to a minute until it is found; if it is not, restart the panel. "
		}
		panel = appStep{Title: "Looking for your Quick Pad…",
			Detail: where + "It must be in Blue Pill mode. To switch that on, connect the panel's USB port to this Mac " +
				"as well and click the button; or restart the panel and press its bottom left button twice while the " +
				"lights run through their colours. If macOS asks whether Quickpad may find devices on the local network, allow it.",
			Action: "bluepill", Button: "Blue Pill over USB…"}
	}

	const setup, setupButton = "setup", "Set Up REAPER…"
	startReaper := appStep{Title: "Start REAPER", Detail: "The Quick Pad shows its controls as soon as REAPER runs."}
	switch r {
	case reaperNotUsed:
		application := appStep{Title: "Start the application", Detail: "The Quick Pad shows its controls as soon as the application answers."}
		if s.Reporting {
			application = appStep{Done: true, Title: "The application is connected"}
		}
		return []appStep{panel, application}
	case reaperAbsent:
		return []appStep{panel, {Title: "Set up REAPER",
			Detail: "REAPER's settings were not found on this Mac. Install REAPER, start it once and quit it. Then set it up.",
			Action: setup, Button: setupButton}, startReaper}
	case reaperNeedsSetup:
		return []appStep{panel, {Title: "Set up REAPER",
			Detail: "Quickpad adds itself to REAPER's control surfaces (Preferences > Control/OSC/web). Quit REAPER first.",
			Action: setup, Button: setupButton}, startReaper}
	case reaperNeedsUpdate:
		return []appStep{panel, {Title: "Update REAPER's setup",
			Detail: "REAPER was set up for another version of Quickpad, or for other controls: what it tells the Quick Pad " +
				"is not what this one shows. Quit REAPER, then set it up again.",
			Action: setup, Button: setupButton}, startReaper}
	}
	isSetUp := appStep{Done: true, Title: "REAPER is set up", Detail: "It lists the device “Quickpad” under Preferences > Control/OSC/web."}
	switch r {
	case reaperWaiting:
		return []appStep{panel, isSetUp, {Title: "Waiting for REAPER…",
			Detail: "REAPER runs but has not answered yet. If it was running during the setup, quit it and set it up again.",
			Action: setup, Button: setupButton}}
	case reaperConnected:
		return []appStep{panel, isSetUp, {Done: true, Title: "REAPER is connected", Detail: "Try it: press PLAY on the Quick Pad."}}
	}
	return []appStep{panel, isSetUp, startReaper}
}

// setupOffer is the question to ask before REAPER is set up without the
// user having chosen that: its message, its explanation and its button.
// update says that REAPER has been set up before, by another version.
func setupOffer(update bool) (message, detail, button string) {
	if update {
		return "Update REAPER's setup for the Quick Pad?",
			"REAPER is set up for the Quick Pad, but not as this Quickpad needs it: the setup is from another version, " +
				"or the controls file asks for something else. Until it is updated, some displays and lights " +
				"of the Quick Pad stay empty. (It is the device “Quickpad” under Preferences > Control/OSC/web.)", "Update"
	}
	return "Set up REAPER for the Quick Pad?",
		"This adds the Quick Pad to REAPER's control surfaces (Preferences > Control/OSC/web). " +
			"A copy of REAPER's settings as they are now is kept.", "Set Up"
}

// firstRun reports whether the app runs for the first time, and remembers
// that it has.
func (m *appModel) firstRun() bool {
	marker := filepath.Join(filepath.Dir(m.userConfig), "welcomed")
	if _, err := os.Stat(marker); err == nil {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err == nil {
		os.WriteFile(marker, []byte("The Getting Started window has been shown.\n"), 0o644)
	}
	return true
}

// The panel is given its address on a direct cable when there is a file that
// says so, next to the controls file.

func (m *appModel) directFile() string {
	return filepath.Join(filepath.Dir(m.userConfig), "direct-cable")
}

func (m *appModel) direct() bool {
	_, err := os.Stat(m.directFile())
	return err == nil
}

// setDirect switches giving the panel its address on and off, and starts the
// service again for that.
func (m *appModel) setDirect(on bool) error {
	file := m.directFile()
	if on {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte("Quickpad gives the panel its address on a cable without a router.\n"), 0o644); err != nil {
			return err
		}
	} else if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
		return err
	}
	select {
	case m.restart <- struct{}{}:
	default:
	}
	return nil
}

// config returns the configuration in use, or nil if it is broken.
func (m *appModel) config() *config.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// controlsPage writes what every control does, as the configuration in use
// has it, as a web page, and returns its file.
func (m *appModel) controlsPage() (string, error) {
	m.mu.Lock()
	cfg, source, err := m.cfg, m.source, m.err
	m.mu.Unlock()
	if cfg == nil {
		if err == nil {
			err = errors.New("the controls have not been read yet")
		}
		return "", err
	}
	file := filepath.Join(filepath.Dir(m.userConfig), "controls.html")
	return file, writeControlsPage(sheet.New(cfg, source), file)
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
