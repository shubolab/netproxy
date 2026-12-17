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
