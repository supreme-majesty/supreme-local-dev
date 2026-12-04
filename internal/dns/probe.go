package dns

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// ProbeUDP sends one DNS A query for name to addr ("host:port") over UDP and
// reports whether a valid answer came back. It exercises the same path the
// OS resolver uses: Docker Desktop can silently lose the UDP forward of a
// published port while TCP keeps working, leaving the container "running"
// but every *.test lookup failing.
func ProbeUDP(ctx context.Context, addr, name string) error {
	query, id, err := buildAQuery(name)
	if err != nil {
		return err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", addr)
	if err != nil {
		return fmt.Errorf("dial %s: %w", addr, err)
	}
	defer conn.Close()

	deadline := time.Now().Add(2 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	if _, err := conn.Write(query); err != nil {
		return fmt.Errorf("send query to %s: %w", addr, err)
	}
	buf := make([]byte, 512)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return fmt.Errorf("no UDP answer from %s: %w", addr, err)
		}
		if n < 12 || binary.BigEndian.Uint16(buf[0:2]) != id {
			continue // stray or truncated datagram; keep waiting until the deadline
		}
		return checkAnswer(buf[:n])
	}
}

// buildAQuery encodes a minimal recursive A/IN query and returns it with its ID.
func buildAQuery(name string) ([]byte, uint16, error) {
	name = strings.Trim(strings.TrimSpace(name), ".")
	if name == "" {
		return nil, 0, errors.New("empty DNS name")
	}
	var idb [2]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return nil, 0, err
	}
	id := binary.BigEndian.Uint16(idb[:])

	msg := make([]byte, 12, 12+len(name)+6)
	binary.BigEndian.PutUint16(msg[0:2], id)
	binary.BigEndian.PutUint16(msg[2:4], 0x0100) // RD
	binary.BigEndian.PutUint16(msg[4:6], 1)      // QDCOUNT
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return nil, 0, fmt.Errorf("invalid DNS name %q", name)
		}
		msg = append(msg, byte(len(label)))
		msg = append(msg, label...)
	}
	msg = append(msg, 0, 0, 1, 0, 1) // root, QTYPE=A, QCLASS=IN
	return msg, id, nil
}

// checkAnswer validates the header of a DNS response.
func checkAnswer(resp []byte) error {
	flags := binary.BigEndian.Uint16(resp[2:4])
	if flags&0x8000 == 0 {
		return errors.New("DNS reply is not a response")
	}
	if rcode := flags & 0x000F; rcode != 0 {
		return fmt.Errorf("DNS server returned rcode %d", rcode)
	}
	if binary.BigEndian.Uint16(resp[6:8]) == 0 {
		return errors.New("DNS server returned no answer records")
	}
	return nil
}
