# netproxy

[English](README.md) · [Go API](https://pkg.go.dev/github.com/shubolab/netproxy)

用 Go 的 `DialContext` 和 `net.Conn` 串联 TCP 代理。可以直接接入应用，也可以在本地提供 HTTP、SOCKS5 代理或固定端口转发。

```sh
go get github.com/shubolab/netproxy
```

需要 Go 1.26 或更新版本。主包只用标准库，SSH 子包依赖 `golang.org/x/crypto/ssh`。目前 API 仍在试验阶段。

## 让 PostgreSQL 走代理

假设本机能连接 SOCKS5，内网的 HTTP 代理能访问数据库。按实际经过的顺序声明两跳。

```go
d := netproxy.Chain(
    netproxy.SOCKS5{Addr: "127.0.0.1:1080"},
    netproxy.HTTP{Addr: "proxy.internal:8080"},
)

ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
if err != nil {
    return err
}
defer conn.Close()
```

这里 SOCKS5 负责连接 HTTP 代理，再由 HTTP 代理通过 CONNECT 建立到数据库的 TCP 连接。HTTP 代理需要允许访问目标的 5432 端口。建连成功后，取消拨号用的 context 不会关闭连接。

如果用 pgx v5 连接池，可以在创建连接池之前直接设置拨号函数，省去手动建连的步骤。

```go
cfg, err := pgxpool.ParseConfig(dsn)
if err != nil {
    return nil, err
}
cfg.ConnConfig.DialFunc = d.DialContext

// 仅当域名需要交给远端代理解析时设置这一项。
cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
    return []string{host}, nil
}
return pgxpool.NewWithConfig(ctx, cfg)
```

## 本地协议转换

入口和上游独立选择。例如，本地应用只支持 SOCKS5，上游只有 HTTPS 代理。

```go
func serve(ctx context.Context) error {
    ln, err := net.Listen("tcp", "127.0.0.1:1080")
    if err != nil {
        return err
    }
    d := netproxy.Chain(netproxy.HTTP{
        Addr:      "proxy.example.org:443",
        TLSConfig: &tls.Config{},
    })
    return netproxy.ServeSOCKS5(ctx, ln, d)
}
```

| 本地入口 | 调用方式 |
| --- | --- |
| 固定 TCP 端口 | `netproxy.Forward(ctx, ln, "db.internal:5432", d)` |
| SOCKS5 CONNECT | `netproxy.ServeSOCKS5(ctx, ln, d)` |
| HTTP 正向代理及 HTTP/1.1 CONNECT | 把 `netproxy.HTTPHandler(d)` 交给 `http.Server` |

**本地入口没有内置鉴权或目标访问控制。** 建议只监听回环地址。取消 context 会关闭 `Forward` 和 `ServeSOCKS5` 的监听器及活动连接。SOCKS5 入口的握手及建连时限为 30 秒。HTTP CONNECT 会接管连接，调用方需要单独管理这些隧道的关闭。

## 通过 SSH 跳板机访问

```go
// sshproxy 的导入路径为 github.com/shubolab/netproxy/sshproxy。
// signer 由应用提供。verifyHostKey 可用 knownhosts.New 创建。
d := netproxy.Chain(sshproxy.SSH{
    Addr: "jump.example.org:22",
    Config: &ssh.ClientConfig{
        User:            "developer",
        Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
        HostKeyCallback: verifyHostKey,
    },
})
```

每次拨号建立独立的 SSH 连接。已有 `*ssh.Client` 时，可以通过 `netproxy.ChainFrom(client, hops...)` 复用它，由调用方管理客户端生命周期。

**SSH 通道不支持读写截止时间。** pgx 默认依靠截止时间中断查询。需要这种行为时，可用 `Forward` 暴露本地 TCP 端口，让 pgx 拨号到这个端口，同时保留数据库原始主机名用于 TLS 证书校验。SSH 只加密到跳板机这一段，数据库 TLS 需单独配置。

## 使用边界

- 空的 `Chain()` 直接拨号。非空链只支持 `tcp` 和数字端口，支持域名、IPv4、IPv6。
- HTTP 和 SOCKS5 上游可通过 `User: url.UserPassword(user, password)` 配置认证。明文 HTTP 和 SOCKS5 用户名密码认证都不会加密凭据。
- 可以并发复用同一个拨号器。创建后请勿修改各跳配置。
- 暂不支持 UDP、SOCKS BIND 和透明代理。

本地运行 `go test -race ./...` 和 `go vet ./...`。测试使用回环地址与临时密钥。

[MIT 许可证](LICENSE)
