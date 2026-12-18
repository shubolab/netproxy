# Go 的 HTTP 客户端如何走代理？

通过单个 HTTP、HTTPS 或 SOCKS5 代理发请求，通常用标准库的 `http.Transport.Proxy` 就够了。需要串联多跳、经过 SSH，或让多种应用协议共用同一个 TCP 拨号器时，再接入 `netproxy`。

## 选择合适的接入点

- 只有一个代理且只发送 HTTP 请求。解析代理 URL 后，将 `Transport.Proxy` 设为 `http.ProxyURL(u)`。[标准库](https://pkg.go.dev/net/http#Transport)支持 `http`、`https`、`socks5` 和 `socks5h`。
- 需要多级代理。把代理链的拨号函数接到 `Transport.DialContext`，让 `Transport.Proxy` 保持为 nil。这样代理链接收的就是目标服务地址。
- 无法修改应用的 HTTP 客户端。可以启动一个[使用 SOCKS5 上游的本地 HTTP 代理](http-to-socks5.md)。

## 创建可复用的 HTTP 客户端

在 Go 模块中执行 `go get github.com/shubolab/netproxy@v0.1.1`。这个客户端会先连 SOCKS5 服务，再通过 HTTP 代理向目标站点建立 CONNECT 隧道。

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

调用一次 `NewHTTPClient("127.0.0.1:1080", "proxy.internal:8080")`，之后用同一个客户端执行 `client.Do(req)`。每次响应都要关闭响应体，条件允许时先读到 EOF，方便复用连接。停用客户端时调用 `client.CloseIdleConnections()`。

这里的 5 秒限制整条代理链的建连时间。`net/http` 可能为了后续请求而[保留正在进行的拨号](https://go.dev/src/net/http/transport.go)，所以它会为拨号提供独立的 context。客户端的 15 秒超时还覆盖重定向和读取响应体。长时间持续接收数据的请求需要另外安排超时策略。

## 分清代理和目标站点的 TLS

目标站点使用 HTTPS 时，由 HTTP 客户端负责与站点协商 TLS。`ForceAttemptHTTP2` 允许隧道内的客户端与目标站点协商 HTTP/2。与代理握手时使用的仍是 HTTP/1.1 CONNECT。

如果上游也是 HTTPS 代理，导入 `crypto/tls` 并在 `netproxy.HTTP` 上设置 `TLSConfig: &tls.Config{}`，让客户端校验代理主机名。某些代理允许直接转发 HTTP 请求，却禁止 CONNECT 到 80 端口。此时访问普通 HTTP 网址也可能失败，详见[常见代理错误](troubleshooting.md)。

## 检查是否意外多走了一层代理

如果从 `http.DefaultTransport` 克隆配置，请在设置拨号器前执行 `tr.Proxy = nil`。[默认传输层](https://pkg.go.dev/net/http#DefaultTransport)会读取环境变量中的代理配置，保留该配置可能让[代理链](chain.md)额外连接一个代理。自定义的 `DialTLSContext` 也可能让 HTTPS 请求绕过 `DialContext`。
