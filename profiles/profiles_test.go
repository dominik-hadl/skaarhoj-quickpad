package profiles

import (
	"regexp"
	"testing"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/config"
)

// REAPER only knows the addresses in its pattern file, so everything the
// profile sends or shows must be in the one that is installed with it.
func TestReaperPatternFileCoversTheProfile(t *testing.T) {
	cfg, err := config.Parse(Reaper)
	if err != nil {
		t.Fatal(err)
	}
	addresses := map[string]bool{}
	for _, target := range cfg.Targets {
		if target.App != "reaper" {
			t.Errorf("the target is not marked as REAPER, so setup would skip it")
		}
		for _, m := range target.Start {
			addresses[m.Send] = true
		}
	}
	note := func(controls map[uint32]config.Control) {
		for _, ctl := range controls {
			for _, a := range []string{ctl.TitleFrom, ctl.TextFrom, ctl.Text2From} {
				addresses[a] = true
			}
			if ctl.LED != nil {
				addresses[ctl.LED.When] = true
			}
			if ctl.Turn != nil {
				addresses[ctl.Turn.Adjust] = true
			}
			for _, a := range ctl.Actions() {
				addresses[a.Send] = true
				addresses[a.Toggle] = true
			}
		}
	}
	note(cfg.Global)
	for _, p := range cfg.Pages {
		note(p.Controls)
	}
	delete(addresses, "")
	if len(addresses) < 10 {
		t.Fatalf("only %d addresses found in the profile", len(addresses))
	}
	for address := range addresses {
		// A pattern is a type letter followed by the address: "t/play".
		pattern := regexp.MustCompile(`(?m)\s[a-z]` + regexp.QuoteMeta(address) + `(\s|$)`)
		if !pattern.Match(ReaperOSC) {
			t.Errorf("%s is not in %s.ReaperOSC", address, ReaperOSCName)
		}
	}
}
