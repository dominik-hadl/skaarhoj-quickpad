// Package sheet says in words what every control of the panel does on every
// page: a cheat sheet. It is made from a configuration, so that it is right
// for the controls as they are, also after the user has changed them.
package sheet

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
)

// Sheet describes the controls of one configuration.
type Sheet struct {
	// Source says where the configuration is from: a file, or the built-in
	// one.
	Source string
	// Layout is where the controls sit on the panel, row by row. It is
	// empty when the configuration does not say.
	Layout [][]Control
	// Always are the controls that are the same on every page, unless a
	// page has its own. Where the name of the page would be, they have
	// PageName.
	Always []Control
	Pages  []Page
}

// PageName stands for the name of the page in the texts of a control that
// is the same on every page.
const PageName = "‹page›"

// Page is one page of controls.
type Page struct {
	Name string
	// Own are the controls that only this page has.
	Own []Control
	// Rows are all controls as they are on this page, as they sit on the
	// panel: row by row, with Empty ones where a control does nothing. A
	// configuration without a layout gives one row.
	Rows [][]Control
}

// Control describes one control on one page.
type Control struct {
	ID uint32
	// Knob says that it is turned: an encoder. Otherwise it is a button.
	Knob bool
	// Always says that it is the same on every page.
	Always bool
	// Empty says that it does nothing on this page.
	Empty bool
	// Title, Text and Text2 are what its display shows. A reported value is
	// named in brackets: "‹track name›".
	Title, Text, Text2 string
	// Label says that the title is a label for what the control does, which
	// the panel underlines. Otherwise it is the title of a value, which the
	// panel draws as a solid bar.
	Label bool
	// Meter says that the display has a level bar.
	Meter bool
	// Lines say what it does and shows.
	Lines []Line
}

// Line is one thing a control does or shows: "Hold" and "save the project".
type Line struct {
	Label, Text string
	// Does says that it is something the control does, not something it
	// shows.
	Does bool
}

// Name is what to call the control: "Knob 8" or "9".
func (c Control) Name() string {
	if c.Knob {
		return fmt.Sprintf("Knob %d", c.ID)
	}
	return fmt.Sprint(c.ID)
}

// New describes the controls of a configuration that came from source.
func New(cfg *config.Config, source string) Sheet {
	// A control is a knob if it is turned on any page: that is what it is.
	knobs := map[uint32]bool{}
	note := func(controls map[uint32]config.Control) {
		for id, ctl := range controls {
			if ctl.Turn != nil {
				knobs[id] = true
			}
		}
	}
	note(cfg.Global)
	for _, p := range cfg.Pages {
		note(p.Controls)
	}
	// The order of the panel, row by row, and then whatever it does not have.
	var order []uint32
	for _, row := range cfg.Layout {
		order = append(order, row...)
	}
	position := map[uint32]int{}
	for i, id := range order {
		position[id] = i
	}
	describeAll := func(controls map[uint32]config.Control, page string, always bool) []Control {
		ids := sortedIDs(controls)
		sort.SliceStable(ids, func(i, j int) bool {
			pi, placedI := position[ids[i]]
			pj, placedJ := position[ids[j]]
			if placedI != placedJ {
				return placedI
			}
			return placedI && pi < pj
		})
		var out []Control
		for _, id := range ids {
			c := describe(id, controls[id], knobs[id], page)
			c.Always = always
			out = append(out, c)
		}
		return out
	}

	s := Sheet{Source: source, Always: describeAll(cfg.Global, PageName, true)}
	for _, row := range cfg.Layout {
		var out []Control
		for _, id := range row {
			out = append(out, Control{ID: id, Knob: knobs[id]})
		}
		s.Layout = append(s.Layout, out)
	}
	for _, p := range cfg.Pages {
		page := Page{Name: p.Name, Own: describeAll(p.Controls, p.Name, false)}
		byID := map[uint32]Control{}
		for _, c := range describeAll(cfg.Global, p.Name, true) {
			byID[c.ID] = c
		}
		for _, c := range page.Own {
			byID[c.ID] = c
		}
		for _, row := range rows(cfg, byID) {
			var out []Control
			for _, id := range row {
				c, ok := byID[id]
				if !ok {
					c = Control{ID: id, Knob: knobs[id], Empty: true}
				}
				out = append(out, c)
			}
			page.Rows = append(page.Rows, out)
		}
		s.Pages = append(s.Pages, page)
	}
	return s
}

