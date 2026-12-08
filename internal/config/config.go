// Package config reads the file that says which panel to use, which
// applications to control and what each control on the panel does.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
)

// Config is a whole configuration file.
type Config struct {
	// Panel is the address of the Raw Panel, "host" or "host:port". Leave it
	// out, or say "auto", to have the panel found on the local network.
	Panel string `yaml:"panel"`
	// Targets are the applications to control, by a name of your choice.
	Targets map[string]Target `yaml:"targets"`
	// DefaultTarget is the target of controls that do not name one. It may
	// be left out when there is only one target.
	DefaultTarget string `yaml:"default_target"`
	// Global holds controls that work the same on every page. A page can
	// still override them.
	Global map[uint32]Control `yaml:"global"`
	// Pages are sets of controls to switch between. The first is shown at
	// start.
	Pages []Page `yaml:"pages"`
	// Layout says where the controls sit on the panel: one list of control
	// numbers per row, from the top. Only the overview of the controls
	// ("quickpad controls") uses it, to draw them as they sit on the panel.
	Layout [][]uint32 `yaml:"layout"`
}

// Target is one application.
type Target struct {
	// Name is what to call the application on the panel, which says that it
	// is waiting for it until it reports. Without it, the name of the target
	// is used ("REAPER" for app: reaper).
	Name string `yaml:"name"`
	// Type is the kind of connection. Only "osc" exists so far.
	Type string `yaml:"type"`
	// App names the application, when it is one that "quickpad setup" can
	// prepare. Only "reaper" exists so far.
	App string `yaml:"app"`
	// Send is where the application listens, "host:port".
	Send string `yaml:"send"`
	// Listen is where the application sends its feedback, ":port".
	Listen string `yaml:"listen"`
	// Start is sent once at start, for example to ask the application to
	// report its current state.
	Start []Message `yaml:"start"`
}

// Message is a command for an application.
type Message struct {
	Send string `yaml:"send"`
	Args []any  `yaml:"args"`
}

// Page is a named set of controls.
type Page struct {
	Name     string             `yaml:"name"`
	Controls map[uint32]Control `yaml:"controls"`
}

// Control says what one control of the panel shows and does.
type Control struct {
	// Target is the application this control talks to.
	Target string `yaml:"target"`
	// Help says in a few words what the display of the control shows, for
	// the overview of the controls ("quickpad controls"). The actions, the
	// LED and the meter each have a help of their own.
	Help string `yaml:"help"`

	// Title, Text and Text2 are fixed display texts. The _from variants
	// show a value the application reports under that address instead.
	Title     string `yaml:"title"`
	TitleFrom string `yaml:"title_from"`
	Text      string `yaml:"text"`
	TextFrom  string `yaml:"text_from"`
	Text2     string `yaml:"text2"`
	Text2From string `yaml:"text2_from"`

	// Meter draws a level as a bar along the bottom of the display.
	Meter *Meter `yaml:"meter"`

	LED *LED `yaml:"led"`

	// Press runs when the control is pressed anywhere, Release when it is
	// let go. Top, Left, Bottom and Right run instead of Press when that
	// edge of a four-way button is pressed.
	//
	// Hold runs when the control is kept down for half a second. A control
	// with a Hold runs its Press when it is let go before that, not when it
	// goes down.
	Press   *Action `yaml:"press"`
	Release *Action `yaml:"release"`
	Hold    *Action `yaml:"hold"`
	Top     *Action `yaml:"top"`
	Left    *Action `yaml:"left"`
	Bottom  *Action `yaml:"bottom"`
	Right   *Action `yaml:"right"`

	// Turn says what turning an encoder does.
	Turn *Turn `yaml:"turn"`
}

// LED says how a control is lit.
type LED struct {
	// Color is one of the names in Colors.
	Color string `yaml:"color"`
	// When is the address of a value reported by the application. The LED
	// is fully lit while that value is on (not zero, not empty).
	When string `yaml:"when"`
	// Idle is how the LED looks otherwise: "dim" (the default), "off" or
	// "on".
	Idle string `yaml:"idle"`
	// Blink makes the lit LED blink: 1 is fastest, 8 slowest.
	Blink uint8 `yaml:"blink"`

	// Level is the address of a level from 0 to 1 that the application
	// reports, such as that of a meter. It takes the place of Color and
	// When: the LED is lit green while there is a level, yellow from the
	// level Yellow on (default 0.75) and red from the level Red on (default
	// 0.9).
	Level  string  `yaml:"level"`
	Yellow float64 `yaml:"yellow"`
	Red    float64 `yaml:"red"`

	// Help says when the LED is lit ("recording"), or which level it shows,
	// for the overview of the controls.
	Help string `yaml:"help"`
}

