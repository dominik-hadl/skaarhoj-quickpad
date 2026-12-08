// Package direct is for a panel on a cable straight to this computer, or on
// a switch with it, without a router. A panel in Blue Pill mode only takes
// its address from a router (DHCP), so here this program gives it one.
//
// It does that on the network adapters where this computer has given itself
// an address (169.254.x.x), which it does when it asked for one and nobody
// answered: there is no router there, so nobody is disturbed. The panel gets
// an address of the same kind. Other devices there that ask for one get
// none, unless the user says that they are panels: they are only listed. Several adapters may have such addresses, and
// the system then does not know which one leads to the panel, so connections
// to it are tied to its adapter (Dialer), for programs that cannot do that
// through a local address (Relay).
package direct

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Link is a network adapter without a router behind it.
type Link struct {
	Name  string // as the system calls it, such as en7
	Index int
	IP    net.IP // of this computer there
	Mask  net.IPMask
}

func (l Link) key() string { return fmt.Sprintf("%s/%d/%s", l.Name, l.Index, l.IP) }

// Dialer returns a dialer for connections through this adapter.
func (l Link) Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, LocalAddr: &net.TCPAddr{IP: l.IP}, Control: bindTo(l)}
}

// Device is something that asked for an address.
type Device struct {
	MAC    string // its hardware address
	Name   string // as it calls itself, if it does
	Vendor string // what it says it is, if it does
	// Panel says that it looks like a SKAARHOJ panel.
	Panel bool
	// Allowed says that it gets an address when it asks: it looks like a
	// panel, or the user said so.
	Allowed bool
	// Asking says that it asked within the last minutes.
	Asking bool
	// IP is the address it has from here, nil for none, and Link the
	// adapter it is on then.
	IP   net.IP
	Link Link
}

// State is what there is to show about a Service.
type State struct {
	// On says that there is a Service at all.
	On bool
	// Links are the adapters on which addresses are given out.
	Links []string
	// Devices are the devices that have asked for an address, also in
	// earlier runs of the program.
	Devices []Device
	// Problem says why no addresses can be given out, if so.
	Problem string
}

// Service gives addresses to the panels on the adapters without a router.
// Other devices that ask for one are noted, and get one when the user says
// that they are panels too (Choose): a network may have devices on it that
// are better left to themselves.
type Service struct {
	log *slog.Logger
	// OnChange, if set, is called when the state has changed.
	OnChange func()

	// file is where the devices are remembered, "" for nowhere.
	file   string
	saving sync.Mutex

	mu      sync.Mutex
	servers map[string]*server
	local   map[string]bool  // hardware addresses of this computer
	known   map[string]known // the devices that have asked, by hardware address
	problem string
}

// known is a device as it is remembered from one run of the program to the
// next. A device keeps its address while it is on, and need not ask again
// for hours, so it is looked for at the address it had.
type known struct {
	IP     string    `json:"ip,omitempty"` // the address it was given
	Name   string    `json:"name,omitempty"`
	Vendor string    `json:"kind,omitempty"`
	Seen   time.Time `json:"seen"`             // when it last asked
	Choice string    `json:"choice,omitempty"` // of the user: "yes" or "no" to an address
}

const (
	// A device that has asked within this time is taken to be there.
	askingFor = 5 * time.Minute
	// More devices than this are not remembered.
	maxKnown = 40
)

// panelPrefix starts the hardware address of a SKAARHOJ UniSketch panel, as
// far as one Quick Pad (92:A1:DA:xx:xx:xx) tells. It is the prefix of the
// first Arduino network boards (90:A2:DA), changed to one for addresses that
// a device gives itself.
const panelPrefix = "92:a1:da:"

func looksLikePanel(mac string) bool { return strings.HasPrefix(strings.ToLower(mac), panelPrefix) }

// New returns a Service. Run runs it. It remembers in file which devices
// have asked and what was chosen for them, if file is not "".
func New(log *slog.Logger, file string) *Service {
	s := &Service{log: log, file: file, servers: map[string]*server{}, known: map[string]known{}}
	if file == "" {
		return s
	}
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, &s.known)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Warn("cannot read which devices have asked for addresses", "file", file, "err", err)
		s.known = map[string]known{}
	}
	return s
}

// allowed says whether a device gets an address. s.mu must be held.
func (s *Service) allowed(mac string) bool {
	switch s.known[mac].Choice {
	case "yes":
		return true
	case "no":
		return false
	}
	return looksLikePanel(mac)
}

// Choose says whether a device gets an address when it asks. A device that
// has one keeps it until it asks again, which may take hours.
func (s *Service) Choose(mac string, yes bool) {
	s.mu.Lock()
	k := s.known[mac]
	if k.Seen.IsZero() {
		k.Seen = time.Now()
	}
	k.Choice = "no"
	if yes {
		k.Choice = "yes"
	} else {
		k.IP = ""
		for _, sv := range s.servers {
			delete(sv.pool.leases, mac)
		}
	}
	s.known[mac] = k
	s.mu.Unlock()
	s.log.Info("chosen whether a device gets an address", "device", mac, "gets one", yes)
	s.save()
	s.changed()
}