// rows returns the layout of the configuration, with a row at the end for
// the controls a page uses that the layout does not have.
func rows(cfg *config.Config, used map[uint32]Control) [][]uint32 {
	placed := map[uint32]bool{}
	var out [][]uint32
	for _, row := range cfg.Layout {
		out = append(out, row)
		for _, id := range row {
			placed[id] = true
		}
	}
	var rest []uint32
	for _, id := range sortedIDs(used) {
		if !placed[id] {
			rest = append(rest, id)
		}
	}
	if len(rest) > 0 {
		out = append(out, rest)
	}
	return out
}

func sortedIDs[V any](m map[uint32]V) []uint32 {
	ids := make([]uint32, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// describe says what a control does on the page of that name.
func describe(id uint32, ctl config.Control, knob bool, page string) Control {
	shown := func(fixed, from string) string {
		if from != "" {
			return "‹" + valueName(from) + "›"
		}
		return strings.ReplaceAll(fixed, "{page}", page)
	}
	c := Control{
		ID:    id,
		Knob:  knob,
		Title: shown(ctl.Title, ctl.TitleFrom),
		Text:  shown(ctl.Text, ctl.TextFrom),
		Text2: shown(ctl.Text2, ctl.Text2From),
		Label: ctl.TextFrom == "" && ctl.Text2From == "",
		Meter: ctl.Meter != nil,
	}
	line := func(label, text string, does bool) {
		if text != "" {
			c.Lines = append(c.Lines, Line{label, text, does})
		}
	}
	add := func(label, text string) { line(label, text, true) }
	shows := func(label, text string) { line(label, text, false) }

	if t := ctl.Turn; t != nil {
		switch {
		case t.Help != "":
			add("Turn", t.Help)
		case t.Adjust != "":
			add("Turn", "changes "+valueName(t.Adjust))
		default:
			add("Turn right", action(t.CW))
			add("Turn left", action(t.CCW))
		}
	}
	press := "Press"
	if knob {
		press = "Push"
	}
	add(press, action(ctl.Press))
	add("Hold", action(ctl.Hold))
	add("Let go", action(ctl.Release))
	add(press+" top", action(ctl.Top))
	add(press+" left", action(ctl.Left))
	add(press+" bottom", action(ctl.Bottom))
	add(press+" right", action(ctl.Right))

	// What the display shows needs saying when it is not what the control
	// does: a value. A fixed text speaks for itself.
	switch {
	case ctl.Help != "":
		shows("Display", ctl.Help)
	default:
		var values []string
		for _, from := range []string{ctl.TitleFrom, ctl.TextFrom, ctl.Text2From} {
			if from != "" {
				values = append(values, valueName(from))
			}
		}
		shows("Display", strings.Join(values, ", "))
	}
	if m := ctl.Meter; m != nil {
		shows("Bar", orElse(m.Help, valueName(m.From)))
	}
	shows("Light", light(ctl.LED))
	return c
}

// action says what an action does: in the words of its help, or else by
// what it sends.
func action(a *config.Action) string {
	switch {
	case a == nil:
		return ""
	case a.Help != "":
		return a.Help
	case a.Page == "next":
		return "next page"
	case a.Page == "previous":
		return "previous page"
	case a.Page != "":
		return fmt.Sprintf("page %q", a.Page)
	case a.Toggle != "":
		return "switches " + valueName(a.Toggle) + " on and off"
	}
	text := "sends " + a.Send
	for _, arg := range a.Args {
		text += fmt.Sprint(" ", arg)
	}
	return text
}

// light says what the LED of a control tells: nothing, if it is only there
// to be seen.
func light(led *config.LED) string {
	switch {
	case led == nil:
		return ""
	case led.Level != "":
		return "green, yellow and red with the " + orElse(led.Help, valueName(led.Level))
	case led.When == "":
		return ""
	}
	color := led.Color
	if led.Blink > 0 {
		color = "blinking " + color
	}
	if led.Help != "" {
		return color + " when " + led.Help
	}
	return color + " when " + valueName(led.When) + " is on"
}

// valueName turns the address of a value into words: "/track/volume/str"
// is the "track volume".
func valueName(address string) string {
	name := strings.TrimSuffix(strings.TrimPrefix(address, "/"), "/str")
	return strings.ReplaceAll(name, "/", " ")
}

func orElse(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
