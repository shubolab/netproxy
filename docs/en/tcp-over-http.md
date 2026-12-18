# How do I tunnel TCP through an HTTP proxy in Go?

For a PostgreSQL, Redis or custom TCP client, pass a `netproxy.HTTP` hop to `netproxy.Chain`. Call `DialContext(ctx, "tcp", "host:port")` to issue HTTP/1.1 CONNECT and get a `net.Conn`. The program can then speak its own protocol over that stream.

## What runs on the wire?

The client sends a request such as `CONNECT db.internal:5432 HTTP/1.1` to the proxy. The proxy opens the destination socket. A successful CONNECT response switches the connection to tunnel mode. [RFC 9110, section 9.3.6](https://www.rfc-editor.org/rfc/rfc9110.html#section-9.3.6) defines this exchange.

A regular HTTP reverse proxy or a server accepting POST requests cannot substitute for a forward proxy with CONNECT enabled. Ask the proxy operator whether it permits the destination and port. Many deployments restrict CONNECT to a small set of ports.

## Can I test without a proxy account?

In a new directory run `go mod init example.org/tunnel`, then `go get github.com/shubolab/netproxy@v0.1.0`. Save this as `main.go` and run `go run .`. The test service sends a greeting as soon as the proxy connects. Only the proxy knows the mapping for `greeting.invalid`.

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
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			defer c.Close()
			io.WriteString(c, "hello over CONNECT\n")
		}
	}()

	const target = "greeting.invalid:9000"
	route := netproxy.DialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != target {
			return nil, errors.New("destination not allowed")
		}
		return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
	})
	proxy := httptest.NewServer(netproxy.HTTPHandler(route))
	defer proxy.Close()

	d := netproxy.Chain(netproxy.HTTP{Addr: proxy.Listener.Addr().String()})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		log.Fatal(err)
	}
	b, err := io.ReadAll(conn)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(string(b))
}
```

Expect `hello over CONNECT`. Reading the greeting also checks that application bytes following the HTTP response survive the handshake. The example reads until the test server closes. For a persistent service, read one message using its framing rules.

## What changes with a real database?

Replace the test proxy address with a real `host:port` and remove the local fixtures. Pass `d.DialContext` into the driver. See [pgx](pgx.md) or [Redis and MySQL](databases.md) for the exact options. For an HTTP request through a single proxy use [net/http](http-client.md) directly.

- A 407 calls for [proxy credentials](authentication.md). A 403 can indicate a port or destination policy. A 502 can indicate a DNS failure or a refused upstream connection.
- For an HTTPS proxy configure `netproxy.HTTP.TLSConfig` to verify the proxy. Enable database TLS in the driver and verify the database hostname separately. Plain CONNECT alone adds no encryption to application bytes.
- The setup context bounds dialing and handshakes. Once the stream is open, set an I/O deadline or use the driver's query timeout. For a second hop see [proxy chains](chain.md).
