# Troubleshoot a proxy chain

Find the earliest failed step. A TCP connection to the first proxy, a successful proxy handshake, a verified application TLS session and a completed database query each establish different facts.

## Which hop failed?

For `Chain(SOCKS5, HTTP)`, a `dial hop 1` error means the initial connection failed. An error labeled `hop 1` during negotiation may mean the SOCKS5 server cannot reach the HTTP proxy. A `hop 2` CONNECT failure comes from the HTTP leg. Use `errors.Is` and `errors.As` to inspect the wrapped cause.

Check the endpoint format first. Use `127.0.0.1:1080` or `[::1]:1080`. Specify a numeric port and leave out URL schemes and embedded credentials. Non-empty chains accept the network `tcp`.

## HTTP 407, 403 or TLS errors

- **407** indicates the proxy requires credentials. Set `HTTP.User` with `url.UserPassword` on the failing hop. Origin authorization belongs to the application.
- **403** can mean the proxy policy denies CONNECT to the requested destination. Check the host and port with the proxy operator.
- **Unknown authority or certificate name mismatch** can occur on the HTTPS proxy or the target connection. Check both trust stores and server names. For a private CA configure the appropriate certificate roots and retain verification.

For [incoming authentication](authentication.md), configure `Server.Authenticate`. Adding credentials to an outbound hop only affects that hop.

## A private hostname fails to resolve

The first dialer must reach the first hop. Each subsequent proxy receives the next address as supplied. Drivers that look up the destination before dialing can fail before the chain runs. Check the [pgx LookupFunc example](pgx.md) and keep the original hostname for TLS verification.

## A timeout leaves a query running

A client deadline can stop a read without confirming server cancellation. Use PostgreSQL's explicit cancellation mechanism when appropriate. The second connection must reach the database instance running the query. See the [experiment and SQLSTATE checks](https://shubolab.github.io/posts/pgx-proxy-cancel/en/).

For `ssh: tcpChan: deadline not supported`, see the [SSH guide](ssh.md). A [loopback forward](forward.md) supplies the local application with a TCP socket that supports deadlines.

## Tunnels survive HTTP server shutdown

HTTP/1.1 CONNECT takes ownership of the connection. Set a cancelable `http.Server.BaseContext` before serving and cancel it when shutting down to interrupt active relays. Also call `Shutdown` to drain ordinary HTTP traffic. A `Forward` or `ServeSOCKS5` listener stops when its parent context is canceled.

## Report a reproducible bug

Include the output of `go version`, the module version, the order of the hops and a minimal example in a [GitHub issue](https://github.com/shubolab/netproxy/issues/new). Replace private hosts with placeholders. Remove DSNs, tokens, proxy credentials and private keys.
