// Package usbconsole talks to a UniSketch panel over its USB cable. The
// panel has a text console there (115200 baud) that reports how the panel
// starts and takes a few maintenance commands; it does not carry the Raw
// Panel protocol. This package reads what the panel says while it starts,
// which tells whether it is in Blue Pill mode and which network address it
// has, can restart it for that, and can send the command that switches Blue
// Pill mode on.
package usbconsole

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
)

// The commands of the console that are used here, from SKAARHOJ's manuals.
const (
	// BluePillCommand switches a UniSketch panel (firmware 2.5.14 or later)
	// to Blue Pill Direct Mode.
	BluePillCommand = "TakeTheBluePill"
	resetCommand    = "reset"
)

// What the panel prints, from SKAARHOJ's manuals.
const (
	// A panel that starts in Blue Pill mode says "Blue Pill DIRECT MODE
	// enabled", twice. (To the command it answers "Blue Pill Mode enabled!
	// (Raw Panel Server Mode), resetting..", which only says that it took
	// the command.)
	bluePillBanner = "blue pill direct mode enabled"
	// The first and the last line of a start, as a Quick Pad with UniSketch
	// 2.5.27 prints them.
	bootStart = "Controller Booting"
	bootDone  = "setup() Done"
	// "IP address: 192.168.10.99"
	addressLine = "ip address:"
)

// A running panel prints a dot and a number every second: how many times a
// second it gets round to everything.
var heartbeat = regexp.MustCompile(`^\.?\s*\d{1,5}\s*\.?$`)

// Report is what the console told about the panel.
type Report struct {
	// Recognised says that there is a SKAARHOJ panel on the port: it is
	// running, or was seen starting.
	Recognised bool
	// Running says that the panel was running and was left at that, so
	// that nothing is known about how it starts.
	Running bool
	// Restarted says that the panel was told to restart, and did.
	Restarted bool
	// Started says that the panel was seen starting, to the end.
	Started bool
	// Gap says that the panel was gone from USB for a moment while it
	// restarted, so the beginning of what it printed may be missing.
	Gap bool
	// BluePill says that the panel announced Blue Pill mode while starting.
	BluePill bool
	// Address is the network address that the panel said it has.
	Address string
	// NoAddress says that the panel has no network address: it asked for
	// one and got none, as there is no router (DHCP server) on its network.
	NoAddress bool
	// Sent says that the Blue Pill command was sent.
	Sent bool
}

// Ports returns the serial ports that may be a panel on USB.
func Ports(goos string) ([]string, error) {
	all, err := serial.GetPortsList()
	if err != nil {
		return nil, err
	}
	return candidates(all, goos), nil
}

// candidates picks the USB serial ports out of all serial ports.
func candidates(all []string, goos string) []string {
	var out []string
	for _, port := range all {
		name := strings.ToLower(filepath.Base(port))
		switch goos {
		case "darwin":
			// Each device is there twice; cu.* is the one to open. Built-in
			// ports such as Bluetooth have no "usb" in their name.
			if !strings.HasPrefix(name, "cu.") || !strings.Contains(name, "usb") {
				continue
			}
		case "linux":
			if !strings.HasPrefix(name, "ttyacm") && !strings.HasPrefix(name, "ttyusb") {
				continue
			}
		}
		out = append(out, port)
	}
	sort.Strings(out)
	return out
}

// Opener opens the console of the panel.
type Opener func() (io.ReadWriteCloser, error)

// Port returns an Opener for the panel on a serial port.
func Port(name string) Opener {
	return func() (io.ReadWriteCloser, error) {
		return serial.Open(name, &serial.Mode{BaudRate: 115200})
	}
}

// Options say what Run does.
type Options struct {
	// Restart restarts a panel that is running, to see how it starts. On a
	// UniSketch panel that may switch Blue Pill mode off.
	Restart bool
	// BluePill switches Blue Pill mode on, unless the panel was seen
	// starting in it.
	BluePill bool
	// Output receives what the panel prints and what is sent to it.
	Output io.Writer

	// Listen is how long to listen at first for what is on the port.
	Listen time.Duration
	// CommandWait is how long to wait for a command to show an effect.
	CommandWait time.Duration
	// Quiet is how long a running panel never is silent: it prints every
	// second. A panel that is silent for that long is restarting.
	Quiet time.Duration
	// StartTimeout is how long the panel may take to start.
	StartTimeout time.Duration
	// Settle is how long to keep listening after the panel has started: the
	// network address comes after that.
	Settle time.Duration
}

