package sheet

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/profiles"
)

const testConfig = `
targets:
  app: {type: osc, send: "127.0.0.1:8000", listen: ":9000"}
layout:
  - [7, 8, 9]
  - [1, 2, 3]
global:
  1:
    text: PLAY
    led: {color: green, when: /play, help: playing}
    press: {send: /play, help: play}
  7:
    title: "Page: {page}"
    text_from: /time/str
    turn:
      cw: {send: /scrub, args: [1.0]}
      ccw: {send: /scrub, args: [-1.0]}
    press: {page: next}
pages:
  - name: one
    controls:
      8:
        title_from: /track/name
        text_from: /track/volume/str
        help: the track and its volume
        meter: {from: /track/vu, help: level of the track}
        led: {color: red, when: /track/recarm, blink: 2}
        turn: {adjust: /track/volume}
        press: {toggle: /track/monitor}
        hold: {page: two}
      2:
        text: "<b>"
        led: {level: /master/vu}
        press: {send: /action, args: [40001, x]}
        release: {send: /stop, help: stop again}
        left: {page: previous}
      20:
        text: EXTRA
        led: {color: white}
        press: {send: /extra, help: something else}
  - name: two
    controls:
      1:
        text: STOP
        press: {send: /stop, help: stop}
`

func parse(t *testing.T, text string) *config.Config {
	t.Helper()
	cfg, err := config.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func lines(c Control) string {
	var out []string
	for _, l := range c.Lines {
		out = append(out, l.Label+": "+l.Text)
	}
	return strings.Join(out, "; ")
}

func TestControlsAreDescribed(t *testing.T) {
	s := New(parse(t, testConfig), "a test")
	byName := map[string]Control{}
	for _, c := range s.Always {
		byName["always/"+c.Name()] = c
	}
	for _, p := range s.Pages {
		for _, c := range p.Own {
			byName[p.Name+"/"+c.Name()] = c
		}
	}
	for name, want := range map[string]struct{ display, lines string }{
		// The words of the help where there is one.
		"always/1": {" / PLAY / ", "Press: play; Light: green when playing"},
		// Without help: what it sends or changes, and which values it shows.
		"always/Knob 7": {"Page: ‹page› / ‹time› / ",
			"Turn right: sends /scrub 1; Turn left: sends /scrub -1; Push: next page; Display: time"},
		"one/Knob 8": {"‹track name› / ‹track volume› / ",
			"Turn: changes track volume; Push: switches track monitor on and off; Hold: page \"two\"; " +
				"Display: the track and its volume; Bar: level of the track; Light: blinking red when track recarm is on"},
		"one/2": {" / <b> / ", "Press: sends /action 40001 x; Let go: stop again; Press left: previous page; " +
			"Light: green, yellow and red with the master vu"},
		// An LED that is only there to be seen says nothing.
		"one/20": {" / EXTRA / ", "Press: something else"},
		"two/1":  {" / STOP / ", "Press: stop"},
	} {
		c, ok := byName[name]
		if !ok {
			t.Errorf("%s is missing", name)
			continue
		}
		if got := c.Title + " / " + c.Text + " / " + c.Text2; got != want.display {
			t.Errorf("%s shows %q, want %q", name, got, want.display)
		}
		if got := lines(c); got != want.lines {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want.lines)
		}
	}
	if c := byName["one/Knob 8"]; !c.Meter || c.Label || c.Always {
		t.Errorf("knob 8 = %+v, want a meter and the title of a value", c)
	}
}

