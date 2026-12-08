package direct

import (
	"context"
	"io"
	"log/slog"
	"net"
	"time"
)

// Relay opens an address on this computer that leads to what dial connects
// to, for a program that can only connect to a plain address. The address
// only takes a connection while dial gets through, and one at a time, so
// that it is refused there when the other side is.
func Relay(ctx context.Context, dial func(context.Context) (net.Conn, error), log *slog.Logger) (string, error) {
	// Any free port; it stays the address from then on.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := l.Addr().String()
	// Most of the time the other side is there, and the address can take
	// its first connection right away.
	far, err := dial(ctx)
	if err != nil {
		l.Close()
	}

	pause := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
			return true
		}
	}
	go func() {
		for first := true; ctx.Err() == nil; first = false {
			if !first || far == nil {
				if far, err = dial(ctx); err != nil {
					if !pause() {
						return
					}
					continue
				}
				if l, err = net.Listen("tcp4", addr); err != nil {
					far.Close()
					log.Warn("cannot open the local end of the connection to the panel", "err", err)
					if !pause() {
						return
					}
					continue
				}
			}
			stop := context.AfterFunc(ctx, func() { l.Close(); far.Close() })
			// Whoever wants the connection tries every few seconds. After
			// longer than that, the far end may be gone.
			l.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
			near, err := l.Accept()
			l.Close()
			if err == nil {
				pipe(near, far)
			}
			far.Close()
			stop()
		}
		if far != nil {
			far.Close()
			l.Close()
		}
	}()
	return addr, nil
}

// pipe copies between two connections until one of them ends, and closes
// both.
func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	copyTo := func(dst, src net.Conn) {
		io.Copy(dst, src)
		done <- struct{}{}
	}
	go copyTo(a, b)
	go copyTo(b, a)
	<-done
	a.Close()
	b.Close()
	<-done
}
