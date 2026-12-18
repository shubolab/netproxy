# 快速上手 netproxy

netproxy 可以让 Go 应用通过一台或多台代理连接 TCP 服务。如果改不了应用的网络代码，也可以在本机开一个监听端口，由 netproxy 负责转发。

## 先跑通双跳示例

使用 Go 1.26 或更新版本的最新补丁。无需克隆仓库、注册代理账号或安装数据库。

```sh
go run github.com/shubolab/netproxy/examples/chain@v0.1.1
```

[示例程序](https://github.com/shubolab/netproxy/blob/v0.1.1/examples/chain/main.go)在回环地址分配临时端口，把一次 HTTP 请求依次发给 SOCKS5 和 HTTP CONNECT 代理，收到响应后自动关停。正常输出如下。

```text
SOCKS5 -> HTTP CONNECT -> 200 OK: hello from the origin
```

## 在 Go 项目中安装

在已有 `go.mod` 的目录里运行以下命令。新项目可以先执行 `go mod init example.org/proxy-demo`。

```sh
go get github.com/shubolab/netproxy@v0.1.1
```

将下面的程序保存为 `main.go`。这次需要一台可以实际访问的 SOCKS5 代理和一个 TCP 目标，地址格式都是 `主机:端口`。

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/shubolab/netproxy"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: proxy-demo proxy:port target:port")
	}
	d := netproxy.Chain(netproxy.SOCKS5{Addr: os.Args[1]})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	fmt.Println("connected to", conn.RemoteAddr())
}
```

假设本机 1080 端口上的 SOCKS5 代理可以访问内网数据库，将地址替换成实际值后运行。

```sh
go run . 127.0.0.1:1080 db.internal:5432
```

拨号成功说明代理已打开目标连接。数据库认证、TLS 校验和查询能否执行还需要单独验证。

## 选择接入方式

| 谁负责建连 | 接入方式 |
| --- | --- |
| 应用自己打开 TCP 连接 | [HTTP CONNECT 隧道](tcp-over-http.md)或[多级代理链](chain.md) |
| 已经有 curl 双跳代理命令 | [将 --preproxy 换成 Go](curl-preproxy.md) |
| HTTP 客户端发起请求 | [配置 net/http](http-client.md) |
| 数据库连接池建立连接 | [PostgreSQL 与 pgx](pgx.md)、[Redis 与 MySQL](databases.md)、[SSH 跳板机](ssh.md) |
| 桌面工具只能填写主机名和端口 | [转发本地端口](forward.md) |
| 客户端和上游代理协议不同 | [HTTP 转 SOCKS5](http-to-socks5.md) 或 [SOCKS5 转 HTTP](socks5-to-http.md) |

## 连接由谁关闭

拨号器可以只创建一次并供多个 goroutine 复用，使用期间请保持配置不变。每次拨号成功后，调用方负责关闭返回的连接。建连结束后，拨号用的 context 到期不会断开已有连接。

主包仅使用 Go 标准库和仓库内代码。[SSH 适配器](ssh.md)依赖 `golang.org/x/crypto/ssh`。0.1.1 版支持 TCP 数据流，暂不支持 UDP ASSOCIATE、SOCKS BIND 或 HTTP/2 CONNECT。
