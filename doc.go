// Package netproxy builds TCP proxy chains from SOCKS5, HTTP CONNECT and
// HTTPS proxies. The sshproxy subpackage adds SSH direct-tcpip forwarding.
//
// # Dialing
//
// [Chain] lists hops in the order a connection visits them. For example,
// this dialer uses SOCKS5 to reach an HTTP proxy. That proxy opens the
// final connection to the database.
//
//	d := netproxy.Chain(
//	    netproxy.SOCKS5{Addr: "127.0.0.1:1080"},
//	    netproxy.HTTP{Addr: "proxy.internal:8080"},
//	)
//	conn, err := d.DialContext(ctx, "tcp", "db.internal:5432")
//
// Pass the method d.DialContext to [net/http.Transport.DialContext] or a
// database driver such as pgx. To reuse an existing dialer or SSH client
// for the first leg, use [ChainFrom]. Always close successful connections.
//
// # Serving
//
// [Forward] sends a local TCP port to one fixed destination. [ServeSOCKS5]
// and [HTTPHandler] let clients choose the destination. All three accept the
// same [Dialer], so the incoming protocol is independent of the route.
//
// Use loopback listeners for local development. The convenience servers
// allow any client that can reach them to dial through the supplied dialer.
// Use [Server] to require client credentials.
// Use [DialFunc] to enforce application-specific destination policies.
package netproxy
