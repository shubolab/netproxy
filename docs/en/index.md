# Get started with netproxy

Use netproxy to connect a Go application to a TCP service through one or more proxies. You can also put a local listener in front of a program whose networking code you cannot change.

## Run a two-hop demo

Use a current patch release of Go 1.26 or newer. This command runs without a checkout, proxy account or database.

```sh
go run github.com/shubolab/netproxy/examples/chain@v0.1.0
```

The [demo source](https://github.com/shubolab/netproxy/blob/v0.1.0/examples/chain/main.go) opens temporary ports on loopback, routes an HTTP request through SOCKS5 and HTTP CONNECT, then closes the listeners. The expected output is:

```text
SOCKS5 -> HTTP CONNECT -> 200 OK: hello from the origin
```

## Add it to a Go module

Run this inside a directory with a `go.mod` file. For a new project, run `go mod init example.org/proxy-demo` first.

```sh
go get github.com/shubolab/netproxy@v0.1.0
```

Save the following as `main.go`. This time the program expects a real SOCKS5 proxy and a TCP destination, both in `host:port` form.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/shubolab/netproxy"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: proxy-demo proxy:port target:port")
	}
	d := netproxy.Chain(netproxy.SOCKS5{Addr: os.Args[1]})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	fmt.Println("connected to", conn.RemoteAddr())
}
```

For a local SOCKS5 server on port 1080 that can reach your database, replace the example addresses and run:

```sh
go run . 127.0.0.1:1080 db.internal:5432
```

A successful dial proves the proxy opened the requested stream. Database authentication, TLS and query execution are separate checks.

## Choose an integration

| What controls the connection? | Use |
| --- | --- |
| Your application opens a TCP socket | [Use HTTP CONNECT](tcp-over-http.md) or [chain proxies](chain.md) |
| A curl command uses two proxies | [Translate --preproxy to Go](curl-preproxy.md) |
| An HTTP client makes requests | [Configure net/http](http-client.md) |
| A database pool opens connections | [PostgreSQL with pgx](pgx.md), [Redis or MySQL](databases.md), [SSH jump host](ssh.md) |
| A desktop tool accepts only host and port | [Forward a local port](forward.md) |
| A client requires a different proxy protocol | [HTTP to SOCKS5](http-to-socks5.md) or [SOCKS5 to HTTP](socks5-to-http.md) |

## Connection ownership

Build the dialer once and keep its configuration immutable. Each successful dial gives the caller a separate connection. A setup context can expire after the dial without closing the stream.

The root package depends only on the Go standard library and its own code. The [SSH adapter](ssh.md) uses `golang.org/x/crypto/ssh`. Version 0.1.0 supports TCP streams. It does not implement UDP ASSOCIATE, SOCKS BIND or HTTP/2 CONNECT.