// seed tells a pool of the devices that were given addresses before.
func (s *Service) seed(p *pool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for mac, k := range s.known {
		ip := net.ParseIP(k.IP)
		if !s.allowed(mac) || len(p.leases) >= maxLeases || p.now().After(k.Seen.Add(keepFor)) || !p.usable(ip, mac) {
			continue
		}
		p.leases[mac] = &lease{ip: ip.To4(), name: k.Name, vendor: k.Vendor, acked: true, expires: k.Seen.Add(keepFor)}
	}
}

// save writes down what is known of the devices.
func (s *Service) save() {
	if s.file == "" {
		return
	}
	s.saving.Lock()
	defer s.saving.Unlock()
	s.mu.Lock()
	data, err := json.MarshalIndent(s.known, "", "  ")
	s.mu.Unlock()
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(s.file), 0o755); err == nil {
			err = os.WriteFile(s.file, append(data, '\n'), 0o644)
		}
	}
	if err != nil {
		s.log.Warn("cannot remember which devices have asked for addresses", "file", s.file, "err", err)
	}
}

// forget drops the devices that were not heard of for longest, when there
// are too many. s.mu must be held.
func (s *Service) forget() {
	for len(s.known) > maxKnown {
		oldest := ""
		for mac, k := range s.known {
			if oldest == "" || k.Seen.Before(s.known[oldest].Seen) {
				oldest = mac
			}
		}
		delete(s.known, oldest)
	}
}

// answer takes the request of a device on an adapter, and returns the reply
// for it, nil for none, and the address to send that to, nil for everybody
// on the adapter.
func (s *Service) answer(sv *server, m message) (reply []byte, to net.IP) {
	mac := m.mac.String()
	now := time.Now()

	s.mu.Lock()
	// This computer asks for an address on the adapter too, and must not
	// get one from itself.
	if s.local[mac] {
		s.mu.Unlock()
		return nil, nil
	}
	k, had := s.known[mac]
	// Worth telling and writing down: a device that was not there before.
	back := !had || now.Sub(k.Seen) > askingFor
	if m.name != "" {
		k.Name = m.name
	}
	if m.vendor != "" {
		k.Vendor = m.vendor
	}
	k.Seen = now
	s.known[mac] = k
	s.forget()
	if !s.allowed(mac) {
		s.mu.Unlock()
		if back {
			s.log.Info("a device asks for an address and gets none: it is not known as a panel",
				"adapter", sv.link.Name, "device", mac, "name", k.Name, "kind", k.Vendor)
			s.save()
			s.changed()
		}
		return nil, nil
	}

	before := sv.pool.leases[mac]
	wasGiven := before != nil && before.acked
	reply, to = sv.pool.handle(m)
	after := sv.pool.leases[mac]
	given := after != nil && after.acked
	if given {
		k.IP = after.ip.String()
	} else if wasGiven {
		k.IP = ""
	}
	s.known[mac] = k
	s.mu.Unlock()

	switch {
	case given && !wasGiven:
		s.log.Info("gave a device an address", "adapter", sv.link.Name, "address", k.IP, "device", mac, "name", k.Name, "kind", k.Vendor)
	case back:
		s.log.Info("a device asks for an address", "adapter", sv.link.Name, "device", mac, "name", k.Name, "kind", k.Vendor)
	}
	if back || given != wasGiven || (given && m.kind == request) {
		s.save()
	}
	if back || given != wasGiven {
		s.changed()
	}
	return reply, to
}

// server gives out the addresses on one adapter.
type server struct {
	link Link
	conn *net.UDPConn
	pool *pool // guarded by Service.mu
	done chan struct{}
}

// every is how often to look at the adapters.
const every = 2 * time.Second

