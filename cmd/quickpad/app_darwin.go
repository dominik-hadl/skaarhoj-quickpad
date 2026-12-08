//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/direct"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/reaper"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/update"
	"github.com/dominik-hadl/skaarhoj-quickpad/profiles"
)

// The menu bar app. It talks to macOS (AppKit) through the Objective-C
// runtime, without cgo, so that it can be built on any computer.

func init() {
	// AppKit only works on the thread the program started on. This keeps
	// main on it.
	runtime.LockOSThread()
}

func sel(name string) objc.SEL  { return objc.RegisterName(name) }
func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func nsString(s string) objc.ID {
	return class("NSString").Send(sel("stringWithUTF8String:"), s)
}

type menuBar struct {
	model *appModel
	exe   string
	log   *slog.Logger
	logTo string
	stop  func() // ends the service and waits for it

	app        objc.ID // NSApplication
	controller objc.ID // receives the menu's actions
	button     objc.ID // the icon in the menu bar
	hasIcon    bool

	panelItem, reaperItem, cableItem, problemItem objc.ID
	loginItem, directItem, usbItem                objc.ID
	cableMenu                                     objc.ID   // Settings > Direct Cable
	deviceItems                                   []objc.ID // its lines for the devices
	devices                                       []direct.Device
	devicesShown                                  string         // what those lines were made from
	usbResult                                     chan [2]string // how switching Blue Pill mode on over USB went
	subtitles                                     bool           // menu items can have a second line

	updateItem, autoUpdateItem objc.ID
	updating                   bool // a newer version is being looked for or installed
	asking                     int  // how many questions are on the screen

	// queue is what other goroutines want done on the main thread.
	queueMu sync.Mutex
	queue   []func()

	offeredSetup bool
	guide        *guide // the Getting Started window, once it has been opened
}

func runApp(ctx context.Context) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logTo := filepath.Join(home, "Library", "Logs", appName+".log")
	logger := appLogger(logTo)
	logger.Info("starting", "version", version, "program", exe)

	if _, err := purego.Dlopen("/System/Library/Frameworks/Cocoa.framework/Cocoa", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		return fmt.Errorf("cannot load AppKit: %w", err)
	}

	model := newAppModel(filepath.Join(home, "Library", "Application Support", appName, configName), logger)
	ui := &menuBar{model: model, exe: exe, log: logger, logTo: logTo}

	pool := class("NSAutoreleasePool").Send(sel("new"))
	ui.app = class("NSApplication").Send(sel("sharedApplication"))
	ui.app.Send(sel("setActivationPolicy:"), 1) // an accessory: no Dock icon, no main menu
	if err := ui.build(); err != nil {
		return err
	}
	ui.refresh()
	if model.firstRun() {
		// The window offers the setup of REAPER, so do not ask as well.
		ui.offeredSetup = true
		ui.showGuide()
	}
	pool.Send(sel("drain"))

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ui.stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	model.changed = func() {
		// Menus may only be touched on the main thread.
		ui.controller.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("refresh:"), objc.ID(0), false)
	}
	go func() { model.supervise(runCtx); close(done) }()
	go model.watchUpdates(runCtx, func(update.Release) { ui.onMain(ui.offerWhenFree) })
	go func() {
		<-ctx.Done() // asked to end from outside, as at logout
		ui.stop()
		os.Exit(0)
	}()

	ui.app.Send(sel("run")) // does not return
	return nil
}

// appLogger writes the log to a file, as the app has no terminal, and sends
// everything else that would go to the terminal there too.
func appLogger(file string) *slog.Logger {
	if info, err := os.Stat(file); err == nil && info.Size() > 5<<20 {
		os.Rename(file, file+".old")
	}
	os.MkdirAll(filepath.Dir(file), 0o755)
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	syscall.Dup2(int(f.Fd()), 1)
	syscall.Dup2(int(f.Fd()), 2)
	return slog.New(slog.NewTextHandler(f, nil))
}

