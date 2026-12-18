# PostgreSQL through SOCKS5 and HTTP CONNECT

[The integration test](pgx_test.go) sends real pgx v5 queries through two local
proxies. This directory has a separate Go module to keep pgx out of the library's
dependencies. Its `replace` directive tests the current checkout.

```text
pgxpool → SOCKS5 → proxy.invalid:8080 (HTTP CONNECT) → db.invalid:5432 (PostgreSQL)
```

Only the SOCKS5 server knows the address behind `proxy.invalid`. Only the HTTP
proxy maps `db.invalid` to the test database. These are per-hop mappings in the
test process. A local DNS lookup or a skipped hop breaks the route.

## Try pgx or pgxpool against your own proxy

From this directory, run the [pgxproxy example](cmd/pgxproxy) with a TCP
database URL and credentials supplied separately, for example in `.pgpass`.
Replace the addresses with your own. Keep the hostname that matches the
database certificate and configure the appropriate root CA.

```sh
export DATABASE_URL='postgres://app@db.internal:5432/app?sslmode=verify-full'
go run ./cmd/pgxproxy -socks5 127.0.0.1:1080 -proxy-dns
go run ./cmd/pgxproxy -http proxy.internal:8080 -single -proxy-dns
go run ./cmd/pgxproxy -socks5 127.0.0.1:1080 -http proxy.internal:8080 -proxy-dns
```

Pick one route. A successful `SELECT 6 * 7` prints `42`. The command requires
a proxy and uses a pool by default. Use `-single` for a single connection,
or omit `-proxy-dns` to resolve the database host locally.
[English setup guide](https://shubolab.github.io/netproxy/en/pgx/) · [中文接入指南](https://shubolab.github.io/netproxy/zh/pgx/)

## Run against a disposable database

From the repository root, run this in Bash with Go 1.26+, Docker and OpenSSL.
The subshell stops its container when the test exits.

```bash
(
  set -eu
  cd integration/pgx
  NETPROXY_PG_PASSWORD=$(openssl rand -hex 16)
  export NETPROXY_PG_PASSWORD
  id=$(docker run -d --rm -p 127.0.0.1::5432 \
    -e POSTGRES_USER=netproxy -e POSTGRES_DB=postgres \
    -e POSTGRES_PASSWORD="$NETPROXY_PG_PASSWORD" postgres:17)
  trap 'docker stop "$id" >/dev/null' EXIT
  for i in {1..30}; do
    if docker exec "$id" pg_isready -h 127.0.0.1 -U netproxy -d postgres >/dev/null; then
      break
    fi
    sleep 1
  done
  docker exec "$id" pg_isready -h 127.0.0.1 -U netproxy -d postgres
  port=$(docker port "$id" 5432/tcp)
  export NETPROXY_PG_PORT="${port##*:}"
  go test -race -count=1 -timeout=30s -v ./...
)
```

For an existing **disposable** local service, supply `NETPROXY_PG_PORT` and
`NETPROXY_PG_PASSWORD` and run the same Go command in this directory. The test
connects only to `127.0.0.1` as role `netproxy` in database `postgres`. It disables
TLS for this loopback fixture. With neither variable set, the test skips. With
partial configuration, it fails.

## What a pass demonstrates

[The command tests](cmd/pgxproxy/main_test.go) check the three routes above with a real query.
The [two-hop pool test](pgx_test.go) checks three additional behaviors.

1. **PostgreSQL acknowledges cancellation.** A second session waits until
   `pg_stat_activity` shows the first session sleeping. pgx sends a cancel
   request over a fresh tunnel to the connection's `RemoteAddr`. The running
   query must return SQLSTATE `57014` (`query_canceled`).
2. **The client deadline works independently.** A separate slow query must
   return an error matching `context.DeadlineExceeded`.
3. **The pool remains usable.** A subsequent `SELECT 6 * 7` must return `42`.

Both tunnels resolve to the same PostgreSQL instance in this fixture. If a
production proxy load-balances database connections, make sure cancellation
requests can reach the backend that owns each query.
