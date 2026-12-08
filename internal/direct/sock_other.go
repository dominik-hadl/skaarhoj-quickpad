//go:build !darwin && !linux

package direct

import (
	"net"
	"syscall"
)

// listen opens the port that devices ask for addresses on, on the address of
// one adapter.
func listen(l Link) (*net.UDPConn, error) {
	return net.ListenUDP("udp4", &net.UDPAddr{IP: l.IP, Port: serverPort})
}

func arrivedOn([]byte) (int, bool) { return 0, false }

// bindTo has nothing to do here: connections go out from the address of the
// adapter.
func bindTo(Link) func(network, address string, c syscall.RawConn) error { return nil }
