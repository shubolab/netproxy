# How do I expose a SOCKS5 proxy as an HTTP proxy in Go?

Use `netproxy.HTTPHandler(d)` with a SOCKS5 dialer when an application only supports HTTP proxy settings. Clients speak HTTP to the listener. The listener opens the requested TCP connection through SOCKS5.

## Run the bridge locally

Save the code as `main.go` in a Go module. Run `go get github.com/shubolab/netproxy@v0.1.0` and `go run .`. The program starts its own SOCKS5 proxy, HTTP bridge and origin on loopback.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"time"

	"github.com/shubolab/netproxy"
)

func main() {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer origin.Close()
	route := netproxy.DialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "app.invalid:8080" {
			return nil, errors.New("unexpected target")
		}
		return (&net.Dialer{}).DialContext(ctx, network, origin.Listener.Addr().String())
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go netproxy.ServeSOCKS5(ctx, ln, route)

	d := netproxy.Chain(netproxy.SOCKS5{Addr: ln.Addr().String()})
	bridge := httptest.NewServer(netproxy.HTTPHandler(d))
	defer bridge.Close()

	proxyURL := &url.URL{Scheme: "http", Host: bridge.Listener.Addr().String()}
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}
	defer client.CloseIdleConnections()
	resp, err := client.Get("http://app.invalid:8080/")
	if err != nil {
		log.Fatal(err)
	}
	resp.Body.Close()
	fmt.Println(resp.Status)
}
```

Expect `204 No Content`. Only the SOCKS5 server knows how to reach `app.invalid:8080`. It maps that exact name to a loopback socket, so the request also tests that the bridge passes the hostname along.

## Connect an existing application

Keep the `netproxy.Chain` and `HTTPHandler` lines. Set `SOCKS5.Addr` to your upstream address. Replace the test HTTP server with an [http.Server listening on loopback](https://github.com/shubolab/netproxy/blob/v0.1.0/example_test.go) and configure that local address in the application's HTTP proxy settings.

- For a plain HTTP request, the client sends an absolute URL. The bridge forwards the request and may reuse an idle upstream connection.
- For an HTTPS destination, the client first sends HTTP/1.1 CONNECT. The bridge opens the SOCKS5 tunnel before acknowledging CONNECT. The client verifies the destination's certificate.

The handler allows 30 seconds for each new dial. Set `ReadHeaderTimeout` separately on `http.Server`. To close active CONNECT tunnels, cancel the context supplied by `http.Server.BaseContext` as well as calling `Shutdown`. CONNECT takes ownership of the client socket.

## Check the direction

The convenience handler accepts unauthenticated clients. Keep it on a trusted listener or [require credentials](authentication.md). If your tool expects a SOCKS5 address instead, see [SOCKS5 clients with an HTTP upstream](socks5-to-http.md). For a Go program that accepts a dialer, [configure its HTTP transport directly](http-client.md).
