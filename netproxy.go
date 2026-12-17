package netproxy

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
)

// Dialer opens a connection to address. Implementations must allow concurrent
// calls. A canceled context interrupts setup, never an established stream.
// Both [net.Dialer] (by pointer) and an existing *ssh.Client satisfy Dialer.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// DialFunc adapts a function to Dialer.
type DialFunc func(context.Context, string, string) (net.Conn, error)

// DialContext calls f with the supplied network and address.
func (f DialFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

// A Hop negotiates a tunnel on a connection to Address. Connect must return
// a connection that owns the input on success. On failure Chain closes it.
// Implementations must be safe for concurrent use and unblock on input close.
type Hop interface {
	// Address returns the proxy endpoint as host:port.
	Address() string

	// Connect asks this proxy to open a stream to target, which may be
	// another hop. The caller has already connected conn to Address().
	Connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error)
}

// Chain builds a reusable dialer in client-to-destination order. With no
// hops it returns a direct *net.Dialer. See [ChainFrom] for the dialing rules.
func Chain(hops ...Hop) Dialer { return ChainFrom(&net.Dialer{}, hops...) }

// ChainFrom uses first to reach the first hop. With no hops it returns first.
// Configure first and the hops before use and keep their settings immutable.
//
// A non-empty chain accepts "tcp" and host:port addresses with numeric ports.
// Only first needs to resolve the initial hop. Each proxy receives the next
// address verbatim. A dial deadline covers setup across the entire chain.
//
// The resulting connection reports the requested target as its RemoteAddr,
// including the original hostname. A new dial may resolve it to a different
// IP. LocalAddr and deadline support depend on the underlying transport.
func ChainFrom(first Dialer, hops ...Hop) Dialer {
	if len(hops) == 0 {
		return first
	}
	hops = slices.Clone(hops)
	return DialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			return nil, net.UnknownNetworkError(network)
		}
		if _, _, err := splitTarget(address); err != nil {
			return nil, err
		}
		for i, h := range hops {
			if _, _, err := splitTarget(h.Address()); err != nil {
				return nil, fmt.Errorf("hop %d: %w", i+1, err)
			}
		}
		raw, err := first.DialContext(ctx, "tcp", hops[0].Address())
		if err != nil {
			return nil, fmt.Errorf("dial hop 1: %w", err)
		}
		// Closing the underlying stream also interrupts handshakes on connections
		// that cannot implement deadlines (for example SSH channels).
		stop := context.AfterFunc(ctx, func() { raw.Close() })
		defer stop()
		conn := raw
		for i, h := range hops {
			target := address
			if i+1 < len(hops) {
				target = hops[i+1].Address()
			}
			next, err := h.Connect(ctx, conn, target)
			if err != nil {
				conn.Close()
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				return nil, fmt.Errorf("hop %d (%T %s): %w", i+1, h, h.Address(), err)
			}
			// Downstream clients (including pgx when sending CancelRequest)
			// may dial RemoteAddr again. Never send them to the first proxy.
			conn = &tunnelConn{Conn: next, target: targetAddr(target)}
		}
		if !stop() {
			conn.Close()
			return nil, ctx.Err()
		}
		return conn, nil
	})
}

type targetAddr string

func (a targetAddr) Network() string { return "tcp" }
func (a targetAddr) String() string  { return string(a) }

type tunnelConn struct {
	net.Conn
	target targetAddr
}

func (c *tunnelConn) RemoteAddr() net.Addr { return c.target }
func (c *tunnelConn) CloseWrite() error    { return closeWrite(c.Conn) }

func splitTarget(addr string) (string, uint16, error) {
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.ParseUint(p, 10, 16)
	if err != nil || port == 0 || host == "" || strings.ContainsAny(host, " /?#@\\\t\r\n\x00") {
		return "", 0, &net.AddrError{Err: "invalid target", Addr: addr}
	}
	return host, uint16(port), nil
}
