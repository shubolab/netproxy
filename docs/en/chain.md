# How do I chain SOCKS5 and HTTP CONNECT proxies in Go?

Use `netproxy.Chain` to dial a TCP destination through several proxies. List them in the order the client reaches them. Use `ChainFrom` when the first connection needs its own dialer.

## Try a complete route on loopback

With Go 1.26 or later, run the [two-hop demo](https://github.com/shubolab/netproxy/blob/v0.1.0/examples/chain/main.go). It starts a SOCKS5 listener, an HTTP CONNECT proxy and a destination server on temporary local ports. You do not need a proxy account.

```sh
go run github.com/shubolab/netproxy/examples/chain@v0.1.0
```

A successful run prints `SOCKS5 -> HTTP CONNECT -> 200 OK: hello from the origin`. The demo restricts each proxy to the next address on the route.

## Open a TCP stream

In your module, run `go get github.com/shubolab/netproxy@v0.1.0`. This helper gives the first connection two seconds and the entire setup five seconds, subject to an earlier caller deadline.

```go
package route

import (
	"context"
	"net"
	"time"

	"github.com/shubolab/netproxy"
)

func OpenTunnel(ctx context.Context, socksAddr, proxyAddr, target string) (net.Conn, error) {
	first := &net.Dialer{Timeout: 2 * time.Second}
	d := netproxy.ChainFrom(first,
		netproxy.SOCKS5{Addr: socksAddr},
		netproxy.HTTP{Addr: proxyAddr},
	)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return d.DialContext(ctx, "tcp", target)
}
```

For a database connection, pass these arguments after `ctx`.

1. `127.0.0.1:1080` is the SOCKS5 server the Go process reaches directly.
2. `proxy.internal:8080` is the HTTP proxy that SOCKS5 must reach.
3. `db.internal:5432` is the database the HTTP proxy must resolve and allow.

Use `host:port` with numeric ports, including brackets for IPv6 literals. Leave out URL schemes. For an HTTPS proxy, add `TLSConfig: &tls.Config{}` to `netproxy.HTTP` and import `crypto/tls`. Configure TLS to the database separately.

## How does this compare with curl?

The two hops correspond to [curl --preproxy with --proxytunnel](curl-preproxy.md). For a single HTTP proxy use [TCP over HTTP CONNECT](tcp-over-http.md). For the opposite order, put `netproxy.HTTP` first. That proxy must allow CONNECT to the SOCKS5 server, which resolves the final target.

## After the handshake

The caller owns the returned connection. Close it when finished. The deferred cancellation in `OpenTunnel` releases the setup timer and leaves a successful stream open. For repeated calls, build the dialer once and share it across goroutines with immutable hop settings.

A non-empty chain reports the requested destination in `RemoteAddr()`. This matters when [pgx opens a second connection](pgx.md). A dial error such as `hop 2` points to the proxy that failed to complete its handshake. Check [credentials](authentication.md) and target permissions at that hop.

For direct TCP use `net.Dialer`. For HTTP requests through one proxy, start with [the standard HTTP transport](http-client.md). In v0.1.0 a non-empty chain accepts `"tcp"` only.
