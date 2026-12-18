# Go 中的 pgx 如何走代理连接 PostgreSQL？

使用 pgx v5 时，把 SOCKS5 或 HTTP CONNECT 拨号器的 `DialContext` 赋给 `DialFunc`。pgxpool 连接池设置 `cfg.ConnConfig.DialFunc`，pgx 单连接设置 `cfg.DialFunc`。如果数据库域名只有代理能解析，还要设置 `LookupFunc`。

## 为什么设置了 HTTP_PROXY 或 HTTPS_PROXY，pgx 仍然直连？

pgx 通过 TCP 传输 PostgreSQL 协议。[默认拨号器](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/config.go#L326-L338)直接打开套接字，不读取 HTTP 代理设置。连接串中保留数据库主机名，代理地址单独交给拨号器。

| 连接路径 | 对应下文的拨号器 `d` |
| --- | --- |
| 只走 SOCKS5 | `netproxy.Chain(netproxy.SOCKS5{Addr: socksAddr})` |
| 只走 HTTP CONNECT | `netproxy.Chain(netproxy.HTTP{Addr: httpAddr})` |
| 先走 SOCKS5，再走 HTTP CONNECT | `netproxy.Chain(netproxy.SOCKS5{Addr: socksAddr}, netproxy.HTTP{Addr: httpAddr})` |

每个代理地址都填 `host:port`。确认 HTTP 代理允许 CONNECT 到数据库端口，通常是 5432。应用必须能直接访问[代理链](chain.md)的第一跳。

## 实际跑一次查询

[pgxproxy 示例](https://github.com/shubolab/netproxy/tree/v0.1.1/integration/pgx/cmd/pgxproxy)使用独立的 Go 模块。在检出 v0.1.1 的仓库根目录执行下面的命令，替换代理地址和数据库 TCP 连接串。提前准备好数据库凭据（例如通过 `.pgpass`）和 pgx 信任的 CA 证书。使用 `sslmode=verify-full` 时，连接串里要保留数据库证书对应的主机名。

```sh
cd integration/pgx
export DATABASE_URL='postgres://app@db.internal:5432/app?sslmode=verify-full'

# 选择一条路径运行，预期输出 42。
go run ./cmd/pgxproxy -socks5 127.0.0.1:1080 -proxy-dns
go run ./cmd/pgxproxy -http proxy.internal:8080 -proxy-dns -single
go run ./cmd/pgxproxy -socks5 127.0.0.1:1080 -http proxy.internal:8080 -proxy-dns
```

示例执行 `SELECT 6 * 7`，整体超时为 10 秒。默认使用连接池，添加 `-single` 可改用单连接。去掉 `-proxy-dns` 后在本机解析数据库域名。命令要求至少指定一台代理。如果没有现成的代理，可以用[临时 PostgreSQL 实例运行本地回环测试](https://github.com/shubolab/netproxy/tree/v0.1.1/integration/pgx)。

## 如何接入 pgxpool 或 pgx.ConnectConfig？

在自己的 Go 模块中安装依赖。

```sh
go get github.com/shubolab/netproxy@v0.1.1
go get github.com/jackc/pgx/v5/pgxpool@v5.9.2
```

从上表选择拨号器，在建立连接前配置好 pgx。下面两个函数都让代理解析数据库域名。

```go
package route

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shubolab/netproxy"
)

func useProxy(cfg *pgx.ConnConfig, d netproxy.Dialer) {
	cfg.DialFunc = d.DialContext
	cfg.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		return []string{host}, nil
	}
	if cfg.ConnectTimeout == 0 {
		cfg.ConnectTimeout = 5 * time.Second
	}
}

func OpenPool(ctx context.Context, dsn string, d netproxy.Dialer) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	useProxy(cfg.ConnConfig, d)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func OpenConn(ctx context.Context, dsn string, d netproxy.Dialer) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	useProxy(cfg, d)
	return pgx.ConnectConfig(ctx, cfg)
}
```

可以通过调用方的 context 限制整个操作的耗时。`Ping` 会让连接池实际建立连接。用完后，连接池调用 `pool.Close()`，单连接调用 `conn.Close(ctx)`。

## 为什么会报 lookup db.internal: no such host？

[pgx 会先解析数据库主机名，再拨号](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/pgconn.go#L208-L234)。如果只有代理认识 `db.internal`，通过 `LookupFunc` 把域名原样交给拨号器即可。走两跳时，SOCKS5 解析 HTTP 代理的域名，HTTP 代理解析数据库域名。如果希望在本机解析数据库地址，删除对 `LookupFunc` 的赋值即可。

如果要经过 [SSH 通道](ssh.md)，请先确认驱动对读写截止时间的要求。使用[本地 TCP 端口转发](forward.md)可以让 pgx 获得支持读写截止时间的套接字。

## PostgreSQL 真的取消查询了吗？

客户端收到 `context.DeadlineExceeded` 只能说明它已经停止等待。显式调用 `CancelRequest` 时，[pgx v5.9.2](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/pgconn.go#L1039-L1054) 会取出第一条连接的 `RemoteAddr()`，再向这个地址建立第二条连接发送取消请求。

非空代理链保留原始目标地址，例如 `db.internal:5432`。如果 DNS 或负载均衡可能为每条连接选择不同的后端，需要确保取消请求能到达执行原查询的 PostgreSQL 实例。

[集成测试](https://github.com/shubolab/netproxy/blob/v0.1.1/integration/pgx/pgx_test.go#L30-L150)分别检查了三件事。

1. 观察连接通过 `pg_stat_activity` 确认查询正在休眠。显式发送取消请求后，原查询返回 SQLSTATE `57014`。
2. 另一条查询触发客户端超时。
3. 连接池仍能执行 `SELECT 6 * 7` 并返回 `42`。

[排查记录](https://shubolab.github.io/posts/pgx-proxy-cancel/)介绍了最初的故障，以及为什么要把这些结果分开验证。

[四种拨号器的对照实验](https://shubolab.github.io/posts/pgx-proxy-remoteaddr/)记录了最后一跳收到的取消目标，并演示如何给已有的连接适配 `RemoteAddr()`。
