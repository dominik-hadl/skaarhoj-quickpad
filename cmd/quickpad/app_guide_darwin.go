//go:build darwin

package main

import (
	"os/exec"
	"structs"

	"github.com/ebitengine/purego/objc"
)

// The "Getting Started" window: a list of what has to be in place for the
// panel to work, which ticks itself off. It opens by itself the first time
// the app runs, and from the menu after that.

// The geometry types of AppKit.
type nsPoint struct {
	_    structs.HostLayout
	X, Y float64
}

type nsSize struct {
	_             structs.HostLayout
	Width, Height float64
}

type nsRect struct {
	_      structs.HostLayout
	Origin nsPoint
	Size   nsSize
}

type nsEdgeInsets struct {
	_                        structs.HostLayout
	Top, Left, Bottom, Right float64
}

const (
	guideWidth = 470.0
	guideInset = 26.0
	guideSteps = 3 // the most steps there can be
)

type guideRow struct {
	title, detail, button objc.ID
	action                string
}

type guide struct {
	window, stack objc.ID
	rows          [guideSteps]guideRow
	login         objc.ID
}

// showGuide opens the window, creating it the first time.
func (ui *menuBar) showGuide() {
	if ui.guide == nil {
		ui.guide = ui.buildGuide()
	}
	ui.refreshGuide()
	ui.app.Send(sel("activateIgnoringOtherApps:"), true)
	ui.guide.window.Send(sel("center"))
	ui.guide.window.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
}

func (ui *menuBar) closeGuide() {
	if ui.guide != nil {
		ui.guide.window.Send(sel("close"))
	}
}

func (ui *menuBar) buildGuide() *guide {
	const (
		titled, closable = 1, 2 // NSWindowStyleMask
		buffered         = 2    // NSBackingStoreBuffered
		vertical         = 1    // NSUserInterfaceLayoutOrientationVertical
		leading          = 5    // NSLayoutAttributeLeading
	)
	g := &guide{}
	g.window = class("NSWindow").Send(sel("alloc")).Send(sel("initWithContentRect:styleMask:backing:defer:"),
		nsRect{Size: nsSize{Width: guideWidth, Height: 420}}, titled|closable, buffered, false)
	g.window.Send(sel("setReleasedWhenClosed:"), false) // it is opened again from the menu
	g.window.Send(sel("setTitle:"), nsString("Getting Started"))

	// Everything is stacked top to bottom, and the window takes the height
	// that needs.
	g.stack = class("NSStackView").Send(sel("new"))
	g.stack.Send(sel("setOrientation:"), vertical)
	g.stack.Send(sel("setAlignment:"), leading)
	g.stack.Send(sel("setDistribution:"), 0) // NSStackViewDistributionFill: one below the other
	g.stack.Send(sel("setSpacing:"), 4.0)
	g.stack.Send(sel("setEdgeInsets:"), nsEdgeInsets{Top: 22, Left: guideInset, Bottom: 22, Right: guideInset})
	g.stack.Send(sel("widthAnchor")).Send(sel("constraintEqualToConstant:"), guideWidth).Send(sel("setActive:"), true)

	add := func(view objc.ID, gapAfter float64) objc.ID {
		g.stack.Send(sel("addArrangedSubview:"), view)
		g.stack.Send(sel("setCustomSpacing:afterView:"), gapAfter, view)
		return view
	}
	label := func(text string, size float64, bold, secondary bool, gapAfter float64) objc.ID {
		l := class("NSTextField").Send(sel("wrappingLabelWithString:"), nsString(text))
		font := sel("systemFontOfSize:")
		if bold {
			font = sel("boldSystemFontOfSize:")
		}
		l.Send(sel("setFont:"), class("NSFont").Send(font, size))
		if secondary {
			l.Send(sel("setTextColor:"), class("NSColor").Send(sel("secondaryLabelColor")))
		}
		l.Send(sel("setSelectable:"), false)
		l.Send(sel("setPreferredMaxLayoutWidth:"), guideWidth-2*guideInset)
		return add(l, gapAfter)
	}
	button := func(title, action string, gapAfter float64) objc.ID {
		b := class("NSButton").Send(sel("buttonWithTitle:target:action:"), nsString(title), ui.controller, sel(action))
		return add(b, gapAfter)
	}

	label("Welcome to Quickpad", 20, true, false, 8)
	label("Quickpad lets your SKAARHOJ Quick Pad control REAPER. It has no window of its own: "+
		"it lives in the menu bar at the top right of the screen, behind the small grid icon. "+
		"This list ticks itself off as things fall into place.", 13, false, false, 18)
	for i := range g.rows {
		g.rows[i].title = label("", 13, true, false, 3)
		g.rows[i].detail = label("", 12, false, true, 6)
		g.rows[i].button = button("", []string{"stepAction0:", "stepAction1:", "stepAction2:"}[i], 16)
	}
	g.login = add(class("NSButton").Send(sel("checkboxWithTitle:target:action:"),
		nsString("Start Quickpad when I log in"), ui.controller, sel("toggleLogin:")), 6)
	label("Every display on the Quick Pad says what its control does. To change that, or to see this "+
		"list again, click the icon in the menu bar.", 12, false, true, 16)
	done := button("Done", "closeGuide:", 0)
	done.Send(sel("setKeyEquivalent:"), nsString("\r")) // Return presses it

	g.window.Send(sel("setContentView:"), g.stack)
	return g
}

// refreshGuide shows the current state of the steps, if the window exists.
func (ui *menuBar) refreshGuide() {
	g := ui.guide
	if g == nil {
		return
	}
	steps := ui.model.steps()
	for i := range g.rows {
		row := &g.rows[i]
		shown := i < len(steps)
		row.title.Send(sel("setHidden:"), !shown)
		row.detail.Send(sel("setHidden:"), !shown || steps[i].Detail == "")
		row.button.Send(sel("setHidden:"), !shown || steps[i].Action == "")
		row.action = ""
		if !shown {
			continue
		}
		step := steps[i]
		mark := "○  "
		switch {
		case step.Done:
			mark = "✓  "
		case step.Warn:
			mark = "⚠  "
		}
		row.title.Send(sel("setStringValue:"), nsString(mark+step.Title))
		row.detail.Send(sel("setStringValue:"), nsString(step.Detail))
		if step.Action != "" {
			row.action = step.Action
			row.button.Send(sel("setTitle:"), nsString(step.Button))
		}
	}
	state := 0
	if loginItemEnabled() {
		state = 1
	}
	g.login.Send(sel("setState:"), state)

	// Texts of another length need another height.
	g.stack.Send(sel("layoutSubtreeIfNeeded"))
	if size := objc.Send[nsSize](g.stack, sel("fittingSize")); size.Height > 0 {
		g.window.Send(sel("setContentSize:"), nsSize{Width: guideWidth, Height: size.Height})
	}
}

// stepAction is the button of a step.
func (ui *menuBar) stepAction(i int) {
	if ui.guide == nil {
		return
	}
	switch ui.guide.rows[i].action {
	case "setup":
		ui.setUpReaper(true)
	case "bluepill":
		ui.bluePillOverUSB()
	case "network":
		// The Local Network list of System Settings.
		exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_LocalNetwork").Run()
	}
}
