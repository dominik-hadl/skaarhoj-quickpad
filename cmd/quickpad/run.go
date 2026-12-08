package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/direct"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/discover"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/service"
)

const configName = "quickpad.yaml"

// configFiles are the places to look for a configuration file: the named
// one, or else quickpad.yaml in the current folder and in the folder of the
// program.
func configFiles(named string) ([]string, error) {
	if named != "" {
		if _, err := os.Stat(named); err != nil {
			return nil, err
		}
		return []string{named}, nil
	}
	files := []string{configName}
	if exe, err := os.Executable(); err == nil {
		files = append(files, filepath.Join(filepath.Dir(exe), configName))
	}
	return files, nil
}

func run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	file := fs.String("config", "", "configuration `file`")
	verbose := fs.Bool("verbose", false, "log every panel event, command and reported value")
	noSetup := fs.Bool("no-setup", false, "do not check whether REAPER is set up")
	cable := fs.Bool("direct", false, "give the panel its address: for a panel on a cable to this computer, without a router")
	devices := fs.String("device", "", "with -direct: hardware `addresses` of devices that get an address too, with commas between them")
	fs.Parse(args)
	if fs.NArg() > 1 {
		return fmt.Errorf("run takes at most one panel address")
	}
	files, err := configFiles(*file)
	if err != nil {
		return err
	}
	cfg, from, err := service.LoadConfig(files)
	if err != nil {
		return err
	}
	fmt.Printf("quickpad %s, using %s\n", version, from)
	if !*noSetup {
		if err := offerSetup(cfg); err != nil {
			return err
		}
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	var giver *direct.Service
	if *cable {
		fmt.Println("Giving the panel its address wherever this computer has a network without a router.")
		file := ""
		if dir, err := os.UserCacheDir(); err == nil {
			file = filepath.Join(dir, "quickpad", directFile)
		}
		giver = direct.New(logger, file)
		for _, mac := range strings.FieldsFunc(*devices, func(r rune) bool { return r == ',' || r == ' ' }) {
			hw, err := net.ParseMAC(mac)
			if err != nil {
				return fmt.Errorf("-device: %w", err)
			}
			giver.Choose(hw.String(), true)
		}
		var mu sync.Mutex
		var before direct.State
		giver.OnChange = func() {
			mu.Lock()
			defer mu.Unlock()
			now := giver.State()
			for _, line := range directNews(before, now) {
				fmt.Println(line)
			}
			before = now
		}
		go giver.Run(ctx)
	} else if *devices != "" {
		return errors.New("-device only goes with -direct")
	}
	var last service.State
	return service.Run(ctx, service.Options{
		ConfigFiles: files,
		Panel:       fs.Arg(0),
		Cable:       giver,
		Logger:      logger,
		OnState: func(s service.State) {
			report(last, s)
			last = s
		},
	})
}

// directNews says what changed about giving out addresses.
func directNews(old, s direct.State) []string {
	var out []string
	if s.Problem != "" && s.Problem != old.Problem {
		out = append(out, "Cannot give the panel an address: "+s.Problem)
	}
	if links := strings.Join(s.Links, ", "); links != strings.Join(old.Links, ", ") {
		if links == "" {
			out = append(out, "No network without a router any more.")
		} else {
			out = append(out, "No router on "+links+": giving out addresses there.")
		}
	}
	had := map[string]direct.Device{}
	for _, d := range old.Devices {
		had[d.MAC] = d
	}
	for _, d := range s.Devices {
		was, known := had[d.MAC]
		switch {
		case d.IP != nil && !d.IP.Equal(was.IP):
			out = append(out, fmt.Sprintf("%s has the address %s on %s.", deviceName(d), d.IP, d.Link.Name))
		case d.IP == nil && d.Asking && !d.Allowed && !(known && was.Asking):
			out = append(out, fmt.Sprintf("%s asks for an address and gets none: it is not known as a panel. If it is one, start again with -device %s", deviceName(d), d.MAC))
		}
	}
	return out
}

// deviceName is what to call a device that asked for an address.
func deviceName(d direct.Device) string {
	name := "The device " + d.MAC
	if d.Panel {
		name = "The panel " + d.MAC
	}
	if d.Name != "" {
		name += " (" + d.Name + ")"
	}
	return name
}

// directFile is where the devices that asked for an address are remembered.
const directFile = "direct-cable-devices.json"

// report prints what changed between two states of the service.
func report(old, s service.State) {
	switch {
	case s.Phase == service.Searching && old.Phase != service.Searching:
		fmt.Println("Looking for the panel on the local network ...")
	case s.Blocked && !old.Blocked:
		fmt.Println("The system does not let quickpad reach the local network. On a Mac, allow it")
		fmt.Println("(or the terminal app) under System Settings > Privacy & Security > Local Network.")
	case s.Phase == service.Searching && s.Searched == 1 && old.Searched == 0:
		fmt.Println("None found yet. Is the panel on, on the same network as this computer, and in")
		fmt.Println("Blue Pill mode? Still looking; or give its address: quickpad 192.168.1.50")
	case s.Phase == service.Searching && s.Panel != "" && old.Panel == "":
		fmt.Println("Found a panel at", s.Panel)
		if len(s.Others) > 0 {
			fmt.Println("There are more panels. To use another one, give its address:")
			for _, p := range s.Others {
				fmt.Println("  quickpad", p.Addr, "  #", p)
			}
		}
	case s.Phase == service.Connecting && old.Phase != service.Connecting && old.Phase != service.Connected:
		fmt.Printf("Panel: %s (Ctrl-C to stop)\n", s.Panel)
	}
}

func targetNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Targets))
	for name := range cfg.Targets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func find(ctx context.Context) error {
	found, err := discover.Find(ctx)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return errors.New("no panel found on the local network")
	}
	for _, p := range found {
		fmt.Println(p)
	}
	return nil
}
