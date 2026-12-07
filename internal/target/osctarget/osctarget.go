// Package osctarget connects to an application over OSC on UDP, such as
// REAPER, Resolume Arena or TouchDesigner.
package osctarget

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/osc"
	"github.com/dominik-hadl/skaarhoj-quickpad/internal/target"
)

// Target sends OSC messages to one address and receives feedback on a local
// port.
type Target struct {
	conn     *net.UDPConn
	remote   *net.UDPAddr
	feedback chan target.Message
	log      *slog.Logger
}

// New opens the local port right away, so that a port already in use is
// reported at start. sendTo is where the application listens ("host:port")
// and listen is where it sends its feedback (":port" or "host:port").
func New(sendTo, listen string, logger *slog.Logger) (*Target, error) {
	remote, err := net.ResolveUDPAddr("udp", sendTo)
	if err != nil {
		return nil, fmt.Errorf("send address %q: %w", sendTo, err)
	}
	local, err := net.ResolveUDPAddr("udp", listen)
	if err != nil {
		return nil, fmt.Errorf("listen address %q: %w", listen, err)
	}
	conn, err := net.ListenUDP("udp", local)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Target{conn: conn, remote: remote, feedback: make(chan target.Message, 1024), log: logger}, nil
}

// LocalAddr is the address feedback is received on.
func (t *Target) LocalAddr() net.Addr { return t.conn.LocalAddr() }

func (t *Target) Feedback() <-chan target.Message { return t.feedback }

func (t *Target) Send(m target.Message) error {
	packet, err := osc.Encode(osc.Message{Address: m.Address, Args: m.Args})
	if err != nil {
		return err
	}
	_, err = t.conn.WriteToUDP(packet, t.remote)
	return err
}

func (t *Target) Run(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { t.conn.Close() })
	defer stop()

	buf := make([]byte, 65536)
	for {
		n, _, err := t.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			// On some systems a send to a port nobody listens on comes back
			// as an error on the next read; the application is just not
			// running yet.
			t.log.Debug("osc receive", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		messages, err := osc.Decode(buf[:n])
		if err != nil {
			t.log.Warn("ignoring a malformed OSC packet", "err", err)
			continue
		}
		for _, m := range messages {
			out := target.Message{Address: m.Address}
			for _, arg := range m.Args {
				switch v := arg.(type) {
				case int32:
					out.Args = append(out.Args, float64(v))
				case float32:
					out.Args = append(out.Args, float64(v))
				case string:
					out.Args = append(out.Args, v)
				case bool:
					if v {
						out.Args = append(out.Args, 1.0)
					} else {
						out.Args = append(out.Args, 0.0)
					}
				}
			}
			select {
			case t.feedback <- out:
			case <-ctx.Done():
				return nil
			}
		}
	}
}
