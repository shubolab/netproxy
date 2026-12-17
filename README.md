# netproxy

[![Go](https://github.com/shubolab/netproxy/actions/workflows/test.yml/badge.svg)](https://github.com/shubolab/netproxy/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/shubolab/netproxy.svg)](https://pkg.go.dev/github.com/shubolab/netproxy)
[中文指南](README.zh-CN.md)

Compose TCP tunnels in Go using `net.Conn` and `DialContext`. Use the same
dialer in an application, behind a local proxy, or in a port forward.

```sh
go get github.com/shubolab/netproxy
```

Requires Go 1.26+. The root package uses only the standard library.
The optional `sshproxy` package uses `golang.org/x/crypto/ssh`.

## Dial through two proxies

```go
package main

import (
    "context"
    "log"
    "time"

    "github.com/shubolab/netproxy"
)

func main() {
    d := netproxy.Chain(
        netproxy.SOCKS5{Addr: "127.0.0.1:1080"},
        netproxy.HTTP{Addr: "proxy.internal:8080"},
    )
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()

    conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
    if err != nil {
        log.Fatal(err)
    }
    defer conn.Close()
}
```

The application connects to SOCKS5 first. SOCKS5 opens a connection to
`proxy.internal:8080`, then HTTP CONNECT requests `db.internal:5432`.
The HTTP proxy must permit that destination. The database still speaks PostgreSQL.

- `Chain()` dials directly. `ChainFrom(first, hops...)` starts from any
  `Dialer`, including an existing `*ssh.Client`.
- A non-empty chain accepts `"tcp"` and `host:port` with numeric ports.
  Proxies receive hostnames as supplied. The first dialer resolves the first hop.
- The context bounds connection setup, including proxy handshakes. Canceling
  it after a successful dial leaves the connection open. Always close the result.
- Reuse the dialer across goroutines. Keep hop configurations immutable.

## Connect a local listener

Choose the incoming protocol independently of the outbound chain `d`.

| Incoming connection | API | Example use |
| --- | --- | --- |
| TCP on a fixed local port | `netproxy.Forward(ctx, ln, "db.internal:5432", d)` | A database GUI without proxy settings |
| SOCKS5 CONNECT | `netproxy.ServeSOCKS5(ctx, ln, d)` | A SOCKS client with an HTTP upstream |
| HTTP requests and HTTP/1.1 CONNECT | `netproxy.HTTPHandler(d)` | An HTTP client with a SOCKS upstream |

**Listeners have no built-in authentication or destination restrictions.**
Bind to a trusted interface such as loopback. Anyone who can reach the
listener can use its upstream access. For example, to accept SOCKS5 locally
and forward through an HTTPS proxy:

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

Canceling `ctx` stops `ServeSOCKS5` and `Forward` and closes active
connections. The SOCKS5 server allows 30 seconds for setup. For HTTP,
use an `http.Server` with a read header timeout. CONNECT hijacks the
connection, so `http.Server.Shutdown` alone does not close active tunnels.

## Authentication and SSH

Set `User: url.UserPassword(user, password)` on an HTTP or SOCKS5 hop.
HTTP uses Basic authentication. A non-nil `TLSConfig` enables TLS to the
HTTP proxy. Use a protected transport for credentials. Plain HTTP and
SOCKS5 username/password authentication do not encrypt them.

```go
// signer and verifyHostKey are supplied by the application.
// For OpenSSH known_hosts files use knownhosts.New.
d := netproxy.Chain(sshproxy.SSH{
    Addr: "jump.example.org:22",
    Config: &ssh.ClientConfig{
        User:            "developer",
        Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
        HostKeyCallback: verifyHostKey,
    },
})
```

Each SSH hop opens a dedicated transport per dial. Closing the returned
connection releases it. To reuse a caller-owned SSH client, pass it to
`ChainFrom` instead. SSH forwarding must be enabled on the server.

## PostgreSQL with pgx v5

```go
// cfg comes from pgxpool.ParseConfig.
cfg.ConnConfig.DialFunc = d.DialContext

// Only when DNS should run at the proxy, preserve the hostname for DialFunc.
cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
    return []string{host}, nil
}
```

**SSH channels lack read/write deadlines.** pgx uses deadlines for its
default query cancellation. For SSH routes that need those semantics, run
`Forward` on loopback and connect pgx to that local TCP socket. Keep the
original database hostname for TLS certificate verification. SSH protects
the path to the jump host, so configure database TLS separately.

## Scope

TCP streams only. No SOCKS BIND, UDP ASSOCIATE, or transparent interception.
The API is experimental. Tests use loopback listeners and ephemeral keys.

```sh
go test -race ./...
go vet ./...
```

[MIT](LICENSE)
