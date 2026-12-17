package netproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"sync"
	"time"
)

// Forward serves a fixed TCP target. Canceling ctx closes ln and active
// connections. Forward waits for them to finish and returns ctx.Err().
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

// ServeSOCKS5 serves unauthenticated SOCKS5 CONNECT on a trusted listener.
// It has the same shutdown behavior as Forward.
func ServeSOCKS5(ctx context.Context, ln net.Listener, d Dialer) error {
	return serve(ctx, ln, func(ctx context.Context, c net.Conn) {
		deadline := time.Now().Add(30 * time.Second)
		c.SetDeadline(deadline)
		var h [3]byte
		if _, err := io.ReadFull(c, h[:2]); err != nil || h[0] != 5 {
			return
		}
		methods := make([]byte, h[1])
		if _, err := io.ReadFull(c, methods); err != nil {
			return
		}
		if !slices.Contains(methods, 0) {
			c.Write([]byte{5, 255})
			return
		}
		if _, err := c.Write([]byte{5, 0}); err != nil {
			return
		}
		if _, err := io.ReadFull(c, h[:]); err != nil || h[0] != 5 || h[2] != 0 {
			return
		}
		reply := func(code byte) error {
			// An upstream tunnel need not expose its remote bind address.
			_, err := c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
			return err
		}
		if h[1] != 1 {
			reply(7)
			return
		}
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
		upstream, err := d.DialContext(dialCtx, "tcp", target)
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

// HTTPHandler returns an unauthenticated HTTP forward proxy and HTTP/1.1
// CONNECT handler. Serve only on a trusted listener. The caller controls
// listener timeouts and must manage hijacked connections on shutdown.
func HTTPHandler(d Dialer) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(pr *httputil.ProxyRequest) { pr.Out.Host = pr.Out.URL.Host },
		Transport: &http.Transport{DialContext: d.DialContext, IdleConnTimeout: 90 * time.Second},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			if r.URL.Scheme != "http" || r.URL.Host == "" || r.URL.User != nil {
				http.Error(w, "expected an absolute HTTP URL", http.StatusBadRequest)
				return
			}
			proxy.ServeHTTP(w, r)
			return
		}
		if r.ProtoMajor != 1 {
			http.Error(w, "HTTP/1.1 required", http.StatusHTTPVersionNotSupported)
			return
		}
		if _, _, err := splitTarget(r.Host); err != nil {
			http.Error(w, "invalid target", http.StatusBadRequest)
			return
		}
		upstream, err := d.DialContext(r.Context(), "tcp", r.Host)
		if err != nil {
			http.Error(w, "connect failed", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, "HTTP/1.1 required", http.StatusHTTPVersionNotSupported)
			return
		}
		defer c.Close()
		c.SetDeadline(time.Time{})
		if _, err = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		relay(r.Context(), buffered(c, rw.Reader), upstream)
	})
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
