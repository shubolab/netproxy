# Go 连接 Redis 或 MySQL 怎么走代理？

go-redis 用 `redis.Options.Dialer`，go-sql-driver/mysql 用 `mysql.Config.DialFunc`。两者都能通过 SOCKS5 或 HTTP CONNECT 建立 TCP 连接。接入时要留意，两个驱动开始数据库 TLS 握手的时机不同。

| 数据库地址 | 示例使用的代理 | 谁发起数据库 TLS 握手？ |
| --- | --- | --- |
| Redis `redis.internal:6380` | SOCKS5 `127.0.0.1:1080` | 自定义拨号函数，返回连接前完成 |
| MySQL `mysql.internal:3306` | HTTP CONNECT `proxy.internal:8080` | MySQL 驱动，收到服务端问候包后发起 |

在 Go 模块中按需安装依赖。以下两段 Go 代码可分别保存在 `route` 包的两个文件里。

```sh
go get github.com/shubolab/netproxy@v0.1.0
go get github.com/redis/go-redis/v9@v9.24.1
go get github.com/go-sql-driver/mysql@v1.11.0
```

## go-redis 怎么通过 SOCKS5 连接启用 TLS 的 Redis？

下面以单机 Redis 为例。`socks` 填代理地址，`addr` 填 Redis 地址。[go-redis v9.24.1](https://github.com/redis/go-redis/blob/v9.24.1/options.go#L983-L1003) 的默认拨号函数负责 TLS 握手。提供自定义 `Dialer` 后，默认拨号逻辑会被替换。此时只设置 `TLSConfig`，直接从拨号函数返回的 TCP 流仍是明文。

```go
package route

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/shubolab/netproxy"
)

func OpenRedis(ctx context.Context, socks, addr, user, password string,
	roots *x509.CertPool) (*redis.Client, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	d := netproxy.Chain(netproxy.SOCKS5{Addr: socks})
	cfg := &tls.Config{ServerName: host, RootCAs: roots}
	client := redis.NewClient(&redis.Options{
		Addr: addr, Username: user, Password: password,
		TLSConfig: cfg, ContextTimeoutEnabled: true,
		Dialer: func(ctx context.Context, network, target string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			raw, err := d.DialContext(ctx, network, target)
			if err != nil {
				return nil, err
			}
			conn := tls.Client(raw, cfg)
			if err := conn.HandshakeContext(ctx); err != nil {
				raw.Close()
				return nil, err
			}
			return conn, nil
		},
	})
	if err := client.Ping(ctx).Err(); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}
```

调用 `OpenRedis(ctx, "127.0.0.1:1080", "redis.internal:6380", user, password, roots)`，传入 Redis 上配置的 ACL 用户。示例中的 5 秒覆盖单次 SOCKS5 建连和 Redis TLS 握手。重试可能延长总耗时。给首次 `Ping` 使用的 `ctx` 设置截止时间，后续命令各自传入新的 context。

## database/sql 连接 MySQL 怎么走 HTTP CONNECT？

[MySQL 驱动的连接器](https://github.com/go-sql-driver/mysql/blob/v1.11.0/connector.go#L97-L182)把 MySQL 目标地址传给 `DialFunc`，收到服务端问候包后才协商 TLS。因此拨号函数直接返回隧道连接即可。如果在 `DialFunc` 里提前用 `tls.Client` 包装连接，TLS 握手就会打乱 MySQL 协议的顺序。

```go
package route

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/shubolab/netproxy"
)

func OpenMySQL(ctx context.Context, proxy, addr, user, password, name string,
	roots *x509.CertPool) (*sql.DB, error) {
	d := netproxy.Chain(netproxy.HTTP{Addr: proxy})
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr = "tcp", addr
	cfg.User, cfg.Passwd, cfg.DBName = user, password, name
	cfg.DialFunc = d.DialContext
	cfg.TLS = &tls.Config{RootCAs: roots}
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout, cfg.WriteTimeout = 10*time.Second, 10*time.Second

	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
```

调用 `OpenMySQL(ctx, "proxy.internal:8080", "mysql.internal:3306", user, password, "app", roots)`。驱动会[从目标地址提取 TLS 校验所用的主机名](https://github.com/go-sql-driver/mysql/blob/v1.11.0/dsn.go#L289-L294)。用连接器创建连接池可以保留拨号函数，把配置转成 DSN 字符串会丢失这个函数。

5 秒的 `Timeout` 限制代理拨号耗时。读写超时分别作用于单次 I/O。要限制整个操作的耗时，给 `PingContext` 和 `QueryContext` 传入带截止时间的 context。

## 如何让代理解析域名，同时正确校验证书？

- `addr` 保留数据库主机名。客户端负责解析第一跳代理，最后一跳代理会收到数据库域名。连接 PostgreSQL 时，[pgx 可能还需要设置 LookupFunc](pgx.md)。
- 两个示例都要求数据库启用 TLS。`roots` 传 `nil` 会使用系统信任的根证书，也可以传入包含数据库 CA 的证书池。证书需覆盖数据库域名。
- 切换代理协议时，修改 `netproxy.Chain` 中的代理类型和地址即可。若使用 HTTPS 代理，写成 `netproxy.HTTP{Addr: proxy, TLSConfig: &tls.Config{}}`。这会给客户端到代理的连接加上 TLS，数据库本身仍要保留 TLS。多跳配置见[代理链](chain.md)。
- 确认代理允许访问目标端口。有些 HTTP 代理允许 CONNECT 到 443，却拒绝连接 3306。更多情况见[故障排查](troubleshooting.md)。
- 复用返回的客户端或连接池，应用退出时关闭。如果应用没有自定义拨号接口，可使用[本地 TCP 端口转发](forward.md)。
