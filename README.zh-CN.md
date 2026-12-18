# netproxy

**netproxy 是一个 Go TCP 代理库，可以把 SOCKS5、HTTP CONNECT 和 HTTPS 代理串成一条链。** 将同一个 `DialContext` 交给 `net/http` 或 PostgreSQL 驱动 pgx，即可让 HTTP 请求和数据库连接走代理。也可以接入 SSH 跳板机、转换本地代理协议或转发固定端口。

[中文文档](https://shubolab.github.io/netproxy/zh/) · [English](README.md) · [Context7](https://context7.com/shubolab/netproxy) · [Go API](https://pkg.go.dev/github.com/shubolab/netproxy) · [代码示例](example_test.go) · [pgx 与 pgxpool](https://shubolab.github.io/netproxy/zh/pgx/) · [MIT](LICENSE)

[![Go 测试](https://github.com/shubolab/netproxy/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/shubolab/netproxy/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/shubolab/netproxy.svg)](https://pkg.go.dev/github.com/shubolab/netproxy)

```sh
go get github.com/shubolab/netproxy@v0.1.1
```

导入 `"github.com/shubolab/netproxy"`，将拨号函数交给 `http.Transport`。下面的客户端会先连接 SOCKS5，再通过内网 HTTP 代理访问目标。

```go
d := netproxy.Chain(
    netproxy.SOCKS5{Addr: "127.0.0.1:1080"},
    netproxy.HTTP{Addr: "proxy.internal:8080"},
)
client := &http.Client{
    Transport: &http.Transport{DialContext: d.DialContext},
    Timeout:   10 * time.Second,
}
```

**没有现成的代理也能试。** [双跳示例](examples/chain/main.go)会在本机回环地址上启动两个代理和一个 HTTP 服务，发起请求，然后自动关闭。

```sh
go run github.com/shubolab/netproxy/examples/chain@v0.1.1
# SOCKS5 -> HTTP CONNECT -> 200 OK: hello from the origin
```

需要 Go 1.26 或更新版本，建议使用所在版本的最新补丁。主包只用标准库和仓库内的代码。[SSH 适配器](https://pkg.go.dev/github.com/shubolab/netproxy/sshproxy)依赖 `golang.org/x/crypto/ssh`。[pgx 测试](integration/pgx/go.mod)有独立的 Go 模块，使用主库无需引入数据库驱动。

## 我的应用怎么走代理？

- **HTTP 请求** · [Go 代理库选型实测](https://shubolab.github.io/posts/go-proxy-libraries/)和 [curl --preproxy 对照](https://shubolab.github.io/netproxy/zh/curl-preproxy/)。
- **TCP 连接** · [使用 HTTP CONNECT 隧道](https://shubolab.github.io/netproxy/zh/tcp-over-http/)或[经过 SSH 跳板机](https://shubolab.github.io/netproxy/zh/ssh/)。
- **数据库** · [运行 pgx 和 pgxpool 单跳、双跳示例](https://github.com/shubolab/netproxy/tree/v0.1.1/integration/pgx#try-pgx-or-pgxpool-against-your-own-proxy)，或[配置 Redis 和 MySQL](https://shubolab.github.io/netproxy/zh/databases/)。

## 该选哪个 API？

| 需求 | API | 实际行为 |
| --- | --- | --- |
| TCP 走 HTTP 代理 | `netproxy.Chain(netproxy.HTTP{Addr: proxy})` | 代理通过 CONNECT 连接目标主机和端口 |
| 使用 HTTPS 代理 | `netproxy.HTTP{Addr: proxy, TLSConfig: &tls.Config{}}` | 先校验代理证书，再通过 TLS 发送 CONNECT |
| 把上游 SOCKS5 转成本地 HTTP 代理 | `netproxy.HTTPHandler(d)` | 本地接收 HTTP 请求，`d` 通过 SOCKS5 拨号 |
| 把上游 HTTP 代理转成本地 SOCKS5 | `netproxy.ServeSOCKS5(ctx, ln, d)` | 本地接收 SOCKS5 请求，`d` 通过 HTTP CONNECT 拨号 |
| 转发数据库端口 | `netproxy.Forward(ctx, ln, "db.internal:5432", d)` | `ln` 上的所有连接都发往同一个目标 |
| 复用已有 SSH 连接 | `netproxy.ChainFrom(client, hops...)` | 调用方管理 `client` 的生命周期，可多次拨号 |

### 多级代理按什么顺序写？

按客户端实际经过的顺序写。使用前面的 `d` 连接 `db.internal:5432`，数据就走下面这条路径。

```text
Go 应用 ──▶ SOCKS5 127.0.0.1:1080 ──▶ HTTP proxy.internal:8080 ──▶ PostgreSQL db.internal:5432
```

本机只需连到第一跳。SOCKS5 代理负责连接 `proxy.internal:8080`，HTTP 代理收到 `CONNECT db.internal:5432` 后解析数据库域名并建连。因此，本机可以不认识内网域名，但最后一跳必须允许访问数据库端口。隧道建好后，应用继续传输原始的 PostgreSQL 数据。

```go
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
if err != nil {
    return err
}
defer conn.Close()
```

[双跳示例](example_test.go)用两个本地代理和一个模拟数据库端点验证了 `conn.RemoteAddr()` 仍为目标主机名和端口。克隆仓库后，在根目录运行 `go test -v -run '^ExampleChain_remoteAddr$' .` 即可复现，无需安装 PostgreSQL。

同一个拨号器可以并发复用，使用期间请保持配置不变。这里的 5 秒包含首次拨号和各跳握手。建连后取消 context 不会关闭连接。握手错误会标明出错的跳数，可以用 `errors.Is` 或 `errors.As` 检查底层原因。

## Go 的 pgx 和 pgxpool 怎么走代理连接 PostgreSQL？

在 DSN 中使用数据库的 TCP 主机地址。下面的 [pgxpool](https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool) 示例把前面的双跳拨号器 `d` 交给连接池。使用 pgx 单连接时，直接设置 `cfg.DialFunc`，按需设置 `cfg.LookupFunc`。

```go
func openPool(ctx context.Context, dsn string, d netproxy.Dialer) (*pgxpool.Pool, error) {
    cfg, err := pgxpool.ParseConfig(dsn)
    if err != nil {
        return nil, err
    }
    cfg.ConnConfig.DialFunc = d.DialContext
    // 仅当需要由代理解析数据库域名时，才覆盖 LookupFunc。
    cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
        return []string{host}, nil
    }
    return pgxpool.NewWithConfig(ctx, cfg)
}
```

用 `pool.Ping(ctx)` 验证连通性，用完通过 `pool.Close()` 关闭连接池。数据库 TLS 仍通过 DSN 配置。

**显式取消查询需要再建一条连接。** pgx 的 `CancelRequest` 会重新拨号到原连接的 `RemoteAddr()`。非空代理链会返回最初请求的目标地址，保留原始域名。如果 DNS 或负载均衡会把新连接分到其他实例，需确保取消请求能回到执行查询的那台数据库。[集成测试](integration/pgx/pgx_test.go)分别验证了数据库返回 `57014` 和客户端超时两种行为。

参阅[单连接和连接池的完整示例](https://shubolab.github.io/netproxy/zh/pgx/)和[双跳代理下的查询取消复现实验](https://shubolab.github.io/posts/pgx-proxy-cancel/)。

## 如何在 HTTP 和 SOCKS5 之间转换？

分别选择本地入口和上游拨号器。假设开发工具只支持 SOCKS5，而上游提供 HTTPS 代理，可以在本地这样接入。

```go
func serve(ctx context.Context) error {
    ln, err := net.Listen("tcp", "127.0.0.1:1080")
    if err != nil {
        return err
    }
    d := netproxy.Chain(netproxy.HTTP{
        Addr:      "proxy.internal:443",
        TLSConfig: &tls.Config{},
    })
    return netproxy.ServeSOCKS5(ctx, ln, d)
}
```

反方向可以用 [`HTTPHandler` 接 SOCKS5 上游](example_test.go)。它接受带完整 URL 的 HTTP 请求和 HTTP/1.1 CONNECT。建议为 HTTP 服务设置 `ReadHeaderTimeout`。要关闭已由 CONNECT 接管的隧道，除了调用 `Shutdown`，还应取消服务的 `BaseContext`。取消 `Forward` 或 `ServeSOCKS5` 的 context 会关闭监听器和活动连接。

### 如何配置认证和访问权限？

- **上游代理认证**由 `HTTP` 或 `SOCKS5` 的 `User` 字段配置，例如 `url.UserPassword(user, password)`。
- **本地入口认证**可用 `netproxy.Server{Dialer: d, Authenticate: verify}`。传入支持并发调用的 `func(username, password string) bool`，再使用该实例的 `HTTPHandler()` 或 `ServeSOCKS5(ctx, ln)`。[查看认证测试](server_test.go)。
- **目标访问控制**可参考示例中的 [`DialFunc`](examples/chain/main.go)。便捷函数默认允许未认证客户端使用代理，建议只监听回环地址。HTTP Basic 和 SOCKS5 用户名密码认证本身不加密凭据，请使用受保护的传输通道。

## 如何让 TCP 连接走 SSH 跳板机？

运行 `go get github.com/shubolab/netproxy/sshproxy@v0.1.1` 安装 SSH 子包。[SSH 示例](sshproxy/example_test.go)演示了如何加载私钥和通过 OpenSSH `known_hosts` 验证主机密钥。准备好 `*ssh.ClientConfig` 后，就能把跳板机作为其中一跳。

```go
d := netproxy.Chain(sshproxy.SSH{
    Addr:   "jump.example.org:22",
    Config: sshConfig,
})
```

每次拨号都会建立独立的 SSH 连接并打开 `direct-tcpip` 通道，关闭返回的连接会同时释放两者。已有 `*ssh.Client` 时，`ChainFrom(client)` 会原样返回这个拨号器。使用期间请保持客户端连接可用。

**SSH 通道不支持读写截止时间。** 如果客户端依赖套接字截止时间中断读写，可以用 [`Forward`](example_test.go) 提供本地 TCP 端口。校验数据库 TLS 证书时请保留原始数据库主机名。SSH 加密覆盖到跳板机这一段，需要端到端保护时应同时启用应用层 TLS。

## 常见问题

| 现象 | 优先检查 |
| --- | --- |
| 拨号前出现 `lookup db.internal: no such host` | 驱动可能在本地解析了域名。检查前面 pgx 示例中的 `LookupFunc`。 |
| `CONNECT: HTTP status 407` | 为出错的那一跳设置 `HTTP.User`。数据库凭据只用于登录数据库。 |
| `CONNECT: HTTP status 403` | 检查 HTTP 代理是否允许 CONNECT 到指定的主机和端口。 |
| `ssh: tcpChan: deadline not supported` | 驱动依赖套接字截止时间时，可改用本地 TCP 端口转发。 |

## 支持范围与验证

当前版本支持 TCP、数字端口、IPv4、IPv6 和域名。暂不支持 SOCKS BIND、UDP ASSOCIATE、透明代理和 HTTP/2 CONNECT。进入 v1 之前 API 仍可能调整。

[CI 结果](https://github.com/shubolab/netproxy/actions/workflows/test.yml)覆盖 Linux、macOS 和 Windows。Linux 还运行竞态检测、SOCKS5 模糊测试、`govulncheck` 和 PostgreSQL 17 集成测试。[测试指南](CONTRIBUTING.md)说明了如何复现。

```sh
go test -race ./...
go vet ./...
```

[MIT 许可证](LICENSE) · [反馈问题](https://github.com/shubolab/netproxy/issues/new)