func (o *Options) defaults() {
	set := func(d *time.Duration, def time.Duration) {
		if *d == 0 {
			*d = def
		}
	}
	set(&o.Listen, 4*time.Second)
	set(&o.CommandWait, 6*time.Second)
	set(&o.Quiet, 2500*time.Millisecond)
	set(&o.StartTimeout, 30*time.Second)
	set(&o.Settle, 5*time.Second)
	if o.Output == nil {
		o.Output = io.Discard
	}
}

// ErrNotAPanel means that the port did not print what a panel prints.
var ErrNotAPanel = errors.New("this does not look like a SKAARHOJ panel: nothing it printed was recognised")

// event is something that happened on the console.
type event struct {
	line string
	lost bool // the port went away, as it does on some panels when they restart
	back bool // and is there again
}

// console is the connection to the panel. It survives the port going away
// and coming back.
type console struct {
	open   Opener
	out    io.Writer
	events chan event

	mu   sync.Mutex
	port io.ReadWriteCloser // nil while it is away

	report     Report
	lines      int       // lines that are not the heartbeat, as a starting panel prints
	heartbeats int       // heartbeats since the last such line
	drops      int       // times the port went away
	heard      time.Time // when the panel last printed something
}

// reopenEvery is how often to look for a port that went away.
var reopenEvery = 300 * time.Millisecond

// pump reads the port into events, and opens it again when it goes away.
func (c *console) pump(ctx context.Context) {
	defer close(c.events)
	send := func(e event) bool {
		select {
		case c.events <- e:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for {
		c.mu.Lock()
		port := c.port
		c.mu.Unlock()

		scan := bufio.NewScanner(port)
		scan.Buffer(make([]byte, 64<<10), 1<<20)
		for scan.Scan() {
			if !send(event{line: strings.TrimSpace(scan.Text())}) {
				return
			}
		}
		c.mu.Lock()
		c.port = nil
		c.mu.Unlock()
		port.Close()
		if !send(event{lost: true}) {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(reopenEvery):
			}
			if port, err := c.open(); err == nil {
				c.mu.Lock()
				c.port = port
				c.mu.Unlock()
				break
			}
		}
		if !send(event{back: true}) {
			return
		}
	}
}

func (c *console) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.port != nil {
		c.port.Close()
	}
}

// stop ends the pump and closes the port.
func (c *console) stop(cancel context.CancelFunc) {
	cancel()
	c.close() // ends a read that the pump waits in
	limit := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-c.events:
			if !ok {
				c.close() // a port that the pump opened meanwhile
				return
			}
		case <-limit:
			return
		}
	}
}

// take notes one event.
func (c *console) take(e event) {
	c.heard = time.Now()
	switch {
	case e.lost:
		c.drops++
		c.heartbeats = 0
		c.report.Gap = true
		fmt.Fprintln(c.out, "(the panel is gone from USB: it is restarting)")
		return
	case e.back:
		fmt.Fprintln(c.out, "(the panel is back on USB)")
		return
	case e.line == "":
		return
	case heartbeat.MatchString(e.line):
		c.heartbeats++
		return // not worth showing
	}
	fmt.Fprintln(c.out, e.line)
	c.lines++
	c.heartbeats = 0
	lower := strings.ToLower(e.line)
	switch {
	case strings.Contains(lower, bluePillBanner):
		c.report.BluePill = true
	case strings.Contains(e.line, bootStart):
		// From here on nothing is missing, whatever happened before.
		c.report.Gap = false
	case strings.Contains(e.line, bootDone):
		c.report.Started = true
	case strings.HasPrefix(lower, addressLine):
		c.report.Address = strings.TrimSpace(e.line[len(addressLine):])
		c.report.NoAddress = c.report.Address == "0.0.0.0"
	case strings.Contains(lower, "dhcp") && strings.Contains(lower, "fail"):
		c.report.NoAddress = true
	case strings.Contains(lower, "dhcp") && (strings.Contains(lower, "ok") || strings.Contains(lower, "renewed")):
		c.report.NoAddress = false
	}
}

