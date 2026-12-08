package direct

import (
	"context"
	"encoding/binary"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

func setAll(c syscall.RawConn, opts [][3]int) error {
	var err error
	if cerr := c.Control(func(fd uintptr) {
		for _, o := range opts {
			if err = unix.SetsockoptInt(int(fd), o[0], o[1], o[2]); err != nil {
				return
			}
		}
	}); cerr != nil {
		return cerr
	}
	return err
}

// listen opens the port that devices ask for addresses on, for one adapter.
// The port takes requests to everybody (broadcasts), so it cannot be opened
// on the address of the adapter; it is tied to the adapter instead. That
// also sends the answers to everybody out of this adapter and no other.
func listen(l Link) (*net.UDPConn, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		return setAll(c, [][3]int{
			// One port for each adapter.
			{unix.SOL_SOCKET, unix.SO_REUSEADDR, 1},
			{unix.SOL_SOCKET, unix.SO_REUSEPORT, 1},
			{unix.IPPROTO_IP, unix.IP_BOUND_IF, l.Index},
			{unix.IPPROTO_IP, unix.IP_RECVIF, 1},
		})
	}}
	conn, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort("", "67"))
	if err != nil {
		return nil, err
	}
	return conn.(*net.UDPConn), nil
}

// arrivedOn reads which adapter a request came in on from what the system
// says about it.
func arrivedOn(oob []byte) (int, bool) {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return 0, false
	}
	for _, m := range msgs {
		// A link address (sockaddr_dl): length, family, then the index.
		if m.Header.Level == unix.IPPROTO_IP && m.Header.Type == unix.IP_RECVIF && len(m.Data) >= 4 {
			return int(binary.NativeEndian.Uint16(m.Data[2:4])), true
		}
	}
	return 0, false
}

// bindTo ties a connection to an adapter.
func bindTo(l Link) func(network, address string, c syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		return setAll(c, [][3]int{{unix.IPPROTO_IP, unix.IP_BOUND_IF, l.Index}})
	}
}
