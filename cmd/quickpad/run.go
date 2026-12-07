package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/discover"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/engine"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/target"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/target/osctarget"
	"github.com/dominik-hadl/skaarhoj-quickpad/profiles"
)

const configName = "quickpad.yaml"

// loadConfig reads the named configuration file. Without a name it is
// quickpad.yaml from the current folder or from the folder of the program,
// or else the built-in configuration.
func loadConfig(file string) (cfg *config.Config, from string, err error) {
	if file == "" {
		candidates := []string{configName}
		if exe, err := os.Executable(); err == nil {
			candidates = append(candidates, filepath.Join(filepath.Dir(exe), configName))
		}
		for _, candidate := range candidates {
			if _, err := os.Stat(candidate); err == nil {
				file = candidate
				break
			}
		}
	}
	if file == "" {
		cfg, err = config.Parse(profiles.Reaper)
		return cfg, "the built-in REAPER configuration", err
	}
	cfg, err = config.Load(file)
	return cfg, file, err
}

func run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	file := fs.String("config", "", "configuration `file`")
	verbose := fs.Bool("verbose", false, "log every panel event, command and reported value")
	noSetup := fs.Bool("no-setup", false, "do not check whether REAPER is set up")
	fs.Parse(args)
	if fs.NArg() > 1 {
		return fmt.Errorf("run takes at most one panel address")
	}
	cfg, from, err := loadConfig(*file)
	if err != nil {
		return err
	}
	if fs.NArg() == 1 {
		cfg.Panel = fs.Arg(0)
	}
	fmt.Printf("quickpad %s, using %s\n", version, from)

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	if !*noSetup {
		if err := offerSetup(cfg); err != nil {
			return err
		}
	}

	targets := map[string]target.Target{}
	for _, name := range targetNames(cfg) {
		t := cfg.Targets[name]
		osc, err := osctarget.New(t.Send, t.Listen, logger)
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("target %s: %s is in use. Is quickpad running already?", name, t.Listen)
		}
		if err != nil {
			return fmt.Errorf("target %s: %w", name, err)
		}
		targets[name] = osc
		fmt.Printf("%s: sending to %s, listening on %s\n", name, t.Send, osc.LocalAddr())
	}

	addr := cfg.Panel
	if addr == "" || addr == "auto" {
		if addr, err = findPanel(ctx); err != nil {
			return err
		}
		if addr == "" {
			return nil // stopped while looking
		}
	}
	addr = panelAddr(addr)
	fmt.Printf("Panel: %s (Ctrl-C to stop)\n", addr)

	// The panel and the targets outlive the engine for a moment, so that it
	// can blank the panel on the way out.
	ioCtx, stopIO := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	p := panel.New(addr, logger)
	wg.Go(func() { p.Run(ioCtx) })
	for name, t := range targets {
		wg.Go(func() {
			if err := t.Run(ioCtx); err != nil {
				logger.Error("target stopped", "target", name, "err", err)
			}
		})
	}
	engine.New(cfg, p, targets, logger).Run(ctx)
	time.Sleep(settle)
	stopIO()
	wg.Wait()
	return nil
}

func targetNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Targets))
	for name := range cfg.Targets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// findPanel looks for a panel on the local network until there is one. It
// returns "" when ctx ends first.
func findPanel(ctx context.Context) (string, error) {
	fmt.Println("Looking for the panel on the local network ...")
	for told := false; ; {
		found, err := discover.Find(ctx)
		if ctx.Err() != nil {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if len(found) > 0 {
			fmt.Println("Found", found[0])
			if len(found) > 1 {
				fmt.Println("There are more panels. To use another one, give its address:")
				for _, p := range found[1:] {
					fmt.Println("  quickpad", p.Addr, "  #", p)
				}
			}
			return found[0].Addr, nil
		}
		if !told {
			told = true
			fmt.Println("None found yet. Is the panel on, on the same network as this computer, and in")
			fmt.Println("Blue Pill mode? Still looking; or give its address: quickpad 192.168.1.50")
		}
		select {
		case <-ctx.Done():
			return "", nil
		case <-time.After(3 * time.Second):
		}
	}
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
