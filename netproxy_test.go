package netproxy_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	np "github.com/shubolab/netproxy"
)

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func start(t *testing.T, serve func(context.Context, net.Listener) error) string {
	t.Helper()
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("shutdown: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("server did not stop")
		}
	})
	return ln.Addr().String()
}

func socksServer(t *testing.T, d np.Dialer) np.SOCKS5 {
	return np.SOCKS5{Addr: start(t, func(ctx context.Context, ln net.Listener) error {
		return np.ServeSOCKS5(ctx, ln, d)
	})}
}

func httpServer(t *testing.T, d np.Dialer) np.HTTP {
	s := httptest.NewServer(np.HTTPHandler(d))
	t.Cleanup(s.Close)
	return np.HTTP{Addr: s.Listener.Addr().String()}
}

func oneConn(t *testing.T, f func(net.Conn)) string {
	ln := listen(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(4 * time.Second))
		f(c)
	}()
	t.Cleanup(func() { ln.Close(); <-done })
	return ln.Addr().String()
}

// A server that waits for the request's FIN before responding.
func roundTrip(t *testing.T, d np.Dialer, target string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := c.RemoteAddr(); got.Network() != "tcp" || got.String() != target {
		t.Fatalf("RemoteAddr = %s %s, want tcp %s", got.Network(), got, target)
	}
	cancel() // Cancellation after DialContext returns must leave the tunnel open.
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	if err = c.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "echo:hello" {
		t.Fatalf("read %q: %v", got, err)
	}
}

func echo(t *testing.T) string {
	return oneConn(t, func(c net.Conn) {
		b, err := io.ReadAll(c)
		if err == nil {
			fmt.Fprintf(c, "echo:%s", b)
		}
	})
}

func TestChains(t *testing.T) {
	direct := &net.Dialer{Timeout: time.Second}
	h := httpServer(t, direct)
	s := socksServer(t, direct)
	for name, d := range map[string]np.Dialer{
		"direct":           np.Chain(),
		"http-socks":       np.Chain(h, s),
		"socks-http":       np.Chain(s, h),
		"socks-http-socks": np.Chain(s, h, s),
	} {
		t.Run(name, func(t *testing.T) { roundTrip(t, d, echo(t)) })
	}
}

func TestProtocolConversion(t *testing.T) {
	h := httpServer(t, &net.Dialer{})
	s := socksServer(t, &net.Dialer{})
	t.Run("SOCKS5 over HTTP", func(t *testing.T) {
		local := socksServer(t, np.Chain(h))
		roundTrip(t, np.Chain(local), echo(t))
	})
	t.Run("HTTP over SOCKS5", func(t *testing.T) {
		local := httpServer(t, np.Chain(s))
		roundTrip(t, np.Chain(local), echo(t))
	})
	t.Run("TCP over HTTP", func(t *testing.T) {
		addr := echo(t)
		local := start(t, func(ctx context.Context, ln net.Listener) error {
			return np.Forward(ctx, ln, addr, np.Chain(h))
		})
		roundTrip(t, np.Chain(), local)
	})
}

func TestHTTPForward(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s", r.URL.RequestURI(), r.Header.Get("Proxy-Authorization"))
	}))
	defer origin.Close()
	h := httpServer(t, np.Chain(socksServer(t, &net.Dialer{})))
	tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: h.Addr, User: url.UserPassword("a", "b")})}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	res, err := client.Get(origin.URL + "/path?q=1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || string(b) != "/path?q=1|" {
		t.Fatalf("body %q: %v", b, err)
	}
}

