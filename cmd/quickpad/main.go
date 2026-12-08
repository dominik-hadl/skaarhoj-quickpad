// Command quickpad connects a SKAARHOJ Quick Pad (or any other Raw Panel) to
// the applications it should control.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel/paneltest"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/service"
	"github.com/dominik-hadl/skaarhoj-quickpad/profiles"
)

const usage = `quickpad connects a SKAARHOJ Quick Pad to the applications it controls.

Usage:
  quickpad [run] [-config FILE] [-direct [-device ADDRESS]] [-verbose]
           [-no-setup] [HOST[:PORT]]
      Control applications from the panel. Without -config this uses
      quickpad.yaml from the current folder or the folder of the program, or
      else the built-in REAPER configuration. Without a panel address (here
      or in the configuration) the panel is looked for on the local network.
      With -direct, the panel may be on a cable straight to this computer,
      or on a switch with it, without a router: quickpad then gives it its
      address, as a router would. Other devices there get none, unless
      -device names their hardware addresses.

  quickpad app
      Run as an app in the macOS menu bar. Quickpad.app does this.

  quickpad setup [-config FILE] [-reaper-dir DIR] [-host ADDRESS] [-force]
      Prepare REAPER on this computer: add the OSC device and its pattern
      file to REAPER's settings. REAPER must not be running.

  quickpad profile
      Print the built-in configuration. To change what the controls do, save
      it as quickpad.yaml and edit that: quickpad profile > quickpad.yaml

  quickpad controls [-config FILE] [-html FILE]
      Say what every control does on every page, as the configuration has
      it. With -html, write that as a web page that draws the panel.

  quickpad find
      List the panels on the local network.

  quickpad usb [-port PORT] [-bluepill] [-restart]
      Talk to a UniSketch panel over its USB cable. With -bluepill, switch
      Blue Pill mode on; the panel restarts and reports whether it is in
      that mode and which network address it has. With -restart, only
      restart it and show that report (a restart may switch Blue Pill mode
      off). Without either, say whether there is a panel on the cable.

  quickpad update [-install]
      Look for a newer version among the releases on GitHub. With -install,
      and from inside the macOS app, put it in the place of the app.

  quickpad monitor [-dump FILE] [-quiet] HOST[:PORT]
      Connect to a panel, list its controls and print what it reports. Each
      display shows its control number, and controls light up when used, so
      you can see which number is which.

  quickpad fakepanel [-listen ADDR]
      Run a fake Quick Pad to develop against without hardware.

  quickpad version
`

// version is set when a release is built.
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Started without anything, as by a double click: run. Inside a macOS
	// app that means the menu bar app.
	command, args := "run", os.Args[1:]
	if exe, err := os.Executable(); err == nil && len(args) == 0 && inAppBundle(exe) {
		command = "app"
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && !looksLikeAddress(args[0]) {
		command, args = args[0], args[1:]
	}

	var err error
	switch command {
	case "run":
		err = run(ctx, args)
	case "app":
		err = runApp(ctx)
	case "setup":
		err = setup(args)
	case "profile":
		_, err = os.Stdout.Write(profiles.Reaper)
	case "controls":
		err = controls(args)
	case "find":
		err = find(ctx)
	case "usb":
		err = usb(ctx, args)
	case "update":
		err = updateCommand(ctx, args)
	case "monitor":
		err = monitor(ctx, args)
	case "fakepanel":
		err = fakePanel(ctx, args)
	case "version":
		fmt.Println("quickpad", version)
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "quickpad:", err)
		if len(os.Args) == 1 && isTerminal(os.Stdin) {
			// Started by a double click: keep the window, so that the
			// message can be read.
			fmt.Fprint(os.Stderr, "\nPress Enter to close.")
			bufio.NewReader(os.Stdin).ReadString('\n')
		}
		os.Exit(1)
	}
}

