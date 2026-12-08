package usbconsole

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// The start of the user's Quick Pad (UniSketch 2.5.27) without and with Blue
// Pill mode, shortened. With it, the panel here has no router to ask.
const (
	bootHead = "(init 115200 baud)\n*****************************\nSKAARHOJ Controller Booting\n*****************************\n" +
		"SK_VERSION: v2.5.27\nSK_MODEL: SK_QUICKPAD\nSK_SERIAL: 123456\n"
	plainBoot = bootHead + "MAC address: 92:A1:DA:00:11:22\nIP address: 192.168.10.99\nSubnet mask: 255.255.255.0\n" +
		"mDNS Service started, announced for port 80\nsetup() Done\n-----------------------------\n"
	blueBoot = bootHead + "Blue Pill DIRECT MODE enabled\nMAC address: 92:A1:DA:00:11:22\nRequesting DHCP address... failed\n" +
		"IP address: 0.0.0.0\n*****\nBlue Pill DIRECT MODE enabled (DHCP + Raw Panel Server Mode on port 9923)\n*****\n" +
		"UNISKETCHTCPCLIENT (RawPanel): Server Mode = ON\nsetup() Done\n-----------------------------\n"
	// What the panel answers to the command, before it restarts.
	pillTaken = ".Blue Pill Mode enabled! (Raw Panel Server Mode), resetting..\n"
)

// fakePanel is a panel on USB: it prints its heartbeat, and how it starts
// when it is told to restart.
type fakePanel struct {
	startsOnOpen bool          // restarts when its console is opened, as some do
	blue         bool          // is in Blue Pill mode
	drops        bool          // goes away from USB while it restarts
	mute         bool          // prints nothing while it starts
	noDone       bool          // does not say when it has started
	bootDelay    time.Duration // is silent for so long before it starts to print
	needCR       bool          // only takes a carriage return as the end of a line
	deaf         bool          // takes no commands
	script       string        // not a panel: prints this and nothing else

	mu        sync.Mutex
	conn      *fakeConn
	awayUntil time.Time
	pending   []byte
	received  bytes.Buffer
}

func (p *fakePanel) open() (io.ReadWriteCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().Before(p.awayUntil) {
		return nil, errors.New("no such port")
	}
	r, w := io.Pipe()
	c := &fakeConn{panel: p, r: r, w: w, restart: make(chan struct{}, 1)}
	p.conn = c
	go c.print(p.startsOnOpen)
	p.startsOnOpen = false
	return c, nil
}

func (p *fakePanel) boot() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	text := plainBoot
	if p.blue {
		text = blueBoot
	}
	switch {
	case p.mute:
		return ""
	case p.noDone:
		return strings.Replace(text, bootDone+"\n", "", 1)
	}
	return text
}

func (p *fakePanel) sent() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.received.String()
}

// fakeConn is the console of the panel, opened once.
type fakeConn struct {
	panel   *fakePanel
	r       *io.PipeReader
	w       *io.PipeWriter
	restart chan struct{}
}

func (c *fakeConn) print(starting bool) {
	p := c.panel
	if p.script != "" {
		c.w.Write([]byte(p.script))
		return
	}
	for {
		if starting {
			time.Sleep(p.bootDelay)
			if _, err := c.w.Write([]byte(p.boot())); err != nil {
				return
			}
		}
		for starting = false; !starting; {
			select {
			case <-c.restart:
				starting = true
			case <-time.After(5 * time.Millisecond):
				if _, err := c.w.Write([]byte(".308\n")); err != nil {
					return
				}
			}
		}
	}
}

