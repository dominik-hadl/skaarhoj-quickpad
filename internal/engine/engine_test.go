package engine

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/target"
)

const testConfig = `
panel: 127.0.0.1
targets:
  app:
    type: osc
    send: 127.0.0.1:8000
    listen: ":9000"
    start:
      - send: /hello
global:
  1:
    title: Play
    text: PLAY
    led: {color: green, when: /play}
    press: {send: /play}
  2:
    title: Rewind
    press: {send: /rewind, args: [1]}
    release: {send: /rewind, args: [0]}
  7:
    title: "{page}"
    press: {page: next}
  3:
    title: Undo
    press: {send: /undo}
    hold: {send: /redo}
    release: {send: /released}
  4:
    title: Monitor
    led: {color: green, when: /monitor}
    press: {toggle: /monitor}
pages:
  - name: track
    controls:
      8:
        title_from: /track/name
        text_from: /track/volume/str
        led: {color: amber, when: /track/mute, idle: "off", blink: 2}
        turn: {adjust: /track/volume, step: 0.125}
      9:
        text: FOUR
        press: {send: /any}
        left: {send: /left}
      10:
        text: LEVEL
        meter: {from: /vu, mark: 0.75}
        led: {level: /vu, idle: "off"}
  - name: edit
    controls:
      8:
        title: Tempo
        turn:
          cw: {send: /tempo/rotary, args: [1]}
          ccw: {send: /tempo/rotary, args: [-1]}
      2:
        title: Shift
        press: {page: track}
`

type fakeSurface struct {
	events chan panel.Event
	mu     sync.Mutex
	leds   map[uint32]panel.LED
	texts  map[uint32]panel.Text
}

func (s *fakeSurface) Events() <-chan panel.Event { return s.events }

func (s *fakeSurface) SetLED(id uint32, led panel.LED) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leds[id] = led
}

func (s *fakeSurface) SetText(id uint32, text panel.Text) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.texts[id] = text
}

func (s *fakeSurface) led(id uint32) panel.LED {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.leds[id]
}

func (s *fakeSurface) text(id uint32) panel.Text {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.texts[id]
}

type fakeTarget struct {
	feedback chan target.Message
	sent     chan target.Message
}

func (t *fakeTarget) Run(ctx context.Context) error   { <-ctx.Done(); return nil }
func (t *fakeTarget) Feedback() <-chan target.Message { return t.feedback }
func (t *fakeTarget) Send(m target.Message) error     { t.sent <- m; return nil }
func (t *fakeTarget) report(address string, args ...any) {
	t.feedback <- target.Message{Address: address, Args: args}
}

type harness struct {
	t       *testing.T
	surface *fakeSurface
	app     *fakeTarget
}

func start(t *testing.T) *harness { return startWith(t, time.Hour) }

func startWith(t *testing.T, lateAfter time.Duration) *harness {
	cfg, err := config.Parse([]byte(testConfig))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{
		t:       t,
		surface: &fakeSurface{events: make(chan panel.Event), leds: map[uint32]panel.LED{}, texts: map[uint32]panel.Text{}},
		app:     &fakeTarget{feedback: make(chan target.Message), sent: make(chan target.Message, 64)},
	}
	e := New(cfg, h.surface, map[string]target.Target{"app": h.app}, nil)
	e.HoldAfter = 150 * time.Millisecond
	e.lateAfter = lateAfter
	e.meterEvery = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	h.sent("/hello")
	return h
}

// sent checks the next command the application received.
func (h *harness) sent(address string, args ...any) {
	h.t.Helper()
	select {
	case m := <-h.app.sent:
		if m.Address != address || !reflect.DeepEqual(m.Args, args) {
			h.t.Fatalf("sent %s %v, want %s %v", m.Address, m.Args, address, args)
		}
	case <-time.After(2 * time.Second):
		h.t.Fatalf("nothing sent, want %s %v", address, args)
	}
}

func (h *harness) nothingSent() {
	h.t.Helper()
	select {
	case m := <-h.app.sent:
		h.t.Fatalf("sent %s %v, want nothing", m.Address, m.Args)
	case <-time.After(50 * time.Millisecond):
	}
}