// wait takes events until the condition holds or the time is up, and says
// whether the condition holds.
func (c *console) wait(ctx context.Context, limit time.Duration, until func() bool) (bool, error) {
	deadline := time.After(limit)
	// Some conditions are about how long nothing has happened.
	tick := time.NewTicker(limit/50 + time.Millisecond)
	defer tick.Stop()
	for !until() {
		select {
		case e, ok := <-c.events:
			if !ok {
				return false, ctx.Err()
			}
			c.take(e)
		case <-tick.C:
		case <-deadline:
			return until(), nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return true, nil
}

// command sends a command that restarts the panel, and says whether the
// panel did: it starts to print, goes away from USB, or falls silent.
func (c *console) command(ctx context.Context, command string, opts Options) (bool, error) {
	// The manuals do not say how a line must end, so try both ways. The
	// second time, end what is left of the first one before the command.
	for _, form := range []string{"%s\n", "\r%s\r\n"} {
		c.lines, c.heartbeats, c.heard = 0, 0, time.Now()
		drops := c.drops
		c.mu.Lock()
		port := c.port
		c.mu.Unlock()
		if port == nil {
			return false, errors.New("the panel is gone from USB")
		}
		fmt.Fprintln(c.out, ">", command)
		if _, err := fmt.Fprintf(port, form, command); err != nil {
			return false, fmt.Errorf("sending %s: %w", command, err)
		}
		ok, err := c.wait(ctx, opts.CommandWait, func() bool {
			return c.lines > 0 || c.drops > drops || time.Since(c.heard) > opts.Quiet
		})
		if ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// watchStart follows the panel while it starts, and a little longer: until
// it says that it has started, or prints its heartbeat again. all says that
// the panel is known to have been restarted just now, so that what it printed
// before the heartbeat is how it starts, whatever it was.
func (c *console) watchStart(ctx context.Context, opts Options, all bool) error {
	_, err := c.wait(ctx, opts.StartTimeout, func() bool { return c.report.Started || c.heartbeats >= 3 })
	if err != nil {
		return err
	}
	if !c.report.Started {
		c.report.Started = all && c.lines >= 3 && c.heartbeats >= 3
		return nil
	}
	_, err = c.wait(ctx, opts.Settle, func() bool { return false })
	return err
}

// Run reads what the panel on a console says about itself. A panel that is
// starting says how; one that is running is left alone, unless the options
// say otherwise. port is the open console; open opens it again if it goes
// away, which it does when the panel restarts.
func Run(ctx context.Context, port io.ReadWriteCloser, open Opener, opts Options) (Report, error) {
	opts.defaults()
	ctx, cancel := context.WithCancel(ctx)
	c := &console{open: open, out: opts.Output, events: make(chan event, 64), port: port}
	go c.pump(ctx)
	defer c.stop(cancel)

	// Some panels restart when their console is opened. The others just go
	// on printing their heartbeat.
	seen, err := c.wait(ctx, opts.Listen, func() bool { return c.lines > 0 || c.heartbeats >= 2 })
	if err != nil {
		return c.report, err
	}
	if !seen {
		return c.report, ErrNotAPanel
	}
	if c.lines > 0 {
		if err := c.watchStart(ctx, opts, false); err != nil {
			return c.report, err
		}
	}
	if !c.report.Started {
		if c.heartbeats < 2 {
			return c.report, ErrNotAPanel
		}
		c.report = Report{Running: true}
		if opts.Restart && !opts.BluePill {
			fmt.Fprintln(c.out, "(the panel is running; restarting it to see how it starts)")
			restarted, err := c.command(ctx, resetCommand, opts)
			if err != nil {
				return Report{Recognised: true}, err
			}
			c.report.Running, c.report.Restarted = !restarted, restarted
			if restarted {
				if err := c.watchStart(ctx, opts, true); err != nil {
					return c.report, err
				}
			}
		} else {
			fmt.Fprintln(c.out, "(the panel is running)")
		}
	}
	c.report.Recognised = true

	if !opts.BluePill || c.report.BluePill {
		return c.report, nil
	}
	c.report = Report{Recognised: true, Sent: true}
	took, err := c.command(ctx, BluePillCommand, opts)
	if err != nil {
		return c.report, err
	}
	c.report.Restarted = took
	if took {
		err = c.watchStart(ctx, opts, true)
	}
	return c.report, err
}