// build creates the icon in the menu bar and its menu.
func (ui *menuBar) build() error {
	action := func(name string, fn func()) objc.MethodDef {
		return objc.MethodDef{Cmd: sel(name), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
			defer func() {
				if r := recover(); r != nil {
					ui.log.Error("menu action failed", "action", name, "panic", fmt.Sprint(r))
				}
			}()
			fn()
		}}
	}
	// The device that a line of the list of devices is about is the tag of
	// the line.
	toggleDevice := objc.MethodDef{Cmd: sel("toggleDevice:"), Fn: func(_ objc.ID, _ objc.SEL, sender objc.ID) {
		defer func() {
			if r := recover(); r != nil {
				ui.log.Error("menu action failed", "action", "toggleDevice:", "panic", fmt.Sprint(r))
			}
		}()
		ui.toggleDevice(int(objc.Send[int](sender, sel("tag"))))
	}}
	cls, err := objc.RegisterClass("QuickpadController", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		toggleDevice,
		action("refresh:", ui.refresh),
		action("setUpReaper:", func() { ui.setUpReaper(true) }),
		action("editControls:", ui.editControls),
		action("showControls:", ui.showControls),
		action("showProblem:", ui.showProblem),
		action("toggleLogin:", ui.toggleLogin),
		action("toggleDirect:", ui.toggleDirect),
		action("bluePillUSB:", ui.bluePillOverUSB),
		action("runQueued:", ui.runQueued),
		action("checkForUpdates:", ui.checkForUpdates),
		action("offerUpdate:", ui.offerUpdate),
		action("toggleAutoUpdate:", ui.toggleAutoUpdate),
		action("usbDone:", ui.usbDone),
		action("reaperLine:", ui.reaperLine),
		action("cableLine:", func() { ui.alert("A panel on a direct cable", directHelp, "OK") }),
		action("showLog:", func() { ui.open(ui.logTo) }),
		action("showGuide:", ui.showGuide),
		action("closeGuide:", ui.closeGuide),
		action("stepAction0:", func() { ui.stepAction(0) }),
		action("stepAction1:", func() { ui.stepAction(1) }),
		action("stepAction2:", func() { ui.stepAction(2) }),
		action("quit:", ui.quit),
	})
	if err != nil {
		return err
	}
	ui.controller = objc.ID(cls).Send(sel("new"))

	const variableLength = -1.0 // NSVariableStatusItemLength
	item := class("NSStatusBar").Send(sel("systemStatusBar")).Send(sel("statusItemWithLength:"), variableLength)
	if item == 0 {
		return errors.New("macOS gave no place in the menu bar")
	}
	item.Send(sel("retain"))
	ui.button = item.Send(sel("button"))
	ui.button.Send(sel("setToolTip:"), nsString(appName))
	for _, symbol := range []string{"square.grid.3x2.fill", "square.grid.2x2.fill", "slider.horizontal.3"} {
		image := class("NSImage").Send(sel("imageWithSystemSymbolName:accessibilityDescription:"), nsString(symbol), nsString(appName))
		if image != 0 {
			ui.button.Send(sel("setImage:"), image)
			ui.hasIcon = true
			break
		}
	}
	if !ui.hasIcon {
		ui.button.Send(sel("setTitle:"), nsString("QP"))
	}

	menu := class("NSMenu").Send(sel("new"))
	// add puts an item into a menu, with the first of the symbols that this
	// macOS has in front of it.
	add := func(menu objc.ID, title, action, key string, symbols ...string) objc.ID {
		var act objc.SEL
		if action != "" {
			act = sel(action)
		}
		item := class("NSMenuItem").Send(sel("alloc")).Send(sel("initWithTitle:action:keyEquivalent:"), nsString(title), act, nsString(key))
		if action != "" {
			item.Send(sel("setTarget:"), ui.controller)
		}
		if image := symbol(title, symbols...); image != 0 {
			item.Send(sel("setImage:"), image)
		}
		menu.Send(sel("addItem:"), item)
		return item
	}
	separator := func(menu objc.ID) { menu.Send(sel("addItem:"), class("NSMenuItem").Send(sel("separatorItem"))) }
	submenu := func(title string, symbols ...string) objc.ID {
		sub := class("NSMenu").Send(sel("new"))
		add(menu, title, "", "", symbols...).Send(sel("setSubmenu:"), sub)
		return sub
	}

	// How things are. Each line leads to what there is to do about it.
	ui.panelItem = add(menu, "Quick Pad", "showGuide:", "")
	ui.reaperItem = add(menu, "REAPER", "reaperLine:", "")
	ui.cableItem = add(menu, "Direct cable", "cableLine:", "")
	ui.problemItem = add(menu, "Problem", "showProblem:", "", "exclamationmark.triangle")
	ui.updateItem = add(menu, "Update", "offerUpdate:", "", "arrow.down.circle")
	ui.subtitles = objc.Send[bool](ui.panelItem, sel("respondsToSelector:"), sel("setSubtitle:"))
	separator(menu)

	// What is used every day.
	add(menu, "Show Controls", "showControls:", "", "square.grid.3x2", "square.grid.2x2")
	add(menu, "Edit Controls…", "editControls:", "", "square.and.pencil", "pencil")
	separator(menu)

	settings := submenu("Settings", "gearshape", "gear")
	ui.loginItem = add(settings, "Start at Login", "toggleLogin:", "")
	ui.autoUpdateItem = add(settings, "Look for Updates Automatically", "toggleAutoUpdate:", "")
	ui.cableMenu = class("NSMenu").Send(sel("new"))
	add(settings, "Direct Cable", "", "", "cable.connector", "link").Send(sel("setSubmenu:"), ui.cableMenu)
	ui.directItem = add(ui.cableMenu, "Give the Panel Its Address", "toggleDirect:", "")
	separator(ui.cableMenu)
	separator(settings)
	add(settings, "Set Up REAPER…", "setUpReaper:", "", "waveform")
	ui.usbItem = add(settings, usbItemTitle, "bluePillUSB:", "", "cable.connector", "bolt.horizontal")

	help := submenu("Help", "questionmark.circle")
	add(help, "Getting Started…", "showGuide:", "", "checklist", "list.bullet")
	add(help, "Show Log", "showLog:", "", "doc.text")
	add(help, "Check for Updates…", "checkForUpdates:", "", "arrow.triangle.2.circlepath", "arrow.clockwise")
	separator(help)
	add(help, appName+" "+version, "", "")

	separator(menu)
	add(menu, "Quit "+appName, "quit:", "q")
	item.Send(sel("setMenu:"), menu)
	return nil
}

