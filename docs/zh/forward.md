# 用 Go 将本地 TCP 端口转发到固定目标

如果客户端只能填写主机和端口，可以用 `netproxy.Forward` 在本机监听。每当客户端连入，转发器就为它单独建立一条到固定目标的连接。客户端继续使用原来的应用协议。

## 在本机运行示例

在 Go 模块中把下面的代码保存为 `main.go`，依次执行 `go get github.com/shubolab/netproxy@v0.1.1` 和 `go run .`。系统会分配两个空闲端口。示例用一条 HTTP 请求验证最终应答的服务。

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/shubolab/netproxy"
)

func main() {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "hello from the fixed target")
	}))
	defer origin.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	target := origin.Listener.Addr().String()
	go func() {
		done <- netproxy.Forward(ctx, ln, target, &net.Dialer{Timeout: 3 * time.Second})
	}()

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String())
	if err != nil {
		log.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(string(body))
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}
```

程序输出 `hello from the fixed target`。客户端只知道转发器监听的端口。转发器在两个方向上复制字节，无需解析 HTTP 请求。

## 接入数据库图形客户端

1. 将监听地址固定为 `127.0.0.1:15432`，方便客户端反复连接。
2. 将 `target` 设为 `db.internal:5432`。如果已经有 SOCKS5 代理，可以把 `Forward` 的最后一个参数换成 `netproxy.Chain(netproxy.SOCKS5{Addr: "127.0.0.1:1080"})`。
3. 保持 `Forward` 运行，让客户端连接本地端口。校验数据库 TLS 证书时，应将证书校验所用的主机名设为数据库的原始域名。

固定转发端口没有代理认证。任何能访问该端口的本机进程都能连到目标，因此仍需启用数据库自身的认证。

## 分开控制拨号超时和服务退出

示例中拨号器的超时只影响单次出站连接。如果使用[多级代理链](chain.md)，可通过 `netproxy.DialFunc` 在每次调用 `DialContext` 时创建独立的超时上下文。若给 `Forward` 的上下文设置超时，到期时整个监听器和活动连接都会关闭。

单次拨号失败只会关闭对应的客户端连接。主动取消父上下文时，`Forward` 会关闭监听器、等待各连接处理完毕，然后返回 `context.Canceled`。可参考[活动连接关闭测试](https://github.com/shubolab/netproxy/blob/v0.1.1/server_test.go)和 [SSH 转发指南](ssh.md)。