func TestPagesAreLaidOutLikeThePanel(t *testing.T) {
	s := New(parse(t, testConfig), "a test")
	// Per page: the rows of the layout, then what the layout does not have.
	// "-" is a control that does nothing there, "*" one that every page has.
	for i, want := range []string{"7* 8 9- | 1* 2 3- | 20", "7* 8- 9- | 1 2- 3-"} {
		var rows []string
		for _, row := range s.Pages[i].Rows {
			var cells []string
			for _, c := range row {
				cell := fmt.Sprint(c.ID)
				if c.Empty {
					cell += "-"
				}
				if c.Always {
					cell += "*"
				}
				cells = append(cells, cell)
			}
			rows = append(rows, strings.Join(cells, " "))
		}
		if got := strings.Join(rows, " | "); got != want {
			t.Errorf("page %q is laid out as %q, want %q", s.Pages[i].Name, got, want)
		}
	}
	// The title names the page it is on, and a knob is one on every page.
	if c := s.Pages[1].Rows[0][0]; c.Title != "Page: two" || !c.Knob {
		t.Errorf("knob 7 on the second page = %+v", c)
	}
	if c := s.Pages[1].Rows[0][1]; !c.Knob || !c.Empty {
		t.Errorf("knob 8 on the second page = %+v, want an unused knob", c)
	}
	// What is on every page is listed in the order of the panel.
	if got := s.Always[0].Name() + ", " + s.Always[1].Name(); got != "Knob 7, 1" {
		t.Errorf("order = %s, want the knob in the top row first", got)
	}

	// Without a layout, a page is one row by number.
	s = New(parse(t, strings.Replace(testConfig, "layout:\n  - [7, 8, 9]\n  - [1, 2, 3]\n", "", 1)), "a test")
	if len(s.Layout) != 0 || len(s.Pages[0].Rows) != 1 || len(s.Pages[0].Rows[0]) != 5 || s.Pages[0].Rows[0][0].ID != 1 {
		t.Errorf("without a layout: %+v", s.Pages[0].Rows)
	}
}

func TestText(t *testing.T) {
	text := New(parse(t, testConfig), "a test").Text()
	for _, want := range []string{
		"from a test\n",
		"    ( 7 ) ( 8 ) [ 9 ]\n    [ 1 ] [ 2 ] [ 3 ]\n",
		"\nOn every page\n    Knob 7   Turn right: sends /scrub 1\n             Turn left: sends /scrub -1\n",
		"\nPage \"one\"\n    Knob 8   Turn: changes track volume\n",
		"\nPage \"two\"\n    1        Press: stop\n",
		"half a second",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the text lacks %q:\n%s", want, text)
		}
	}
}

func TestHTML(t *testing.T) {
	page, err := New(parse(t, testConfig), "a <test>").HTML()
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	for _, want := range []string{
		"<!doctype html>",
		"from a &lt;test&gt;", // texts of the user cannot break the page
		`<div class="one">&lt;b&gt;</div>`,
		"Page “one”",
		"Page “two”",
		"repeat(3, ",
		`<div class="title value">‹track name›</div>`,
		`<div class="title value">Page: two</div>`,
		`<div class="bar"></div>`,
		`<dt class="does">Hold</dt><dd>page &#34;two&#34;</dd>`,
		`<dt>Light</dt><dd>green when playing</dd>`,
		"Not used on this page.",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// It must open from a file, without anything else.
	for _, bad := range []string{"<script", "http://", "https://", "<link", "<img"} {
		if strings.Contains(html, bad) {
			t.Errorf("the page contains %q: it must stand alone", bad)
		}
	}
}

// The built-in profile says everything in words: nobody should have to read
// an OSC address on the sheet.
func TestBuiltInProfileIsDescribedInWords(t *testing.T) {
	s := New(parse(t, string(profiles.Reaper)), "the built-in one")
	if len(s.Layout) != 2 || len(s.Layout[0]) != 6 || !s.Layout[0][0].Knob || s.Layout[1][0].Knob {
		t.Errorf("layout = %+v, want the Quick Pad's two rows of six", s.Layout)
	}
	check := func(where string, controls []Control) {
		for _, c := range controls {
			if len(c.Lines) == 0 {
				t.Errorf("%s, %s: nothing is said about it", where, c.Name())
			}
			for _, l := range c.Lines {
				if strings.Contains(l.Text, "/") {
					t.Errorf("%s, %s: %q is not in words: give it a help", where, c.Name(), l.Label+": "+l.Text)
				}
			}
		}
	}
	check("always", s.Always)
	for _, p := range s.Pages {
		check("page "+p.Name, p.Own)
		for _, row := range p.Rows {
			for _, c := range row {
				if c.Empty {
					t.Errorf("page %s: control %d does nothing", p.Name, c.ID)
				}
			}
		}
	}
}
