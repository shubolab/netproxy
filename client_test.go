package netproxy_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"

	np "github.com/shubolab/netproxy"
)

// replayConn keeps client writes separate from the scripted proxy replies.
// The tests use wire data independent of the package's server implementations.
type replayConn struct {
	net.Conn
	replies  io.Reader
	requests bytes.Buffer
	closed   bool
}

func (c *replayConn) Read(p []byte) (int, error)  { return c.replies.Read(p) }
func (c *replayConn) Write(p []byte) (int, error) { return c.requests.Write(p) }
func (c *replayConn) Close() error {
	c.closed = true
	return nil
}

func TestChainFromWireOrder(t *testing.T) {
	// A SOCKS hop opens the HTTP proxy. That proxy opens the IPv6 target.
	// The first application bytes arrive alongside the CONNECT response.
	const replies = "\x05\x00" + "\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00" +
		"HTTP/1.1 103 Early Hints\r\n\r\nHTTP/1.1 200 OK\r\n\r\nhello"
	wire := &replayConn{replies: strings.NewReader(replies)}
	first := np.DialFunc(func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != "first.invalid:1080" {
			t.Fatalf("first dial: %s %s", network, addr)
		}
		return wire, nil
	})
	d := np.ChainFrom(first,
		np.SOCKS5{Addr: "first.invalid:1080"},
		np.HTTP{Addr: "http.invalid:8080", User: url.UserPassword("a", "b")},
	)
	const target = "[2001:db8::1]:443"
	c, err := d.DialContext(t.Context(), "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// No-auth greeting, then CONNECT to the 12-byte domain and port 8080.
	const socks = "\x05\x01\x00" + "\x05\x01\x00\x03\x0chttp.invalid\x1f\x90"
	if got := wire.requests.Next(len(socks)); string(got) != socks {
		t.Fatalf("SOCKS request: %x", got)
	}
	req, err := http.ReadRequest(bufio.NewReader(&wire.requests))
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "CONNECT" || req.RequestURI != target || req.Host != target {
		t.Fatalf("request: %s %q, host %q", req.Method, req.RequestURI, req.Host)
	}
	if req.Header.Get("Proxy-Authorization") != "Basic YTpi" || req.Header.Get("Authorization") != "" {
		t.Error("expected credentials only in Proxy-Authorization")
	}
	if got, err := io.ReadAll(c); err != nil || string(got) != "hello" {
		t.Fatalf("greeting: %q, %v", got, err)
	}
}

func TestChainFromErrors(t *testing.T) {
	cause := errors.New("first dial failed")
	calls := 0
	first := np.DialFunc(func(context.Context, string, string) (net.Conn, error) {
		calls++
		return nil, cause
	})
	h := np.HTTP{Addr: "first.invalid:80"}
	d := np.ChainFrom(first, h, np.SOCKS5{Addr: "missing-port"})
	if _, err := d.DialContext(t.Context(), "tcp", "db.invalid:5432"); err == nil || calls != 0 {
		t.Fatalf("invalid second hop: err=%v, dials=%d", err, calls)
	}

	d = np.ChainFrom(first, h)
	if _, err := d.DialContext(t.Context(), "tcp", "db.invalid:5432"); !errors.Is(err, cause) {
		t.Fatalf("lost dial error: %v", err)
	}

	// A truncated second handshake must release the first tunnel.
	wire := &replayConn{replies: strings.NewReader("HTTP/1.1 200 OK\r\n\r\n\x05")}
	base := np.DialFunc(func(context.Context, string, string) (net.Conn, error) {
		return wire, nil
	})
	d = np.ChainFrom(base, h, np.SOCKS5{Addr: "second.invalid:1080"})
	_, err := d.DialContext(t.Context(), "tcp", "db.invalid:5432")
	if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "second.invalid:1080") || !wire.closed {
		t.Fatalf("second handshake: err=%v, closed=%v", err, wire.closed)
	}
}

func TestHTTPSProxyIdentity(t *testing.T) {
	// Even when the certificate is trusted, verify the proxy identity
	// before sending a CONNECT request or any proxy credentials.
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("sent a request to a proxy with a mismatched certificate")
	}))
	proxy.Config.ErrorLog = log.New(io.Discard, "", 0) // The TLS alert is expected.
	proxy.StartTLS()
	defer proxy.Close()

	roots := x509.NewCertPool()
	roots.AddCert(proxy.Certificate())
	h := np.HTTP{
		Addr:      proxy.Listener.Addr().String(),
		TLSConfig: &tls.Config{RootCAs: roots, ServerName: "wrong.invalid"},
		User:      url.UserPassword("a", "b"),
	}
	_, err := np.Chain(h).DialContext(t.Context(), "tcp", "db.invalid:5432")
	var mismatch x509.HostnameError
	if !errors.As(err, &mismatch) {
		t.Fatalf("expected certificate hostname mismatch, got %v", err)
	}
}

