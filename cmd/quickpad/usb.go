package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/usbconsole"
)

// usb shows what a UniSketch panel reports on its USB console while it
// starts, and can switch it to Blue Pill mode from there.
func usb(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("usb", flag.ExitOnError)
	port := fs.String("port", "", "serial `port` of the panel, if there are several")
	bluePill := fs.Bool("bluepill", false, "switch the panel to Blue Pill mode")
	restart := fs.Bool("restart", false, "restart the panel to see how it starts; that may switch Blue Pill mode off")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return errors.New("usb takes no arguments, only options")
	}

	if *port == "" {
		found, err := usbPort()
		if err != nil {
			return err
		}
		*port = found
	}

	switch {
	case *bluePill:
		fmt.Printf("Opening %s to switch Blue Pill mode on. The panel restarts for that; it takes up to a minute.\n\n", *port)
	case *restart:
		fmt.Printf("Opening %s to restart the panel and see how it starts; it takes up to a minute.\n\n", *port)
	default:
		fmt.Printf("Opening %s.\n\n", *port)
	}
	open := usbconsole.Port(*port)
	console, err := open()
	if err != nil {
		return fmt.Errorf("%s: %w (is another program using it, such as the SKAARHOJ Firmware Updater?)", *port, err)
	}

	report, err := usbconsole.Run(ctx, console, open, usbconsole.Options{
		Restart:  *restart,
		BluePill: *bluePill,
		Output:   indented{os.Stdout},
	})
	fmt.Println()
	if err != nil {
		return err
	}
	for _, line := range usbSummary(report) {
		fmt.Println(line)
	}
	return nil
}

// usbPort finds the one USB serial port that may be the panel. Its error
// says what to do when there is none, or more than one.
func usbPort() (string, error) {
	ports, err := usbconsole.Ports(runtime.GOOS)
	if err != nil {
		return "", err
	}
	switch len(ports) {
	case 0:
		return "", errors.New("no USB serial port found. Connect the panel's USB port to this computer, with a cable that carries data and not only power")
	case 1:
		return ports[0], nil
	}
	return "", fmt.Errorf("there are several USB serial ports. Say which is the panel:\n  quickpad usb -port %s", strings.Join(ports, "\n  quickpad usb -port "))
}

// bluePillOverUSB switches the panel on a USB serial port to Blue Pill mode
// and says in sentences how that went. What the panel prints goes to
// standard output.
func bluePillOverUSB(ctx context.Context, port string) ([]string, error) {
	open := usbconsole.Port(port)
	console, err := open()
	if err != nil {
		return nil, fmt.Errorf("%s: %w (is another program using it, such as the SKAARHOJ Firmware Updater?)", port, err)
	}
	report, err := usbconsole.Run(ctx, console, open, usbconsole.Options{BluePill: true, Output: indented{os.Stdout}})
	if err != nil {
		return nil, err
	}
	return usbSummary(report), nil
}

// usbSummary says in sentences what the console told about the panel.
func usbSummary(r usbconsole.Report) []string {
	const (
		check  = "It is if Quickpad finds the panel on the network."
		needs  = "The command needs UniSketch 2.5.14 or later."
		missed = "not all of what it printed while starting was caught"
		how    = "To switch it on: quickpad usb -bluepill"
	)
	var out []string
	switch {
	case !r.Recognised:
		return []string{"Nothing that a SKAARHOJ panel prints was seen. Is this the right port, and is the panel a UniSketch one?"}
	case r.Sent && r.BluePill:
		out = append(out, "Blue Pill mode is switched on.")
	case r.BluePill:
		out = append(out, "The panel is in Blue Pill mode.")
	case r.Sent && !r.Restarted:
		out = append(out, "The command was sent, but the panel did not react to it. "+needs)
	case r.Sent && (!r.Started || r.Gap):
		out = append(out, "The command was sent and the panel restarted, but "+missed+", so it is not confirmed that Blue Pill mode is on. "+check)
	case r.Sent:
		out = append(out, "The command was sent and the panel restarted, but it did not announce Blue Pill mode. "+needs)
	case r.Running:
		return []string{
			"This is a SKAARHOJ panel, and it is running. Whether it is in Blue Pill mode, it only says when it starts.",
			"  " + how,
			"  To restart it and look: quickpad usb -restart   (a restart may switch Blue Pill mode off)",
			"  " + check,
		}
	case !r.Started || r.Gap:
		out = append(out, "The panel restarted, but "+missed+", so it is not known whether it is in Blue Pill mode. "+check+" "+how)
	default:
		out = append(out, "The panel is not in Blue Pill mode: it started as a panel with its own configuration. "+how)
	}
	switch {
	case r.NoAddress:
		out = append(out, "The panel has no network address: it asked for one and got none, as there is no router on its network. "+
			"Connect it to a network with one, or let Quickpad give it one (in the app: Settings > Panel on a Direct Cable; here: quickpad -direct).")
	case r.Address != "" && r.BluePill:
		out = append(out, "Its network address is "+r.Address+".")
	case r.Address != "":
		out = append(out, "Its network address is "+r.Address+", for its own configuration; in Blue Pill mode it takes one from a router instead.")
	}
	return out
}

// indented sets off what the panel prints from what quickpad says.
type indented struct{ w *os.File }

func (i indented) Write(p []byte) (int, error) {
	for _, line := range strings.SplitAfter(string(p), "\n") {
		if line != "" {
			fmt.Fprint(i.w, "    ", line)
		}
	}
	return len(p), nil
}
