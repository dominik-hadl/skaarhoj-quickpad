package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/reaper"
	"github.com/dominik-hadl/skaarhoj-quickpad/profiles"
)

// reaperDevices returns the OSC device REAPER needs for each target of the
// configuration that is REAPER. host is where REAPER reaches quickpad.
func reaperDevices(cfg *config.Config, host string) ([]reaper.Device, error) {
	var devices []reaper.Device
	for _, name := range targetNames(cfg) {
		t := cfg.Targets[name]
		if t.App != "reaper" {
			continue
		}
		receive, err := port(t.Send)
		if err != nil {
			return nil, fmt.Errorf("targets.%s.send: %w", name, err)
		}
		send, err := port(t.Listen)
		if err != nil {
			return nil, fmt.Errorf("targets.%s.listen: %w", name, err)
		}
		devices = append(devices, reaper.Device{
			Name:        "Quickpad",
			ReceivePort: receive,
			SendHost:    host,
			SendPort:    send,
			Pattern:     profiles.ReaperOSCName,
		})
	}
	return devices, nil
}

func port(addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(p)
}

func setup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	file := fs.String("config", "", "configuration `file`")
	dir := fs.String("reaper-dir", "", "REAPER's resource `folder` (the one with reaper.ini), if it is not in the usual place")
	host := fs.String("host", "127.0.0.1", "`address` of the computer that runs quickpad, as seen from REAPER")
	force := fs.Bool("force", false, "do it even though REAPER seems to be running")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return errors.New("setup takes no arguments, only options")
	}
	cfg, from, err := loadConfig(*file)
	if err != nil {
		return err
	}
	devices, err := reaperDevices(cfg, *host)
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return fmt.Errorf("%s has no target with \"app: reaper\", so there is nothing to set up", from)
	}
	if *dir == "" {
		if *dir, err = reaper.ResourceDir(); err != nil {
			return err
		}
	}
	if !*force && reaper.Running() {
		return errors.New("REAPER is running. Quit it first: it saves its settings when it quits, which would undo the setup")
	}
	return install(*dir, devices)
}

func install(dir string, devices []reaper.Device) error {
	changed := false
	for _, d := range devices {
		done, err := reaper.Install(dir, d, profiles.ReaperOSC)
		if err != nil {
			return err
		}
		for _, line := range done {
			changed = true
			fmt.Println(line)
		}
	}
	if changed {
		fmt.Println("REAPER is set up. Start it, and leave quickpad running.")
	} else {
		fmt.Println("REAPER is set up already.")
	}
	return nil
}

// offerSetup checks whether REAPER on this computer is set up for the
// configuration, and offers to do it if not.
func offerSetup(cfg *config.Config) error {
	var local []reaper.Device
	devices, err := reaperDevices(cfg, "127.0.0.1")
	if err != nil {
		return err
	}
	for i, name := range reaperTargets(cfg) {
		// A REAPER on another computer is set up there.
		if host, _, err := net.SplitHostPort(cfg.Targets[name].Send); err == nil {
			if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
				local = append(local, devices[i])
			}
		}
	}
	if len(local) == 0 {
		return nil
	}
	dir, err := reaper.ResourceDir()
	if err != nil {
		return nil
	}
	missing := false
	for _, d := range local {
		ok, err := reaper.Installed(dir, d, profiles.ReaperOSC)
		if err != nil {
			return nil // no REAPER here, or unreadable settings: nothing to offer
		}
		missing = missing || !ok
	}
	if !missing {
		return nil
	}

	const hint = "REAPER is not set up for the panel yet. To do that: quickpad setup"
	if !isTerminal(os.Stdin) {
		fmt.Println(hint)
		return nil
	}
	in := bufio.NewReader(os.Stdin)
	fmt.Print("REAPER is not set up for the panel yet. Set it up now? [Y/n] ")
	answer, err := in.ReadString('\n')
	if err != nil {
		fmt.Println("\nLater: quickpad setup") // nobody there to answer
		return nil
	}
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "" && a != "y" && a != "yes" {
		fmt.Println("Not now. Later: quickpad setup")
		return nil
	}
	for reaper.Running() {
		fmt.Print("REAPER is running. Quit it (it saves its settings when it quits, which would undo the setup), then press Enter. ")
		if _, err := in.ReadString('\n'); err != nil {
			return nil
		}
	}
	return install(dir, local)
}

func reaperTargets(cfg *config.Config) []string {
	var names []string
	for _, name := range targetNames(cfg) {
		if cfg.Targets[name].App == "reaper" {
			names = append(names, name)
		}
	}
	return names
}
