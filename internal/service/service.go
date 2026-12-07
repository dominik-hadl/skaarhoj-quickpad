// Package service runs a configuration from start to end: it reads the
// configuration, opens the applications, finds the panel and runs the engine
// between them. The command line tool and the menu bar app both use it.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sort"
	"strconv"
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

const (
	// settle is how long to wait after the last feedback before
	// disconnecting, so that the panel has taken it.
	settle = 300 * time.Millisecond
	// How long to wait between looks for a panel.
	searchPause = 3 * time.Second
	// A panel that was found by looking for it, and has been gone for this
	// long, is looked for again: its address may have changed.
	lostAfter = 20 * time.Second
)

// BuiltIn is how State.Config names the built-in configuration.
const BuiltIn = "the built-in REAPER configuration"

// Phase is how far the service has come.
type Phase int

const (
	Starting   Phase = iota
	Searching        // looking for a panel on the local network
	Connecting       // the address is known, the panel is not there (yet)
	Connected
)

// State is what there is to show about a running service.
type State struct {
	// Config is the configuration file in use, or BuiltIn.
	Config string
	Phase  Phase
	// Searched counts the looks for a panel that found none.
	Searched int
	// Blocked says that the system does not let the program reach the local
	// network, so that looking is in vain.
	Blocked bool
	// Panel is the address of the panel, once known.
	Panel string
	// PanelInfo describes the panel, once connected.
	PanelInfo panel.Info
	// Others are further panels that were found.
	Others []discover.Panel
	// Reporting says whether every application has reported something.
	Reporting bool
	// Page is the name of the page the panel shows.
	Page string
}

// Options say what to run.
type Options struct {
	// ConfigFiles are the places to look for a configuration file. The first
	// that exists is used, and the built-in configuration if none does.
	ConfigFiles []string
	// Panel replaces the panel address of the configuration.
	Panel  string
	Logger *slog.Logger
	// OnState, if set, is called whenever the state changes. Calls do not
	// overlap. It must not block.
	OnState func(State)
}

// LoadConfig reads the first of the files that exists, or the built-in
// configuration if none does, and says which it was.
func LoadConfig(files []string) (*config.Config, string, error) {
	for _, file := range files {
		if _, err := os.Stat(file); err == nil {
			cfg, err := config.Load(file)
			return cfg, file, err
		}
	}
	cfg, err := config.Parse(profiles.Reaper)
	return cfg, BuiltIn, err
}

// PanelAddr adds the Raw Panel port to an address without one.
func PanelAddr(addr string) string {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return net.JoinHostPort(addr, strconv.Itoa(discover.Port))
	}
	return addr
}

type service struct {
	opts Options
	log  *slog.Logger

	mu    sync.Mutex
	state State
}

func (s *service) snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *service) update(change func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.state)
	if s.opts.OnState != nil {
		state := s.state
		state.Others = append([]discover.Panel(nil), state.Others...)
		s.opts.OnState(state)
	}
}

// Run runs the service until ctx ends. It returns an error when it cannot
// start: a broken configuration, or a port that is taken.
func Run(ctx context.Context, opts Options) error {
	s := &service{opts: opts, log: opts.Logger}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}

	cfg, from, err := LoadConfig(opts.ConfigFiles)
	if err != nil {
		return err
	}
	s.update(func(st *State) { st.Config = from })

	targets := map[string]target.Target{}
	ioCtx, stopIO := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() { stopIO(); wg.Wait() }()
	names := make([]string, 0, len(cfg.Targets))
	for name := range cfg.Targets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t := cfg.Targets[name]
		osc, err := osctarget.New(t.Send, t.Listen, s.log)
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("target %s: %s is in use. Is quickpad running already?", name, t.Listen)
		}
		if err != nil {
			return fmt.Errorf("target %s: %w", name, err)
		}
		targets[name] = osc
		s.log.Info("application", "target", name, "sending to", t.Send, "listening on", osc.LocalAddr().String())
		wg.Go(func() {
			if err := osc.Run(ioCtx); err != nil {
				s.log.Error("target stopped", "target", name, "err", err)
			}
		})
	}

	fixed := cfg.Panel
	if opts.Panel != "" {
		fixed = opts.Panel
	}
	if fixed == "auto" {
		fixed = ""
	}
	for ctx.Err() == nil {
		addr := fixed
		if addr == "" {
			if addr = s.search(ctx); addr == "" {
				break
			}
		}
		s.session(ctx, cfg, targets, PanelAddr(addr), fixed == "")
	}
	return nil
}

// search looks for a panel on the local network until there is one. It
// returns "" when ctx ends first.
func (s *service) search(ctx context.Context) string {
	s.update(func(st *State) { *st = State{Config: st.Config, Phase: Searching} })
	for {
		found, err := discover.Find(ctx)
		if ctx.Err() != nil {
			return ""
		}
		blocked := errors.Is(err, discover.ErrBlocked)
		if err != nil && (!blocked || !s.snapshot().Blocked) {
			s.log.Warn("cannot look for panels", "err", err)
		}
		if len(found) > 0 {
			s.update(func(st *State) { st.Panel, st.Others = found[0].Addr, found[1:] })
			s.log.Info("panel found", "panel", found[0].String())
			return found[0].Addr
		}
		s.update(func(st *State) { st.Searched, st.Blocked = st.Searched+1, blocked })
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(searchPause):
		}
	}
}

// session runs the engine on the panel at addr until ctx ends or, if the
// address was found by looking for it, the panel has been gone for a while.
func (s *service) session(ctx context.Context, cfg *config.Config, targets map[string]target.Target, addr string, found bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.update(func(st *State) { st.Phase, st.Panel = Connecting, addr })

	ioCtx, stopIO := context.WithCancel(context.Background())
	done := make(chan struct{})
	p := panel.New(addr, s.log)
	go func() { p.Run(ioCtx); close(done) }()
	// The panel outlives the engine for a moment, so that the engine can
	// blank it on the way out.
	defer func() { time.Sleep(settle); stopIO(); <-done }()

	var lost *time.Timer
	if found {
		lost = time.AfterFunc(lostAfter, func() {
			s.log.Warn("the panel is gone, looking for it again", "address", addr)
			cancel()
		})
		defer lost.Stop()
	}
	e := engine.New(cfg, p, targets, s.log)
	e.OnState = func(es engine.State) {
		if lost != nil {
			if es.PanelConnected {
				lost.Stop()
			} else {
				lost.Reset(lostAfter)
			}
		}
		s.update(func(st *State) {
			st.Phase = Connecting
			if es.PanelConnected {
				st.Phase, st.PanelInfo = Connected, p.Info()
			}
			st.Reporting, st.Page = es.Reporting, es.Page
		})
	}
	e.Run(ctx)
}
