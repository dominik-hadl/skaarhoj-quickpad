// Package target defines what the engine needs from an application it
// controls. Each kind of connection (OSC today) is a Target implementation;
// which application sits behind it is a matter of configuration.
package target

import "context"

// Message is a command sent to an application or a value it reports, under
// an address such as "/play" or "/track/volume".
//
// Arguments are int, float64, string or bool. Values reported by a target
// only ever hold float64 or string: integers and booleans arrive as numbers.
type Message struct {
	Address string
	Args    []any
}

// Target is a connection to one application.
type Target interface {
	// Run moves messages until ctx is cancelled.
	Run(ctx context.Context) error
	// Send sends a command to the application.
	Send(Message) error
	// Feedback delivers the values the application reports. It must be read
	// continuously while Run is running.
	Feedback() <-chan Message
}
