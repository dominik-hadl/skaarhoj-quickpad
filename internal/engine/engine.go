// Package engine connects a panel to applications according to a
// configuration: panel events become commands, and the values applications
// report become LED and display feedback.
package engine

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/target"
)

const (
	// Values that applications report can change many times a second (a
	// running time display, for instance). The panel is updated at most
	// this often for them; panel input is always answered at once.
	renderInterval = 100 * time.Millisecond
	// How long a control must be kept down for its hold action.
	defaultHoldAfter = 500 * time.Millisecond
	defaultStep      = 0.02
	// An application that first reports later than this after the start was
	// started after us, and has missed the start messages.
	defaultLateAfter = 3 * time.Second
	// A level, such as that of a meter, changes all the time while there is
	// sound: REAPER reports one 15 times a second. The panel is slow, so it
	// only gets the highest level of each such interval, which also keeps a
	// short peak visible.
	defaultMeterEvery = 250 * time.Millisecond
)

// What a display says in place of the values of an application that has
// not reported anything yet, above the name of the application.
const waitingFor = "Waiting for"

// Surface is the part of a panel the engine uses.
type Surface interface {
	Events() <-chan panel.Event
	SetLED(id uint32, led panel.LED)
	SetText(id uint32, text panel.Text)
}

// Engine runs one configuration.
type Engine struct {
	// HoldAfter is how long a control must be kept down for its hold
	// action. Set it before Run.
	HoldAfter time.Duration
	// OnState, if set, is called from Run whenever the state changes, and
	// once at the start. Set it before Run.
	OnState func(State)

	state          State
	panelConnected bool
	lateAfter      time.Duration
	meterEvery     time.Duration
	started        time.Time
	cfg            *config.Config
	surface        Surface
	targets        map[string]target.Target
	log            *slog.Logger

	page    int
	ids     []uint32            // every control the configuration mentions
	watched map[valueKey]bool   // values the configuration shows or changes
	values  map[valueKey]any    // their last reported value: float64 or string
	levels  map[valueKey]*level // those of them that are shown as a level
	pressed map[uint32]int      // number of edges held down, per control
	held    map[heldKey]*hold   // what is being held down
	holds   chan holdDue
	holdSeq int
	dirty   bool
	heard   map[string]bool // targets that have reported something
}

// State is what the engine knows about the panel and the applications.
type State struct {
	// PanelConnected says whether the panel is there.
	PanelConnected bool
	// Reporting says whether every application has reported something.
	Reporting bool
	// Page is the name of the page the panel shows.
	Page string
}

type valueKey struct{ target, address string }

type heldKey struct {
	id   uint32
	edge panel.Edge
}

// hold is a control that is down. What it does is decided at the press, so
// that the release still belongs to its press after a page switch.
type hold struct {
	target  string
	tap     *config.Action // still to run if let go before the hold action
	long    *config.Action // still to run if kept down
	release *config.Action
	seq     int
}

type holdDue struct {
	key heldKey
	seq int
}

// level is a value that is shown as a level: by a meter, or by an LED.
type level struct {
	now   float64 // as last reported
	peak  float64 // the highest since the panel was last given one
	shown float64 // what the panel shows
}

type feedback struct {
	target string
	msg    target.Message
}

// New returns an engine. targets must hold a target for every name in the
// configuration.
func New(cfg *config.Config, surface Surface, targets map[string]target.Target, logger *slog.Logger) *Engine {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	e := &Engine{
		HoldAfter:  defaultHoldAfter,
		lateAfter:  defaultLateAfter,
		meterEvery: defaultMeterEvery,
		cfg:        cfg,
		surface:    surface,
		targets:    targets,
		log:        logger,
		watched:    map[valueKey]bool{},
		values:     map[valueKey]any{},
		levels:     map[valueKey]*level{},
		pressed:    map[uint32]int{},
		held:       map[heldKey]*hold{},
		holds:      make(chan holdDue, 16),
		heard:      map[string]bool{},
	}
	seen := map[uint32]bool{}
	note := func(controls map[uint32]config.Control) {
		for id, ctl := range controls {
			if !seen[id] {
				seen[id] = true
				e.ids = append(e.ids, id)
			}
			addresses := ctl.Reported()
			if ctl.Turn != nil {
				addresses = append(addresses, ctl.Turn.Adjust)
			}
			for _, a := range ctl.Actions() {
				addresses = append(addresses, a.Toggle)
			}
			for _, address := range addresses {
				if address != "" {
					e.watched[valueKey{cfg.TargetOf(ctl), address}] = true
				}
			}
			for _, address := range ctl.Levels() {
				e.levels[valueKey{cfg.TargetOf(ctl), address}] = &level{}
			}
		}
	}
	note(cfg.Global)
	for _, p := range cfg.Pages {
		note(p.Controls)
	}
	sort.Slice(e.ids, func(i, j int) bool { return e.ids[i] < e.ids[j] })
	return e
}

