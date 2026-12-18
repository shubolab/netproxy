# Forward a local TCP port to a fixed target in Go

Use `netproxy.Forward` when a client can choose a host and port but has no proxy settings. Each accepted connection gets its own stream to one destination. The client keeps speaking its original protocol.

## Run a loopback example

Save this as `main.go` in a Go module. Run `go get github.com/shubolab/netproxy@v0.1.1`, then `go run .`. The OS picks two unused ports. A local HTTP request makes it easy to see which server answered.

```go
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
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "hello from the fixed target")
	}))
	defer origin.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	target := origin.Listener.Addr().String()
	go func() {
		done <- netproxy.Forward(ctx, ln, target, &net.Dialer{Timeout: 3 * time.Second})
	}()

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String())
	if err != nil {
		log.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(string(body))
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}
```

The program prints `hello from the fixed target`. The client only knows the listener address. The forwarder copies bytes in both directions and never parses an HTTP request.

## Adapt it to a database GUI

1. Listen on `127.0.0.1:15432` so the GUI can reconnect to a stable port.
2. Set `target` to `db.internal:5432`. To use an existing SOCKS5 proxy, pass `netproxy.Chain(netproxy.SOCKS5{Addr: "127.0.0.1:1080"})` as the last argument to `Forward`.
3. Keep `Forward` running until shutdown. Point the GUI at the loopback port. If it verifies database TLS, configure the original database hostname as the certificate identity.

This port has no proxy authentication. Any local process with access can reach the target. Keep the database's own authentication enabled.

## Bound setup and stop the listener

The dialer's timeout above applies to each outgoing dial. For a [multi-hop chain](chain.md), use a `netproxy.DialFunc` that derives a fresh timeout context for each `DialContext` call. A timeout on the context passed to `Forward` stops the entire listener and active connections.

A failed dial closes just that client. Canceling the parent context closes the listener, waits for handlers to finish and returns `context.Canceled`. See the [active-stream shutdown test](https://github.com/shubolab/netproxy/blob/v0.1.1/server_test.go) and [SSH forwarding guide](ssh.md).