// Defaults of an LED that shows a level.
const (
	DefaultYellow = 0.75
	DefaultRed    = 0.9
)

// Thresholds returns the levels from which an LED that shows a level is
// yellow and red.
func (l *LED) Thresholds() (yellow, red float64) {
	yellow, red = l.Yellow, l.Red
	if yellow == 0 {
		yellow = DefaultYellow
	}
	if red == 0 {
		red = DefaultRed
	}
	return yellow, red
}

// Meter is a level shown as a bar on a display.
type Meter struct {
	// From is the address of a level from 0 to 1 that the application
	// reports.
	From string `yaml:"from"`
	// Mark puts a marker on the bar at this level, for example where the
	// level becomes too high. Without it there is none.
	Mark float64 `yaml:"mark"`
	// Help says what the bar shows, for the overview of the controls.
	Help string `yaml:"help"`
}

// Action is what a press, hold or release does: send a command, flip a
// value, or switch to another page.
type Action struct {
	// Send is the address of a command, sent with Args.
	Send string `yaml:"send"`
	Args []any  `yaml:"args"`
	// Toggle is the address of an on/off value the application reports. It
	// is sent 1 when the value is off and 0 when it is on.
	Toggle string `yaml:"toggle"`
	// Page is the name of the page to switch to, or "next" or "previous".
	Page string `yaml:"page"`
	// Help says in a few words what the action does ("previous marker"),
	// for the overview of the controls.
	Help string `yaml:"help"`
}

// Turn is what turning an encoder does: either adjust a value the
// application reports, or run an action per step.
type Turn struct {
	// Adjust is the address of a value to change. The application must
	// report it under the same address so that the current value is known.
	Adjust string `yaml:"adjust"`
	// Step is how much one step changes the value (default 0.02), and Min
	// and Max its limits (default 0 and 1).
	Step float64  `yaml:"step"`
	Min  float64  `yaml:"min"`
	Max  *float64 `yaml:"max"`

	// CW and CCW run once per step clockwise and counter-clockwise.
	CW  *Action `yaml:"cw"`
	CCW *Action `yaml:"ccw"`

	// Help says in a few words what turning does ("volume of the track"),
	// for the overview of the controls.
	Help string `yaml:"help"`
}

// Colors are the LED colour names a configuration may use.
var Colors = map[string]panel.Color{
	"white":  panel.White,
	"red":    panel.Red,
	"amber":  panel.Amber,
	"yellow": panel.Yellow,
	"green":  panel.Green,
	"cyan":   panel.Cyan,
	"blue":   panel.Blue,
	"purple": panel.Purple,
	"pink":   panel.Pink,
}

// Load reads and checks a configuration file.
func Load(file string) (*Config, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return cfg, nil
}

