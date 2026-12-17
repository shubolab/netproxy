package netproxy

import (
	"context"
	"io"
	"net"
	"slices"
	"time"
)

// ServeSOCKS5 serves unauthenticated SOCKS5 CONNECT on a trusted listener.
// It is shorthand for Server{Dialer: d}.ServeSOCKS5(ctx, ln).
func ServeSOCKS5(ctx context.Context, ln net.Listener, d Dialer) error {
	return Server{Dialer: d}.ServeSOCKS5(ctx, ln)
}

// ServeSOCKS5 accepts SOCKS5 CONNECT requests. Negotiation and outbound
// dialing share a 30-second deadline. The server rejects BIND and UDP
// ASSOCIATE. Cancellation and listener ownership follow [Forward].
func (s Server) ServeSOCKS5(ctx context.Context, ln net.Listener) error {
	return serve(ctx, ln, s.serveSOCKS5)
}

func (s Server) serveSOCKS5(ctx context.Context, c net.Conn) {
	deadline := time.Now().Add(30 * time.Second)
	c.SetDeadline(deadline)
	if !s.negotiate(c) {
		return
	}

	var h [3]byte
	if _, err := io.ReadFull(c, h[:]); err != nil || h[0] != 5 || h[2] != 0 {
		return
	}
	reply := func(code byte) error {
		// A chained proxy may not expose the final bind address.
		_, err := c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
		return err
	}
	if h[1] != 1 {
		reply(7)
		return
	} // Command not supported.
	target, err := readTarget(c)
	if err != nil {
		reply(8)
		return
	}
	if _, _, err := splitTarget(target); err != nil {
		reply(8)
		return
	}
	dialCtx, cancel := context.WithDeadline(ctx, deadline)
	upstream, err := s.Dialer.DialContext(dialCtx, "tcp", target)
	cancel()
	if err != nil {
		reply(1)
		return
	}
	defer upstream.Close()
	if reply(0) != nil {
		return
	}
	c.SetDeadline(time.Time{})
	relay(ctx, c, upstream)
}

// Only accept the configured method, even when the client offers both.
func (s Server) negotiate(c net.Conn) bool {
	var version [1]byte
	if _, err := io.ReadFull(c, version[:]); err != nil || version[0] != 5 {
		return false
	}
	methods, err := readField(c)
	if err != nil {
		return false
	}
	var method byte
	if s.Authenticate != nil {
		method = 2
	}
	if !slices.Contains(methods, method) {
		c.Write([]byte{5, 255})
		return false
	}
	if _, err = c.Write([]byte{5, method}); err != nil {
		return false
	}
	if method == 0 {
		return true
	}

	// RFC 1929 uses its own subnegotiation version.
	if _, err = io.ReadFull(c, version[:]); err != nil || version[0] != 1 {
		return false
	}
	user, err := readField(c)
	if err != nil {
		return false
	}
	password, err := readField(c)
	if err != nil {
		return false
	}
	if len(user) == 0 || len(password) == 0 || !s.Authenticate(string(user), string(password)) {
		c.Write([]byte{1, 1})
		return false
	}
	_, err = c.Write([]byte{1, 0})
	return err == nil
}

// SOCKS5 variable-length fields have a one-byte length prefix.
func readField(r io.Reader) ([]byte, error) {
	var n [1]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	b := make([]byte, int(n[0]))
	_, err := io.ReadFull(r, b)
	return b, err
}