// looksLikeAddress tells a panel address from a command, so that
// "quickpad 192.168.1.50" works.
func looksLikeAddress(s string) bool {
	return strings.ContainsAny(s, ".:")
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// settle is how long to wait after the last feedback before disconnecting,
// so that the panel has taken it.
const settle = 300 * time.Millisecond

// panelAddr adds the default Raw Panel port to an address without one.
func panelAddr(addr string) string { return service.PanelAddr(addr) }

func monitor(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("monitor", flag.ExitOnError)
	dump := fs.String("dump", "", "write the panel description (info, controls, raw topology) to this `file`")
	quiet := fs.Bool("quiet", false, "only watch: do not light LEDs or write to displays")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("monitor needs the panel address, for example: quickpad monitor 192.168.1.50")
	}
	addr := panelAddr(fs.Arg(0))

	p := panel.New(addr, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(runCtx); close(done) }()
	defer func() { cancel(); <-done }()

	fmt.Printf("Connecting to %s ... (Ctrl-C to stop)\n", addr)
	turns := map[uint32]int{}
	for {
		select {
		case <-ctx.Done():
			if !*quiet {
				for _, c := range p.Controls() {
					p.SetLED(c.ID, panel.LED{})
					p.SetText(c.ID, panel.Text{})
				}
				time.Sleep(settle)
			}
			return nil

		case e := <-p.Events():
			switch e.Kind {
			case panel.Connected:
				describe(p)
				if *dump != "" {
					if err := writeDump(p, *dump); err != nil {
						return err
					}
					fmt.Printf("Wrote %s\n", *dump)
				}
				if !*quiet {
					for _, c := range p.Controls() {
						if c.HasLED() || c.Display != nil {
							idle(p, c.ID)
						}
					}
				}
				fmt.Println("Press, turn and push the controls:")
			case panel.Disconnected:
				fmt.Println("Disconnected, waiting for the panel ...")
			default:
				fmt.Println(" ", e)
				if *quiet {
					continue
				}
				switch e.Kind {
				case panel.Press:
					p.SetLED(e.Control, panel.LED{Brightness: panel.On, Color: edgeColor(e.Edge)})
					p.SetText(e.Control, panel.Text{Title: fmt.Sprintf("#%d", e.Control), Line1: orDefault(e.Edge.String(), "press")})
				case panel.Release:
					idle(p, e.Control)
				case panel.Turn:
					turns[e.Control] += e.Value
					p.SetText(e.Control, panel.Text{Title: fmt.Sprintf("#%d", e.Control), Line1: fmt.Sprintf("%+d", turns[e.Control])})
				}
			}
		}
	}
}

// idle shows a control's number on its display and dims its LED.
func idle(p *panel.Panel, id uint32) {
	p.SetLED(id, panel.LED{Brightness: panel.Dim, Color: panel.White})
	p.SetText(id, panel.Text{Title: "Control", Label: true, Line1: fmt.Sprintf("#%d", id)})
}

func edgeColor(e panel.Edge) panel.Color {
	switch e {
	case panel.EdgeTop:
		return panel.Blue
	case panel.EdgeLeft:
		return panel.Yellow
	case panel.EdgeBottom:
		return panel.Green
	case panel.EdgeRight:
		return panel.Red
	case panel.EdgeEncoder:
		return panel.Purple
	}
	return panel.White
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func describe(p *panel.Panel) {
	info := p.Info()
	encoding := "ASCII"
	if info.Binary {
		encoding = "binary"
	}
	fmt.Printf("\nConnected: %s, serial %s", info.Model, info.Serial)
	if info.Name != "" {
		fmt.Printf(", name %q", info.Name)
	}
	if info.Version != "" {
		fmt.Printf(", version %s", info.Version)
	}
	fmt.Printf(" (%s encoding)\n\n", encoding)

	// Top to bottom, left to right, as the controls sit on the panel.
	controls := p.Controls()
	sort.SliceStable(controls, func(i, j int) bool {
		if controls[i].Y != controls[j].Y {
			return controls[i].Y < controls[j].Y
		}
		return controls[i].X < controls[j].X
	})
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tKIND\tLABEL\tDISPLAY\tLED\tPOSITION (mm)\tDESCRIPTION")
	for _, c := range controls {
		kind := c.Kind.String()
		if c.Push {
			kind += "+push"
		}
		display := "-"
		if d := c.Display; d != nil {
			display = fmt.Sprintf("%dx%d %s", d.W, d.H, orDefault(d.Type, "mono"))
		}
		note := ""
		if !c.Available {
			note = " (disabled)"
		}
		fmt.Fprintf(w, "#%d\t%s\t%s\t%s\t%s\t%.0f, %.0f\t%s%s\n",
			c.ID, kind, c.Label, display, orDefault(c.Output, "-"), float64(c.X)/10, float64(c.Y)/10, c.Desc, note)
	}
	w.Flush()
	fmt.Println()
}

func writeDump(p *panel.Panel, file string) error {
	topoJSON, svg := p.Topology()
	out, err := json.MarshalIndent(struct {
		Info        panel.Info
		Controls    []panel.Control
		Topology    json.RawMessage
		TopologySVG string
	}{p.Info(), p.Controls(), json.RawMessage(topoJSON), svg}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(out, '\n'), 0o644)
}

func fakePanel(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("fakepanel", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:9923", "`address` to listen on")
	fs.Parse(args)

	fake, err := paneltest.Listen(*listen)
	if err != nil {
		return err
	}
	defer fake.Close()
	fmt.Printf("Fake Quick Pad listening on %s (Ctrl-C to stop).\n", fake.Addr())
	fmt.Println("Type panel lines to send them to connected clients, for example: HWC#3.4=Down")

	lines := make(chan string)
	go func() {
		var line string
		for {
			if _, err := fmt.Scanln(&line); err != nil {
				return
			}
			lines <- line
		}
	}()
	seen := 0
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case line := <-lines:
			fake.Send(line)
		case <-tick.C:
			received := fake.Received()
			for _, l := range received[seen:] {
				fmt.Println("  <-", l)
			}
			seen = len(received)
		}
	}
}
