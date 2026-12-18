# How do I reproduce curl --preproxy in Go?

To reach an HTTP proxy through SOCKS5, put `netproxy.SOCKS5` before `netproxy.HTTP` in a chain. The result matches the route of `curl --preproxy socks5h://… --proxy http://… --proxytunnel`. The last flag matters for a plain HTTP destination.

## Map the curl options to Go

Substitute addresses you control. This command requests an HTTP health check through two proxies. It ignores the local curl config and overrides NO_PROXY for this request.

```sh
curl -q --fail --silent --show-error --max-time 5 --noproxy '' \
  --preproxy socks5h://127.0.0.1:1080 \
  --proxy http://proxy.internal:3128 \
  --proxytunnel http://app.internal:8080/health
```

| [curl option](https://curl.se/docs/manpage.html#--preproxy) | Who resolves the next name? |
| --- | --- |
| `--preproxy socks5h://127.0.0.1:1080` | The SOCKS5 proxy resolves `proxy.internal`. With `socks5://` curl would look it up locally. |
| `--proxy http://proxy.internal:3128` | The second hop receives the HTTP proxy request. |
| [`--proxytunnel`](https://curl.se/docs/manpage.html#--proxytunnel) | The HTTP proxy handles `CONNECT app.internal:8080` and resolves the origin. |

With `github.com/shubolab/netproxy@v0.1.0` installed, create the client once. Call `TunnelClient("127.0.0.1:1080", "proxy.internal:3128")`, then `client.Get("http://app.internal:8080/health")`. Check the error, status and body, then close the response body.

```go
package route

import (
	"net/http"
	"time"

	"github.com/shubolab/netproxy"
)

func TunnelClient(socksAddr, httpAddr string) *http.Client {
	d := netproxy.Chain(
		netproxy.SOCKS5{Addr: socksAddr},
		netproxy.HTTP{Addr: httpAddr},
	)
	return &http.Client{
		Transport: &http.Transport{DialContext: d.DialContext},
		Timeout:   5 * time.Second,
	}
}
```

## Why did the proxy receive GET instead of CONNECT?

With a plain HTTP URL, curl can send an absolute-form GET to its HTTP proxy. The chain above always opens a tunnel, so use `--proxytunnel` for a like-for-like check. If you want absolute-form forwarding instead, configure `http.Transport.Proxy` for the HTTP proxy and give `DialContext` only the SOCKS5 hop. See [HTTP client configuration](http-client.md).

## Compare both clients on the same local route

With curl installed, run this in a checkout of the current main branch. No external proxy or database is required.

```sh
go test -count=1 -v -run '^TestCurlPreproxy$' ./examples/chain
```

The [test](https://github.com/shubolab/netproxy/blob/main/examples/chain/preproxy_test.go) gives each hop one allowed destination. It runs curl and the Go client and requires both to receive `ok` from `app.invalid`. Check for PASS on the named test. A missing curl executable produces SKIP. For non-HTTP applications, reuse the [TCP dialer](chain.md).
