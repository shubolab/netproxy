package netproxy_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/shubolab/netproxy"
)

// This example starts a loopback HTTP CONNECT proxy and a local origin.
// The client sends an ordinary HTTP request inside the TCP tunnel.
func ExampleChain() {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello")
	}))
	defer origin.Close()
	proxy := httptest.NewServer(netproxy.HTTPHandler(&net.Dialer{}))
	defer proxy.Close()

	d := netproxy.Chain(netproxy.HTTP{Addr: proxy.Listener.Addr().String()})
	tr := &http.Transport{DialContext: d.DialContext}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	resp, err := client.Get(origin.URL)
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(resp.Status, string(b))
	// Output: 200 OK hello
}

// pgx uses RemoteAddr when it dials a second connection to cancel a query.
// This example uses two loopback proxies and a simulated database endpoint.
// Each proxy knows only the next address, so no local DNS lookup is needed.
func ExampleChain_remoteAddr() {
	const target = "db.invalid:5432"
	const proxy = "proxy.invalid:8080"

	// The last hop accepts only the database name. A pipe stands in for
	// the database connection. No PostgreSQL server or driver is needed.
	database := netproxy.DialFunc(func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != target {
			return nil, fmt.Errorf("unexpected database %q", addr)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			io.WriteString(server, "ready")
		}()
		return client, nil
	})
	httpProxy := httptest.NewServer(netproxy.HTTPHandler(database))
	defer httpProxy.Close()

	// The first hop maps the HTTP proxy name to its loopback address.
	next := netproxy.DialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != proxy {
			return nil, fmt.Errorf("unexpected proxy %q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", httpProxy.Listener.Addr().String())
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- netproxy.ServeSOCKS5(ctx, ln, next) }()
	defer func() {
		cancel()
		if err := <-done; err != context.Canceled {
			log.Fatal(err)
		}
	}()

	d := netproxy.Chain(
		netproxy.SOCKS5{Addr: ln.Addr().String()},
		netproxy.HTTP{Addr: proxy},
	)
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	greeting, err := io.ReadAll(conn)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(conn.RemoteAddr().Network(), conn.RemoteAddr(), string(greeting))
	// Output: tcp db.invalid:5432 ready
}

// Supply a configured dialer for the first leg. The context deadline
// applies across both handshakes.
func ExampleChainFrom() {
	first := &net.Dialer{Timeout: 2 * time.Second}
	d := netproxy.ChainFrom(first,
		netproxy.SOCKS5{Addr: "127.0.0.1:1080"},
		netproxy.HTTP{Addr: "proxy.internal:443", TLSConfig: &tls.Config{}},
	)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	// Hand conn to a PostgreSQL client that accepts a net.Conn.
}

// Expose a fixed database endpoint to a desktop client on a loopback port.
func ExampleForward() {
	ln, err := net.Listen("tcp", "127.0.0.1:15432")
	if err != nil {
		log.Fatal(err)
	}
	d := netproxy.Chain(netproxy.SOCKS5{Addr: "127.0.0.1:1080"})
	log.Fatal(netproxy.Forward(context.Background(), ln, "db.internal:5432", d))
}

// Accept local SOCKS5 requests and route them through an HTTPS proxy.
func ExampleServeSOCKS5() {
	ln, err := net.Listen("tcp", "127.0.0.1:1080")
	if err != nil {
		log.Fatal(err)
	}
	d := netproxy.Chain(netproxy.HTTP{Addr: "proxy.internal:443", TLSConfig: &tls.Config{}})
	log.Fatal(netproxy.ServeSOCKS5(context.Background(), ln, d))
}

// Provide an HTTP forward proxy to clients that cannot use SOCKS5 directly.
func ExampleHTTPHandler() {
	d := netproxy.Chain(netproxy.SOCKS5{Addr: "127.0.0.1:1080"})
	srv := &http.Server{
		Addr:              "127.0.0.1:8080",
		Handler:           netproxy.HTTPHandler(d),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}
