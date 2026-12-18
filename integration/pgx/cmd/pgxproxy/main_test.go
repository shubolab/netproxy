package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/shubolab/netproxy"
)

func TestConfig(t *testing.T) {
	const dsn = "postgres://app@db.invalid:5432/app?sslmode=verify-full"
	opts := options{http: "proxy.invalid:8080", proxyDNS: true}
	if _, err := config(dsn, options{}); err == nil {
		t.Fatal("missing proxy should not fall back to direct dialing")
	}
	for _, bad := range []string{"", "postgres:///app?sslmode=verify-full", "postgres://db.invalid/app"} {
		if _, err := config(bad, opts); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}

	cfg, err := config(dsn, opts)
	if err != nil {
		t.Fatal(err)
	}
	tls := cfg.ConnConfig.TLSConfig
	if tls == nil || tls.InsecureSkipVerify || tls.ServerName != "db.invalid" {
		t.Fatal("expected certificate verification for the database hostname")
	}
}

// The proxy only accepts its designated target. Using local DNS for a .invalid
// name, omitting a hop or reversing the chain prevents the query from running.
func only(want, dest string) netproxy.Dialer {
	return netproxy.DialFunc(func(ctx context.Context, network, target string) (net.Conn, error) {
		if network != "tcp" || target != want {
			return nil, fmt.Errorf("expected tcp %s, got %s %s", want, network, target)
		}
		return (&net.Dialer{}).DialContext(ctx, network, dest)
	})
}

func socksServer(t *testing.T, route netproxy.Dialer) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- netproxy.ServeSOCKS5(ctx, ln, route) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("SOCKS5 shutdown: %v", err)
		}
	})
	return ln.Addr().String()
}

func TestProxyQuery(t *testing.T) {
	port, password := os.Getenv("NETPROXY_PG_PORT"), os.Getenv("NETPROXY_PG_PASSWORD")
	if port == "" && password == "" {
		t.Skip("set NETPROXY_PG_PORT and NETPROXY_PG_PASSWORD to run against a disposable database")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || password == "" {
		t.Fatal("expected a valid NETPROXY_PG_PORT and a nonempty NETPROXY_PG_PASSWORD")
	}
	t.Setenv("PGPASSWORD", password)
	// TLS is disabled only for this disposable loopback fixture.
	const dsn = "postgres://netproxy@db.invalid:5432/postgres?sslmode=disable"
	db := only("db.invalid:5432", net.JoinHostPort("127.0.0.1", port))
	proxy := httptest.NewServer(netproxy.HTTPHandler(db))
	defer proxy.Close()
	httpAddr := proxy.Listener.Addr().String()
	socks := socksServer(t, db)
	chain := socksServer(t, only("proxy.invalid:8080", httpAddr))

	for name, opts := range map[string]options{
		"pool via SOCKS5":         {socks5: socks, proxyDNS: true},
		"single via HTTP CONNECT": {http: httpAddr, proxyDNS: true, single: true},
		"pool via both":           {socks5: chain, http: "proxy.invalid:8080", proxyDNS: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			n, err := query(ctx, dsn, opts)
			if err != nil || n != 42 {
				t.Fatalf("expected 42, got %d, error %v", n, err)
			}
		})
	}
}