// symbol returns the first of the symbols (SF Symbols) that this macOS has,
// or 0 if it has none of them.
func symbol(description string, names ...string) objc.ID {
	for _, name := range names {
		image := class("NSImage").Send(sel("imageWithSystemSymbolName:accessibilityDescription:"), nsString(name), nsString(description))
		if image != 0 {
			return image
		}
	}
	return 0
}

// dot returns the coloured dot for a level, which macOS has ready.
func dot(l level) objc.ID {
	name := "NSStatusNone"
	switch l {
	case levelGood:
		name = "NSStatusAvailable"
	case levelWaiting:
		name = "NSStatusPartiallyAvailable"
	case levelBad:
		name = "NSStatusUnavailable"
	}
	return class("NSImage").Send(sel("imageNamed:"), nsString(name))
}

// refresh shows the current state. It runs on the main thread.
func (ui *menuBar) refresh() {
	v := ui.model.view()
	show := func(item objc.ID, line statusLine) {
		item.Send(sel("setHidden:"), line.Title == "")
		if line.Title == "" {
			return
		}
		title := line.Title
		if ui.subtitles {
			item.Send(sel("setSubtitle:"), nsString(line.Detail))
		} else if line.Detail != "" {
			title += " (" + line.Detail + ")"
		}
		item.Send(sel("setTitle:"), nsString(title))
		if image := dot(line.Level); image != 0 {
			item.Send(sel("setImage:"), image)
		}
	}
	show(ui.panelItem, v.Panel)
	show(ui.reaperItem, v.Reaper)
	show(ui.cableItem, v.Cable)
	ui.problemItem.Send(sel("setHidden:"), v.Problem == "")
	if v.Problem != "" {
		ui.problemItem.Send(sel("setTitle:"), nsString(v.Problem))
	}
	check := func(item objc.ID, on bool) {
		state := 0
		if on {
			state = 1
		}
		item.Send(sel("setState:"), state)
	}
	check(ui.loginItem, loginItemEnabled())
	check(ui.directItem, ui.model.direct())
	check(ui.autoUpdateItem, ui.model.autoUpdate())
	ui.updateItem.Send(sel("setHidden:"), v.Update == "" && !ui.updating)
	switch {
	case ui.updating:
		ui.updateItem.Send(sel("setTitle:"), nsString("Updating "+appName+"…"))
	case v.Update != "":
		ui.updateItem.Send(sel("setTitle:"), nsString(v.Update))
	}
	ui.showDevices()

	// The icon is dimmed until the panel is there.
	if ui.hasIcon {
		ui.button.Send(sel("setAppearsDisabled:"), !v.Connected)
	} else if v.Connected {
		ui.button.Send(sel("setTitle:"), nsString("QP"))
	} else {
		ui.button.Send(sel("setTitle:"), nsString("QP…"))
	}
	tip := v.Panel.Title
	if v.Panel.Detail != "" {
		tip += "\n" + v.Panel.Detail
	}
	ui.button.Send(sel("setToolTip:"), nsString(appName+"\n"+tip))

	ui.refreshGuide()

	if v.NeedSetup && !ui.offeredSetup {
		ui.offeredSetup = true
		ui.setUpReaper(false)
	}
}

