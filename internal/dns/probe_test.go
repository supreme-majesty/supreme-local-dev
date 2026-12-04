package dns

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

// fakeDNS answers every query on a loopback UDP socket using reply.
func fakeDNS(t *testing.T, reply func(q []byte) []byte) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if r := reply(append([]byte(nil), buf[:n]...)); r != nil {
				_, _ = pc.WriteTo(r, from)
			}
		}
	}()
	return pc.LocalAddr().String()
}

// answerA turns a query into a response with one A record (127.0.0.1).
func answerA(q []byte, rcode uint16, answers uint16) []byte {
	r := append([]byte(nil), q...)
	binary.BigEndian.PutUint16(r[2:4], 0x8180|rcode)
	binary.BigEndian.PutUint16(r[6:8], answers)
	if answers > 0 {
		r = append(r, 0xC0, 0x0C, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
	}
	return r
}

func TestProbeUDPSuccess(t *testing.T) {
	addr := fakeDNS(t, func(q []byte) []byte { return answerA(q, 0, 1) })
	if err := ProbeUDP(context.Background(), addr, "sld.test"); err != nil {
		t.Fatalf("expected healthy probe, got %v", err)
	}
}

func TestProbeUDPFailures(t *testing.T) {
	cases := map[string]func(q []byte) []byte{
		"nxdomain":   func(q []byte) []byte { return answerA(q, 3, 0) },
		"no answers": func(q []byte) []byte { return answerA(q, 0, 0) },
		"silent":     func(q []byte) []byte { return nil },
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			addr := fakeDNS(t, reply)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if err := ProbeUDP(ctx, addr, "sld.test"); err == nil {
				t.Fatal("expected probe failure")
			}
		})
	}
}

func TestBuildAQuery(t *testing.T) {
	q, id, err := buildAQuery("a.b.test.")
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint16(q[0:2]) != id {
		t.Error("query ID mismatch")
	}
	want := []byte{1, 'a', 1, 'b', 4, 't', 'e', 's', 't', 0, 0, 1, 0, 1}
	if string(q[12:]) != string(want) {
		t.Errorf("question = %v, want %v", q[12:], want)
	}
	if _, _, err := buildAQuery(""); err == nil {
		t.Error("expected error for empty name")
	}
}
