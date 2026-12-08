package direct

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"testing"
	"time"
)

var (
	own  = net.IPv4(169, 254, 10, 1).To4()
	mask = net.CIDRMask(16, 32)
)

// ask builds the request of a device.
func ask(kind byte, mac string, options ...[]byte) []byte {
	b := make([]byte, headerSize)
	b[0], b[1], b[2] = 1, 1, 6
	copy(b[4:8], []byte{1, 2, 3, 4})
	b[10] = 0x80 // answer to everybody, please
	hw, _ := net.ParseMAC(mac)
	copy(b[28:34], hw)
	copy(b[236:240], cookie)
	b = append(b, optType, 1, kind)
	for _, o := range options {
		b = append(b, o...)
	}
	return append(b, optEnd)
}

func option(code byte, value []byte) []byte { return append([]byte{code, byte(len(value))}, value...) }

// answer is what matters of a reply.
type answer struct {
	kind   byte
	yours  net.IP
	server net.IP
	mask   net.IP
	lease  time.Duration
}

func read(t *testing.T, reply []byte) answer {
	t.Helper()
	if len(reply) < minSize || reply[0] != 2 || string(reply[4:8]) != "\x01\x02\x03\x04" || reply[10] != 0x80 {
		t.Fatalf("not a reply to the request: % x", reply)
	}
	a := answer{yours: nonZero(reply[16:20])}
	for opts := reply[headerSize:]; len(opts) > 1 && opts[0] != optEnd; opts = opts[2+int(opts[1]):] {
		value := opts[2 : 2+int(opts[1])]
		switch opts[0] {
		case optType:
			a.kind = value[0]
		case optServer:
			a.server = net.IP(value)
		case optMask:
			a.mask = net.IP(value)
		case optLeaseTime:
			a.lease = time.Duration(binary.BigEndian.Uint32(value)) * time.Second
		}
	}
	return a
}

func handle(t *testing.T, p *pool, request []byte) (reply []byte, to net.IP) {
	t.Helper()
	m, ok := parse(request)
	if !ok {
		t.Fatalf("request not understood: % x", request)
	}
	return p.handle(m)
}

func TestLease(t *testing.T) {
	const panel = "90:a2:da:00:11:22"
	p := newPool(own, mask)
	now := time.Now()
	p.now = func() time.Time { return now }

	// The panel asks who has an address for it, and then for the one it is
	// offered.
	reply, to := handle(t, p, ask(discover, panel, option(optName, []byte("WIZnet001122"))))
	offered := read(t, reply)
	if offered.kind != offer || to != nil || !offered.server.Equal(own) || offered.mask.String() != "255.255.0.0" || offered.lease != leaseTime {
		t.Fatalf("offer = %+v to %v", offered, to)
	}
	if !selfAssigned.Contains(offered.yours) || offered.yours.Equal(own) || offered.yours[2] == 0 || offered.yours[2] == 255 {
		t.Fatalf("offered %v", offered.yours)
	}
	reply, to = handle(t, p, ask(request, panel, option(optRequested, offered.yours), option(optServer, own)))
	if got := read(t, reply); got.kind != ack || to != nil || !got.yours.Equal(offered.yours) {
		t.Fatalf("answer to the request = %+v to %v", got, to)
	}
	if l := p.leases[panel]; l == nil || !l.acked || l.name != "WIZnet001122" || !l.expires.Equal(now.Add(keepFor)) {
		t.Fatalf("lease = %+v", l)
	}

	// Later it asks to keep the address, from that address.
	renew := ask(request, panel)
	copy(renew[12:16], offered.yours)
	reply, to = handle(t, p, renew)
	if got := read(t, reply); got.kind != ack || !to.Equal(offered.yours) || !got.yours.Equal(offered.yours) {
		t.Fatalf("answer to the renewal = %+v to %v", got, to)
	}

	// It gets the same address when it starts again, and another device
	// another one.
	reply, _ = handle(t, p, ask(discover, panel))
	if got := read(t, reply); !got.yours.Equal(offered.yours) {
		t.Errorf("offered %v the second time, %v the first", got.yours, offered.yours)
	}
	reply, _ = handle(t, p, ask(discover, "90:a2:da:00:11:23"))
	if got := read(t, reply); got.yours.Equal(offered.yours) {
		t.Errorf("two devices were offered %v", got.yours)
	}

	// An address that is not the one it was given is refused, so that it
	// asks from the start.
	reply, _ = handle(t, p, ask(request, panel, option(optRequested, net.IPv4(192, 168, 2, 219).To4())))
	if got := read(t, reply); got.kind != nak || got.yours != nil {
		t.Errorf("answer to a request for another address = %+v", got)
	}

	// Giving the address back.
	if reply, _ = handle(t, p, ask(release, panel)); reply != nil || p.leases[panel] != nil {
		t.Errorf("after the release: reply % x, lease %+v", reply, p.leases[panel])
	}
}

