# 用 pgx 通过 SOCKS5 和 HTTP CONNECT 连接 PostgreSQL

把代理链的 `DialContext` 赋给 `pgxpool.Config.ConnConfig.DialFunc`。如果只有代理能解析数据库域名，还要覆盖 `LookupFunc`，否则 pgx 可能在拨号之前就尝试本地 DNS 解析。

## 在首次建连前配置连接池

使用包含数据库主机名的 TCP 连接串，例如 `postgres://app@db.internal:5432/app?sslmode=verify-full`。根据实际环境准备数据库凭据和受信任的根证书，并确认 HTTP 代理允许 CONNECT 到 5432 端口。

在 Go 模块中安装示例使用的版本。

```sh
go get github.com/shubolab/netproxy@v0.1.0
go get github.com/jackc/pgx/v5/pgxpool@v5.9.2
```

两个代理地址可以分别填 `127.0.0.1:1080` 和 `proxy.internal:8080`。只经过一个代理时，从 `Chain` 中删除不用的那一跳即可。直连数据库时可以使用 pgx 默认的拨号和解析逻辑。

```go
package route

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shubolab/netproxy"
)

func OpenPool(ctx context.Context, dsn, socksAddr, proxyAddr string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	d := netproxy.Chain(
		netproxy.SOCKS5{Addr: socksAddr},
		netproxy.HTTP{Addr: proxyAddr},
	)
	cfg.ConnConfig.DialFunc = d.DialContext
	cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		return []string{host}, nil
	}
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second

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
```

函数将连接超时设为 5 秒，然后调用 `Ping` 验证连接池是否可以访问 PostgreSQL。调用方可以给 context 设置整个操作的截止时间。连接池创建成功后，应用退出时调用 `pool.Close()` 释放资源。

## 确定谁来解析域名

示例中的 `LookupFunc` 会原样返回 `db.internal`。SOCKS5 服务解析 HTTP 代理的域名，HTTP 代理解析数据库域名。使用[多级代理链](chain.md)时，PostgreSQL 的 TLS 参数仍由数据库连接串配置。如果希望在本机解析数据库地址，删除对 `LookupFunc` 的赋值即可。

如果要经过 [SSH 通道](ssh.md)，请先确认驱动对读写截止时间的要求。使用[本地 TCP 端口转发](forward.md)可以让 pgx 获得支持读写截止时间的套接字。

## 验证 PostgreSQL 是否真的取消了查询

客户端收到 `context.DeadlineExceeded` 只能说明它已经停止等待。显式调用 `CancelRequest` 时，[pgx v5.9.2](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/pgconn.go#L1039-L1054) 会取出第一条连接的 `RemoteAddr()`，再向这个地址建立第二条连接发送取消请求。

非空代理链保留原始目标地址，例如 `db.internal:5432`。如果 DNS 或负载均衡可能为每条连接选择不同的后端，需要确保取消请求能到达执行原查询的 PostgreSQL 实例。

[可复现的集成测试](https://github.com/shubolab/netproxy/tree/v0.1.0/integration/pgx)分别检查了三件事。

1. 观察连接通过 `pg_stat_activity` 确认查询正在休眠。显式发送取消请求后，原查询返回 SQLSTATE `57014`。
2. 另一条查询触发客户端超时。
3. 连接池仍能执行 `SELECT 6 * 7` 并返回 `42`。

[排查记录](https://shubolab.github.io/posts/pgx-proxy-cancel/)介绍了最初的故障，以及为什么要把这些结果分开验证。
