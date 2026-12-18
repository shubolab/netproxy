# Go 如何串联 SOCKS5 和 HTTP CONNECT 两级代理？

通过 `netproxy.Chain` 让 TCP 连接依次经过多个代理。按客户端实际经过的顺序填写各跳。如果连接第一跳时需要单独指定拨号器，可以用 `ChainFrom`。

## 先在本机跑通双跳示例

使用 Go 1.26 或更新版本运行[双跳示例](https://github.com/shubolab/netproxy/blob/v0.1.1/examples/chain/main.go)。它会在回环地址上分配临时端口，启动 SOCKS5、HTTP CONNECT 和目标服务，无需已有的代理账号。

```sh
go run github.com/shubolab/netproxy/examples/chain@v0.1.1
```

运行成功会输出 `SOCKS5 -> HTTP CONNECT -> 200 OK: hello from the origin`。示例为每个代理限定了唯一允许连接的下一跳地址。

## 建立 TCP 连接

在项目的 Go 模块中执行 `go get github.com/shubolab/netproxy@v0.1.1`。下面的函数给首次拨号留出 2 秒，整个建连过程最多 5 秒。如果调用方设置了更早的截止时间，则以该时间为准。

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

例如要连接数据库，`ctx` 后面的三个参数可以依次这样填。

1. `127.0.0.1:1080` 是 Go 程序直接连接的 SOCKS5 服务。
2. `proxy.internal:8080` 是 SOCKS5 服务需要能访问的 HTTP 代理。
3. `db.internal:5432` 是 HTTP 代理需要能解析并允许访问的数据库。

地址统一写成 `host:port`，使用数字端口，IPv6 地址用方括号括起来。地址中不带协议前缀。使用 HTTPS 代理时，导入 `crypto/tls` 并给 `netproxy.HTTP` 添加 `TLSConfig: &tls.Config{}`。连数据库所需的 TLS 仍由数据库客户端单独配置。

## 如何对应到 curl 命令？

以上两跳对应 [curl --preproxy 配合 --proxytunnel](curl-preproxy.md)。只有一台 HTTP 代理时，参见 [TCP 走 HTTP CONNECT](tcp-over-http.md)。如果要先连 HTTP 代理，把 `netproxy.HTTP` 放在第一跳。此时 HTTP 代理需要允许 CONNECT 到 SOCKS5 服务器，最终目标域名由 SOCKS5 服务器解析。

## 握手成功之后

调用方负责关闭返回的连接。`OpenTunnel` 退出时执行的 `cancel()` 会释放建连定时器，已经建好的连接可以继续读写。频繁拨号时可以把拨号器移到函数外创建一次，保持各跳配置不变，供多个 goroutine 并发复用。

非空代理链返回的 `RemoteAddr()` 保留原始目标地址，这会影响 [pgx 发起的第二条连接](pgx.md)。若握手失败，错误中的 `hop 2` 表示第二跳未完成握手，可检查该代理的[认证配置](authentication.md)和目标端口权限。

直连 TCP 可以直接用 `net.Dialer`。只有一个代理且只发送 HTTP 请求时，优先考虑[标准库 HTTP 客户端](http-client.md)。v0.1.1 的非空代理链只接受 `"tcp"`。