func TestLeaseOddCases(t *testing.T) {
	const panel = "90:a2:da:00:11:22"
	other := net.IPv4(169, 254, 99, 1).To4()

	t.Run("it chose another server", func(t *testing.T) {
		p := newPool(own, mask)
		handle(t, p, ask(discover, panel))
		reply, _ := handle(t, p, ask(request, panel, option(optRequested, other), option(optServer, other)))
		if reply != nil || p.leases[panel] != nil {
			t.Errorf("reply % x, lease %+v", reply, p.leases[panel])
		}
	})
	t.Run("it has an address from before the program started", func(t *testing.T) {
		p := newPool(own, mask)
		had := net.IPv4(169, 254, 85, 79).To4()
		reply, _ := handle(t, p, ask(request, panel, option(optRequested, had)))
		if got := read(t, reply); got.kind != ack || !got.yours.Equal(had) {
			t.Errorf("answer = %+v", got)
		}
		// But not the address of this computer, or one from elsewhere.
		for _, bad := range []net.IP{own, net.IPv4(10, 0, 0, 5).To4(), net.IPv4(169, 254, 0, 7).To4(), net.IPv4(169, 254, 255, 7).To4()} {
			reply, _ := handle(t, p, ask(request, "90:a2:da:00:11:99", option(optRequested, bad)))
			if got := read(t, reply); got.kind != nak {
				t.Errorf("answer to a request for %v = %+v", bad, got)
			}
		}
	})
	t.Run("somebody else has the address", func(t *testing.T) {
		p := newPool(own, mask)
		reply, _ := handle(t, p, ask(discover, panel))
		first := read(t, reply).yours
		handle(t, p, ask(decline, panel, option(optRequested, first)))
		reply, _ = handle(t, p, ask(discover, panel))
		if second := read(t, reply).yours; second == nil || second.Equal(first) {
			t.Errorf("offered %v again after it was declined (%v)", second, first)
		}
	})
	t.Run("not for a whole network", func(t *testing.T) {
		p := newPool(own, mask)
		now := time.Now()
		p.now = func() time.Time { return now }
		for i := range maxLeases {
			mac := fmt.Sprintf("90:a2:da:00:00:%02x", i)
			reply, _ := handle(t, p, ask(discover, mac))
			handle(t, p, ask(request, mac, option(optRequested, read(t, reply).yours)))
		}
		if reply, _ := handle(t, p, ask(discover, panel)); reply != nil {
			t.Errorf("one device too many got an offer: %+v", read(t, reply))
		}
		// Until the others are gone.
		now = now.Add(keepFor + time.Second)
		if reply, _ := handle(t, p, ask(discover, panel)); reply == nil {
			t.Error("no offer after the other leases ran out")
		}
	})
}

func TestParseRefuses(t *testing.T) {
	good := ask(discover, "90:a2:da:00:11:22")
	if _, ok := parse(good); !ok {
		t.Fatal("a request was not understood")
	}
	for name, change := range map[string]func([]byte) []byte{
		"too short":             func(b []byte) []byte { return b[:100] },
		"a reply":               func(b []byte) []byte { b[0] = 2; return b },
		"not Ethernet":          func(b []byte) []byte { b[1] = 6; return b },
		"no magic cookie":       func(b []byte) []byte { b[236] = 0; return b },
		"through a relay":       func(b []byte) []byte { b[24] = 10; return b },
		"no kind":               func(b []byte) []byte { return append(b[:headerSize], optEnd) },
		"an option cut off":     func(b []byte) []byte { return append(b[:headerSize], optName, 20, 'x') },
		"an option without end": func(b []byte) []byte { return append(b[:headerSize], optName) },
	} {
		if _, ok := parse(change(append([]byte(nil), good...))); ok {
			t.Errorf("%s: taken for a request", name)
		}
	}
}

func addrs(list ...string) []net.Addr {
	var out []net.Addr
	for _, s := range list {
		ip, ipnet, _ := net.ParseCIDR(s)
		ipnet.IP = ip
		out = append(out, ipnet)
	}
	return out
}

