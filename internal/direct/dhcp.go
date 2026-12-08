package direct

import (
	"bytes"
	"encoding/binary"
	"hash/fnv"
	"net"
	"time"
)

// DHCP as far as a panel needs it: RFC 2131, for one small network.
const (
	serverPort = 67
	clientPort = 68

	// How long a device may keep its address without asking again. Long
	// enough for a show: a panel that asks and gets no answer, because this
	// program is not running, may stop working while it waits for one.
	leaseTime = 4 * time.Hour
	// How long a device is remembered after it last asked. It need not ask
	// again while it is on, and it is looked for at the address it had.
	keepFor = 30 * 24 * time.Hour
	// More devices than this get no address: this is for a panel or a few,
	// not for a network.
	maxLeases = 8

	headerSize = 240 // with the magic cookie
	minSize    = 300 // of a reply, as BOOTP wants it
)

var cookie = []byte{99, 130, 83, 99}

// DHCP message types.
const (
	discover = 1
	offer    = 2
	request  = 3
	decline  = 4
	ack      = 5
	nak      = 6
	release  = 7
)

// DHCP options.
const (
	optMask      = 1
	optName      = 12
	optRequested = 50
	optLeaseTime = 51
	optType      = 53
	optServer    = 54
	optVendor    = 60
	optEnd       = 255
)

// message is a request of a device, as far as it matters here.
type message struct {
	raw       []byte
	kind      byte
	mac       net.HardwareAddr
	client    net.IP // the address the device has, if it has one
	requested net.IP
	server    net.IP // the server the device has chosen
	name      string
	vendor    string
}

// parse reads a request. It says false for everything that is not one, or
// that came through a relay from another network.
func parse(b []byte) (message, bool) {
	if len(b) < headerSize || b[0] != 1 || b[1] != 1 || b[2] != 6 || !bytes.Equal(b[236:240], cookie) {
		return message{}, false
	}
	if !net.IP(b[24:28]).Equal(net.IPv4zero) {
		return message{}, false
	}
	m := message{
		raw:    b,
		mac:    append(net.HardwareAddr(nil), b[28:34]...),
		client: nonZero(b[12:16]),
	}
	for opts := b[headerSize:]; len(opts) > 0; {
		code := opts[0]
		if code == optEnd {
			break
		}
		if code == 0 {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2 || len(opts) < 2+int(opts[1]) {
			return message{}, false
		}
		value := opts[2 : 2+int(opts[1])]
		opts = opts[2+len(value):]
		switch {
		case code == optType && len(value) == 1:
			m.kind = value[0]
		case code == optRequested && len(value) == 4:
			m.requested = nonZero(value)
		case code == optServer && len(value) == 4:
			m.server = nonZero(value)
		case code == optName:
			m.name = printable(value)
		case code == optVendor:
			m.vendor = printable(value)
		}
	}
	return m, m.kind != 0
}

func nonZero(b []byte) net.IP {
	if ip := net.IP(b); !ip.Equal(net.IPv4zero) {
		return append(net.IP(nil), ip...)
	}
	return nil
}

func printable(b []byte) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c >= 0x20 && c < 0x7f {
			out = append(out, c)
		}
	}
	return string(out)
}

// reply builds the answer to a request.
func (m message) reply(kind byte, server, yours net.IP, mask net.IPMask) []byte {
	b := make([]byte, headerSize, minSize)
	b[0], b[1], b[2] = 2, 1, 6
	copy(b[4:8], m.raw[4:8])     // transaction
	copy(b[10:12], m.raw[10:12]) // flags
	if kind == ack {
		copy(b[12:16], m.raw[12:16]) // the address the device has
	}
	if yours != nil {
		copy(b[16:20], yours.To4())
	}
	copy(b[28:44], m.raw[28:44]) // hardware address
	copy(b[236:240], cookie)

	option := func(code byte, value []byte) {
		b = append(b, code, byte(len(value)))
		b = append(b, value...)
	}
	option(optType, []byte{kind})
	option(optServer, server.To4())
	if kind != nak {
		seconds := func(d time.Duration) []byte {
			return binary.BigEndian.AppendUint32(nil, uint32(d/time.Second))
		}
		option(optLeaseTime, seconds(leaseTime))
		option(optMask, mask)
	}
	b = append(b, optEnd)
	for len(b) < minSize {
		b = append(b, 0)
	}
	return b
}

// lease is an address that a device was given, or offered.
type lease struct {
	ip      net.IP
	name    string
	vendor  string
	acked   bool
	expires time.Time
}

