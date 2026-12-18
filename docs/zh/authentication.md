# 在 Go 中配置 HTTP 与 SOCKS5 代理认证

用 `Server.Authenticate` 校验连接到本地入口的客户端，用 `HTTP.User` 或 `SOCKS5.User` 登录指定的上游代理。做协议转换时，两端可以使用不同的凭据。

## 在 TLS 上试用 Basic 认证

在 Go 模块中把示例保存为 `main.go`，执行 `go get github.com/shubolab/netproxy@v0.1.1` 和 `go run .`。代理只允许访问一个回环地址上的服务。每次运行都会生成新密码，并用独立的证书池信任测试服务器的证书。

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

程序输出 `authenticated tunnel open`。把客户端凭据改为 `User: url.UserPassword("demo", "wrong")` 并重新运行，代理应在拨号器连接目标之前返回 `407`。若代理证书受系统信任，可使用 `TLSConfig: &tls.Config{}` 让 Go 通过系统根证书校验代理。

## 区分凭据的使用位置

- **HTTP。** 客户端在首次 CONNECT 时通过 `Proxy-Authorization` 发送 Basic 凭据。目标服务使用独立的 `Authorization` 请求头。[正向代理测试](https://github.com/shubolab/netproxy/blob/v0.1.1/server_test.go)验证了转发到目标服务的请求不会携带代理凭据。
- **SOCKS5。** 调用 `s.ServeSOCKS5(ctx, ln)` 可复用同一个校验函数。客户端在对应代理上设置 `User: url.UserPassword(user, password)`。用户名和密码各占 1 至 255 字节。配置 `User` 后，客户端会要求使用密码认证。
- **两种协议共用的规则。** 校验函数必须支持并发调用。回调为 nil 时允许未认证客户端连接。即使密码正确，仍应在拨号器中单独检查目标地址是否获准访问。

[HTTP Basic](https://www.rfc-editor.org/rfc/rfc7617#section-4) 和 [SOCKS5 密码认证](https://www.rfc-editor.org/rfc/rfc1929#section-3)在未加密的链路上会暴露凭据。请通过 TLS 连接 HTTP 代理。SOCKS5 可以只在可信的回环接口上使用，或通过 [SSH 连接](ssh.md)传输。通往目标服务的 TLS 握手发生在代理认证之后，无法保护此前发送的登录凭据。