// Run handles panel events and application feedback until ctx is cancelled,
// then blanks the controls it used.
func (e *Engine) Run(ctx context.Context) {
	fromTargets := make(chan feedback, 256)
	for name, t := range e.targets {
		go func() {
			for {
				select {
				case m := <-t.Feedback():
					select {
					case fromTargets <- feedback{name, m}:
					case <-ctx.Done():
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	render := time.NewTicker(renderInterval)
	defer render.Stop()
	meter := time.NewTicker(e.meterEvery)
	defer meter.Stop()

	e.started = time.Now()
	for name := range e.cfg.Targets {
		e.sendStart(name)
	}
	e.render()
	e.notify(true)
	for {
		e.notify(false)
		select {
		case <-ctx.Done():
			for _, id := range e.ids {
				e.surface.SetLED(id, panel.LED{})
				e.surface.SetText(id, panel.Text{})
			}
			return
		case ev := <-e.surface.Events():
			e.handleEvent(ev)
			e.render()
		case due := <-e.holds:
			if h := e.held[due.key]; h != nil && h.seq == due.seq && h.long != nil {
				action := h.long
				h.long, h.tap = nil, nil
				e.run(h.target, action)
				e.render()
			}
		case f := <-fromTargets:
			e.handleFeedback(f)
		case <-render.C:
			if e.dirty {
				e.render()
			}
		case <-meter.C:
			if e.stepLevels() {
				e.render()
			}
		}
	}
}

// notify tells OnState about a changed state, or about any state if first.
func (e *Engine) notify(first bool) {
	state := State{
		PanelConnected: e.panelConnected,
		Reporting:      len(e.heard) == len(e.targets),
		Page:           e.cfg.Pages[e.page].Name,
	}
	if first || state != e.state {
		e.state = state
		if e.OnState != nil {
			e.OnState(state)
		}
	}
}

func (e *Engine) sendStart(targetName string) {
	for _, m := range e.cfg.Targets[targetName].Start {
		e.send(targetName, m.Send, m.Args)
	}
}

func (e *Engine) send(targetName, address string, args []any) {
	t, ok := e.targets[targetName]
	if !ok {
		return
	}
	e.log.Debug("send", "target", targetName, "address", address, "args", args)
	if err := t.Send(target.Message{Address: address, Args: args}); err != nil {
		e.log.Warn("cannot send", "target", targetName, "address", address, "err", err)
	}
}

// control returns what a control does on the current page.
func (e *Engine) control(id uint32) (config.Control, bool) {
	if ctl, ok := e.cfg.Pages[e.page].Controls[id]; ok {
		return ctl, true
	}
	ctl, ok := e.cfg.Global[id]
	return ctl, ok
}

func (e *Engine) handleEvent(ev panel.Event) {
	e.log.Debug("panel", "event", ev.String())
	switch ev.Kind {
	case panel.Connected:
		e.log.Info("panel connected")
		e.panelConnected = true
	case panel.Disconnected:
		e.log.Warn("panel disconnected")
		e.panelConnected = false
		// Releases are lost with the connection, so let go of everything
		// that was held: a rewind must not keep running.
		held := e.held
		e.pressed, e.held = map[uint32]int{}, map[heldKey]*hold{}
		for _, h := range held {
			e.run(h.target, h.release)
		}

	case panel.Press:
		e.pressed[ev.Control]++
		ctl, ok := e.control(ev.Control)
		if !ok {
			return
		}
		action := ctl.Press
		switch ev.Edge {
		case panel.EdgeTop:
			action = orElse(ctl.Top, action)
		case panel.EdgeLeft:
			action = orElse(ctl.Left, action)
		case panel.EdgeBottom:
			action = orElse(ctl.Bottom, action)
		case panel.EdgeRight:
			action = orElse(ctl.Right, action)
		}
		key := heldKey{ev.Control, ev.Edge}
		h := &hold{target: e.cfg.TargetOf(ctl), release: ctl.Release}
		e.held[key] = h
		if ctl.Hold == nil {
			e.run(h.target, action)
			return
		}
		// Which of the two it is to be is only known later.
		e.holdSeq++
		h.tap, h.long, h.seq = action, ctl.Hold, e.holdSeq
		due := holdDue{key, h.seq}
		time.AfterFunc(e.HoldAfter, func() {
			select {
			case e.holds <- due:
			default: // the engine has stopped reading
			}
		})

	case panel.Release:
		if e.pressed[ev.Control] > 0 {
			e.pressed[ev.Control]--
		}
		key := heldKey{ev.Control, ev.Edge}
		if h, ok := e.held[key]; ok {
			delete(e.held, key)
			e.run(h.target, h.tap)
			e.run(h.target, h.release)
		}

	case panel.Turn:
		ctl, ok := e.control(ev.Control)
		if !ok || ctl.Turn == nil || ev.Value == 0 {
			return
		}
		e.turn(e.cfg.TargetOf(ctl), ctl.Turn, ev.Value)
	}
}

func orElse(a, b *config.Action) *config.Action {
	if a != nil {
		return a
	}
	return b
}

func (e *Engine) run(targetName string, a *config.Action) {
	switch {
	case a == nil:
	case a.Send != "":
		e.send(targetName, a.Send, a.Args)
	case a.Toggle != "":
		key := valueKey{targetName, a.Toggle}
		next := 1.0
		if isOn(e.values[key]) {
			next = 0.0
		}
		// Remember it right away, so that a second press flips it back even
		// if the application has not answered yet.
		e.values[key] = next
		e.send(targetName, a.Toggle, []any{next})
	case a.Page != "":
		n := len(e.cfg.Pages)
		switch a.Page {
		case "next":
			e.page = (e.page + 1) % n
		case "previous":
			e.page = (e.page + n - 1) % n
		default:
			if i := e.cfg.PageIndex(a.Page); i >= 0 {
				e.page = i
			}
		}
		e.log.Info("page", "name", e.cfg.Pages[e.page].Name)
	}
}

func (e *Engine) turn(targetName string, t *config.Turn, steps int) {
	if t.Adjust == "" {
		action := t.CW
		if steps < 0 {
			action, steps = t.CCW, -steps
		}
		for range steps {
			e.run(targetName, action)
		}
		return
	}
	key := valueKey{targetName, t.Adjust}
	current, ok := e.values[key].(float64)
	if !ok {
		// Without the current value the first step could make it jump.
		e.log.Warn("cannot adjust: the application has not reported the value yet", "address", t.Adjust)
		return
	}
	step, max := t.Step, 1.0
	if step == 0 {
		step = defaultStep
	}
	if t.Max != nil {
		max = *t.Max
	}
	next := math.Min(math.Max(current+float64(steps)*step, t.Min), max)
	if next == current {
		return
	}
	// Remember it right away, so that fast turning adds up before the
	// application has answered.
	e.values[key] = next
	e.send(targetName, t.Adjust, []any{next})
}

func (e *Engine) handleFeedback(f feedback) {
	if !e.heard[f.target] {
		e.heard[f.target] = true
		e.dirty = true // the displays no longer say that they wait for it
		e.log.Info("application is reporting", "target", f.target)
		if time.Since(e.started) > e.lateAfter {
			e.sendStart(f.target)
		}
	}
	e.log.Debug("feedback", "target", f.target, "address", f.msg.Address, "args", f.msg.Args)
	key := valueKey{f.target, f.msg.Address}
	if !e.watched[key] {
		return
	}
	var value any = 1.0 // a message without arguments is a plain "on"
	if len(f.msg.Args) > 0 {
		value = f.msg.Args[0]
	}
	if l := e.levels[key]; l != nil {
		// Not shown before its time: see stepLevels.
		v, _ := value.(float64)
		l.now = math.Min(math.Max(v, 0), 1)
		l.peak = math.Max(l.peak, l.now)
		e.values[key] = value
		return
	}
	if e.values[key] != value {
		e.values[key] = value
		e.dirty = true
	}
}

// stepLevels moves every level on to the highest that was reported since
// the last time, and says whether that changed any.
func (e *Engine) stepLevels() bool {
	changed := false
	for _, l := range e.levels {
		if l.shown != l.peak {
			l.shown, changed = l.peak, true
		}
		l.peak = l.now
	}
	return changed
}

// render shows the current state on every control the configuration uses.
// The panel leaves out what has not changed.
func (e *Engine) render() {
	e.dirty = false
	for _, id := range e.ids {
		ctl, ok := e.control(id)
		if !ok {
			e.surface.SetLED(id, panel.LED{})
			e.surface.SetText(id, panel.Text{})
			continue
		}
		name := e.cfg.TargetOf(ctl)
		e.surface.SetLED(id, e.led(name, ctl.LED, e.pressed[id] > 0))
		if !e.heard[name] && (ctl.TitleFrom != "" || ctl.TextFrom != "" || ctl.Text2From != "") {
			// Its values are not known, and would not be for as long as the
			// application is not there. Say so, instead of showing nothing.
			e.surface.SetText(id, panel.Text{
				Title: e.text(name, ctl.Title, ""),
				Label: true,
				Line1: waitingFor,
				Line2: e.cfg.TargetName(name),
			})
			continue
		}
		e.surface.SetText(id, panel.Text{
			Title: e.text(name, ctl.Title, ctl.TitleFrom),
			// A solid title bar marks a value that is being shown, a thin
			// line a label for what the control does.
			Label: ctl.TextFrom == "" && ctl.Text2From == "",
			Line1: e.text(name, ctl.Text, ctl.TextFrom),
			Line2: e.text(name, ctl.Text2, ctl.Text2From),
			Meter: e.meter(name, ctl.Meter),
		})
	}
}

func (e *Engine) meter(targetName string, m *config.Meter) panel.Meter {
	if m == nil || !e.heard[targetName] {
		return panel.Meter{}
	}
	steps := func(v float64) int { return int(math.Round(v * panel.MeterFull)) }
	return panel.Meter{
		Show:  true,
		Level: steps(e.levels[valueKey{targetName, m.From}].shown),
		Mark:  steps(m.Mark),
	}
}

func (e *Engine) led(targetName string, led *config.LED, pressed bool) panel.LED {
	if led == nil {
		if pressed {
			return panel.LED{Brightness: panel.On, Color: panel.White}
		}
		return panel.LED{}
	}
	out := panel.LED{Color: config.Colors[led.Color]}
	lit := led.When != "" && isOn(e.values[valueKey{targetName, led.When}])
	if led.Level != "" {
		// Green, yellow and red as on a meter. Without a level it is as any
		// other LED that is not lit, in green.
		v := e.levels[valueKey{targetName, led.Level}].shown
		yellow, red := led.Thresholds()
		lit, out.Color = v > 0, panel.Green
		switch {
		case v >= red:
			out.Color = panel.Red
		case v >= yellow:
			out.Color = panel.Yellow
		}
	}
	switch {
	case lit:
		out.Brightness, out.Blink = panel.On, led.Blink
	case pressed:
		out.Brightness = panel.On
	case led.Idle == "off":
		out.Brightness = panel.Off
	case led.Idle == "on":
		out.Brightness = panel.On
	default:
		out.Brightness = panel.Dim
	}
	return out
}

// text returns a display text: the fixed one, in which "{page}" stands for
// the name of the current page, or the value reported under from.
func (e *Engine) text(targetName, fixed, from string) string {
	if from == "" {
		return strings.ReplaceAll(fixed, "{page}", e.cfg.Pages[e.page].Name)
	}
	switch v := e.values[valueKey{targetName, from}].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'g', 4, 64)
	}
	return ""
}

func isOn(value any) bool {
	switch v := value.(type) {
	case float64:
		return v != 0
	case string:
		return v != "" && v != "0"
	}
	return false
}
