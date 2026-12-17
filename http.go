package netproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"

	"github.com/shubolab/netproxy/internal/handshake"
)

// HTTP is an HTTP/1.1 CONNECT hop over TCP or TLS. It can tunnel any TCP
// protocol the proxy allows. Target TLS, if any, belongs to the application.
type HTTP struct {
	// Addr is the proxy's host:port.
	Addr string

	// TLSConfig enables HTTPS to the proxy when non-nil. A zero-value
	// config uses system roots and the hostname from Addr.
	TLSConfig *tls.Config

	// User enables preemptive Basic proxy authentication. Use TLS to
	// protect the username and password on the way to the proxy.
	User *url.Userinfo
}

// Address returns the endpoint to dial before sending CONNECT.
func (h HTTP) Address() string { return h.Addr }

// Connect negotiates a tunnel on an existing connection to this proxy.
// Use the returned stream to preserve any buffered application data.
// Cancellation closes conn during setup. Close conn on any error.
func (h HTTP) Connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error) {
	return handshake.Run(ctx, conn, func() (net.Conn, error) {
		return h.connect(ctx, conn, target)
	})
}

func (h HTTP) connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error) {
	if _, _, err := splitTarget(target); err != nil {
		return nil, err
	}
	if h.TLSConfig != nil {
		cfg := h.TLSConfig.Clone()
		if cfg.ServerName == "" {
			host, _, err := net.SplitHostPort(h.Addr)
			if err != nil {
				return nil, err
			}
			cfg.ServerName = host
		}
		cfg.NextProtos = []string{"http/1.1"}
		c := tls.Client(conn, cfg)
		if err := c.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		conn = c
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: target},
		Host:   target,
		Header: make(http.Header),
	}
	if h.User != nil {
		password, _ := h.User.Password()
		token := base64.StdEncoding.EncodeToString([]byte(h.User.Username() + ":" + password))
		req.Header.Set("Proxy-Authorization", "Basic "+token)
	}
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	// Bound the response header while allowing the tunnel to run indefinitely.
	limited := &io.LimitedReader{R: conn, N: 64 << 10}
	r := bufio.NewReader(limited)
	for {
		resp, err := http.ReadResponse(r, req)
		if err != nil {
			return nil, err
		}
		// Interim responses (e.g. 103 Early Hints) share the header budget.
		// A 101 would switch protocols, which CONNECT did not request.
		switch {
		case resp.StatusCode/100 == 1 && resp.StatusCode != http.StatusSwitchingProtocols:
			continue
		case resp.StatusCode/100 == 2:
			return buffered(conn, r), nil
		default:
			return nil, fmt.Errorf("CONNECT: HTTP status %d", resp.StatusCode)
		}
	}
}

// The first application bytes can arrive in the same read as the handshake.
func buffered(c net.Conn, r *bufio.Reader) net.Conn {
	if r.Buffered() == 0 {
		return c
	}
	return &prefixedConn{Conn: c, r: io.LimitReader(r, int64(r.Buffered()))}
}

type prefixedConn struct {
	net.Conn
	mu sync.Mutex
	r  io.Reader
}

func (c *prefixedConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, err := c.r.Read(p)
	if n == 0 && err == io.EOF {
		return c.Conn.Read(p)
	}
	return n, err
}

func (c *prefixedConn) CloseWrite() error { return closeWrite(c.Conn) }
