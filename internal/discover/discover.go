// Package discover finds Raw Panels on the local network, so that nobody has
// to look up the panel's address: it asks every address of the networks this
// computer is on whether a Raw Panel answers there.
package discover

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Port is the port Raw Panels listen on.
const Port = 9923

const (
	dialTimeout   = 600 * time.Millisecond
	answerTimeout = 1500 * time.Millisecond
	// Networks larger than this are not searched completely, only the part
	// around this computer's own address.
	maxHosts   = 254
	concurrent = 128
)

// Panel is a Raw Panel that answered.
type Panel struct {
	Addr   string // host:port
	Model  string
	Serial string
	Name   string
}

func (p Panel) String() string {
	s := p.Model
	if s == "" {
		s = "Raw Panel"
	}
	if p.Serial != "" {
		s += ", serial " + p.Serial
	}
	if p.Name != "" {
		s += ", " + strconv.Quote(p.Name)
	}
	return s + " at " + p.Addr
}

// ErrBlocked means that the system refused every connection to the local
// network. macOS does that to an app that has not been allowed to use the
// local network (System Settings > Privacy & Security > Local Network).
var ErrBlocked = errors.New("the system does not let this program reach the local network")

// Find returns the panels on this computer's local networks, ordered by
// address.
func Find(ctx context.Context) ([]Panel, error) {
	hosts, err := localHosts()
	if err != nil {
		return nil, err
	}
	var (
		mu      sync.Mutex
		found   []Panel
		refused int // connections the system refused to even try
		wg      sync.WaitGroup
		tokens  = make(chan struct{}, concurrent)
	)
	for _, host := range hosts {
		wg.Go(func() {
			tokens <- struct{}{}
			defer func() { <-tokens }()
			p, err := probe(ctx, &net.Dialer{Timeout: dialTimeout}, net.JoinHostPort(host, strconv.Itoa(Port)))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				found = append(found, p)
			case errors.Is(err, syscall.EHOSTUNREACH):
				refused++
			}
		})
	}
	wg.Wait()
	sort.Slice(found, func(i, j int) bool { return found[i].Addr < found[j].Addr })
	if err := ctx.Err(); err != nil {
		return found, err
	}
	// An address nobody uses makes a connection time out. "No route" to
	// every address of the computer's own network is the system saying no.
	if len(hosts) > 0 && refused == len(hosts) {
		return nil, ErrBlocked
	}
	return found, nil
}

// Probe asks whether a Raw Panel answers at addr.
func Probe(ctx context.Context, addr string) (Panel, bool) {
	p, err := probe(ctx, &net.Dialer{Timeout: dialTimeout}, addr)
	return p, err == nil
}

// ProbeVia asks whether a Raw Panel answers at addr, connecting with a
// dialer of the caller.
func ProbeVia(ctx context.Context, dialer *net.Dialer, addr string) (Panel, bool) {
	p, err := probe(ctx, dialer, addr)
	return p, err == nil
}

var errNoPanel = errors.New("not a Raw Panel")

func probe(ctx context.Context, dialer *net.Dialer, addr string) (Panel, error) {
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Panel{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	// A panel answers "list" with lines such as _model=SK_QUICKPAD.
	conn.SetDeadline(time.Now().Add(answerTimeout))
	if _, err := conn.Write([]byte("list\n")); err != nil {
		return Panel{}, err
	}
	p := Panel{Addr: addr}
	lines := bufio.NewScanner(conn)
	for lines.Scan() {
		key, value, _ := strings.Cut(strings.TrimSpace(lines.Text()), "=")
		switch key {
		case "_model":
			p.Model = value
		case "_serial":
			p.Serial = value
		case "_name":
			p.Name = value
		}
		if p.Model != "" && p.Serial != "" {
			// The name, if there is one, follows right away.
			conn.SetDeadline(time.Now().Add(150 * time.Millisecond))
		}
	}
	if p.Model == "" && p.Serial == "" {
		return Panel{}, errNoPanel
	}
	return p, nil
}

// localHosts returns the other addresses of the local networks this computer
// is on.
func localHosts() ([]string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var hosts []string
	for _, ifc := range interfaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || !ipnet.IP.IsPrivate() {
				continue
			}
			for _, host := range hostsAround(ipnet) {
				if !seen[host] {
					seen[host] = true
					hosts = append(hosts, host)
				}
			}
		}
	}
	return hosts, nil
}

// hostsAround returns the other addresses of an IPv4 network, or of the 254
// around the given address if the network is larger than that.
func hostsAround(ipnet *net.IPNet) []string {
	ip := ipnet.IP.To4()
	if ip == nil {
		return nil
	}
	ones, bits := ipnet.Mask.Size()
	if bits != 32 || ones > 30 {
		return nil
	}
	if ones < 24 {
		ones = 24
	}
	own := binary.BigEndian.Uint32(ip)
	size := uint32(1) << (32 - ones)
	first := own &^ (size - 1)
	var hosts []string
	for n := first + 1; n < first+size-1 && len(hosts) < maxHosts; n++ {
		if n == own {
			continue
		}
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], n)
		hosts = append(hosts, net.IP(b[:]).String())
	}
	return hosts
}