const usbItemTitle = "Switch On Blue Pill Mode over USB…"

// bluePillOverUSB switches the panel to Blue Pill mode through its USB
// port. That takes a while, so it happens beside the menu, and usbDone says
// how it went.
func (ui *menuBar) bluePillOverUSB() {
	if ui.usbResult != nil {
		ui.alert("Still switching Blue Pill mode on", "The panel is restarting. That takes up to a minute.", "OK")
		return
	}
	port, err := usbPort()
	if err != nil {
		ui.alert("The Quick Pad was not found on USB",
			"Connect the USB port of the Quick Pad to this Mac, with a cable that carries data and not only power, and try again.\n\n("+
				strings.ReplaceAll(err.Error(), "quickpad usb", ui.exe+" usb -bluepill")+")", "OK")
		return
	}
	if ui.alert("Switch the Quick Pad to Blue Pill mode?",
		"Quickpad tells the panel on USB to switch to Blue Pill mode, which is the mode Quickpad controls it in. "+
			"The panel restarts for that; it takes up to a minute.\n\n"+
			"In Blue Pill mode the panel does not use its own configuration. It is not lost: "+
			"to go back, restart the panel and press its bottom left button twice while the lights run through their colours.",
		"Switch On", "Cancel") != 0 {
		return
	}
	ui.log.Info("switching Blue Pill mode on over USB", "port", port)
	result := make(chan [2]string, 1)
	ui.usbResult = result
	ui.usbItem.Send(sel("setTitle:"), nsString("Switching Blue Pill Mode On…"))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		lines, err := bluePillOverUSB(ctx, port)
		switch {
		case err != nil:
			ui.log.Error("Blue Pill mode over USB", "err", err)
			result <- [2]string{"Blue Pill mode could not be switched on", err.Error()}
		default:
			ui.log.Info("Blue Pill mode over USB", "result", strings.Join(lines, " "))
			result <- [2]string{strings.TrimSuffix(lines[0], "."), strings.Join(lines[1:], "\n\n")}
		}
		ui.controller.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("usbDone:"), objc.ID(0), false)
	}()
}

// usbDone says how switching Blue Pill mode on went. It runs on the main
// thread.
func (ui *menuBar) usbDone() {
	if ui.usbResult == nil {
		return
	}
	result := <-ui.usbResult
	ui.usbResult = nil
	ui.usbItem.Send(sel("setTitle:"), nsString(usbItemTitle))
	ui.alert(result[0], result[1], "OK")
}

