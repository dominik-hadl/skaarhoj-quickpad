// Package osc encodes and decodes Open Sound Control 1.0 packets.
package osc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// Message is an OSC message. Args hold int32, float32, string, bool or
// []byte values; Encode also accepts int and float64.
type Message struct {
	Address string
	Args    []any
}

// Encode returns the packet for one message.
func Encode(m Message) ([]byte, error) {
	if len(m.Address) == 0 || m.Address[0] != '/' {
		return nil, fmt.Errorf("osc: address %q does not start with /", m.Address)
	}
	out := appendString(nil, m.Address)
	tags := []byte{','}
	var data []byte
	for _, arg := range m.Args {
		switch v := arg.(type) {
		case int32:
			tags, data = append(tags, 'i'), binary.BigEndian.AppendUint32(data, uint32(v))
		case int:
			if v < math.MinInt32 || v > math.MaxInt32 {
				return nil, fmt.Errorf("osc: integer %d does not fit in 32 bits", v)
			}
			tags, data = append(tags, 'i'), binary.BigEndian.AppendUint32(data, uint32(int32(v)))
		case float32:
			tags, data = append(tags, 'f'), binary.BigEndian.AppendUint32(data, math.Float32bits(v))
		case float64:
			tags, data = append(tags, 'f'), binary.BigEndian.AppendUint32(data, math.Float32bits(float32(v)))
		case string:
			tags, data = append(tags, 's'), appendString(data, v)
		case bool:
			if v {
				tags = append(tags, 'T')
			} else {
				tags = append(tags, 'F')
			}
		case []byte:
			tags = append(tags, 'b')
			data = binary.BigEndian.AppendUint32(data, uint32(len(v)))
			data = pad(append(data, v...))
		default:
			return nil, fmt.Errorf("osc: cannot send argument of type %T", arg)
		}
	}
	out = appendString(out, string(tags))
	return append(out, data...), nil
}

// Decode returns the messages in a packet, which is either one message or a
// bundle of messages and further bundles. Time tags are ignored: everything
// is taken as meant for now.
func Decode(packet []byte) ([]Message, error) {
	return decode(packet, nil, 0)
}

var errShort = errors.New("osc: packet is cut short")

func decode(packet []byte, out []Message, depth int) ([]Message, error) {
	if depth > 8 {
		return nil, errors.New("osc: bundles nested too deeply")
	}
	if len(packet) >= 8 && string(packet[:8]) == "#bundle\x00" {
		rest := packet[8:]
		if len(rest) < 8 {
			return nil, errShort
		}
		rest = rest[8:] // time tag
		for len(rest) > 0 {
			if len(rest) < 4 {
				return nil, errShort
			}
			size := int(binary.BigEndian.Uint32(rest))
			rest = rest[4:]
			if size < 0 || size > len(rest) {
				return nil, errShort
			}
			var err error
			if out, err = decode(rest[:size], out, depth+1); err != nil {
				return nil, err
			}
			rest = rest[size:]
		}
		return out, nil
	}

	address, rest, err := readString(packet)
	if err != nil {
		return nil, err
	}
	if len(address) == 0 || address[0] != '/' {
		return nil, fmt.Errorf("osc: address %q does not start with /", address)
	}
	m := Message{Address: address}
	if len(rest) == 0 { // very old senders leave out the type tags
		return append(out, m), nil
	}
	tags, rest, err := readString(rest)
	if err != nil {
		return nil, err
	}
	if len(tags) == 0 || tags[0] != ',' {
		return nil, fmt.Errorf("osc: malformed type tags %q", tags)
	}
	for _, tag := range tags[1:] {
		switch tag {
		case 'i':
			if len(rest) < 4 {
				return nil, errShort
			}
			m.Args, rest = append(m.Args, int32(binary.BigEndian.Uint32(rest))), rest[4:]
		case 'f':
			if len(rest) < 4 {
				return nil, errShort
			}
			m.Args, rest = append(m.Args, math.Float32frombits(binary.BigEndian.Uint32(rest))), rest[4:]
		case 's', 'S':
			var s string
			if s, rest, err = readString(rest); err != nil {
				return nil, err
			}
			m.Args = append(m.Args, s)
		case 'b':
			if len(rest) < 4 {
				return nil, errShort
			}
			size := int(binary.BigEndian.Uint32(rest))
			rest = rest[4:]
			padded := (size + 3) &^ 3
			if size < 0 || padded > len(rest) {
				return nil, errShort
			}
			m.Args, rest = append(m.Args, append([]byte(nil), rest[:size]...)), rest[padded:]
		case 'T':
			m.Args = append(m.Args, true)
		case 'F':
			m.Args = append(m.Args, false)
		case 'h', 'd', 't': // 64-bit integer, double, time tag: skipped
			if len(rest) < 8 {
				return nil, errShort
			}
			rest = rest[8:]
		case 'N', 'I': // nil, impulse: no data
		default:
			return nil, fmt.Errorf("osc: unsupported argument type %q", tag)
		}
	}
	return append(out, m), nil
}

func appendString(b []byte, s string) []byte {
	return pad(append(append(b, s...), 0))
}

func pad(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func readString(b []byte) (s string, rest []byte, err error) {
	for i, c := range b {
		if c == 0 {
			end := (i + 4) &^ 3 // the terminator and padding to four bytes
			if end > len(b) {
				return "", nil, errShort
			}
			return string(b[:i]), b[end:], nil
		}
	}
	return "", nil, errShort
}
