# How do I connect pgx to PostgreSQL through a proxy in Go?

To connect pgx v5 to PostgreSQL through SOCKS5 or HTTP CONNECT, set `DialFunc` to the proxy dialer's `DialContext`.

Use `cfg.ConnConfig.DialFunc` for pgxpool and `cfg.DialFunc` for a single pgx connection. Set `LookupFunc` too if the proxy must resolve the database hostname.

## Why does pgx ignore HTTP_PROXY and HTTPS_PROXY?

pgx speaks the PostgreSQL wire protocol over TCP. Its [default dialer](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/config.go#L326-L338) opens a socket without consulting HTTP proxy settings. Keep the database host in the connection string and supply proxy addresses separately.

| Route | Dialer to pass as `d` below |
| --- | --- |
| SOCKS5 only | `netproxy.Chain(netproxy.SOCKS5{Addr: socksAddr})` |
| HTTP CONNECT only | `netproxy.Chain(netproxy.HTTP{Addr: httpAddr})` |
| SOCKS5, then HTTP CONNECT | `netproxy.Chain(netproxy.SOCKS5{Addr: socksAddr}, netproxy.HTTP{Addr: httpAddr})` |

Use `host:port` for each proxy address. Check that the HTTP proxy allows CONNECT to the database port, often 5432. The first hop in a [chain](chain.md) must be reachable from the application.

## Try a real query

The [pgxproxy example](https://github.com/shubolab/netproxy/tree/v0.1.1/integration/pgx/cmd/pgxproxy) uses a separate Go module. Run the commands from the root of the v0.1.1 repository checkout. Replace the proxy addresses and TCP database URL with your own. Configure credentials (for example via `.pgpass`) and the CA trusted by pgx. Keep the name on the database certificate in the URL for `sslmode=verify-full`.

```sh
cd integration/pgx
export DATABASE_URL='postgres://app@db.internal:5432/app?sslmode=verify-full'

# Pick one route. Each command should print 42.
go run ./cmd/pgxproxy -socks5 127.0.0.1:1080 -proxy-dns
go run ./cmd/pgxproxy -http proxy.internal:8080 -proxy-dns -single
go run ./cmd/pgxproxy -socks5 127.0.0.1:1080 -http proxy.internal:8080 -proxy-dns
```

The example runs `SELECT 6 * 7` with a ten-second deadline. It uses a pool by default. Add `-single` for one connection or omit `-proxy-dns` to use the local resolver. The example requires at least one proxy. To test without external proxies, run the [loopback tests with a disposable PostgreSQL instance](https://github.com/shubolab/netproxy/tree/v0.1.1/integration/pgx).

## How do I wire this into pgxpool or pgx.ConnectConfig?

Install the dependencies in your application's Go module.

```sh
go get github.com/shubolab/netproxy@v0.1.1
go get github.com/jackc/pgx/v5/pgxpool@v5.9.2
```

Choose a dialer from the table and configure the connection before opening it. Both helpers below let the proxy resolve the database name.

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

Give the caller's context a deadline for the whole operation. `Ping` forces a pool to establish a connection. Close the returned pool with `pool.Close()` or the single connection with `conn.Close(ctx)`.

## Why do I get lookup db.internal: no such host?

[pgx looks up the database host before dialing](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/pgconn.go#L208-L234). If only the proxy knows `db.internal`, returning the name unchanged in `LookupFunc` passes it to the dialer. With two hops, SOCKS5 resolves the HTTP proxy and the HTTP proxy resolves the database. For local DNS, remove the `LookupFunc` assignment.

If the route includes an [SSH channel](ssh.md), check the driver's deadline requirements. A local [TCP forward](forward.md) gives pgx a socket with read and write deadlines.

## Did PostgreSQL cancel the query?

A client returning `context.DeadlineExceeded` tells you when the client stopped waiting. For an explicit `CancelRequest`, [pgx v5.9.2](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/pgconn.go#L1039-L1054) dials the first connection's `RemoteAddr()` over a second connection.

A non-empty netproxy chain reports the requested destination, such as `db.internal:5432`. If DNS or a load balancer can choose a different backend for each connection, make sure cancellation reaches the PostgreSQL instance running that query.

The [integration test](https://github.com/shubolab/netproxy/blob/v0.1.1/integration/pgx/pgx_test.go#L30-L150) checks three outcomes independently.

1. An observer sees the query sleeping in `pg_stat_activity`. After an explicit cancel request, the query returns SQLSTATE `57014`.
2. A separate query reaches the client deadline.
3. The pool can still execute `SELECT 6 * 7` and return `42`.

Read the [debugging write-up](https://shubolab.github.io/posts/pgx-proxy-cancel/en/) for the original failure and how the test distinguishes these outcomes.

The [four-dialer comparison](https://shubolab.github.io/posts/pgx-proxy-remoteaddr/en/) traces the cancellation target at the last hop and shows how to adapt `RemoteAddr()` on an existing connection.
