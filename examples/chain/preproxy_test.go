package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"

	"github.com/shubolab/netproxy"
)

// Both clients must pass the proxy hostname to SOCKS5 and the origin
// hostname to CONNECT. Neither .invalid name resolves on the local host.
func TestCurlPreproxy(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("install curl to compare --preproxy with the Go dialer")
	}
	const target = "app.invalid:8080"
	const upstream = "proxy.invalid:3128"
	const url = "http://" + target + "/health"
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != target || r.URL.Path != "/health" {
			http.Error(w, "wrong destination", http.StatusBadRequest)
			return
		}
		io.WriteString(w, "ok")
	}))
	defer origin.Close()

	resolve := func(want, actual string) netproxy.Dialer {
		return netproxy.DialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != want {
				return nil, fmt.Errorf("unexpected destination %s %s", network, addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, actual)
		})
	}
	proxy := httptest.NewServer(netproxy.HTTPHandler(resolve(target, origin.Listener.Addr().String())))
	defer proxy.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	done := make(chan error, 1)
	go func() {
		done <- netproxy.ServeSOCKS5(ctx, ln, resolve(upstream, proxy.Listener.Addr().String()))
	}()
	defer func() { stop(); <-done }()

	// Disable ~/.curlrc and override NO_PROXY, even on developer machines.
	socks := ln.Addr().String()
	cmd := exec.CommandContext(ctx, curl, "-q", "--fail", "--silent", "--show-error",
		"--max-time", "5", "--noproxy", "", "--preproxy", "socks5h://"+socks,
		"--proxy", "http://"+upstream, "--proxytunnel", url)
	got, err := cmd.CombinedOutput()
	if err != nil || string(got) != "ok" {
		t.Fatalf("curl returned %q, %v", got, err)
	}

	d := netproxy.Chain(netproxy.SOCKS5{Addr: socks}, netproxy.HTTP{Addr: upstream})
	client := &http.Client{Transport: &http.Transport{DialContext: d.DialContext}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("Go returned %s %q, %v", resp.Status, body, err)
	}
}