// showDevices lists the devices that asked for an address under Settings >
// Direct Cable, each with a tick if it gets one.
func (ui *menuBar) showDevices() {
	devices, on := ui.model.devices()
	shown := fmt.Sprint(on, devices)
	if shown == ui.devicesShown && ui.deviceItems != nil {
		return
	}
	for _, item := range ui.deviceItems {
		ui.cableMenu.Send(sel("removeItem:"), item)
		item.Send(sel("release"))
	}
	ui.deviceItems, ui.devices, ui.devicesShown = nil, devices, shown

	line := func(title, detail, action string) objc.ID {
		var act objc.SEL
		if action != "" {
			act = sel(action)
		}
		if detail != "" && !ui.subtitles {
			title += " (" + detail + ")"
		}
		item := class("NSMenuItem").Send(sel("alloc")).Send(sel("initWithTitle:action:keyEquivalent:"), nsString(title), act, nsString(""))
		if action != "" {
			item.Send(sel("setTarget:"), ui.controller)
		}
		if detail != "" && ui.subtitles {
			item.Send(sel("setSubtitle:"), nsString(detail))
		}
		ui.cableMenu.Send(sel("addItem:"), item)
		ui.deviceItems = append(ui.deviceItems, item)
		return item
	}
	switch {
	case !on:
		line("For a panel on a cable without a router", "", "")
	case len(devices) == 0:
		line("No device has asked for an address yet", "", "")
	default:
		line("Devices that asked for an address:", "", "")
		for i, d := range devices {
			title, detail := deviceLine(d)
			item := line(title, detail, "toggleDevice:")
			item.Send(sel("setTag:"), i)
			if d.Allowed {
				item.Send(sel("setState:"), 1)
			}
		}
	}
}

// toggleDevice changes whether a device of the list gets an address.
func (ui *menuBar) toggleDevice(i int) {
	if i < 0 || i >= len(ui.devices) {
		return
	}
	d := ui.devices[i]
	ui.model.chooseDevice(d.MAC, !d.Allowed)
	ui.refresh()
}

// onMain has something done on the main thread, where alone the menu and
// windows may be touched. It can be called from any goroutine.
func (ui *menuBar) onMain(fn func()) {
	ui.queueMu.Lock()
	ui.queue = append(ui.queue, fn)
	ui.queueMu.Unlock()
	ui.controller.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("runQueued:"), objc.ID(0), false)
}

func (ui *menuBar) runQueued() {
	ui.queueMu.Lock()
	queue := ui.queue
	ui.queue = nil
	ui.queueMu.Unlock()
	for _, fn := range queue {
		fn()
	}
}

// checkForUpdates asks GitHub for the newest version and says what it found.
func (ui *menuBar) checkForUpdates() {
	if ui.updating {
		return
	}
	if !isRelease() {
		ui.alert("This "+appName+" is not a released version",
			"It is version “"+version+"”, which cannot be compared with the released ones.", "OK")
		return
	}
	ui.updating = true
	ui.refresh()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, newer, err := ui.model.lookForUpdate(ctx)
		ui.onMain(func() {
			ui.updating = false
			ui.refresh()
			switch {
			case err != nil:
				ui.log.Info("could not look for a newer version", "err", err)
				ui.alert("The newest version is not known", updateProblem(err), "OK")
			case !newer:
				ui.alert(appName+" is up to date", "You have "+appName+" "+version+", which is the newest version.", "OK")
			default:
				ui.offerUpdate()
			}
		})
	}()
}

// offerUpdate asks whether to install the newer version that was found.
func (ui *menuBar) offerUpdate() {
	r, ok := ui.model.newerVersion()
	if !ok || ui.updating {
		return
	}
	message, detail, notes := updateOffer(r)
	var whatIsNew objc.ID
	if len(notes) > 0 {
		whatIsNew = notesView(notes)
	}
	switch ui.alertWith(whatIsNew, message, detail, "Install and Restart", "Later", "Show on GitHub") {
	case 0:
		ui.installUpdate(r)
	case 2:
		ui.open(r.Page)
	}
}