func (c *fakeConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (c *fakeConn) Close() error {
	c.w.Close()
	return c.r.Close()
}

func (c *fakeConn) Write(b []byte) (int, error) {
	p := c.panel
	p.mu.Lock()
	p.received.Write(b)
	restart, taken := false, false
	for _, ch := range b {
		if ch != '\r' && (ch != '\n' || p.needCR) {
			p.pending = append(p.pending, ch)
			continue
		}
		line := string(p.pending)
		p.pending = p.pending[:0]
		switch {
		case p.deaf || p.script != "":
		case line == BluePillCommand:
			p.blue, restart, taken = true, true, true
		case line == resetCommand:
			restart = true
		}
	}
	if restart && p.drops {
		p.awayUntil = time.Now().Add(30 * time.Millisecond)
		p.startsOnOpen = true
	}
	drops := p.drops
	p.mu.Unlock()
	if taken {
		// It says so, and restarts at once.
		c.w.Write([]byte(pillTaken))
	}
	switch {
	case restart && drops:
		c.w.Close()
	case restart:
		select {
		case c.restart <- struct{}{}:
		default:
		}
	}
	return len(b), nil
}

func TestRun(t *testing.T) {
	reopenEvery = 20 * time.Millisecond
	const reset, pill = "reset\n", BluePillCommand + "\n"

	const here, nowhere = "192.168.10.99", "0.0.0.0"
	for name, tc := range map[string]struct {
		panel    *fakePanel
		restart  bool
		bluePill bool
		want     Report
		wantErr  error
		wantSent string
		wantBlue bool
	}{
		"running: left alone": {
			want: Report{Recognised: true, Running: true},
		},
		"running: restart it to look": {
			restart:  true,
			want:     Report{Recognised: true, Restarted: true, Started: true, Address: here},
			wantSent: reset,
		},
		"switch it on": {
			bluePill: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, BluePill: true, Address: nowhere, NoAddress: true, Sent: true},
			wantSent: pill, wantBlue: true,
		},
		"switch it on, never mind the restart": {
			bluePill: true, restart: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, BluePill: true, Address: nowhere, NoAddress: true, Sent: true},
			wantSent: pill, wantBlue: true,
		},
		"USB goes away, as on the real one": {
			panel: &fakePanel{drops: true}, restart: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, Address: here},
			wantSent: reset,
		},
		"switch it on, USB goes away": {
			panel: &fakePanel{drops: true}, bluePill: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, BluePill: true, Address: nowhere, NoAddress: true, Sent: true},
			wantSent: pill, wantBlue: true,
		},
		"starts when opened": {
			panel: &fakePanel{startsOnOpen: true},
			want:  Report{Recognised: true, Started: true, Address: here},
		},
		"starts when opened, in Blue Pill mode": {
			panel: &fakePanel{startsOnOpen: true, blue: true}, bluePill: true,
			want:     Report{Recognised: true, Started: true, BluePill: true, Address: nowhere, NoAddress: true},
			wantBlue: true,
		},
		"starts when opened, switch it on": {
			panel: &fakePanel{startsOnOpen: true}, bluePill: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, BluePill: true, Address: nowhere, NoAddress: true, Sent: true},
			wantSent: pill, wantBlue: true,
		},
		"lines end with a carriage return": {
			panel: &fakePanel{needCR: true}, restart: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, Address: here},
			wantSent: reset + "\rreset\r\n",
		},
		"takes no commands": {
			panel: &fakePanel{deaf: true}, restart: true,
			want:     Report{Recognised: true, Running: true},
			wantSent: reset + "\rreset\r\n",
		},
		"takes no commands, switch it on": {
			panel: &fakePanel{deaf: true}, bluePill: true,
			want:     Report{Recognised: true, Sent: true},
			wantSent: pill + "\r" + BluePillCommand + "\r\n",
		},
		"silent for a while, then starts": {
			panel: &fakePanel{bootDelay: 400 * time.Millisecond}, restart: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, Address: here},
			wantSent: reset,
		},
		"does not say when it has started": {
			panel: &fakePanel{noDone: true, blue: true}, restart: true,
			want:     Report{Recognised: true, Restarted: true, Started: true, BluePill: true, Address: nowhere, NoAddress: true},
			wantSent: reset, wantBlue: true,
		},
		"USB goes away and the start is missed": {
			panel: &fakePanel{drops: true, mute: true}, bluePill: true,
			want:     Report{Recognised: true, Restarted: true, Gap: true, Sent: true},
			wantSent: pill, wantBlue: true,
		},
		"something else on the port": {
			panel: &fakePanel{script: "AT\nOK\n"}, bluePill: true,
			wantErr: ErrNotAPanel,
		},
		"nothing on the port": {
			panel:   &fakePanel{script: "\n"},
			wantErr: ErrNotAPanel,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			panel := tc.panel
			if panel == nil {
				panel = &fakePanel{}
			}
			port, err := panel.open()
			if err != nil {
				t.Fatal(err)
			}
			var shown bytes.Buffer
			got, err := Run(context.Background(), port, panel.open, Options{
				Restart: tc.restart, BluePill: tc.bluePill, Output: &shown,
				Listen: 300 * time.Millisecond, CommandWait: 300 * time.Millisecond, Quiet: 150 * time.Millisecond,
				StartTimeout: time.Second, Settle: 30 * time.Millisecond,
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Errorf("report = %+v, want %+v\n%s", got, tc.want, shown.String())
			}
			if sent := panel.sent(); sent != tc.wantSent {
				t.Errorf("sent %q, want %q", sent, tc.wantSent)
			}
			if strings.Contains(shown.String(), "308") {
				t.Errorf("the output shows the heartbeat:\n%s", shown.String())
			}
			if got.Started && !strings.Contains(shown.String(), bootStart) {
				t.Errorf("the output lacks what the panel printed:\n%s", shown.String())
			}
			panel.mu.Lock()
			defer panel.mu.Unlock()
			if panel.blue != tc.wantBlue {
				t.Errorf("Blue Pill mode = %v, want %v", panel.blue, tc.wantBlue)
			}
		})
	}
}

func TestHeartbeat(t *testing.T) {
	for line, want := range map[string]bool{
		"308": true, ".308": true, ". 309": true, "7.": true,
		"": false, "setup() Done": false, "IP = 0.0.0.0": false, "v2.5.27": false, "123456": false,
	} {
		if got := heartbeat.MatchString(line); got != want {
			t.Errorf("heartbeat(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestCandidates(t *testing.T) {
	mac := []string{"/dev/cu.Bluetooth-Incoming-Port", "/dev/cu.debug-console", "/dev/cu.usbmodem1101",
		"/dev/tty.usbmodem1101", "/dev/cu.usbserial-A50285BI", "/dev/cu.SLAB_USBtoUART", "/dev/cu.wlan-debug"}
	if got, want := candidates(mac, "darwin"), []string{"/dev/cu.SLAB_USBtoUART", "/dev/cu.usbmodem1101", "/dev/cu.usbserial-A50285BI"}; !reflect.DeepEqual(got, want) {
		t.Errorf("darwin: %v, want %v", got, want)
	}
	linux := []string{"/dev/ttyS0", "/dev/ttyACM0", "/dev/ttyUSB1"}
	if got, want := candidates(linux, "linux"), []string{"/dev/ttyACM0", "/dev/ttyUSB1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("linux: %v, want %v", got, want)
	}
	if got := candidates([]string{"COM3", "COM7"}, "windows"); len(got) != 2 {
		t.Errorf("windows: %v, want both", got)
	}
}
