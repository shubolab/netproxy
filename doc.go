// Package netproxy builds TCP proxy chains over SOCKS5, HTTP CONNECT and
// HTTPS with a DialContext method for pgx, net/http and other Go clients.
// The sshproxy subpackage adds SSH direct-tcpip forwarding.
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
// Set [net/http.Transport.DialContext] to d.DialContext for HTTP requests.
// To reuse an existing dialer or SSH client for the first leg, use [ChainFrom].
// Always close successful connections.
//
// # PostgreSQL with pgx
//
// Set DialFunc on a pgx connection config, or ConnConfig.DialFunc on a
// pgxpool config, to d.DialContext. If only the proxy can resolve the
// database hostname, use LookupFunc to pass the name through unchanged.
// See the [pgx and pgxpool guide] for both configurations.
//
// A non-empty chain reports the requested destination as RemoteAddr.
// This lets pgx dial the database again for CancelRequest. If the hostname
// resolves to multiple servers, route both dials to the same instance.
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
//
// [pgx and pgxpool guide]: https://shubolab.github.io/netproxy/en/pgx/
package netproxy