// offerWhenFree offers the newer version that was found after the start, once
// no other question is on the screen.
func (ui *menuBar) offerWhenFree() {
	if ui.asking > 0 {
		time.AfterFunc(5*time.Second, func() { ui.onMain(ui.offerWhenFree) })
		return
	}
	ui.offerUpdate()
}

// installUpdate downloads a newer version, puts it in the place of this app
// and starts it.
func (ui *menuBar) installUpdate(r update.Release) {
	if err := replaceable(ui.exe); err != nil {
		if ui.alert(appName+" cannot update itself here", err.Error()+".\n\nYou can download the new version yourself.", "Show on GitHub", "Cancel") == 0 {
			ui.open(r.Page)
		}
		return
	}
	app := appBundle(ui.exe)
	ui.log.Info("installing a newer version", "version", r.Version, "app", app)
	ui.updating = true
	ui.refresh()
	go func() {
		err := installUpdate(context.Background(), r, app)
		ui.onMain(func() {
			ui.updating = false
			ui.refresh()
			if err != nil {
				ui.log.Error("could not install the newer version", "err", err)
				if ui.alert("The update could not be installed", err.Error()+".\n\nYou can download the new version yourself.", "Show on GitHub", "Cancel") == 0 {
					ui.open(r.Page)
				}
				return
			}
			ui.log.Info("installed, starting again", "version", r.Version)
			// Open the new app once this one has ended.
			wait := `while kill -0 "$0" 2>/dev/null; do sleep 0.2; done; exec /usr/bin/open "$1"`
			again := exec.Command("/bin/sh", "-c", wait, strconv.Itoa(os.Getpid()), app)
			again.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := again.Start(); err != nil {
				ui.alert(appName+" "+r.Version+" is installed", "Open "+appName+" again to use it.", "Quit")
			}
			ui.quit()
		})
	}()
}

func (ui *menuBar) toggleAutoUpdate() {
	if err := ui.model.setAutoUpdate(!ui.model.autoUpdate()); err != nil {
		ui.alert("The setting could not be changed", err.Error(), "OK")
	}
	ui.refresh()
}

// reaperLine is what choosing the line about REAPER does: the setup if that
// is what it asks for, and else the list of what has to be in place.
func (ui *menuBar) reaperLine() {
	if ui.model.view().NeedSetup {
		ui.setUpReaper(true)
		return
	}
	ui.showGuide()
}

// toggleDirect switches on and off that Quickpad gives the panel its address
// on a cable without a router.
func (ui *menuBar) toggleDirect() {
	on := !ui.model.direct()
	if on && ui.alert("Use a direct cable to the panel?", directHelp, "Switch On", "Cancel") != 0 {
		return
	}
	if !on && ui.alert("Stop giving the panel its address?",
		"A panel on a cable straight to this Mac, or on a switch without a router, is then no longer found.",
		"Switch Off", "Cancel") != 0 {
		return
	}
	if err := ui.model.setDirect(on); err != nil {
		ui.alert("The setting could not be changed", err.Error(), "OK")
	}
	ui.log.Info("panel on a direct cable", "on", on)
	ui.refresh()
}

// alert shows a message and returns the number of the button that was
// chosen, counting from 0.
func (ui *menuBar) alert(message, detail string, buttons ...string) int {
	return ui.alertWith(0, message, detail, buttons...)
}

// alertWith is alert with a view under the text, if one is given.
func (ui *menuBar) alertWith(view objc.ID, message, detail string, buttons ...string) int {
	ui.asking++
	defer func() { ui.asking-- }()
	ui.app.Send(sel("activateIgnoringOtherApps:"), true)
	alert := class("NSAlert").Send(sel("new"))
	defer alert.Send(sel("release"))
	alert.Send(sel("setMessageText:"), nsString(message))
	alert.Send(sel("setInformativeText:"), nsString(detail))
	if view != 0 {
		alert.Send(sel("setAccessoryView:"), view)
	}
	for _, b := range buttons {
		alert.Send(sel("addButtonWithTitle:"), nsString(b))
	}
	const firstButton = 1000 // NSAlertFirstButtonReturn
	return int(alert.Send(sel("runModal"))) - firstButton
}