// Run gives out addresses until ctx ends.
func (s *Service) Run(ctx context.Context) {
	defer func() {
		s.mu.Lock()
		servers := s.servers
		s.servers = map[string]*server{}
		s.mu.Unlock()
		for _, sv := range servers {
			sv.conn.Close()
			<-sv.done
		}
	}()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		s.look()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// look starts and stops servers as adapters come and go.
func (s *Service) look() {
	links, local, err := findLinks()
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	want := map[string]Link{}
	for _, l := range links {
		want[l.key()] = l
	}

	s.mu.Lock()
	s.local = local
	var gone []*server
	for key, sv := range s.servers {
		if _, ok := want[key]; !ok {
			gone = append(gone, sv)
			delete(s.servers, key)
		}
	}
	var missing []Link
	for key, l := range want {
		if s.servers[key] == nil {
			missing = append(missing, l)
		}
	}
	s.mu.Unlock()

	for _, sv := range gone {
		sv.conn.Close()
		<-sv.done
		s.log.Info("no longer giving out addresses", "adapter", sv.link.Name)
	}
	var started []*server
	for _, l := range missing {
		conn, err := listen(l)
		if err != nil {
			problem = explain(err)
			continue
		}
		sv := &server{link: l, conn: conn, pool: newPool(l.IP, l.Mask), done: make(chan struct{})}
		s.seed(sv.pool)
		started = append(started, sv)
		s.log.Info("giving out addresses: there is no router here", "adapter", l.Name, "own address", l.IP.String())
	}

	s.mu.Lock()
	for _, sv := range started {
		s.servers[sv.link.key()] = sv
		go s.serve(sv)
	}
	changed := len(gone) > 0 || len(started) > 0 || problem != s.problem
	if problem != "" && problem != s.problem {
		s.log.Warn("cannot give out addresses", "problem", problem)
	}
	s.problem = problem
	s.mu.Unlock()
	if changed {
		s.changed()
	}
}

func explain(err error) string {
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return "another program gives out addresses on this computer already (is Internet Sharing on?)"
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return "the system does not let this program give out addresses: " + err.Error()
	}
	return err.Error()
}

func (s *Service) changed() {
	if s.OnChange != nil {
		s.OnChange()
	}
}

// serve answers the requests on one adapter.
func (s *Service) serve(sv *server) {
	defer close(sv.done)
	buf, oob := make([]byte, 1500), make([]byte, 256)
	elsewhere := false
	for {
		n, oobn, _, _, err := sv.conn.ReadMsgUDP(buf, oob)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				s.log.Warn("stopped giving out addresses", "adapter", sv.link.Name, "err", err)
			}
			return
		}
		if index, ok := arrivedOn(oob[:oobn]); ok && index != sv.link.Index {
			if !elsewhere {
				elsewhere = true
				s.log.Info("not answering a request that came in on another adapter", "adapter", sv.link.Name, "came in on", index)
			}
			continue
		}
		m, ok := parse(buf[:n])
		if !ok {
			continue
		}
		reply, to := s.answer(sv, m)
		if reply == nil {
			continue
		}
		dst := &net.UDPAddr{IP: net.IPv4bcast, Port: clientPort}
		if to != nil {
			dst.IP = to
		}
		if _, err := sv.conn.WriteToUDP(reply, dst); err != nil {
			s.log.Warn("cannot answer a device", "adapter", sv.link.Name, "device", m.mac.String(), "err", err)
		}
	}
}

// State returns what there is to show.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{On: true, Problem: s.problem}
	now := time.Now()
	for _, sv := range s.servers {
		st.Links = append(st.Links, sv.link.Name)
	}
	for mac, k := range s.known {
		if now.After(k.Seen.Add(keepFor)) {
			continue
		}
		d := Device{MAC: mac, Name: k.Name, Vendor: k.Vendor, Panel: looksLikePanel(mac),
			Allowed: s.allowed(mac), Asking: now.Sub(k.Seen) < askingFor}
		for _, sv := range s.servers {
			// Also an address that was given long ago: a device keeps its
			// address while it is on.
			if l := sv.pool.leases[mac]; l != nil && l.acked {
				d.IP, d.Link = l.ip, sv.link
			}
		}
		st.Devices = append(st.Devices, d)
	}
	sort.Strings(st.Links)
	sort.Slice(st.Devices, func(i, j int) bool { return st.Devices[i].MAC < st.Devices[j].MAC })
	return st
}

// selfAssigned are the addresses that a computer gives itself when no router
// gives it one.
var selfAssigned = &net.IPNet{IP: net.IPv4(169, 254, 0, 0).To4(), Mask: net.CIDRMask(16, 32)}

// findLinks returns the adapters without a router, and the hardware addresses
// of all adapters of this computer.
func findLinks() ([]Link, map[string]bool, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, nil, err
	}
	local := map[string]bool{}
	var links []Link
	for _, ifc := range interfaces {
		if len(ifc.HardwareAddr) > 0 {
			local[ifc.HardwareAddr.String()] = true
		}
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagBroadcast == 0 ||
			ifc.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || len(ifc.HardwareAddr) != 6 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		if l, ok := linkOf(ifc.Name, ifc.Index, addrs); ok {
			links = append(links, l)
		}
	}
	return links, local, nil
}

// linkOf says whether an adapter with these addresses is one without a
// router: its only address (of the old kind, IPv4) is one it gave itself.
func linkOf(name string, index int, addrs []net.Addr) (Link, bool) {
	var found []*net.IPNet
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.To4() == nil {
			continue
		}
		if !selfAssigned.Contains(ipnet.IP) {
			return Link{}, false
		}
		found = append(found, ipnet)
	}
	if len(found) != 1 {
		return Link{}, false
	}
	// Whatever the system says the mask is, these addresses are one network.
	return Link{Name: name, Index: index, IP: found[0].IP.To4(), Mask: selfAssigned.Mask}, true
}
