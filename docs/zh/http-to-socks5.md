# Go 如何将上游 SOCKS5 代理转成本地 HTTP 代理？

当应用只能配置 HTTP 代理时，可以把 SOCKS5 拨号器传给 `netproxy.HTTPHandler(d)`。客户端向本地监听器发送 HTTP 请求，监听器通过上游 SOCKS5 连接目标。

## 在本机运行示例

在 Go 模块中把代码保存为 `main.go`，执行 `go get github.com/shubolab/netproxy@v0.1.1` 和 `go run .`。程序在本机回环地址上启动 SOCKS5 代理、HTTP 入口和目标服务。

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

预期输出为 `204 No Content`。只有 SOCKS5 服务端知道如何访问 `app.invalid:8080`，它把这个特定地址映射到本机服务。请求成功也证明了 HTTP 入口将域名原样传给了 SOCKS5。

## 接入已有应用

保留创建 `netproxy.Chain` 和 `HTTPHandler` 的代码，把 `SOCKS5.Addr` 改成现有上游地址。用[监听本机回环地址的 http.Server](https://github.com/shubolab/netproxy/blob/v0.1.1/example_test.go) 替换测试服务器，最后在应用的 HTTP 代理设置中填写本地地址。

- 访问普通 HTTP 服务时，客户端会发送完整 URL。入口转发该请求，并可能复用空闲的上游连接。
- 访问 HTTPS 服务时，客户端先发送 HTTP/1.1 CONNECT。入口建好 SOCKS5 隧道后才确认 CONNECT 成功，由客户端校验目标服务的证书。

处理器为每次新拨号设置 30 秒上限。读取请求头的时限要通过 `http.Server.ReadHeaderTimeout` 单独配置。由于 CONNECT 会接管客户端套接字，关闭服务时除了调用 `Shutdown`，还应取消 `http.Server.BaseContext` 提供的上下文来关闭活动隧道。

## 确认代理方向

便捷函数允许未认证客户端连接。请只在可信接口监听，或[要求客户端认证](authentication.md)。如果工具中要填的是 SOCKS5 地址，请看[本地 SOCKS5 入口接 HTTP 上游](socks5-to-http.md)。如果可以修改 Go 应用，也可以[直接为 HTTP 客户端配置拨号器](http-client.md)。
