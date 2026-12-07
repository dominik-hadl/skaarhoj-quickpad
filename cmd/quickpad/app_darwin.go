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
	"strings"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/reaper"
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

	panelItem, reaperItem, pageItem, problemItem, loginItem objc.ID

	offeredSetup bool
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
	cls, err := objc.RegisterClass("QuickpadController", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		action("refresh:", ui.refresh),
		action("setUpReaper:", func() { ui.setUpReaper(true) }),
		action("editControls:", ui.editControls),
		action("showProblem:", ui.showProblem),
		action("toggleLogin:", ui.toggleLogin),
		action("showLog:", func() { ui.open(ui.logTo) }),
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
	add := func(title, action string) objc.ID {
		var act objc.SEL
		if action != "" {
			act = sel(action)
		}
		item := class("NSMenuItem").Send(sel("alloc")).Send(sel("initWithTitle:action:keyEquivalent:"), nsString(title), act, nsString(""))
		if action != "" {
			item.Send(sel("setTarget:"), ui.controller)
		}
		menu.Send(sel("addItem:"), item)
		return item
	}
	separator := func() { menu.Send(sel("addItem:"), class("NSMenuItem").Send(sel("separatorItem"))) }

	// Lines without an action only show something: macOS greys them.
	ui.panelItem = add("Panel", "")
	ui.reaperItem = add("REAPER", "")
	ui.pageItem = add("Page", "")
	ui.problemItem = add("Problem", "showProblem:")
	separator()
	add("Set Up REAPER…", "setUpReaper:")
	add("Edit Controls…", "editControls:")
	separator()
	ui.loginItem = add("Start at Login", "toggleLogin:")
	add("Show Log", "showLog:")
	separator()
	add(appName+" "+version, "")
	add("Quit "+appName, "quit:")
	item.Send(sel("setMenu:"), menu)
	return nil
}

// refresh shows the current state. It runs on the main thread.
func (ui *menuBar) refresh() {
	v := ui.model.view()
	show := func(item objc.ID, title string) {
		item.Send(sel("setHidden:"), title == "")
		if title != "" {
			item.Send(sel("setTitle:"), nsString(title))
		}
	}
	show(ui.panelItem, v.Panel)
	show(ui.reaperItem, v.Reaper)
	show(ui.pageItem, v.Page)
	show(ui.problemItem, v.Problem)
	state := 0
	if loginItemEnabled() {
		state = 1
	}
	ui.loginItem.Send(sel("setState:"), state)

	// The icon is dimmed until the panel is there.
	if ui.hasIcon {
		ui.button.Send(sel("setAppearsDisabled:"), !v.Connected)
	} else if v.Connected {
		ui.button.Send(sel("setTitle:"), nsString("QP"))
	} else {
		ui.button.Send(sel("setTitle:"), nsString("QP…"))
	}

	if v.NeedSetup && !ui.offeredSetup {
		ui.offeredSetup = true
		ui.setUpReaper(false)
	}
}

// alert shows a message and returns the number of the button that was
// chosen, counting from 0.
func (ui *menuBar) alert(message, detail string, buttons ...string) int {
	ui.app.Send(sel("activateIgnoringOtherApps:"), true)
	alert := class("NSAlert").Send(sel("new"))
	defer alert.Send(sel("release"))
	alert.Send(sel("setMessageText:"), nsString(message))
	alert.Send(sel("setInformativeText:"), nsString(detail))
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
		if ui.alert("Set up REAPER for the Quick Pad?",
			"This adds the Quick Pad to REAPER's control surfaces (Preferences > Control/OSC/web). "+
				"A copy of REAPER's settings as they are now is kept.", "Set Up", "Not Now") != 0 {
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