func TestHTTPConnectRejectsBadReplies(t *testing.T) {
	h := np.HTTP{Addr: "proxy.invalid:80"}
	header := strings.Repeat("x", 34<<10)
	for name, reply := range map[string]string{
		"truncated":             "HTTP/1.1 200 OK\r\n",
		"bad-status":            "not HTTP\r\n\r\n",
		"upgrade":               "HTTP/1.1 101 Switching Protocols\r\n\r\nHTTP/1.1 200 OK\r\n\r\n",
		"redirect":              "HTTP/1.1 302 Found\r\nLocation: http://other.invalid\r\n\r\n",
		"combined-header-limit": "HTTP/1.1 103 Early Hints\r\nX: " + header + "\r\n\r\nHTTP/1.1 200 OK\r\nX: " + header + "\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			wire := &replayConn{replies: strings.NewReader(reply)}
			if _, err := h.Connect(t.Context(), wire, "db.invalid:5432"); err == nil {
				t.Fatal("expected CONNECT rejection")
			}
		})
	}
}

func TestSharedHTTPSDialer(t *testing.T) {
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxy.Close)
	roots := x509.NewCertPool()
	roots.AddCert(proxy.Certificate())
	cfg := &tls.Config{RootCAs: roots, NextProtos: []string{"h2"}}
	d := np.Chain(np.HTTP{Addr: proxy.Listener.Addr().String(), TLSConfig: cfg})

	for _, target := range []string{"a.invalid:80", "b.invalid:443", "c.invalid:5432", "[::1]:6379"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			c, err := d.DialContext(t.Context(), "tcp", target)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.RemoteAddr().String() != target {
				t.Fatalf("got %s, want %s", c.RemoteAddr(), target)
			}
			if cfg.ServerName != "" || len(cfg.NextProtos) != 1 || cfg.NextProtos[0] != "h2" {
				t.Error("dial mutated the shared TLS configuration")
			}
		})
	}
}

func TestConnectAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, h := range []np.Hop{np.HTTP{}, np.SOCKS5{}} {
		wire := &replayConn{replies: strings.NewReader("")}
		_, err := h.Connect(ctx, wire, "db.invalid:5432")
		if !errors.Is(err, context.Canceled) || !wire.closed || wire.requests.Len() != 0 {
			t.Errorf("%T: err=%v, closed=%v, sent %d bytes", h, err, wire.closed, wire.requests.Len())
		}
	}
}

func TestSOCKS5RejectsBadInputs(t *testing.T) {
	long := strings.Repeat("x", 256)
	for _, tt := range []struct {
		name, target string
		user         *url.Userinfo
	}{
		{"long-host", long + ":80", nil},
		{"ipv6-zone", "[fe80::1%eth0]:80", nil},
		{"long-user", "db:5432", url.UserPassword(long, "p")},
		{"long-password", "db:5432", url.UserPassword("u", long)},
		{"empty-password", "db:5432", url.User("u")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wire := &replayConn{replies: strings.NewReader("")}
			h := np.SOCKS5{User: tt.user}
			if _, err := h.Connect(t.Context(), wire, tt.target); err == nil || wire.requests.Len() != 0 {
				t.Fatalf("err=%v, sent %d bytes", err, wire.requests.Len())
			}
		})
	}
}

func TestSOCKS5RejectsAuthDowngrade(t *testing.T) {
	h := np.SOCKS5{User: url.UserPassword("user", "password")}
	wire := &replayConn{replies: strings.NewReader("\x05\x00")}
	_, err := h.Connect(t.Context(), wire, "db:5432")
	if err == nil || wire.requests.String() != "\x05\x01\x02" {
		t.Fatalf("err=%v, sent %d bytes", err, wire.requests.Len())
	}
}

// FuzzSOCKS5Reply checks the boundary between BND.ADDR, BND.PORT and the
// first tunnel bytes, including replies delivered one byte at a time.
func FuzzSOCKS5Reply(f *testing.F) {
	for _, s := range []string{
		"\x05\x00\x00\x01\x7f\x00\x00\x01\x00\x50hello",
		"\x05\x00\x00\x03\x03foo\x01\xbb",
		"\x05\x00\x00\x04" + strings.Repeat("\x00", 18) + "hello",
		"\x05\x00\x00\x03\xffshort",
		"\x05\x00\x00\x03\x00",
		"\x05\x00\x00\x02",
		"\x05\x05\x00\x01",
		"\x04\x00\x00\x01",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, reply []byte) {
		if len(reply) > 1024 {
			return
		}
		// RFC 1928: four header bytes plus address plus two port bytes.
		end := 0
		if len(reply) >= 4 && bytes.HasPrefix(reply, []byte{5, 0, 0}) {
			switch reply[3] {
			case 1:
				end = 10
			case 4:
				end = 22
			case 3:
				if len(reply) >= 5 && reply[4] != 0 {
					end = 7 + int(reply[4])
				}
			}
		}
		r := io.MultiReader(strings.NewReader("\x05\x00"), bytes.NewReader(reply))
		wire := &replayConn{replies: iotest.OneByteReader(r)}
		c, err := (np.SOCKS5{}).Connect(t.Context(), wire, "db:5432")
		if end == 0 || len(reply) < end {
			if err == nil {
				t.Fatal("accepted malformed reply")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(c); err != nil || !bytes.Equal(got, reply[end:]) {
			t.Fatalf("payload: got %x, want %x, %v", got, reply[end:], err)
		}
	})
}
