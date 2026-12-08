package direct

import (
	"context"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// listen opens the port that devices ask for addresses on, for one adapter.
// Tying it to the adapter needs root on Linux.
func listen(l Link) (*net.UDPConn, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if cerr := c.Control(func(fd uintptr) {
			if err = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err == nil {
				err = unix.BindToDevice(int(fd), l.Name)
			}
		}); cerr != nil {
			return cerr
		}
		return err
	}}
	conn, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort("", "67"))
	if err != nil {
		return nil, err
	}
	return conn.(*net.UDPConn), nil
}

// arrivedOn has nothing to say here: the port only gets what comes in on its
// adapter.
func arrivedOn([]byte) (int, bool) { return 0, false }

// bindTo ties a connection to an adapter, where the system lets this program
// do that. Otherwise the address of the adapter has to do.
func bindTo(l Link) func(network, address string, c syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) { unix.BindToDevice(int(fd), l.Name) })
	}
}