// pool gives out the addresses of one network.
type pool struct {
	own    net.IP // of this computer
	mask   net.IPMask
	leases map[string]*lease // by hardware address
	bad    map[string]bool   // addresses that a device found in use
	now    func() time.Time
}

func newPool(own net.IP, mask net.IPMask) *pool {
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	return &pool{own: own.To4(), mask: mask, leases: map[string]*lease{}, bad: map[string]bool{}, now: time.Now}
}

// usable says whether a device may have an address: it is one of this
// network, and nobody else has it.
func (p *pool) usable(ip net.IP, mac string) bool {
	ip = ip.To4()
	network := &net.IPNet{IP: p.own.Mask(p.mask), Mask: p.mask}
	if ip == nil || !network.Contains(ip) || ip.Equal(p.own) || p.bad[ip.String()] {
		return false
	}
	// Not the first and last 256 addresses: the first and last of the network
	// mean the network itself and everybody on it, and of the self-assigned
	// addresses (169.254.x.x) the first and last 256 are not to be used.
	if ones, bits := p.mask.Size(); bits-ones > 9 {
		host := binary.BigEndian.Uint32(ip) &^ binary.BigEndian.Uint32(p.mask)
		if last := uint32(1)<<(bits-ones) - 1; host < 256 || host > last-256 {
			return false
		}
	} else if ip.Equal(network.IP) || ip[3] == 255 {
		return false
	}
	for other, l := range p.leases {
		if other != mac && l.ip.Equal(ip) {
			return false
		}
	}
	return true
}

// pick chooses the address for a device: the one it has, or else one that
// follows from its hardware address, so that it gets the same one each time.
func (p *pool) pick(mac string) net.IP {
	if l := p.leases[mac]; l != nil {
		return l.ip
	}
	for m, l := range p.leases {
		if p.now().After(l.expires) {
			delete(p.leases, m)
		}
	}
	if len(p.leases) >= maxLeases {
		return nil
	}
	h := fnv.New32a()
	h.Write([]byte(mac))
	ones, bits := p.mask.Size()
	hosts := uint32(1) << (bits - ones)
	network := binary.BigEndian.Uint32(p.own.Mask(p.mask))
	for i, host := uint32(0), h.Sum32()%hosts; i < hosts && i < 1<<16; i, host = i+1, (host+1)%hosts {
		ip := binary.BigEndian.AppendUint32(nil, network|host)
		if p.usable(ip, mac) {
			return ip
		}
	}
	return nil
}

// handle answers a request. It returns nil for no answer, and the address to
// send the answer to, or nil for everybody on the network: a device without
// an address cannot be reached in another way.
func (p *pool) handle(m message) (reply []byte, to net.IP) {
	mac := m.mac.String()
	switch m.kind {
	case discover:
		ip := p.pick(mac)
		if ip == nil {
			return nil, nil
		}
		if p.leases[mac] == nil {
			// Keep the address for the device for a moment, until it asks
			// for it.
			p.leases[mac] = &lease{ip: ip, expires: p.now().Add(time.Minute)}
		}
		p.leases[mac].name, p.leases[mac].vendor = m.name, m.vendor
		return m.reply(offer, p.own, ip, p.mask), nil

	case request:
		if m.server != nil && !m.server.Equal(p.own) {
			// It has chosen another server.
			if l := p.leases[mac]; l != nil && !l.acked {
				delete(p.leases, mac)
			}
			return nil, nil
		}
		want := m.requested
		if want == nil {
			want = m.client
		}
		l := p.leases[mac]
		if l == nil && m.server == nil && want != nil && len(p.leases) < maxLeases && p.usable(want, mac) {
			// It has an address from before this program started.
			l = &lease{ip: want.To4()}
			p.leases[mac] = l
		}
		if l == nil || want == nil || !l.ip.Equal(want) {
			return m.reply(nak, p.own, nil, nil), nil
		}
		l.acked, l.expires = true, p.now().Add(keepFor)
		if m.name != "" {
			l.name = m.name
		}
		if m.vendor != "" {
			l.vendor = m.vendor
		}
		return m.reply(ack, p.own, l.ip, p.mask), m.client

	case decline:
		// Somebody else has the address.
		if l := p.leases[mac]; l != nil {
			p.bad[l.ip.String()] = true
			delete(p.leases, mac)
		}

	case release:
		delete(p.leases, mac)
	}
	return nil, nil
}
