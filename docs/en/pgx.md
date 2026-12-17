# Connect PostgreSQL through SOCKS5 and HTTP CONNECT with pgx

Set `pgxpool.Config.ConnConfig.DialFunc` to the chain's `DialContext`. If only the proxy can resolve the database name, override `LookupFunc` too. Otherwise pgx may attempt local DNS before dialing.

## Configure the pool before the first connection

Use a TCP DSN with the database hostname, such as `postgres://app@db.internal:5432/app?sslmode=verify-full`. Configure the database credentials and trust roots for your environment. Confirm that the HTTP proxy permits CONNECT to port 5432.

Install the versions used here in your Go module.

```sh
go get github.com/shubolab/netproxy@v0.1.0
go get github.com/jackc/pgx/v5/pgxpool@v5.9.2
```

Pass `127.0.0.1:1080` and `proxy.internal:8080` as the two proxy addresses. For a single proxy, remove the unused hop from `Chain`. For a direct connection, use pgx's default dialing and name resolution.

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

The helper sets a five-second connection timeout, then calls `Ping` to verify that the pool can reach PostgreSQL. Give the caller's context a deadline for the whole operation. The caller owns a successful pool and should call `pool.Close()` at shutdown.

## Decide where DNS runs

With this `LookupFunc`, pgx passes `db.internal` through unchanged. The SOCKS5 server resolves the HTTP proxy's hostname and the HTTP proxy resolves the database hostname. The [proxy chain](chain.md) leaves PostgreSQL's TLS settings in the DSN. To resolve database addresses locally, remove the `LookupFunc` override.

If the connection uses an [SSH channel](ssh.md), check the driver's deadline requirements. A local [TCP forward](forward.md) gives pgx a socket with read and write deadlines.

## Verify that PostgreSQL cancels the query

A client returning `context.DeadlineExceeded` tells you when the client stopped waiting. To test explicit server-side cancellation, [pgx v5.9.2](https://github.com/jackc/pgx/blob/v5.9.2/pgconn/pgconn.go#L1039-L1054) opens a second connection for `CancelRequest` using `RemoteAddr()` from the first one.

A non-empty netproxy chain reports the original destination, such as `db.internal:5432`. If DNS or a load balancer can choose a different backend for each connection, make sure the cancellation reaches the PostgreSQL instance running that query.

The [reproducible integration test](https://github.com/shubolab/netproxy/tree/v0.1.0/integration/pgx) checks three outcomes independently.

1. An observer sees the query sleeping in `pg_stat_activity`. After an explicit cancel request, the query returns SQLSTATE `57014`.
2. A separate query reaches the client deadline.
3. The pool can still execute `SELECT 6 * 7` and return `42`.

Read the [debugging write-up](https://shubolab.github.io/posts/pgx-proxy-cancel/en/) for the original failure and how the test distinguishes these outcomes.
