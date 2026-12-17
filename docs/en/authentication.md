# Authenticate HTTP and SOCKS5 proxy connections in Go

Set `Server.Authenticate` to check clients connecting to your listener. Set `HTTP.User` or `SOCKS5.User` to log in to a specific upstream hop. A bridge can use different credentials on each side.

## Try Basic authentication over TLS

Save the example as `main.go` in a Go module. Run `go get github.com/shubolab/netproxy@v0.1.0` and `go run .`. The proxy accepts only one loopback destination. Each run generates a fresh password and trusts the test server's certificate in a dedicated pool.

```go
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"time"

	"github.com/shubolab/netproxy"
)

func main() {
	origin := httptest.NewServer(http.NotFoundHandler())
	defer origin.Close()
	target := origin.Listener.Addr().String()
	secret := rand.Text()
	s := netproxy.Server{
		Authenticate: func(user, password string) bool {
			return user == "demo" &&
				subtle.ConstantTimeCompare([]byte(password), []byte(secret)) == 1
		},
		Dialer: netproxy.DialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != target {
				return nil, errors.New("unexpected target")
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}),
	}
	proxy := httptest.NewTLSServer(s.HTTPHandler())
	defer proxy.Close()

	roots := x509.NewCertPool()
	roots.AddCert(proxy.Certificate())
	d := netproxy.Chain(netproxy.HTTP{
		Addr:      proxy.Listener.Addr().String(),
		TLSConfig: &tls.Config{RootCAs: roots},
		User:      url.UserPassword("demo", secret),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	fmt.Println("authenticated tunnel open")
}
```

The program prints `authenticated tunnel open`. Change the client field to `User: url.UserPassword("demo", "wrong")` and rerun it. The proxy should return `407` before the dialer opens any connection to the destination. For a proxy with a publicly trusted certificate, use `TLSConfig: &tls.Config{}` to select the system trust roots.

## Choose the credential boundary

- **HTTP.** The client sends Basic credentials in `Proxy-Authorization` on the first CONNECT. The origin's `Authorization` header is separate. The [forward proxy tests](https://github.com/shubolab/netproxy/blob/v0.1.0/server_test.go) check that proxy credentials stay out of origin requests.
- **SOCKS5.** Call `s.ServeSOCKS5(ctx, ln)` to reuse the verifier. Set `User: url.UserPassword(user, password)` on the client hop. Each field must contain 1 to 255 bytes. The client requires password authentication when `User` is set.
- **Both.** The callback must be safe for concurrent calls. A nil callback permits unauthenticated clients. Check allowed destinations in the dialer independently of the password.

[HTTP Basic](https://www.rfc-editor.org/rfc/rfc7617#section-4) and [SOCKS5 password authentication](https://www.rfc-editor.org/rfc/rfc1929#section-3) expose credentials on unprotected transports. Use TLS to the HTTP proxy. Keep SOCKS5 on a trusted loopback interface or carry it over a [protected SSH connection](ssh.md). TLS to the target starts too late to protect the proxy login.
