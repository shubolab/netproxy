package handshake

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestWithoutCancellation(t *testing.T) {
	c, peer := net.Pipe()
	defer c.Close()
	defer peer.Close()
	got, err := Run(context.Background(), c, func() (net.Conn, error) { return c, nil })
	if err != nil || got != c {
		t.Fatalf("got %v, %v", got, err)
	}
}

// Closing a connection on cancellation must interrupt a blocking read even
// when the protocol adapter has no support for read/write deadlines.
func TestCancelDuringRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c, peer := net.Pipe()
	defer c.Close()
	defer peer.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	got, err := Run(ctx, c, func() (net.Conn, error) {
		cancel()
		var b [1]byte
		if _, err := c.Read(b[:]); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("read: %v", err)
		}
		// Simulate a handshake that returns a result just as cancellation wins.
		return c, nil
	})
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v", got, err)
	}
}
