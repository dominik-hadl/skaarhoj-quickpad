// Package panel talks to a SKAARHOJ Raw Panel (such as the Quick Pad) and
// presents it as a set of controls that send events and take LED and display
// feedback. It knows nothing about the applications being controlled.
package panel

import "fmt"

// Info identifies a connected panel.
type Info struct {
	Model    string
	Serial   string
	Name     string
	Version  string
	Platform string
	// Binary is true when the connection uses the protobuf encoding and false
	// for plain-text ASCII (UniSketch and Link IO panels).
	Binary bool
}

// Kind is what a control is, as far as input is concerned.
type Kind int

const (
	KindOther   Kind = iota // displays without input, GPIs, faders, joysticks...
	KindButton              // one-way button
	KindFourWay             // button that reports which edge was pressed
	KindEncoder             // rotary encoder, possibly with push
)

func (k Kind) String() string {
	switch k {
	case KindButton:
		return "button"
	case KindFourWay:
		return "four-way"
	case KindEncoder:
		return "encoder"
	}
	return "other"
}

// Display describes the display tile of a control.
type Display struct {
	W, H int
	Type string // "" (monochrome), "gray", "color" or "text"
}

// Control is one hardware component of the panel, read from its topology.
type Control struct {
	ID      uint32
	Label   string // default label from the topology
	Desc    string // type description from the topology
	Kind    Kind
	Input   string // raw topology input type: "b", "b4", "pb", "p", ...
	Output  string // raw topology output type: "rgb", "mono", ...
	Push    bool   // encoder that can also be pressed
	Display *Display
	X, Y    int // centre on the panel, in 0.1 mm from the top left
	// Available is false when the panel's map says the control is disabled.
	Available bool
}

// HasLED reports whether the control can show LED feedback.
func (c Control) HasLED() bool { return c.Output != "" && c.Output != "gpo" }

// Edge says which part of a control was pressed.
type Edge uint8

const (
	EdgeNone    Edge = 0 // one-way button
	EdgeTop     Edge = 1
	EdgeLeft    Edge = 2
	EdgeBottom  Edge = 4
	EdgeRight   Edge = 8
	EdgeEncoder Edge = 16 // an encoder was pushed
)

func (e Edge) String() string {
	switch e {
	case EdgeNone:
		return ""
	case EdgeTop:
		return "top"
	case EdgeLeft:
		return "left"
	case EdgeBottom:
		return "bottom"
	case EdgeRight:
		return "right"
	case EdgeEncoder:
		return "push"
	}
	return fmt.Sprintf("edge%d", uint8(e))
}

// EventKind is the type of an Event.
type EventKind int

const (
	// Connected: the panel is connected and its controls are known.
	Connected EventKind = iota
	// Disconnected: the connection was lost; the panel reconnects by itself.
	Disconnected
	// Press and Release of a button, a button edge or an encoder.
	Press
	Release
	// Turn of an encoder; Value is the number of steps, negative for
	// counter-clockwise.
	Turn
	// Absolute position (faders): Value is 0..1000.
	Absolute
	// Speed (joysticks): Value is -500..500.
	Speed
)

func (k EventKind) String() string {
	return [...]string{"connected", "disconnected", "press", "release", "turn", "absolute", "speed"}[k]
}

// Event is something the panel reports.
type Event struct {
	Kind    EventKind
	Control uint32 // 0 for Connected and Disconnected
	Edge    Edge
	Value   int
}

func (e Event) String() string {
	switch e.Kind {
	case Connected, Disconnected:
		return e.Kind.String()
	case Press, Release:
		if e.Edge != EdgeNone {
			return fmt.Sprintf("#%d %s %s", e.Control, e.Kind, e.Edge)
		}
		return fmt.Sprintf("#%d %s", e.Control, e.Kind)
	}
	return fmt.Sprintf("#%d %s %+d", e.Control, e.Kind, e.Value)
}

// Color is an LED colour. Panels speaking ASCII only have 2 bits per channel,
// so use the named colours below or expect rounding.
type Color struct{ R, G, B uint8 }

var (
	White  = Color{255, 255, 255}
	Red    = Color{255, 0, 0}
	Amber  = Color{255, 85, 0}
	Yellow = Color{255, 255, 0}
	Green  = Color{0, 255, 0}
	Cyan   = Color{0, 255, 255}
	Blue   = Color{0, 85, 255}
	Purple = Color{85, 0, 255}
	Pink   = Color{255, 0, 255}
)

// Brightness of an LED.
type Brightness int

const (
	Off Brightness = iota
	Dim
	On
)

// LED is the feedback shown by the light of a control.
type LED struct {
	Brightness Brightness
	Color      Color
	// Blink selects a blink pattern 1..15 (1 is fast, 8 is slow); 0 is steady.
	Blink uint8
}

// Text is the content of a display tile. The zero value clears the tile.
type Text struct {
	Title string
	// Label draws a thin line under the title instead of a solid bar. By
	// convention a solid bar means "current value" and a line means "what
	// pressing this does".
	Label bool
	Line1 string
	Line2 string
	// Meter draws a level as a bar along the bottom edge of the tile.
	Meter Meter
}

// MeterFull is the level of a full meter. A 64 pixel wide display has two
// pixels per step, and a level that moves all the time changes the display
// less often than it would with finer steps.
const MeterFull = 32

// Meter is a bar that shows a level.
type Meter struct {
	// Show draws the bar, also when the level is 0.
	Show bool
	// Level is how much of the bar is filled: 0 to MeterFull.
	Level int
	// Mark puts a marker on the bar at this level. 0 is no marker.
	Mark int
}