// setUpReaper prepares REAPER for the panel. asked says whether the user
// chose it from the menu; otherwise it is an offer.
func (ui *menuBar) setUpReaper(asked bool) {
	cfg := ui.model.config()
	if cfg == nil {
		ui.showProblem()
		return
	}
	rs, err := checkReaper(cfg)
	switch {
	case len(rs.devices) == 0:
		ui.alert("Nothing to set up", "The controls file has no REAPER on this Mac in it.", "OK")
		return
	case errors.Is(err, reaper.ErrNoSettings):
		ui.alert("REAPER's settings were not found", "Start REAPER once, quit it, and choose Set Up REAPER again.", "OK")
		return
	case err != nil:
		ui.alert("REAPER could not be set up", err.Error(), "OK")
		return
	case !rs.missing:
		ui.alert("REAPER is set up already", "Under Preferences > Control/OSC/web, REAPER lists the device “Quickpad”.", "OK")
		return
	}
	if !asked {
		if message, detail, button := setupOffer(rs.outdated); ui.alert(message, detail, button, "Not Now") != 0 {
			return
		}
	}
	for reaper.Running() {
		if ui.alert("Quit REAPER first",
			"REAPER saves its settings when it quits, which would undo the setup. Quit REAPER, then continue.",
			"Continue", "Cancel") != 0 {
			return
		}
	}
	done, err := installDevices(rs.dir, rs.devices)
	ui.log.Info("REAPER setup", "done", strings.Join(done, " "), "err", err)
	if err != nil {
		ui.alert("REAPER could not be set up", err.Error(), "OK")
		return
	}
	ui.alert("REAPER is set up", "Start REAPER. The Quick Pad shows its controls as soon as both are there.", "OK")
}

// editControls opens the controls file in the text editor, starting it as a
// copy of the built-in one.
func (ui *menuBar) editControls() {
	file := ui.model.userConfig
	if _, err := os.Stat(file); err != nil {
		err := os.MkdirAll(filepath.Dir(file), 0o755)
		if err == nil {
			err = os.WriteFile(file, profiles.Reaper, 0o644)
		}
		if err != nil {
			ui.alert("The controls file could not be created", err.Error(), "OK")
			return
		}
		ui.alert("Your controls file opens in the text editor",
			"It says what every control of the Quick Pad shows and does, and explains itself. "+
				"Quickpad uses your changes as soon as you save.\n\nTo go back to the original, delete the file:\n"+file, "OK")
	}
	if err := exec.Command("/usr/bin/open", "-t", file).Run(); err != nil {
		ui.alert("The controls file could not be opened", file+"\n\n"+err.Error(), "OK")
	}
}

// showControls opens the overview of what every control does, as the
// controls are now, in the browser.
func (ui *menuBar) showControls() {
	file, err := ui.model.controlsPage()
	if err != nil {
		ui.alert("The controls could not be shown", err.Error(), "OK")
		return
	}
	ui.open(file)
}

func (ui *menuBar) showProblem() {
	if v := ui.model.view(); v.Problem != "" {
		ui.alert(strings.TrimSuffix(v.Problem, "…"), v.Detail, "OK")
	}
}

func (ui *menuBar) toggleLogin() {
	if err := setLoginItem(!loginItemEnabled(), ui.exe); err != nil {
		ui.alert("Start at Login could not be changed", err.Error(), "OK")
	}
	ui.refresh()
}

func (ui *menuBar) open(file string) {
	if err := exec.Command("/usr/bin/open", file).Run(); err != nil {
		ui.alert("Could not open "+file, err.Error(), "OK")
	}
}

func (ui *menuBar) quit() {
	ui.stop() // blanks the panel
	ui.app.Send(sel("terminate:"), objc.ID(0))
}
