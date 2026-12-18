# How do I connect a SOCKS5 client to an HTTP CONNECT proxy?

Use `netproxy.ServeSOCKS5` with an HTTP dialer when the application expects SOCKS5 and your upstream accepts HTTP CONNECT. After both handshakes, the application exchanges ordinary TCP bytes with the destination.

## Read a greeting over the tunnel

Save the code as `main.go` in a Go module. Run `go get github.com/shubolab/netproxy@v0.1.0`, then `go run .`. The example uses a loopback HTTP proxy and a destination simulated by `net.Pipe`.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"time"

	"github.com/shubolab/netproxy"
)

func main() {
	route := netproxy.DialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "greeting.invalid:9090" {
			return nil, errors.New("unexpected target")
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			io.WriteString(server, "ready\n")
		}()
		return client, nil
	})
	proxy := httptest.NewServer(netproxy.HTTPHandler(route))
	defer proxy.Close()

	d := netproxy.Chain(netproxy.HTTP{Addr: proxy.Listener.Addr().String()})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go netproxy.ServeSOCKS5(ctx, ln, d)

	app := netproxy.Chain(netproxy.SOCKS5{Addr: ln.Addr().String()})
	conn, err := app.DialContext(ctx, "tcp", "greeting.invalid:9090")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	data, err := io.ReadAll(conn)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(string(data))
}
```

The program prints `ready`. The destination speaks first. Its greeting may arrive in the same read as the HTTP success response, so the client must preserve bytes buffered during CONNECT. The [buffered greeting test](https://github.com/shubolab/netproxy/blob/v0.1.0/netproxy_test.go) checks this behavior with a larger payload.

## Use a real HTTP or HTTPS proxy

Replace `proxy.Listener.Addr().String()` with the upstream `host:port`. For an HTTPS proxy, import `crypto/tls` and set `TLSConfig: &tls.Config{}` on the `netproxy.HTTP` hop. This enables TLS between the bridge and the proxy. Keep the application's own TLS enabled for connections that require it.

Give the SOCKS5 listener a stable loopback address such as `127.0.0.1:1080`. Call `ServeSOCKS5` in the foreground with a service lifetime context and check its returned error. The five-second context in the demo stops the entire example.

## Know what the client sees

- Pass a hostname through SOCKS5 if the HTTP proxy should resolve it. A client that resolves locally and sends an IP has already chosen the address.
- The upstream must permit CONNECT to the requested port. If a dial fails, the SOCKS5 client receives general failure `0x01`. To inspect HTTP errors such as `403` or `407`, test the HTTP dialer directly.
- Negotiation and dialing share 30 seconds. The listener supports TCP CONNECT only. BIND and UDP ASSOCIATE return `0x07`.

The simple listener has no client authentication. See [proxy credentials](authentication.md) or [the opposite direction](http-to-socks5.md).
