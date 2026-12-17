package netproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
)

// Server accepts proxy clients and opens their requested connections using
// Dialer. Use a trusted listener and restrict destinations in Dialer as needed.
// Credentials alone do not encrypt the connection to the proxy.
type Server struct {
	// Dialer is required and must support concurrent calls.
	Dialer Dialer

	// Authenticate, if set, requires HTTP Basic proxy authentication or
	// SOCKS5 username/password authentication. It may run concurrently.
	// A nil callback permits unauthenticated clients.
	Authenticate func(username, password string) bool
}

// Forward copies each accepted TCP connection to the same target via d.
// For example, use a loopback listener to give a database GUI a local port.
// Configure d to bound dial time if needed.
//
// After target validation Forward owns ln. Canceling ctx closes ln and
// active connections, waits for handlers to return and returns ctx.Err().
// An Accept error also stops all handlers. Individual dial or copy failures
// close just that client connection.
func Forward(ctx context.Context, ln net.Listener, target string, d Dialer) error {
	if _, _, err := splitTarget(target); err != nil {
		return err
	}
	return serve(ctx, ln, func(ctx context.Context, c net.Conn) {
		upstream, err := d.DialContext(ctx, "tcp", target)
		if err != nil {
			return
		}
		defer upstream.Close()
		relay(ctx, c, upstream)
	})
}

func serve(parent context.Context, ln net.Listener, handle func(context.Context, net.Conn)) error {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer func() {
		cancel()
		if stop() {
			ln.Close()
		}
		wg.Wait()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		wg.Go(func() {
			defer c.Close()
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			handle(ctx, c)
		})
	}
}

func closeWrite(c net.Conn) error {
	if w, ok := c.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.ErrUnsupported
}

// A clean EOF ends just one direction. A peer may wait for that EOF before
// sending its response. An error must release both blocked copy loops.
func relay(ctx context.Context, a, b net.Conn) {
	closeBoth := func() { a.Close(); b.Close() }
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	copyStream := func(dst, src net.Conn) {
		if _, err := io.Copy(dst, src); err != nil || closeWrite(dst) != nil {
			closeBoth()
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); copyStream(a, b) }()
	copyStream(b, a)
	<-done
}
