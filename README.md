# netproxy

**netproxy is a Go library for building TCP proxy chains with SOCKS5, HTTP CONNECT and HTTPS proxies.** Pass the same `DialContext` function to a pgx connection pool or a `net/http` client. You can also route through an SSH jump host, bridge local proxies or forward a fixed port.

[Documentation](https://shubolab.github.io/netproxy/) · [简体中文](README.zh-CN.md) · [Context7](https://context7.com/shubolab/netproxy) · [Go API](https://pkg.go.dev/github.com/shubolab/netproxy) · [Examples](example_test.go) · [pgx and pgxpool](https://shubolab.github.io/netproxy/en/pgx/) · [MIT](LICENSE)

[![Go tests](https://github.com/shubolab/netproxy/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/shubolab/netproxy/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/shubolab/netproxy.svg)](https://pkg.go.dev/github.com/shubolab/netproxy)

```sh
go get github.com/shubolab/netproxy@v0.1.1
```

Import `"github.com/shubolab/netproxy"`. To send a Go HTTP request through SOCKS5 and then an HTTP proxy, use the chain as the transport dialer.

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

**Try it without setting up proxies.** The [runnable demo](examples/chain/main.go) starts two proxies and an HTTP server on loopback, makes a request and shuts everything down.

```sh
go run github.com/shubolab/netproxy/examples/chain@v0.1.1
# SOCKS5 -> HTTP CONNECT -> 200 OK: hello from the origin
```

Requires Go 1.26 or newer. Use the latest patch of your Go release. The root package uses only the standard library and netproxy's own code. The [SSH adapter](https://pkg.go.dev/github.com/shubolab/netproxy/sshproxy) uses `golang.org/x/crypto/ssh`. The [pgx tests](integration/pgx/go.mod) live in a separate module.

## Which proxy setup fits my application?

- **Go HTTP requests** · [Choose a proxy library](https://shubolab.github.io/posts/go-proxy-libraries/en/) or [translate curl --preproxy](https://shubolab.github.io/netproxy/en/curl-preproxy/).
- **TCP streams** · [Open a CONNECT tunnel](https://shubolab.github.io/netproxy/en/tcp-over-http/) or [dial through an SSH jump host](https://shubolab.github.io/netproxy/en/ssh/).
- **Database connections** · [Run pgx or pgxpool with one or two proxies](https://github.com/shubolab/netproxy/tree/v0.1.1/integration/pgx#try-pgx-or-pgxpool-against-your-own-proxy) or [configure Redis and MySQL](https://shubolab.github.io/netproxy/en/databases/).

## Which API do I need?

| Task | API | What happens |
| --- | --- | --- |
| Dial a TCP endpoint through HTTP CONNECT | `netproxy.Chain(netproxy.HTTP{Addr: proxy})` | The proxy connects to the requested host and port. |
| Use an HTTPS proxy | `netproxy.HTTP{Addr: proxy, TLSConfig: &tls.Config{}}` | The client verifies the proxy certificate and sends CONNECT over TLS. |
| Convert a SOCKS5 proxy to an HTTP proxy | `netproxy.HTTPHandler(d)` | An HTTP client connects locally. Set `d` to the upstream SOCKS5 dialer. |
| Expose an HTTP proxy to SOCKS5 clients | `netproxy.ServeSOCKS5(ctx, ln, d)` | The local SOCKS5 listener sends TCP connections through `d`. |
| Forward a database port | `netproxy.Forward(ctx, ln, "db.internal:5432", d)` | Every connection on `ln` goes to the same target. |
| Use an existing SSH connection | `netproxy.ChainFrom(client, hops...)` | The caller owns `client` and can reuse it across dials. |

### How does proxy chaining work?

Write hops in connection order. For the two hops above, dialing `db.internal:5432` produces this route.

```text
Go app ──▶ SOCKS5 127.0.0.1:1080 ──▶ HTTP proxy.internal:8080 ──▶ PostgreSQL db.internal:5432
                 opens proxy.internal:8080       CONNECT db.internal:5432
```

The application reaches the first hop. Each proxy gets the next hostname, so the database name can resolve inside the remote network. The last proxy must allow the target port. After setup the connection carries the original application bytes.

```go
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
if err != nil {
    return err
}
defer conn.Close()
```

The [two-hop example](example_test.go) checks that `conn.RemoteAddr()` still reports the target hostname and port. Run `go test -v -run '^ExampleChain_remoteAddr$' .` in the repository root. It uses two loopback proxies and a simulated database endpoint, so you can run it without PostgreSQL.

Reuse a dialer across goroutines and keep its configuration immutable. The context covers dialing and all handshakes. Canceling it after a successful dial leaves the stream open. A handshake error identifies the failing hop and wraps the cause for `errors.Is` or `errors.As`.

## How do I connect PostgreSQL through a proxy with pgx?

Keep the database TCP hostname in the DSN. This [pgxpool](https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool) example uses the two-hop dialer `d` from above. For a single pgx connection, set `cfg.DialFunc` and the optional `cfg.LookupFunc` directly.

```go
func openPool(ctx context.Context, dsn string, d netproxy.Dialer) (*pgxpool.Pool, error) {
    cfg, err := pgxpool.ParseConfig(dsn)
    if err != nil {
        return nil, err
    }
    cfg.ConnConfig.DialFunc = d.DialContext
    // Keep this override only when the proxy should resolve the hostname.
    cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
        return []string{host}, nil
    }
    return pgxpool.NewWithConfig(ctx, cfg)
}
```

Call `pool.Ping(ctx)` to check connectivity and `pool.Close()` when finished. Keep the database's TLS settings in the DSN.

**Query cancellation needs a second connection.** pgx's explicit `CancelRequest` dials the original connection's `RemoteAddr()`. A non-empty chain reports the requested target, including its hostname. If DNS or a load balancer can choose a different backend on each dial, arrange for cancellation to reach the same database instance. The [integration test](integration/pgx/pgx_test.go) checks PostgreSQL's `57014` response separately from a client timeout.

See the [complete pgx and pgxpool examples](https://shubolab.github.io/netproxy/en/pgx/) and [how to verify a cancellation through two proxies](https://shubolab.github.io/posts/pgx-proxy-cancel/en/).

## How do I bridge HTTP and SOCKS5?

Choose the local protocol independently from the upstream dialer. This function gives a SOCKS5-only application access to an HTTPS proxy.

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

For the reverse direction, use [`HTTPHandler` with a SOCKS5 upstream](example_test.go). It accepts absolute-form HTTP requests and HTTP/1.1 CONNECT. Set `ReadHeaderTimeout` on your HTTP server. To stop hijacked CONNECT tunnels, cancel the server's `BaseContext` as well as calling `Shutdown`. Canceling the context of `Forward` or `ServeSOCKS5` closes its listener and active streams.

### Authentication and listener access

- **Upstream credentials** go in the `User` field of an `HTTP` or `SOCKS5` hop, using `url.UserPassword(user, password)`.
- **Incoming credentials** are optional. Use `netproxy.Server{Dialer: d, Authenticate: verify}` with a concurrency-safe `func(username, password string) bool`. Call its `HTTPHandler()` or `ServeSOCKS5(ctx, ln)` method. [See the authentication tests](server_test.go).
- **Access control** matters even for local use. The convenience functions allow unauthenticated connections. Bind to loopback and restrict targets with a [`DialFunc`](examples/chain/main.go). HTTP Basic and SOCKS5 password authentication need a protected transport to keep credentials private.

## How do I use an SSH jump host?

Install `go get github.com/shubolab/netproxy/sshproxy@v0.1.1` for SSH support. The [SSH example](sshproxy/example_test.go) loads a client key and checks the server against OpenSSH `known_hosts`. Given a configured `*ssh.ClientConfig`, use the adapter as a hop.

```go
d := netproxy.Chain(sshproxy.SSH{
    Addr:   "jump.example.org:22",
    Config: sshConfig,
})
```

Each dial opens a dedicated SSH transport and a `direct-tcpip` channel. Closing the returned connection closes both. For an existing `*ssh.Client`, `ChainFrom(client)` returns that dialer unchanged. Keep it open while using its channels.

**SSH channels do not support read/write deadlines.** If an application relies on socket deadlines, use [`Forward`](example_test.go) to provide a loopback TCP port. Preserve the target hostname for database TLS verification. SSH protects traffic to the jump host. Enable application TLS for protection through to the destination.

## Troubleshooting

| Symptom | First thing to check |
| --- | --- |
| `lookup db.internal: no such host` before dialing | The database driver may resolve the hostname locally. Check the pgx `LookupFunc` above. |
| `CONNECT: HTTP status 407` | Configure `HTTP.User` for that hop. Database credentials authenticate to a different service. |
| `CONNECT: HTTP status 403` | Check whether the HTTP proxy permits CONNECT to that destination and port. |
| `ssh: tcpChan: deadline not supported` | Use a loopback TCP forward when the driver needs socket deadlines. |

## Scope and verification

This release supports TCP with numeric ports, IPv4, IPv6 and DNS names. It does not implement SOCKS BIND, UDP ASSOCIATE, transparent interception or HTTP/2 CONNECT. The API is pre-v1.

[CI results](https://github.com/shubolab/netproxy/actions/workflows/test.yml) cover Linux, macOS and Windows, plus Linux race detection, SOCKS5 fuzzing, `govulncheck` and PostgreSQL 17. The [test guide](CONTRIBUTING.md) explains how to reproduce the checks.

```sh
go test -race ./...
go vet ./...
```

[MIT license](LICENSE) · [Report a bug](https://github.com/shubolab/netproxy/issues/new)
