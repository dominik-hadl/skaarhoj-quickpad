package panel_test

import (
	"context"
	"testing"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel/paneltest"
)

// Connecting takes a couple of seconds because the encoding is probed first.
const timeout = 8 * time.Second

func next(t *testing.T, p *panel.Panel) panel.Event {
	t.Helper()
	select {
	case e := <-p.Events():
		return e
	case <-time.After(timeout):
		t.Fatal("timed out waiting for a panel event")
		return panel.Event{}
	}
}

func expect(t *testing.T, p *panel.Panel, want panel.Event) {
	t.Helper()
	if got := next(t, p); got != want {
		t.Fatalf("event = %+v, want %+v", got, want)
	}
}

func TestPanel(t *testing.T) {
	fake, err := paneltest.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()

	p := panel.New(fake.Addr(), nil)
	// Feedback set before the panel is connected must arrive once it is.
	p.SetLED(7, panel.LED{Brightness: panel.Dim, Color: panel.Green})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(timeout):
			t.Error("Run did not return after cancel")
		}
	}()

	expect(t, p, panel.Event{Kind: panel.Connected})

	t.Run("describes the panel", func(t *testing.T) {
		info := p.Info()
		if info.Model != "SK_QUICKPAD" || info.Serial != "000000" || info.Binary {
			t.Errorf("info = %+v", info)
		}
		controls := p.Controls()
		if len(controls) != 16 {
			t.Fatalf("got %d controls, want 16", len(controls))
		}
		btn, enc, section := controls[0], controls[6], controls[12]
		if section.Kind != panel.KindOther || section.Display != nil || section.HasLED() {
			t.Errorf("section label = %+v", section)
		}
		if enc.Kind != panel.KindEncoder || !enc.Push || enc.Display == nil || !enc.HasLED() {
			t.Errorf("encoder = %+v", enc)
		}
		if btn.Kind != panel.KindFourWay || btn.Display == nil || btn.Display.W != 64 || btn.Display.H != 32 || !btn.Available {
			t.Errorf("button = %+v", btn)
		}
	})

	t.Run("sends remembered feedback once the control is announced", func(t *testing.T) {
		if !fake.WaitFor(timeout, "HWC#7=5", "HWCc#7=204") {
			t.Fatalf("received %q", fake.Received())
		}
		fake.Send("HWC#12=Up") // by now the whole map has been processed
		expect(t, p, panel.Event{Kind: panel.Release, Control: 12})
		if got := fake.Received(); len(got) != 2 {
			t.Errorf("feedback was sent more than once: %q", got)
		}
	})

	t.Run("translates events", func(t *testing.T) {
		fake.Send("HWC#3.4=Down")
		fake.Send("HWC#3.4=Up")
		fake.Send("HWC#7=Enc:-2")
		fake.Send("HWC#7.16=Down")
		fake.Send("HWC#12=Down")
		expect(t, p, panel.Event{Kind: panel.Press, Control: 3, Edge: panel.EdgeBottom})
		expect(t, p, panel.Event{Kind: panel.Release, Control: 3, Edge: panel.EdgeBottom})
		expect(t, p, panel.Event{Kind: panel.Turn, Control: 7, Value: -2})
		expect(t, p, panel.Event{Kind: panel.Press, Control: 7, Edge: panel.EdgeEncoder})
		expect(t, p, panel.Event{Kind: panel.Press, Control: 12})
	})

	t.Run("sends feedback once", func(t *testing.T) {
		fake.Reset()
		p.SetLED(3, panel.LED{Brightness: panel.On, Color: panel.Red})
		p.SetText(3, panel.Text{Title: "Transport", Label: true, Line1: "PLAY"})
		if !fake.WaitFor(timeout, "HWC#3=4", "HWCc#3=240", "HWCt#3=|||Transport|1|PLAY") {
			t.Fatalf("received %q", fake.Received())
		}
		fake.Reset()
		p.SetLED(3, panel.LED{Brightness: panel.On, Color: panel.Red})
		p.SetText(3, panel.Text{Title: "Transport", Label: true, Line1: "PLAY"})
		p.SetText(4, panel.Text{}) // a marker to wait for
		if !fake.WaitFor(timeout, "HWCt#4=") {
			t.Fatalf("received %q", fake.Received())
		}
		if got := fake.Received(); len(got) != 1 {
			t.Errorf("unchanged feedback was sent again: %q", got)
		}
	})

	t.Run("keeps text within the ASCII limits", func(t *testing.T) {
		fake.Reset()
		p.SetText(5, panel.Text{Title: "Sélection|x", Line1: "abcdefghijklmnopqrstuvwxyz0123456789", Line2: "abcdefghijklmnopqrstuvwxyz0123456789"})
		deadline := time.Now().Add(timeout)
		for len(fake.Received()) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		got := fake.Received()
		if len(got) != 1 {
			t.Fatalf("received %q", got)
		}
		const prefix = "HWCt#5="
		if len(got[0])-len(prefix) > 63 {
			t.Errorf("text command is %d characters: %q", len(got[0])-len(prefix), got[0])
		}
		if want := "HWCt#5=|||S?lection/x||"; got[0][:len(want)] != want {
			t.Errorf("got %q, want prefix %q", got[0], want)
		}
	})

	t.Run("draws a meter as a scale", func(t *testing.T) {
		for _, tc := range []struct {
			text panel.Text
			want string
		}{
			{panel.Text{Title: "Push: arm", Line1: "Vocals", Meter: panel.Meter{Show: true, Level: 20, Mark: 26}},
				"HWCt#6=20|7||Push: arm||Vocals||||1|0|32|0|26"},
			// No marker, and a level beyond the end of the bar.
			{panel.Text{Line1: "Vocals", Meter: panel.Meter{Show: true, Level: 99}},
				"HWCt#6=32|7||||Vocals||||1|0|32|0|32"},
			// An empty meter is still drawn.
			{panel.Text{Title: "Level", Label: true, Meter: panel.Meter{Show: true, Mark: 26}},
				"HWCt#6=0|7||Level|1|||||1|0|32|0|26"},
		} {
			fake.Reset()
			p.SetText(6, tc.text)
			if !fake.WaitFor(timeout, tc.want) {
				t.Errorf("received %q, want %q", fake.Received(), tc.want)
			}
		}

		// The numbers of the meter leave less room for the texts.
		fake.Reset()
		long := "abcdefghijklmnopqrstuvwxyz0123456789"
		p.SetText(6, panel.Text{Title: long, Line1: long, Line2: long, Meter: panel.Meter{Show: true, Level: 32, Mark: 31}})
		deadline := time.Now().Add(timeout)
		for len(fake.Received()) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		got := fake.Received()
		if len(got) != 1 || len(got[0])-len("HWCt#6=") > 63 || len(got[0])-len("HWCt#6=") < 58 {
			t.Errorf("a long text with a meter should fill the 63 characters and no more: %q", got)
		}
	})

	t.Run("holds feedback back while the panel is busy", func(t *testing.T) {
		fake.Reset()
		fake.Send("BSY")
		fake.Send("HWC#12=Up") // wait until BSY is processed
		expect(t, p, panel.Event{Kind: panel.Release, Control: 12})
		p.SetLED(9, panel.LED{Brightness: panel.On, Color: panel.Blue})
		p.SetLED(9, panel.LED{Brightness: panel.On, Color: panel.Yellow})
		time.Sleep(200 * time.Millisecond)
		if got := fake.Received(); len(got) != 0 {
			t.Fatalf("feedback sent to a busy panel: %q", got)
		}
		fake.Send("RDY")
		if !fake.WaitFor(timeout, "HWC#9=4", "HWCc#9=252") {
			t.Fatalf("received %q", fake.Received())
		}
		if got := fake.Received(); len(got) != 2 {
			t.Errorf("only the latest feedback should be sent: %q", got)
		}
	})

	t.Run("reconnects and restores feedback", func(t *testing.T) {
		fake.Reset()
		fake.DropClients()
		expect(t, p, panel.Event{Kind: panel.Disconnected})
		expect(t, p, panel.Event{Kind: panel.Connected})
		if !fake.WaitFor(timeout, "HWC#7=5", "HWC#3=4", "HWCc#3=240", "HWCt#3=|||Transport|1|PLAY") {
			t.Errorf("received %q", fake.Received())
		}
	})

	t.Run("restores feedback when a control comes back", func(t *testing.T) {
		fake.Send("map=3:0")
		fake.Send("HWC#12=Up") // wait until the map line is processed
		expect(t, p, panel.Event{Kind: panel.Release, Control: 12})
		if c := p.Controls()[2]; c.Available {
			t.Errorf("control 3 still available: %+v", c)
		}
		fake.Reset()
		fake.Send("map=3:3")
		if !fake.WaitFor(timeout, "HWC#3=4", "HWCc#3=240", "HWCt#3=|||Transport|1|PLAY") {
			t.Errorf("received %q", fake.Received())
		}
	})
}
