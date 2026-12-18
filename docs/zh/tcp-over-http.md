# Go 如何通过 HTTP CONNECT 代理建立 TCP 连接？

在 Go 中用 `netproxy.Chain` 包含一个 `netproxy.HTTP`，再调用 `DialContext(ctx, "tcp", "主机:端口")`。HTTP/1.1 CONNECT 握手完成后会返回一条 `net.Conn`，可以直接收发 PostgreSQL、Redis 或自定义 TCP 协议的数据。

## 代理收到的第一条请求是什么？

例如连接 PostgreSQL，客户端先向代理发送 `CONNECT db.internal:5432 HTTP/1.1` 请求。代理连接数据库，成功响应后双方开始转发字节流。协议细节见 [RFC 9110 第 9.3.6 节](https://www.rfc-editor.org/rfc/rfc9110.html#section-9.3.6)。

需要一台支持 CONNECT 的正向代理。普通的反向代理或接受 POST 的网站无法直接代替它。许多代理会限制目标端口，先确认代理允许访问数据库地址和 5432 端口。

## 没有代理账号，怎么在本地验证？

在空目录依次执行 `go mod init example.org/tunnel` 和 `go get github.com/shubolab/netproxy@v0.1.0`。把下方代码保存为 `main.go`，执行 `go run .`。只有代理知道 `greeting.invalid` 对应的真实地址，目标服务在连接建立后立即发送一行问候语。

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

预期输出为 `hello over CONNECT`。目标服务先开口，可以检查紧跟在代理响应后面的首批应用数据能否被完整读出。示例读到服务端断开为止。长连接要按应用协议的消息边界读取。

## 换成真正的数据库要改哪些地方？

移除临时监听器和测试代理，把 `netproxy.HTTP` 的地址换成真实的 `host:port`，再将 `d.DialContext` 交给驱动。具体配置见 [pgx](pgx.md) 和 [Redis、MySQL](databases.md)。单纯通过一台代理发送 HTTP 请求可以直接用 [net/http](http-client.md)。

- 407 表示需要[代理认证](authentication.md)，403 可能是访问策略限制，502 可能来自 DNS 失败或目标拒绝连接。
- 如果使用 HTTPS 代理，在 `netproxy.HTTP.TLSConfig` 中配置代理证书校验。数据库连接的 TLS 和主机名校验仍由驱动负责。明文 CONNECT 本身不加密应用数据。
- 拨号 context 限制建连和握手时间。隧道建成后，另行设置读写截止时间或驱动的查询超时。需要继续经过下一跳时，参见[多级代理链](chain.md)。
