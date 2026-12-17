package netproxy_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	np "github.com/shubolab/netproxy"
)

func TestServerAuthentication(t *testing.T) {
	var calls atomic.Int32
	s := np.Server{
		Dialer: np.DialFunc(func(ctx context.Context, n, a string) (net.Conn, error) {
			calls.Add(1)
			return (&net.Dialer{}).DialContext(ctx, n, a)
		}),
		Authenticate: func(u, p string) bool { return u == "developer" && p == "test:pass" },
	}
	hp := httptest.NewServer(s.HTTPHandler())
	defer hp.Close()
	sp := start(t, s.ServeSOCKS5)
	for _, proto := range []string{"http", "socks5"} {
		t.Run(proto, func(t *testing.T) {
			dialer := func(user *url.Userinfo) np.Dialer {
				if proto == "http" {
					return np.Chain(np.HTTP{Addr: hp.Listener.Addr().String(), User: user})
				}
				return np.Chain(np.SOCKS5{Addr: sp, User: user})
			}
			before := calls.Load()
			for _, user := range []*url.Userinfo{nil, url.UserPassword("developer", "invalid")} {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				c, err := dialer(user).DialContext(ctx, "tcp", "127.0.0.1:1")
				cancel()
				if err == nil {
					c.Close()
					t.Fatal("unauthorized connection accepted")
				}
				if calls.Load() != before {
					t.Fatal("dialed before checking credentials")
				}
			}
			roundTrip(t, dialer(url.UserPassword("developer", "test:pass")), echo(t))
		})
	}
}

func TestForwardProxyCredentials(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s", r.Header.Get("Authorization"), r.Header.Get("Proxy-Authorization"))
	}))
	defer origin.Close()
	s := np.Server{Dialer: np.Chain(), Authenticate: func(u, p string) bool { return u == "a" && p == "b" }}
	for _, auth := range []string{"", "Bearer no", "Basic ###", "Basic YWI=", "Basic YTpi"} {
		req := httptest.NewRequest("GET", origin.URL, nil)
		req.Header.Set("Authorization", "Bearer origin")
		req.Header.Set("Proxy-Authorization", auth)
		w := httptest.NewRecorder()
		s.HTTPHandler().ServeHTTP(w, req)
		if auth == "Basic YTpi" {
			if w.Code != 200 || w.Body.String() != "Bearer origin|" {
				t.Fatalf("status %d, body %q", w.Code, w.Body)
			}
		} else if w.Code != 407 || w.Header().Get("Proxy-Authenticate") == "" {
			t.Fatalf("invalid credentials: status %d, challenge %q", w.Code, w.Header().Get("Proxy-Authenticate"))
		}
	}
}

func TestHTTPHandlerErrors(t *testing.T) {
	denied := np.DialFunc(func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, errors.New("private upstream error")
	})
	for _, tc := range []struct {
		method, url   string
		major, status int
	}{
		{"GET", "/local", 1, 400},
		{"GET", "https://db.invalid", 1, 400},
		{"GET", "http://user:pass@db.invalid/", 1, 400},
		{"CONNECT", "db.invalid", 1, 400},
		{"CONNECT", "db.invalid:5432", 2, 505},
		{"CONNECT", "db.invalid:5432", 1, 502},
	} {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		req.ProtoMajor = tc.major
		w := httptest.NewRecorder()
		np.HTTPHandler(denied).ServeHTTP(w, req)
		if w.Code != tc.status || strings.Contains(w.Body.String(), "private") {
			t.Errorf("%s %s HTTP/%d: got %d %q", tc.method, tc.url, tc.major, w.Code, w.Body)
		}
	}
}

func TestSOCKS5ServerErrors(t *testing.T) {
	var calls atomic.Int32
	proxy := socksServer(t, np.DialFunc(func(context.Context, string, string) (net.Conn, error) {
		calls.Add(1)
		return nil, errors.New("denied")
	}))
	for _, tc := range []struct {
		name, request string
		code          byte
	}{
		{"unsupported command", "\x05\x02\x00", 7},
		{"unknown address type", "\x05\x01\x00\x07", 8},
		{"invalid port", "\x05\x01\x00\x03\x02db\x00\x00", 8},
		{"dial failed", "\x05\x01\x00\x03\x02db\x15\x38", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := net.DialTimeout("tcp", proxy.Addr, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			if _, err = io.WriteString(c, "\x05\x01\x00"+tc.request); err != nil {
				t.Fatal(err)
			}
			var got [12]byte
			if _, err = io.ReadFull(c, got[:]); err != nil || got != [12]byte{5, 0, 5, tc.code, 0, 1} {
				t.Fatalf("greeting and error reply: %x, %v", got, err)
			}
		})
	}
	if calls.Load() != 1 {
		t.Errorf("dial count = %d, want 1", calls.Load())
	}
}

// The client can send its first bytes in the same write as CONNECT.
// net/http may have already read them when the handler hijacks the socket.
func TestHTTPConnectBufferedRequest(t *testing.T) {
	target := echo(t)
	proxy := httpServer(t, np.Chain())
	c, err := net.DialTimeout("tcp", proxy.Addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\nhello", target, target); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(c)
	resp, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("response: %s", resp.Status)
	}
	if err = c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != "echo:hello" {
		t.Fatalf("payload %q, %v", got, err)
	}
}

func TestForwardStopsActiveStreams(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := net.Pipe()
	defer b.Close()
	d := np.DialFunc(func(context.Context, string, string) (net.Conn, error) { return a, nil })
	done := make(chan error, 1)
	go func() { done <- np.Forward(ctx, ln, "example.invalid:80", d) }()
	c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	b.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = io.WriteString(c, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(b, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("active stream blocked shutdown")
	}
	if _, err = b.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("peer still open: %v", err)
	}
}