func TestTLSProxy(t *testing.T) {
	handler := np.HTTPHandler(&net.Dialer{})
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "Basic YTpi" {
			w.WriteHeader(407)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	roots := x509.NewCertPool()
	roots.AddCert(proxy.Certificate())
	h := np.HTTP{Addr: proxy.Listener.Addr().String(), TLSConfig: &tls.Config{RootCAs: roots}}
	if c, err := np.Chain(h).DialContext(t.Context(), "tcp", "example.invalid:80"); err == nil || !strings.Contains(err.Error(), "407") {
		if c != nil {
			c.Close()
		}
		t.Fatalf("expected 407, got %v", err)
	}
	h.User = url.UserPassword("a", "b")
	roundTrip(t, np.Chain(h), echo(t))
}

func TestBufferedGreeting(t *testing.T) {
	addr := oneConn(t, func(c net.Conn) {
		if _, err := http.ReadRequest(bufio.NewReader(c)); err != nil {
			return
		}
		io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\nSSH-2.0-test\r\n"+strings.Repeat("x", 70000))
	})
	c, err := np.Chain(np.HTTP{Addr: addr}).DialContext(t.Context(), "tcp", "example.invalid:22")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "SSH-2.0-test\r\n"+strings.Repeat("x", 70000) {
		t.Fatalf("greeting: %d bytes, %v", len(got), err)
	}
}

func TestRemoteDNS(t *testing.T) {
	for _, target := range []string{"db.internal.invalid:5432", "[2001:db8::f]:5432", "192.0.2.7:5432"} {
		t.Run(target, func(t *testing.T) {
			addr := echo(t)
			d := np.DialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
				if address != target {
					return nil, fmt.Errorf("unexpected target %q", address)
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			})
			roundTrip(t, np.Chain(socksServer(t, d)), target)
		})
	}
}

func TestCanceledHandshake(t *testing.T) {
	for _, proto := range []string{"http", "socks"} {
		t.Run(proto, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			addr := oneConn(t, func(c net.Conn) {
				var b [1]byte
				if _, err := io.ReadFull(c, b[:]); err == nil {
					cancel()
				}
				io.Copy(io.Discard, c)
			})
			var hop np.Hop = np.HTTP{Addr: addr}
			if proto == "socks" {
				hop = np.SOCKS5{Addr: addr}
			}
			_, err := np.Chain(hop).DialContext(ctx, "tcp", "example.invalid:80")
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestInvalidTargets(t *testing.T) {
	d := np.ChainFrom(np.DialFunc(func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("unexpected network access")
		return nil, nil
	}), np.HTTP{Addr: "localhost:8080"})
	for _, addr := range []string{"no-port", ":80", "host:0", "host:65536", "db\r\nBad:80"} {
		if _, err := d.DialContext(t.Context(), "tcp", addr); err == nil {
			t.Errorf("accepted %q", addr)
		}
	}
	if _, err := d.DialContext(t.Context(), "udp", "localhost:53"); err == nil {
		t.Error("accepted UDP")
	}
}

func TestSOCKS5Auth(t *testing.T) {
	for _, accept := range []bool{false, true} {
		addr := oneConn(t, func(c net.Conn) {
			exchange := func(expect, reply string) bool {
				data := make([]byte, len(expect))
				if _, err := io.ReadFull(c, data); err != nil || string(data) != expect {
					t.Errorf("unexpected message: %x, %v", data, err)
					return false
				}
				_, err := io.WriteString(c, reply)
				return err == nil
			}
			if !exchange("\x05\x01\x02", "\x05\x02") {
				return
			}
			if !accept {
				exchange("\x01\x01u\x01p", "\x01\x01")
				return
			}
			if !exchange("\x01\x01u\x01p", "\x01\x00") {
				return
			}
			exchange("\x05\x01\x00\x03\x02db\x15\x38", "\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00")
		})
		d := np.Chain(np.SOCKS5{Addr: addr, User: url.UserPassword("u", "p")})
		c, err := d.DialContext(t.Context(), "tcp", "db:5432")
		if c != nil {
			c.Close()
		}
		if (err == nil) != accept {
			t.Fatalf("accept=%v: %v", accept, err)
		}
	}
}

func TestShutdownDuringHandshake(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- np.ServeSOCKS5(ctx, ln, &net.Dialer{}) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = c.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(c, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handshake blocked shutdown")
	}
}
