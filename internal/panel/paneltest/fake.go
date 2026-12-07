// Package paneltest provides a fake Raw Panel server that speaks the
// plain-text ASCII encoding, as UniSketch and Link IO panels do. It stands in
// for a Quick Pad in tests and during development without hardware.
package paneltest

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// QuickPadTopology is the topology of a real Quick Pad (UniSketch, firmware
// v2.5.27). Controls 1-6 are the bottom row of four-way buttons, 7 and 8 the
// two encoders at the top left, 9-12 the four-way buttons to their right, and
// 13-16 are section labels without input or output.
const QuickPadTopology = `{"HWc":[{"id":1,"x":241,"y":662,"txt":"X1","type":134},{"id":2,"x":415,"y":662,"txt":"X2","type":134},{"id":3,"x":588,"y":662,"txt":"X3","type":134},{"id":4,"x":762,"y":662,"txt":"X4","type":134},{"id":5,"x":936,"y":662,"txt":"X5","type":134},{"id":6,"x":1109,"y":662,"txt":"X6","type":134},{"id":7,"x":241,"y":312,"txt":"A","type":14},{"id":8,"x":415,"y":312,"txt":"B","type":14},{"id":9,"x":588,"y":312,"txt":"X7","type":134},{"id":10,"x":762,"y":312,"txt":"X8","type":134},{"id":11,"x":936,"y":312,"txt":"X9","type":134},{"id":12,"x":1109,"y":312,"txt":"X10","type":134},{"id":13,"x":200,"y":35,"txt":"Controller","type":250},{"id":14,"x":275,"y":445,"txt":"Section 1","type":250},{"id":15,"x":625,"y":97,"txt":"Section 2","type":250},{"id":16,"x":275,"y":97,"txt":"Section 3","type":250}],"typeIndex":{"14":{"w":160,"out":"rgb","in":"pb","disp":{"w":64,"h":32,"subidx":0},"desc":"Encoder","sub":[{"_":"r","_x":-67,"_y":-190,"_w":134,"_h":76,"rx":5,"ry":5,"style":"fill:rgb(33,33,33);"}]},"134":{"w":150,"h":130,"out":"rgb","in":"b4","disp":{"w":64,"h":32,"subidx":0},"desc":"Elastomer Four-Way Button","sub":[{"_":"r","_x":-67,"_y":-190,"_w":134,"_h":76,"rx":5,"ry":5,"style":"fill:rgb(33,33,33);"}]},"250":{"w":214,"h":34,"desc":"Controller / Module","sub":[{"_":"r","_x":-105,"_y":-15,"_w":210,"_h":30,"rx":5,"ry":5,"style":"fill:rgb(103,118,131);"}]}}}`

// Fake is a fake Raw Panel server.
type Fake struct {
	Model    string
	Serial   string
	Topology string

	ln net.Listener

	mu       sync.Mutex
	conns    map[net.Conn]struct{}
	received []string
}

// Listen starts a fake panel on addr; use "127.0.0.1:0" for a free port.
func Listen(addr string) (*Fake, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	f := &Fake{
		Model:    "SK_QUICKPAD",
		Serial:   "000000",
		Topology: QuickPadTopology,
		ln:       ln,
		conns:    map[net.Conn]struct{}{},
	}
	go f.accept()
	return f, nil
}

// Addr is the address clients connect to.
func (f *Fake) Addr() string { return f.ln.Addr().String() }

// Close stops the fake panel and disconnects its clients.
func (f *Fake) Close() {
	f.ln.Close()
	f.DropClients()
}

// DropClients closes all client connections, as a panel does when it
// restarts.
func (f *Fake) DropClients() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.conns {
		c.Close()
	}
}

// Send sends a line to all clients, for example "HWC#3.4=Down".
func (f *Fake) Send(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.conns {
		fmt.Fprintf(c, "%s\n", line)
	}
}

// Received returns the feedback lines (LED, colour, text and so on) received
// so far, oldest first.
func (f *Fake) Received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.received...)
}

// Reset forgets the lines received so far.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.received = nil
}

// WaitFor waits until all the given lines have been received and reports
// whether they were.
func (f *Fake) WaitFor(timeout time.Duration, lines ...string) bool {
	deadline := time.Now().Add(timeout)
	for {
		got := map[string]bool{}
		for _, l := range f.Received() {
			got[l] = true
		}
		missing := false
		for _, l := range lines {
			if !got[l] {
				missing = true
			}
		}
		if !missing {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *Fake) accept() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns[c] = struct{}{}
		f.mu.Unlock()
		go f.serve(c)
	}
}

func (f *Fake) serve(c net.Conn) {
	defer func() {
		c.Close()
		f.mu.Lock()
		delete(f.conns, c)
		f.mu.Unlock()
	}()
	reply := func(lines ...string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, l := range lines {
			fmt.Fprintf(c, "%s\n", l)
		}
	}
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		switch {
		case line == "":
		// The replies below are what the real Quick Pad sends, in the order
		// it sends them: it first reports every component as absent, and
		// only announces the real ones after the topology.
		case line == "list":
			reply("_model="+f.Model, "_serial="+f.Serial, "_version=v2.5.27", "_bluePillReady=1")
		case line == "map":
			for id := 0; id <= 254; id++ {
				reply(fmt.Sprintf("map=%d:0", id))
			}
		case line == "PanelTopology?":
			reply("_panelTopology_svgbase=<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 1350 825\"></svg>",
				"_panelTopology_HWC="+f.Topology, "RDY")
			for id := 1; id <= 16; id++ {
				reply(fmt.Sprintf("map=%d:%d", id, id))
			}
		case line == "ping":
			reply("ack")
		case line == "ack", line == "nack":
		case strings.HasPrefix(line, "HeartBeatTimer="):
			reply("_heartBeatTimer=" + strings.TrimPrefix(line, "HeartBeatTimer="))
		case strings.HasPrefix(line, "HWC"):
			f.mu.Lock()
			f.received = append(f.received, line)
			f.mu.Unlock()
		default:
			// Includes the binary probe clients send to detect the encoding.
			reply("nack")
		}
	}
}
