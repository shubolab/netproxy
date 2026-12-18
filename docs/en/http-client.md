# How do I configure a Go HTTP client to use a proxy?

For a single HTTP, HTTPS or SOCKS5 proxy, Go's `http.Transport.Proxy` is usually sufficient. Use `netproxy` when the client needs multiple hops, SSH, or the same TCP dialer as another application protocol.

## Choose the right transport hook

- One proxy for HTTP requests only. Set `Transport.Proxy` to `http.ProxyURL(u)` with a parsed proxy URL. The [standard library](https://pkg.go.dev/net/http#Transport) accepts `http`, `https`, `socks5` and `socks5h`.
- A chain of proxies. Set `Transport.DialContext` to the chain's dial function and leave `Transport.Proxy` nil. The chain receives the destination address.
- An application that cannot change its Go transport. Run a [local HTTP proxy backed by SOCKS5](http-to-socks5.md).

## Build a reusable client

Install `go get github.com/shubolab/netproxy@v0.1.1` in your Go module. This client reaches a SOCKS5 server first and then asks an HTTP proxy for a CONNECT tunnel to the origin.

```go
package route

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/shubolab/netproxy"
)

func NewHTTPClient(socksAddr, proxyAddr string) *http.Client {
	d := netproxy.Chain(
		netproxy.SOCKS5{Addr: socksAddr},
		netproxy.HTTP{Addr: proxyAddr},
	)
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return d.DialContext(ctx, network, addr)
		},
		IdleConnTimeout:   90 * time.Second,
		ForceAttemptHTTP2: true,
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}
}
```

Call `NewHTTPClient("127.0.0.1:1080", "proxy.internal:8080")` once. Pass that client your requests with `client.Do(req)`. Close every response body and read it to EOF when practical so the connection can be reused. Call `client.CloseIdleConnections()` when retiring the client.

The five-second limit bounds the entire proxy dial. `net/http` can keep a [dial in progress for a future request](https://go.dev/src/net/http/transport.go), so the transport supplies its own dial context. The 15-second client timeout covers the request, redirects and reading the body. Choose a different policy for long-lived streams.

## Check the two TLS layers

An HTTPS origin still uses the HTTP client's TLS settings. `ForceAttemptHTTP2` allows HTTP/2 negotiation with the origin inside the tunnel. The proxy handshake itself uses HTTP/1.1 CONNECT.

For an HTTPS proxy, also supply `TLSConfig: &tls.Config{}` on the `netproxy.HTTP` hop and import `crypto/tls`. This verifies the proxy using its hostname. If the proxy denies CONNECT to port 80, a plain HTTP URL can fail even though ordinary HTTP forwarding works. Check [common proxy errors](troubleshooting.md).

## Avoid an accidental extra proxy

If you clone `http.DefaultTransport`, set `tr.Proxy = nil` before installing the dialer. The [default transport](https://pkg.go.dev/net/http#DefaultTransport) reads proxy environment variables. Leaving that setting in place can make your [chain](chain.md) dial an additional proxy. A custom `DialTLSContext` can also bypass `DialContext` for HTTPS requests.