func (h *harness) press(id uint32, edge panel.Edge) {
	h.surface.events <- panel.Event{Kind: panel.Press, Control: id, Edge: edge}
}

func (h *harness) release(id uint32, edge panel.Edge) {
	h.surface.events <- panel.Event{Kind: panel.Release, Control: id, Edge: edge}
}

func (h *harness) turn(id uint32, steps int) {
	h.surface.events <- panel.Event{Kind: panel.Turn, Control: id, Value: steps}
}

// eventually waits for the panel to show what check accepts.
func (h *harness) eventually(what string, check func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			h.t.Fatalf("panel never showed: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPressSendsAndFeedbackLights(t *testing.T) {
	h := start(t)
	h.eventually("idle play button", func() bool {
		return h.surface.led(1) == panel.LED{Brightness: panel.Dim, Color: panel.Green} &&
			h.surface.text(1) == panel.Text{Title: "Play", Label: true, Line1: "PLAY"}
	})

	h.press(1, panel.EdgeBottom)
	h.sent("/play")
	h.eventually("pressed button lit", func() bool { return h.surface.led(1).Brightness == panel.On })
	h.release(1, panel.EdgeBottom)
	h.eventually("released button dim", func() bool { return h.surface.led(1).Brightness == panel.Dim })

	h.app.report("/play", 1.0)
	h.eventually("playing lit", func() bool { return h.surface.led(1).Brightness == panel.On })
	h.app.report("/play", 0.0)
	h.eventually("stopped dim", func() bool { return h.surface.led(1).Brightness == panel.Dim })
	h.nothingSent()
}

func TestReleaseAndEdges(t *testing.T) {
	h := start(t)
	h.press(2, panel.EdgeTop)
	h.sent("/rewind", 1)
	h.release(2, panel.EdgeTop)
	h.sent("/rewind", 0)

	h.press(9, panel.EdgeLeft)
	h.sent("/left")
	h.release(9, panel.EdgeLeft)
	h.press(9, panel.EdgeRight)
	h.sent("/any")
	h.release(9, panel.EdgeRight)
	h.nothingSent()
}

func TestHeldControlIsLetGoWhenThePanelDisconnects(t *testing.T) {
	h := start(t)
	h.press(2, panel.EdgeNone)
	h.sent("/rewind", 1)
	h.surface.events <- panel.Event{Kind: panel.Disconnected}
	h.sent("/rewind", 0)
}

func TestAdjust(t *testing.T) {
	h := start(t)
	h.turn(8, 1)
	h.nothingSent() // the current value is not known yet

	h.app.report("/track/volume", 0.5)
	h.app.report("/track/volume/str", "-6.0dB")
	h.app.report("/track/name", "Vocals")
	h.eventually("volume display", func() bool {
		return h.surface.text(8) == panel.Text{Title: "Vocals", Line1: "-6.0dB"}
	})

	h.turn(8, 2)
	h.sent("/track/volume", 0.75)
	h.turn(8, 1) // adds up before the application has answered
	h.sent("/track/volume", 0.875)
	h.turn(8, 5)
	h.sent("/track/volume", 1.0)
	h.turn(8, 1)
	h.nothingSent() // already at the maximum
	h.turn(8, -20)
	h.sent("/track/volume", 0.0)

	h.app.report("/track/mute", 1.0)
	h.eventually("mute blinking", func() bool {
		return h.surface.led(8) == panel.LED{Brightness: panel.On, Color: panel.Amber, Blink: 2}
	})
	h.app.report("/track/mute", 0.0)
	h.eventually("mute off", func() bool { return h.surface.led(8) == panel.LED{Color: panel.Amber} })
}

func TestStartIsRepeatedForAnApplicationStartedLater(t *testing.T) {
	h := startWith(t, 20*time.Millisecond)
	time.Sleep(60 * time.Millisecond)
	h.app.report("/play", 0.0)
	h.sent("/hello")
	h.app.report("/play", 1.0)
	h.nothingSent()

	// One that answers straight away has seen the start messages.
	h = start(t)
	h.app.report("/play", 0.0)
	h.nothingSent()
}

func TestStateIsReported(t *testing.T) {
	cfg, err := config.Parse([]byte(testConfig))
	if err != nil {
		t.Fatal(err)
	}
	surface := &fakeSurface{events: make(chan panel.Event), leds: map[uint32]panel.LED{}, texts: map[uint32]panel.Text{}}
	app := &fakeTarget{feedback: make(chan target.Message), sent: make(chan target.Message, 64)}
	e := New(cfg, surface, map[string]target.Target{"app": app}, nil)
	states := make(chan State, 16)
	e.OnState = func(s State) { states <- s }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	want := func(s State) {
		t.Helper()
		select {
		case got := <-states:
			if got != s {
				t.Fatalf("state = %+v, want %+v", got, s)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no state, want %+v", s)
		}
	}
	want(State{Page: "track"})
	surface.events <- panel.Event{Kind: panel.Connected}
	want(State{PanelConnected: true, Page: "track"})
	app.report("/play", 1.0)
	want(State{PanelConnected: true, Reporting: true, Page: "track"})
	surface.events <- panel.Event{Kind: panel.Press, Control: 7, Edge: panel.EdgeEncoder}
	want(State{PanelConnected: true, Reporting: true, Page: "edit"})
	surface.events <- panel.Event{Kind: panel.Disconnected}
	want(State{Reporting: true, Page: "edit"})
}

func TestTapAndHold(t *testing.T) {
	h := start(t)

	// A tap: the press action runs when the control is let go.
	h.press(3, panel.EdgeNone)
	h.nothingSent()
	h.release(3, panel.EdgeNone)
	h.sent("/undo")
	h.sent("/released")

	// A hold: the hold action runs while it is still down, and the press
	// action does not run at all.
	h.press(3, panel.EdgeNone)
	h.sent("/redo")
	h.release(3, panel.EdgeNone)
	h.sent("/released")

	// A tap straight after is not taken for the end of the earlier hold.
	h.press(3, panel.EdgeNone)
	h.release(3, panel.EdgeNone)
	h.sent("/undo")
	h.sent("/released")
	time.Sleep(200 * time.Millisecond)
	h.nothingSent()
}

func TestToggle(t *testing.T) {
	h := start(t)
	h.press(4, panel.EdgeNone)
	h.sent("/monitor", 1.0)
	h.release(4, panel.EdgeNone)
	h.press(4, panel.EdgeNone) // before the application has answered
	h.sent("/monitor", 0.0)
	h.release(4, panel.EdgeNone)
	h.eventually("monitor dim", func() bool { return h.surface.led(4).Brightness == panel.Dim })

	h.app.report("/monitor", 1.0)
	h.eventually("monitor lit", func() bool { return h.surface.led(4).Brightness == panel.On })
	h.press(4, panel.EdgeNone)
	h.sent("/monitor", 0.0)
}

func TestPages(t *testing.T) {
	h := start(t)
	h.eventually("first page", func() bool {
		return h.surface.text(9).Line1 == "FOUR" && h.surface.text(7).Title == "track"
	})

	h.press(7, panel.EdgeEncoder)
	h.release(7, panel.EdgeEncoder)
	h.eventually("second page", func() bool {
		return h.surface.text(8).Title == "Tempo" && // replaced
			h.surface.text(9) == panel.Text{} && // not on this page: blank
			h.surface.text(7).Title == "edit" && // names the page
			h.surface.text(2).Title == "Shift" && // overrides the global control
			h.surface.text(1).Title == "Play" // global control stays
	})

	h.turn(8, 2)
	h.sent("/tempo/rotary", 1)
	h.sent("/tempo/rotary", 1)
	h.turn(8, -1)
	h.sent("/tempo/rotary", -1)

	// The release belongs to the press, even though the page changed in
	// between: control 2 is "Shift" here but "Rewind" on the page it leads to.
	h.press(2, panel.EdgeNone)
	h.eventually("back on the first page", func() bool { return h.surface.text(2).Title == "Rewind" })
	h.release(2, panel.EdgeNone)
	h.nothingSent()

	h.press(7, panel.EdgeEncoder)
	h.release(7, panel.EdgeEncoder)
	h.press(7, panel.EdgeEncoder)
	h.release(7, panel.EdgeEncoder)
	h.eventually("wrapped around to the first page", func() bool { return h.surface.text(9).Line1 == "FOUR" })
}

func TestDisplaysSayThatTheyWaitForTheApplication(t *testing.T) {
	h := start(t)
	// Only displays that show reported values say it: the others are right
	// as they are, and their controls work.
	h.eventually("waiting", func() bool {
		return h.surface.text(8) == panel.Text{Label: true, Line1: "Waiting for", Line2: "app"} &&
			h.surface.text(1) == panel.Text{Title: "Play", Label: true, Line1: "PLAY"} &&
			h.surface.text(10) == panel.Text{Label: true, Line1: "LEVEL"}
	})
	h.press(1, panel.EdgeNone)
	h.sent("/play")
	h.release(1, panel.EdgeNone)

	// Anything the application says ends the wait, also what is not shown.
	h.app.report("/something/else", 1.0)
	h.eventually("values, though still empty", func() bool {
		return h.surface.text(8) == panel.Text{} &&
			h.surface.text(10) == panel.Text{Label: true, Line1: "LEVEL", Meter: panel.Meter{Show: true, Mark: 24}}
	})

	// A fixed title stays while waiting.
	h = start(t)
	h.press(7, panel.EdgeEncoder)
	h.release(7, panel.EdgeEncoder)
	h.eventually("second page", func() bool { return h.surface.text(8).Title == "Tempo" })
	if got := h.surface.text(8); got != (panel.Text{Title: "Tempo", Label: true}) {
		t.Errorf("a display without reported values = %+v", got)
	}
}

func TestMeterAndLevelLED(t *testing.T) {
	h := start(t)
	for _, tc := range []struct {
		level float64
		meter int
		led   panel.LED
	}{
		{0.5, 16, panel.LED{Brightness: panel.On, Color: panel.Green}},
		{0.8, 26, panel.LED{Brightness: panel.On, Color: panel.Yellow}},
		{0.95, 30, panel.LED{Brightness: panel.On, Color: panel.Red}},
		{1.5, 32, panel.LED{Brightness: panel.On, Color: panel.Red}}, // more than full
		{0.0, 0, panel.LED{Color: panel.Green}},
	} {
		h.app.report("/vu", tc.level)
		want := panel.Text{Label: true, Line1: "LEVEL", Meter: panel.Meter{Show: true, Level: tc.meter, Mark: 24}}
		h.eventually("the level", func() bool { return h.surface.text(10) == want && h.surface.led(10) == tc.led })
	}
}

// A level changes far more often than the panel can show. It gets the
// highest of each interval, at the end of the interval and not before.
func TestLevelsAreShownOncePerInterval(t *testing.T) {
	cfg, err := config.Parse([]byte(testConfig))
	if err != nil {
		t.Fatal(err)
	}
	surface := &fakeSurface{leds: map[uint32]panel.LED{}, texts: map[uint32]panel.Text{}}
	e := New(cfg, surface, nil, nil)
	report := func(v float64) {
		e.handleFeedback(feedback{"app", target.Message{Address: "/vu", Args: []any{v}}})
	}
	shown := func() int {
		e.render()
		return surface.text(10).Meter.Level
	}

	report(0.9)
	report(0.1)
	e.render()
	report(0.2)
	if e.dirty {
		t.Error("a level asked for the panel to be updated right away")
	}
	if got := shown(); got != 0 {
		t.Errorf("level before the interval is over = %d, want 0", got)
	}
	for i, want := range []int{29, 6} { // the peak, then what it fell to
		if !e.stepLevels() {
			t.Errorf("interval %d: no change", i)
		}
		if got := shown(); got != want {
			t.Errorf("interval %d: level = %d, want %d", i, got, want)
		}
	}
	report(0.2)
	if e.stepLevels() {
		t.Error("a level that stays where it is changed something")
	}
}