func TestLinkOf(t *testing.T) {
	for name, tc := range map[string]struct {
		addrs []net.Addr
		want  string // the address of this computer there, "" for no link
	}{
		"gave itself an address":       {addrs("fe80::1/64", "169.254.44.7/16"), "169.254.44.7"},
		"has an address from a router": {addrs("192.168.2.14/24", "fe80::1/64"), ""},
		"has both":                     {addrs("169.254.44.7/16", "192.168.2.14/24"), ""},
		"has two of them":              {addrs("169.254.44.7/16", "169.254.44.8/16"), ""},
		"has no address":               {addrs("fe80::1/64"), ""},
		"Internet Sharing":             {addrs("192.168.2.1/24"), ""},
	} {
		link, ok := linkOf("en7", 12, tc.addrs)
		if got := link.IP.String(); ok != (tc.want != "") || (ok && got != tc.want) {
			t.Errorf("%s: %v %v, want %q", name, link, ok, tc.want)
		}
		if ok && (link.Name != "en7" || link.Index != 12 || link.Mask.String() != "ffff0000") {
			t.Errorf("%s: link = %+v", name, link)
		}
	}
}

func TestRelay(t *testing.T) {
	// The far end says who it is and repeats what it is told.
	far, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	go func() {
		for {
			conn, err := far.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				fmt.Fprintln(conn, "panel")
				lines := bufio.NewScanner(conn)
				for lines.Scan() {
					fmt.Fprintln(conn, lines.Text())
				}
			}()
		}
	}()

	there := make(chan bool, 1)
	there <- true
	reachable := true
	dial := func(ctx context.Context) (net.Conn, error) {
		select {
		case reachable = <-there:
		default:
		}
		if !reachable {
			return nil, errors.New("no route to host")
		}
		return net.Dial("tcp4", far.Addr().String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, err := Relay(ctx, dial, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}

	talk := func() error {
		conn, err := net.DialTimeout("tcp4", addr, time.Second)
		if err != nil {
			return err
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		lines := bufio.NewScanner(conn)
		fmt.Fprintln(conn, "hello")
		for _, want := range []string{"panel", "hello"} {
			if !lines.Scan() || lines.Text() != want {
				return fmt.Errorf("got %q (%v), want %q", lines.Text(), lines.Err(), want)
			}
		}
		return nil
	}
	// eventually tries until it works: the address takes one connection at
	// a time, and the next one when the far end is reached again.
	eventually := func() error {
		var err error
		for range 40 {
			if err = talk(); err == nil {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return err
	}
	if err := talk(); err != nil {
		t.Fatalf("first connection: %v", err)
	}
	if err := eventually(); err != nil {
		t.Fatalf("second connection: %v", err)
	}

	// While the far end cannot be reached, the address refuses connections.
	there <- false
	time.Sleep(50 * time.Millisecond)
	talk() // uses up the connection that was ready
	time.Sleep(200 * time.Millisecond)
	if err := talk(); err == nil {
		t.Error("connected although the far end cannot be reached")
	}
	there <- true
	if err := eventually(); err != nil {
		t.Fatalf("after the far end came back: %v", err)
	}

	cancel()
	time.Sleep(100 * time.Millisecond)
	if conn, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
		conn.Close()
		// It may have been taken while the relay was closing; not again.
		time.Sleep(100 * time.Millisecond)
		if conn, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
			conn.Close()
			t.Error("the address still takes connections after the end")
		}
	}
}

// onAdapter gives a Service an adapter to answer on, without the network.
func onAdapter(s *Service) *server {
	sv := &server{link: Link{Name: "en7", Index: 12, IP: own, Mask: mask}, pool: newPool(own, mask)}
	s.seed(sv.pool)
	s.servers[sv.link.key()] = sv
	return sv
}

// asks sends a Service the request of a device, and returns the reply.
func asks(t *testing.T, s *Service, sv *server, request []byte) []byte {
	t.Helper()
	m, ok := parse(request)
	if !ok {
		t.Fatalf("request not understood: % x", request)
	}
	reply, _ := s.answer(sv, m)
	return reply
}

func device(t *testing.T, s *Service, mac string) Device {
	t.Helper()
	for _, d := range s.State().Devices {
		if d.MAC == mac {
			return d
		}
	}
	t.Fatalf("%s is not among the devices: %+v", mac, s.State().Devices)
	return Device{}
}

func TestOnlyPanelsGetAddresses(t *testing.T) {
	const panel, amp = "92:a1:da:00:11:22", "00:1d:c1:00:11:22"
	file := filepath.Join(t.TempDir(), "state", "devices.json")
	log := slog.New(slog.DiscardHandler)
	s := New(log, file)
	changes := 0
	s.OnChange = func() { changes++ }
	sv := onAdapter(s)

	// A panel gets an address without further ado.
	given := read(t, asks(t, s, sv, ask(discover, panel, option(optName, []byte("WIZnet001122"))))).yours
	if got := read(t, asks(t, s, sv, ask(request, panel, option(optRequested, given)))); got.kind != ack {
		t.Fatalf("answer to the panel = %+v", got)
	}
	if d := device(t, s, panel); !d.Panel || !d.Allowed || !d.Asking || !d.IP.Equal(given) || d.Link.Name != "en7" || d.Name != "WIZnet001122" {
		t.Errorf("the panel: %+v", d)
	}

	// Another device gets none, but is noted ...
	if reply := asks(t, s, sv, ask(discover, amp, option(optVendor, []byte("amp 1.0")))); reply != nil {
		t.Fatalf("a device that is not a panel got an answer: %+v", read(t, reply))
	}
	if d := device(t, s, amp); d.Panel || d.Allowed || !d.Asking || d.IP != nil || d.Vendor != "amp 1.0" {
		t.Errorf("the other device: %+v", d)
	}
	if changes != 3 { // the panel asked, the panel got its address, the other device asked
		t.Errorf("%d changes were told of, want 3", changes)
	}
	// ... until the user says that it is to get one.
	s.Choose(amp, true)
	other := read(t, asks(t, s, sv, ask(discover, amp))).yours
	if other == nil || other.Equal(given) {
		t.Fatalf("offered the chosen device %v (the panel has %v)", other, given)
	}
	asks(t, s, sv, ask(request, amp, option(optRequested, other)))
	if d := device(t, s, amp); !d.Allowed || !d.IP.Equal(other) {
		t.Errorf("the chosen device: %+v", d)
	}

	// The program starts again: both are still there, at their addresses,
	// without having asked again, and the choice holds.
	s = New(log, file)
	sv = onAdapter(s)
	if d := device(t, s, panel); !d.IP.Equal(given) || d.Name != "WIZnet001122" {
		t.Errorf("the panel after the restart: %+v", d)
	}
	if d := device(t, s, amp); !d.Allowed || !d.IP.Equal(other) {
		t.Errorf("the chosen device after the restart: %+v", d)
	}
	if got := read(t, asks(t, s, sv, ask(discover, panel))).yours; !got.Equal(given) {
		t.Errorf("offered the panel %v after the restart, %v before", got, given)
	}

	// The user can also say no, to a panel as well.
	s.Choose(amp, false)
	s.Choose(panel, false)
	for _, mac := range []string{amp, panel} {
		if reply := asks(t, s, sv, ask(discover, mac)); reply != nil {
			t.Errorf("%s got an answer after it was refused", mac)
		}
		if d := device(t, s, mac); d.Allowed || d.IP != nil {
			t.Errorf("%s after it was refused: %+v", mac, d)
		}
	}
	s = New(log, file)
	onAdapter(s)
	if d := device(t, s, panel); d.Allowed || d.IP != nil {
		t.Errorf("the refused panel after a restart: %+v", d)
	}
}

func TestDevicesNotToAnswer(t *testing.T) {
	const panel = "92:a1:da:00:11:22"
	log := slog.New(slog.DiscardHandler)

	// This computer asks on the adapter too. Even if it looked like a panel,
	// it gets nothing and is not listed.
	s := New(log, "")
	sv := onAdapter(s)
	s.local = map[string]bool{panel: true}
	if reply := asks(t, s, sv, ask(discover, panel)); reply != nil || len(s.State().Devices) != 0 {
		t.Errorf("this computer answered itself: reply %v, devices %+v", reply != nil, s.State().Devices)
	}

	// A device that was not heard of for a long time is forgotten, and so
	// are the oldest when there are too many.
	s = New(log, "")
	s.known[panel] = known{IP: "169.254.85.79", Seen: time.Now().Add(-keepFor - time.Hour)}
	sv = onAdapter(s)
	if len(sv.pool.leases) != 0 || len(s.State().Devices) != 0 {
		t.Errorf("a device from long ago is still there: %+v, %+v", sv.pool.leases, s.State().Devices)
	}
	for i := range maxKnown + 10 {
		asks(t, s, sv, ask(discover, fmt.Sprintf("00:1d:c1:00:%02x:%02x", i/256, i%256)))
	}
	if len(s.known) != maxKnown {
		t.Errorf("%d devices are remembered, want %d", len(s.known), maxKnown)
	}
}
