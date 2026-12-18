# Go 如何让 SOCKS5 客户端走 HTTP CONNECT 上游？

当应用需要 SOCKS5 代理、上游提供 HTTP CONNECT 时，将 HTTP 拨号器传给 `netproxy.ServeSOCKS5`。两段握手完成后，应用就能与目标交换普通 TCP 字节流。

## 通过隧道接收服务端问候语

在 Go 模块中把代码保存为 `main.go`，执行 `go get github.com/shubolab/netproxy@v0.1.0` 和 `go run .`。示例在回环地址上启动 HTTP 代理，用 `net.Pipe` 模拟目标服务。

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

程序输出 `ready`。这个目标服务会主动发送第一条消息。问候语和 HTTP 成功响应可能在同一次读取中到达，因此 CONNECT 客户端必须保留握手时已经读入缓冲区的业务数据。[问候语缓冲测试](https://github.com/shubolab/netproxy/blob/v0.1.0/netproxy_test.go)还用更长的数据验证了这一点。

## 换成真实 HTTP 或 HTTPS 代理

把 `proxy.Listener.Addr().String()` 换成上游的 `主机:端口`。使用 HTTPS 代理时，导入 `crypto/tls` 并在 `netproxy.HTTP` 上设置 `TLSConfig: &tls.Config{}`。这会加密本地入口到代理的连接。目标服务需要 TLS 时，仍应保留应用自身的 TLS 配置。

给 SOCKS5 监听器设置固定的回环地址，例如 `127.0.0.1:1080`。让 `ServeSOCKS5` 在前台使用与服务生命周期一致的上下文，并检查其返回错误。示例中的五秒超时会停止整个程序。

## 理解客户端收到的结果

- 需要由 HTTP 代理解析域名时，应让 SOCKS5 客户端传递主机名。客户端若先在本机解析再传 IP，就已经选定了目标地址。
- 上游必须允许 CONNECT 到指定端口。拨号失败时，SOCKS5 客户端收到通用错误 `0x01`。如需查看 HTTP 的 `403`、`407` 等具体状态，可单独测试 HTTP 拨号器。
- 协商与出站拨号共用 30 秒时限。入口只支持 TCP CONNECT，BIND 与 UDP ASSOCIATE 会返回 `0x07`。

便捷函数默认不校验客户端身份。可继续阅读[代理认证](authentication.md)或[反方向的转换指南](http-to-socks5.md)。
