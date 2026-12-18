# How do I connect to a database through an SSH jump host in Go?

An SSH jump host can open a TCP connection to a service on its network using a `direct-tcpip` channel. Use the `sshproxy.SSH` hop to give each tunnel its own SSH transport or reuse a client that your application already manages.

## Verify the host and open a tunnel

Install the adapter in your Go module with `go get github.com/shubolab/netproxy/sshproxy@v0.1.0`. The SSH server must allow TCP forwarding to the destination.

This helper takes an SSH signer and a path to an OpenSSH `known_hosts` file. The signer proves the client's identity. The host key callback checks the server against an entry you trust. The [full key-loading example](https://github.com/shubolab/netproxy/blob/v0.1.0/sshproxy/example_test.go) shows how to obtain the signer.

```go
package route

import (
	"context"
	"net"
	"time"

	"github.com/shubolab/netproxy"
	"github.com/shubolab/netproxy/sshproxy"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func DialViaSSH(ctx context.Context, jump, user, hostsFile, target string,
	key ssh.Signer) (net.Conn, error) {
	verify, err := knownhosts.New(hostsFile)
	if err != nil {
		return nil, err
	}
	d := netproxy.Chain(sshproxy.SSH{
		Addr: jump,
		Config: &ssh.ClientConfig{
			User:            user,
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(key)},
			HostKeyCallback: verify,
		},
	})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return d.DialContext(ctx, "tcp", target)
}

func ForwardPG(ctx context.Context, ln net.Listener, jump, user, hostsFile string,
	key ssh.Signer) error {
	dialer := netproxy.DialFunc(func(ctx context.Context, network, target string) (net.Conn, error) {
		return DialViaSSH(ctx, jump, user, hostsFile, target, key)
	})
	return netproxy.Forward(ctx, ln, "db.internal:5432", dialer)
}
```

For example, pass `jump.example.org:22` as `jump` and `db.internal:5432` as `target`. Supply the real path to `known_hosts`. The jump host resolves the database name. A successful dial returns a connection that the caller must close. The ten-second setup budget starts after loading the host key file and includes the SSH handshake and channel request.

## How can pgx keep TCP deadlines and verify the database certificate?

1. Bind a loopback listener with `net.Listen("tcp", "127.0.0.1:15432")` and handle any bind error. Run `ForwardPG` in its own goroutine with a long-lived, cancelable context. Collect the returned error. Each accepted socket opens a fresh SSH connection to the jump host, which dials `db.internal:5432`.
2. For [pgxpool](pgx.md), parse `postgres://app@db.internal:15432/app?sslmode=verify-full`. Keep the default TCP dialer. On this dedicated pool set `cfg.ConnConfig.LookupFunc` to return `[]string{"127.0.0.1"}, nil` for `db.internal`. This sends the socket to the local port while preserving the database name for TLS. Use a trusted database CA.
3. Create the pool and call `Ping` with a timeout. The driver now sees a local TCP socket with deadline support. Close the pool before canceling the forwarder. Only trusted local users should have access to the listening port.

## Decide who owns the SSH connection

- **One connection per dial.** With `netproxy.Chain(sshproxy.SSH{...})`, closing the returned stream releases both its channel and the SSH transport. To reach the jump host through SOCKS5, put the SOCKS5 hop [before the SSH hop](chain.md).
- **A shared SSH client.** If you have an authenticated `*ssh.Client`, call `client.DialContext` directly. `netproxy.ChainFrom(client)` returns that same client. To reach an HTTP proxy from the jump host, use `netproxy.ChainFrom(client, netproxy.HTTP{Addr: "proxy.internal:8080"})`. Your application owns the client and handles reconnection.

## Account for deadlines and encryption

A setup context can interrupt channel creation. After setup, [SSH channels lack socket deadlines](https://github.com/golang/crypto/blob/v0.62.0/ssh/tcpip.go). When a database driver relies on read or write deadlines, give it a [loopback TCP forward](forward.md) and preserve the database hostname in its TLS configuration. SSH encrypts the path to the jump host. Configure application TLS to protect traffic all the way to the destination.

If verification fails, confirm the host key through a trusted channel before changing `known_hosts`. A rejected forwarding request can also mean that the SSH server restricts the destination. The [SSH tests](https://github.com/shubolab/netproxy/blob/v0.1.0/sshproxy/ssh_test.go) exercise both failure modes.