// Parse reads and checks a configuration.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true) // a misspelt key is an error, not silently ignored
	if err := dec.Decode(&cfg); err != nil {
		return nil, err
	}
	if err := cfg.check(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Actions returns every action a control can run.
func (ctl Control) Actions() []*Action {
	all := []*Action{ctl.Press, ctl.Release, ctl.Hold, ctl.Top, ctl.Left, ctl.Bottom, ctl.Right}
	if ctl.Turn != nil {
		all = append(all, ctl.Turn.CW, ctl.Turn.CCW)
	}
	var out []*Action
	for _, a := range all {
		if a != nil {
			out = append(out, a)
		}
	}
	return out
}

// TargetOf returns the name of the target a control talks to.
func (c *Config) TargetOf(ctl Control) string {
	if ctl.Target != "" {
		return ctl.Target
	}
	return c.DefaultTarget
}

// TargetName returns what to call a target on the panel: its name if it has
// one, or else the name it has in the configuration.
func (c *Config) TargetName(target string) string {
	t := c.Targets[target]
	switch {
	case t.Name != "":
		return t.Name
	case t.App == "reaper":
		return "REAPER"
	}
	return target
}

// Reported returns the addresses of the values a control shows: in its
// texts, with its LED and as a meter.
func (ctl Control) Reported() []string {
	all := []string{ctl.TitleFrom, ctl.TextFrom, ctl.Text2From}
	if ctl.LED != nil {
		all = append(all, ctl.LED.When, ctl.LED.Level)
	}
	if ctl.Meter != nil {
		all = append(all, ctl.Meter.From)
	}
	var out []string
	for _, address := range all {
		if address != "" {
			out = append(out, address)
		}
	}
	return out
}

// Levels returns the addresses of the values a control shows as a level,
// which change many times a second: its meter and an LED that shows a level.
func (ctl Control) Levels() []string {
	var out []string
	if ctl.Meter != nil && ctl.Meter.From != "" {
		out = append(out, ctl.Meter.From)
	}
	if ctl.LED != nil && ctl.LED.Level != "" {
		out = append(out, ctl.LED.Level)
	}
	return out
}

// PageIndex returns the position of the page with the given name, or -1.
func (c *Config) PageIndex(name string) int {
	for i, p := range c.Pages {
		if p.Name == name {
			return i
		}
	}
	return -1
}

func (c *Config) check() error {
	var problems []string
	bad := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if len(c.Targets) == 0 {
		bad("targets: at least one is needed")
	}
	for name, t := range c.Targets {
		if t.Type != "osc" {
			bad("targets.%s.type: %q is not known, use \"osc\"", name, t.Type)
		}
		if t.App != "" && t.App != "reaper" {
			bad("targets.%s.app: %q is not known, use \"reaper\" or leave it out", name, t.App)
		}
		if t.Send == "" || t.Listen == "" {
			bad("targets.%s: send and listen are both needed", name)
		}
		for i, m := range t.Start {
			if !strings.HasPrefix(m.Send, "/") {
				bad("targets.%s.start[%d].send: %q must start with /", name, i, m.Send)
			}
		}
	}
	switch {
	case c.DefaultTarget != "":
		if _, ok := c.Targets[c.DefaultTarget]; !ok {
			bad("default_target: there is no target %q", c.DefaultTarget)
		}
	case len(c.Targets) == 1:
		for name := range c.Targets {
			c.DefaultTarget = name
		}
	}

	if len(c.Pages) == 0 {
		bad("pages: at least one is needed")
	}
	seen := map[string]bool{}
	for i, p := range c.Pages {
		switch {
		case p.Name == "":
			bad("pages[%d].name is missing", i)
		case p.Name == "next" || p.Name == "previous":
			bad("pages[%d].name: %q is reserved", i, p.Name)
		case seen[p.Name]:
			bad("pages[%d].name: %q is used twice", i, p.Name)
		}
		seen[p.Name] = true
	}

	checkControls := func(where string, controls map[uint32]Control) {
		ids := make([]uint32, 0, len(controls))
		for id := range controls {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			c.checkControl(fmt.Sprintf("%s.%d", where, id), controls[id], bad)
		}
	}
	checkControls("global", c.Global)
	for _, p := range c.Pages {
		checkControls("pages."+p.Name, p.Controls)
	}

	placed := map[uint32]bool{}
	for i, row := range c.Layout {
		if len(row) == 0 {
			bad("layout[%d]: a row needs at least one control", i)
		}
		for _, id := range row {
			if placed[id] {
				bad("layout[%d]: control %d is there twice", i, id)
			}
			placed[id] = true
		}
	}

	if len(problems) > 0 {
		sort.Strings(problems)
		return errors.New(strings.Join(problems, "\n"))
	}
	return nil
}

func (c *Config) checkControl(where string, ctl Control, bad func(string, ...any)) {
	name := c.TargetOf(ctl)
	if _, ok := c.Targets[name]; !ok {
		if name == "" {
			bad("%s.target is needed, as there are several targets and no default_target", where)
		} else {
			bad("%s.target: there is no target %q", where, name)
		}
	}
	for field, pair := range map[string][2]string{
		"title": {ctl.Title, ctl.TitleFrom},
		"text":  {ctl.Text, ctl.TextFrom},
		"text2": {ctl.Text2, ctl.Text2From},
	} {
		if pair[0] != "" && pair[1] != "" {
			bad("%s: %s and %s_from cannot both be set", where, field, field)
		}
		if pair[1] != "" && !strings.HasPrefix(pair[1], "/") {
			bad("%s.%s_from: %q must start with /", where, field, pair[1])
		}
	}
	if m := ctl.Meter; m != nil {
		switch {
		case m.From == "":
			bad("%s.meter: needs from, the address of the level to show", where)
		case !strings.HasPrefix(m.From, "/"):
			bad("%s.meter.from: %q must start with /", where, m.From)
		}
		if m.Mark < 0 || m.Mark > 1 {
			bad("%s.meter.mark: %v is not a level, use 0 to 1", where, m.Mark)
		}
	}
	if led := ctl.LED; led != nil {
		switch {
		case led.Level != "":
			if led.Color != "" || led.When != "" || led.Blink != 0 {
				bad("%s.led: level cannot be combined with color, when and blink", where)
			}
			if !strings.HasPrefix(led.Level, "/") {
				bad("%s.led.level: %q must start with /", where, led.Level)
			}
			if yellow, red := led.Thresholds(); yellow < 0 || red > 1 || yellow >= red {
				bad("%s.led: yellow and red must be levels from 0 to 1, yellow below red", where)
			}
		case led.Yellow != 0 || led.Red != 0:
			bad("%s.led: yellow and red only go with level", where)
		default:
			if _, ok := Colors[led.Color]; !ok {
				bad("%s.led.color: %q is not known, use one of %s", where, led.Color, colorNames())
			}
		}
		if led.When != "" && !strings.HasPrefix(led.When, "/") {
			bad("%s.led.when: %q must start with /", where, led.When)
		}
		switch led.Idle {
		case "", "dim", "off", "on":
		default:
			bad("%s.led.idle: %q is not known, use dim, off or on", where, led.Idle)
		}
		if led.Blink > 15 {
			bad("%s.led.blink: %d is too high, use 1 to 15", where, led.Blink)
		}
	}
	for field, a := range map[string]*Action{
		"press": ctl.Press, "release": ctl.Release, "hold": ctl.Hold,
		"top": ctl.Top, "left": ctl.Left, "bottom": ctl.Bottom, "right": ctl.Right,
	} {
		c.checkAction(where+"."+field, a, bad)
	}
	if t := ctl.Turn; t != nil {
		hasSteps := t.CW != nil || t.CCW != nil
		switch {
		case t.Adjust != "" && hasSteps:
			bad("%s.turn: adjust cannot be combined with cw and ccw", where)
		case t.Adjust == "" && !hasSteps:
			bad("%s.turn: needs adjust, or cw and ccw", where)
		case t.Adjust != "" && !strings.HasPrefix(t.Adjust, "/"):
			bad("%s.turn.adjust: %q must start with /", where, t.Adjust)
		}
		if t.Max != nil && *t.Max <= t.Min {
			bad("%s.turn: max must be greater than min", where)
		}
		c.checkAction(where+".turn.cw", t.CW, bad)
		c.checkAction(where+".turn.ccw", t.CCW, bad)
	}
}

func (c *Config) checkAction(where string, a *Action, bad func(string, ...any)) {
	if a == nil {
		return
	}
	kinds := 0
	for _, set := range []string{a.Send, a.Toggle, a.Page} {
		if set != "" {
			kinds++
		}
	}
	switch {
	case kinds == 0:
		bad("%s: needs send, toggle or page", where)
	case kinds > 1:
		bad("%s: only one of send, toggle and page can be set", where)
	case a.Send != "" && !strings.HasPrefix(a.Send, "/"):
		bad("%s.send: %q must start with /", where, a.Send)
	case a.Toggle != "" && !strings.HasPrefix(a.Toggle, "/"):
		bad("%s.toggle: %q must start with /", where, a.Toggle)
	case a.Page != "" && a.Page != "next" && a.Page != "previous" && c.PageIndex(a.Page) < 0:
		bad("%s.page: there is no page %q", where, a.Page)
	}
	if len(a.Args) > 0 && a.Send == "" {
		bad("%s.args: only a send takes args", where)
	}
	for i, arg := range a.Args {
		switch arg.(type) {
		case int, float64, string, bool:
		default:
			bad("%s.args[%d]: must be a number, a text or true/false", where, i)
		}
	}
}

func colorNames() string {
	names := make([]string, 0, len(Colors))
	for name := range Colors {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
