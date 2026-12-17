// Command chain runs a self-contained two-hop proxy demo on loopback.
// Run it with go run ./examples/chain. All ports are assigned by the OS.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/shubolab/netproxy"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	// Each test proxy is restricted to its single expected destination.
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello from the origin")
	}))
	defer origin.Close()
	proxy := httptest.NewServer(netproxy.HTTPHandler(only(origin.Listener.Addr().String())))
	defer proxy.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- netproxy.ServeSOCKS5(ctx, ln, only(proxy.Listener.Addr().String())) }()
	defer func() { cancel(); <-done }()

	// The application needs only the proxy addresses and a DialContext hook.
	d := netproxy.Chain(
		netproxy.SOCKS5{Addr: ln.Addr().String()},
		netproxy.HTTP{Addr: proxy.Listener.Addr().String()},
	)
	transport := &http.Transport{DialContext: d.DialContext}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	resp, err := client.Get(origin.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || string(body) != "hello from the origin" {
		return fmt.Errorf("unexpected response: %s %q", resp.Status, body)
	}
	fmt.Printf("SOCKS5 -> HTTP CONNECT -> %s: %s\n", resp.Status, body)
	return nil
}

func only(want string) netproxy.Dialer {
	return netproxy.DialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != want {
			return nil, errors.New("unexpected destination")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	})
}
