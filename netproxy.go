// Package netproxy composes TCP tunnels and forwards local connections.
// Hops run in the order supplied. Only the first address needs local DNS.
package netproxy

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
)

// Dialer is implemented by *net.Dialer and *ssh.Client.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// DialFunc adapts a function to Dialer.
type DialFunc func(context.Context, string, string) (net.Conn, error)

func (f DialFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

// A Hop negotiates a tunnel on a connection to Address. Connect must return
// a connection that owns the input on success. On failure Chain closes it.
// Implementations must be safe for concurrent use and unblock on input close.
type Hop interface {
	Address() string
	Connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error)
}

// Chain uses a net.Dialer to reach the first hop. With zero hops it dials directly.
func Chain(hops ...Hop) Dialer { return ChainFrom(&net.Dialer{}, hops...) }

// ChainFrom uses first to reach the first hop. Do not mutate the hops after use.
// A non-empty chain accepts network "tcp" and numeric ports.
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
			conn = next
		}
		if !stop() {
			conn.Close()
			return nil, ctx.Err()
		}
		return conn, nil
	})
}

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
