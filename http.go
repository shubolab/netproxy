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
)

// HTTP is a CONNECT proxy. A non-nil TLSConfig enables TLS to the proxy.
// User, if set, uses preemptive Basic authentication.
type HTTP struct {
	Addr      string
	TLSConfig *tls.Config
	User      *url.Userinfo
}

func (h HTTP) Address() string { return h.Addr }

// Connect establishes an HTTP/1.1 CONNECT tunnel to target.
func (h HTTP) Connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error) {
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
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: make(http.Header)}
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
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("CONNECT: HTTP status %d", resp.StatusCode)
	}
	return buffered(conn, r), nil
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
