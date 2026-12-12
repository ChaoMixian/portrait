package tunhelper

import (
	"bytes"
	"io"
	"net"
	"net/netip"
	"testing"
)

func TestValidateOpenRequest(t *testing.T) {
	valid := OpenRequest{
		Name:     "utun10",
		Prefix:   netip.MustParsePrefix("100.64.0.0/10"),
		SelfAddr: netip.MustParseAddr("100.77.94.57"),
		MTU:      1500,
	}
	got, err := ValidateOpenRequest(valid)
	if err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if got.MTU != 1500 {
		t.Fatalf("MTU = %d, want 1500", got.MTU)
	}

	cases := []struct {
		name string
		req  OpenRequest
	}{
		{
			name: "default route rejected",
			req: OpenRequest{
				Prefix:   netip.MustParsePrefix("0.0.0.0/0"),
				SelfAddr: netip.MustParseAddr("10.0.0.1"),
			},
		},
		{
			name: "prefix too broad",
			req: OpenRequest{
				Prefix:   netip.MustParsePrefix("100.0.0.0/7"),
				SelfAddr: netip.MustParseAddr("100.1.0.1"),
			},
		},
		{
			name: "prefix too narrow",
			req: OpenRequest{
				Prefix:   netip.MustParsePrefix("100.64.0.0/31"),
				SelfAddr: netip.MustParseAddr("100.64.0.0"),
			},
		},
		{
			name: "self outside prefix",
			req: OpenRequest{
				Prefix:   netip.MustParsePrefix("100.64.0.0/10"),
				SelfAddr: netip.MustParseAddr("10.0.0.1"),
			},
		},
		{
			name: "mtu out of bounds",
			req: OpenRequest{
				Prefix:   netip.MustParsePrefix("100.64.0.0/10"),
				SelfAddr: netip.MustParseAddr("100.77.94.57"),
				MTU:      99999,
			},
		},
	}
	for _, tc := range cases {
		if _, err := ValidateOpenRequest(tc.req); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}

func TestPacketStreamRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	psA := NewPacketStream(a)
	psB := NewPacketStream(b)

	want := []byte{0x45, 0x00, 0x00, 0x1c, 0xde, 0xad, 0xbe, 0xef}
	errCh := make(chan error, 1)
	go func() {
		_, err := psA.WritePacket(want)
		errCh <- err
	}()

	buf := make([]byte, 64)
	n, err := psB.ReadPacket(buf)
	if err != nil {
		t.Fatalf("ReadPacket: %v", err)
	}
	if wErr := <-errCh; wErr != nil {
		t.Fatalf("WritePacket: %v", wErr)
	}
	if !bytes.Equal(buf[:n], want) {
		t.Fatalf("got %x, want %x", buf[:n], want)
	}

	// Short buffer drains oversized packet without desynchronizing subsequent packets.
	go func() {
		_, _ = psA.WritePacket(bytes.Repeat([]byte{0xAA}, 20))
		_, _ = psA.WritePacket(want)
	}()
	small := make([]byte, 8)
	if _, err := psB.ReadPacket(small); err != io.ErrShortBuffer {
		t.Fatalf("expected ErrShortBuffer, got %v", err)
	}
	n, err = psB.ReadPacket(buf)
	if err != nil || !bytes.Equal(buf[:n], want) {
		t.Fatalf("after short buffer got (%x, %v), want %x", buf[:n], err, want)
	}
}
