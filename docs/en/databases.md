# How do I connect Go to Redis or MySQL through a proxy?

Use `redis.Options.Dialer` for go-redis or `mysql.Config.DialFunc` for go-sql-driver/mysql. Both can open TCP connections through SOCKS5 or HTTP CONNECT. They differ in who starts TLS inside the tunnel.

| Destination | Proxy hop in this example | Who starts database TLS? |
| --- | --- | --- |
| Redis at `redis.internal:6380` | SOCKS5 at `127.0.0.1:1080` | Your custom dialer, before returning the connection |
| MySQL at `mysql.internal:3306` | HTTP CONNECT at `proxy.internal:8080` | The MySQL driver, after reading the server greeting |

Install the dependencies for the helpers you use in a Go module. Save each Go block in its own file in package `route`.

```sh
go get github.com/shubolab/netproxy@v0.1.1
go get github.com/redis/go-redis/v9@v9.24.1
go get github.com/go-sql-driver/mysql@v1.11.0
```

## How do I use SOCKS5 with go-redis and TLS?

For a standalone Redis endpoint that requires TLS, pass the proxy address as `socks` and the Redis address as `addr`. In [go-redis v9.24.1](https://github.com/redis/go-redis/blob/v9.24.1/options.go#L983-L1003), the default dialer handles TLS. Providing a custom `Dialer` replaces that code path. Setting `TLSConfig` alone would leave a custom dialer returning a plain TCP stream.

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

Call `OpenRedis(ctx, "127.0.0.1:1080", "redis.internal:6380", user, password, roots)`. Use the ACL user configured on Redis. The five-second limit covers one attempt through SOCKS5 and the Redis TLS handshake. Retries may take longer. Give `ctx` a deadline for the initial `Ping` and pass a fresh context to each later command.

## How do I use HTTP CONNECT with database/sql and MySQL?

[The driver's connector](https://github.com/go-sql-driver/mysql/blob/v1.11.0/connector.go#L97-L182) calls `DialFunc` with the MySQL target and reads the server greeting before negotiating TLS. Return the tunnel directly. Wrapping it in `tls.Client` inside `DialFunc` would send the TLS handshake too early.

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

Call `OpenMySQL(ctx, "proxy.internal:8080", "mysql.internal:3306", user, password, "app", roots)`. The driver [takes the TLS server name from the target address](https://github.com/go-sql-driver/mysql/blob/v1.11.0/dsn.go#L289-L294). Keep the connector so the pool retains the dial function. Serializing the config as a DSN would lose that function.

The five-second `Timeout` bounds the proxy dial. Read and write limits apply to individual I/O operations. Use a deadline on `PingContext` and `QueryContext` to bound the operation as a whole.

## How do I keep DNS and certificates working?

- Keep the database hostname in `addr`. The client resolves the first proxy, and the last proxy receives the database name. For PostgreSQL, [pgx may also need a LookupFunc](pgx.md).
- Both helpers expect TLS-enabled databases. Pass `nil` for `roots` to use system roots, or provide a certificate pool containing the database CA. The certificate must cover the database hostname.
- To swap proxy protocols, change the hop passed to `netproxy.Chain` and its address. For an HTTPS proxy, use `netproxy.HTTP{Addr: proxy, TLSConfig: &tls.Config{}}`. This adds TLS to the proxy itself. Keep database TLS in place. See [proxy chains](chain.md) for multiple hops.
- Check that the proxy allows TCP connections to the database port. An HTTP proxy can allow CONNECT to 443 and deny 3306. See [troubleshooting](troubleshooting.md).
- Reuse the returned client or pool. Close it at shutdown. If the application lacks a dial hook, use a [local TCP forward](forward.md).
