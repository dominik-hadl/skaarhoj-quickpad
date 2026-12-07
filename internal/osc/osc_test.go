package osc

import (
	"bytes"
	"reflect"
	"testing"
)

func TestEncode(t *testing.T) {
	// The example from the OSC 1.0 specification.
	got, err := Encode(Message{Address: "/oscillator/4/frequency", Args: []any{float32(440)}})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("/oscillator/4/frequency\x00,f\x00\x00\x43\xdc\x00\x00")
	if !bytes.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	got, err = Encode(Message{Address: "/play"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("/play\x00\x00\x00,\x00\x00\x00"); !bytes.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	if _, err := Encode(Message{Address: "play"}); err == nil {
		t.Error("an address without a leading slash was accepted")
	}
	if _, err := Encode(Message{Address: "/x", Args: []any{struct{}{}}}); err == nil {
		t.Error("an unsupported argument type was accepted")
	}
}

func TestRoundTrip(t *testing.T) {
	in := Message{Address: "/a/b", Args: []any{int32(-7), float32(0.25), "hello", true, false, []byte{1, 2, 3}, ""}}
	packet, err := Encode(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(packet)%4 != 0 {
		t.Errorf("packet length %d is not a multiple of 4", len(packet))
	}
	out, err := Decode(packet)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || !reflect.DeepEqual(out[0], in) {
		t.Errorf("got %+v, want %+v", out, in)
	}
}

func TestEncodeConvertsGoNumbers(t *testing.T) {
	packet, err := Encode(Message{Address: "/action", Args: []any{40157, 0.5}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := Decode(packet)
	if err != nil {
		t.Fatal(err)
	}
	want := []any{int32(40157), float32(0.5)}
	if !reflect.DeepEqual(out[0].Args, want) {
		t.Errorf("got %#v, want %#v", out[0].Args, want)
	}
}

func TestDecodeBundle(t *testing.T) {
	a, _ := Encode(Message{Address: "/play", Args: []any{float32(1)}})
	b, _ := Encode(Message{Address: "/time/str", Args: []any{"0:01.500"}})
	element := func(p []byte) []byte {
		return append([]byte{0, 0, 0, byte(len(p))}, p...)
	}
	inner := append([]byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01"), element(b)...)
	bundle := append([]byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01"), element(a)...)
	bundle = append(bundle, element(inner)...)

	out, err := Decode(bundle)
	if err != nil {
		t.Fatal(err)
	}
	want := []Message{
		{Address: "/play", Args: []any{float32(1)}},
		{Address: "/time/str", Args: []any{"0:01.500"}},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("got %+v, want %+v", out, want)
	}
}

func TestDecodeRejectsBrokenPackets(t *testing.T) {
	good, _ := Encode(Message{Address: "/a", Args: []any{int32(1), "text"}})
	for cut := 1; cut < len(good); cut++ {
		if cut == 4 { // "/a" alone is a valid message without type tags
			continue
		}
		if _, err := Decode(good[:cut]); err == nil {
			t.Errorf("packet cut to %d bytes was accepted", cut)
		}
	}
	for _, bad := range [][]byte{
		nil,
		[]byte("noslash\x00,\x00\x00\x00"),
		[]byte("/a\x00\x00,z\x00\x00"),
		[]byte("#bundle\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\xff/a\x00\x00"),
	} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("packet %q was accepted", bad)
		}
	}
}
