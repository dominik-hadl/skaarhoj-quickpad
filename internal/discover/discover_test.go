package discover

import (
	"context"
	"net"
	"testing"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/panel/paneltest"
)

func TestProbeFindsAPanel(t *testing.T) {
	fake, err := paneltest.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()

	p, ok := Probe(context.Background(), fake.Addr())
	if !ok || p.Model != "SK_QUICKPAD" || p.Serial == "" || p.Addr != fake.Addr() {
		t.Errorf("Probe = %+v, %v", p, ok)
	}
}

func TestProbeIgnoresOtherServers(t *testing.T) {
	// Something that accepts connections but is not a panel.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
			conn.Close()
		}
	}()
	if p, ok := Probe(context.Background(), l.Addr().String()); ok {
		t.Errorf("Probe = %+v, want nothing", p)
	}

	// Nothing listening at all.
	addr := l.Addr().String()
	l.Close()
	if p, ok := Probe(context.Background(), addr); ok {
		t.Errorf("Probe of a closed port = %+v, want nothing", p)
	}
}

func TestHostsAround(t *testing.T) {
	network := func(cidr string) *net.IPNet {
		ip, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		ipnet.IP = ip
		return ipnet
	}
	for cidr, want := range map[string]struct {
		n           int
		first, last string
	}{
		"192.168.2.40/24": {253, "192.168.2.1", "192.168.2.254"},
		"10.1.7.9/16":     {253, "10.1.7.1", "10.1.7.254"}, // only the part around it
		"192.168.2.5/29":  {5, "192.168.2.1", "192.168.2.6"},
		"192.168.2.5/31":  {0, "", ""},
		"fd00::5/64":      {0, "", ""},
	} {
		got := hostsAround(network(cidr))
		if len(got) != want.n {
			t.Errorf("%s: %d hosts, want %d", cidr, len(got), want.n)
			continue
		}
		if want.n > 0 && (got[0] != want.first || got[len(got)-1] != want.last) {
			t.Errorf("%s: %s to %s, want %s to %s", cidr, got[0], got[len(got)-1], want.first, want.last)
		}
	}
}
