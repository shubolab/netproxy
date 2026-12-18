# Go 怎么实现 curl --preproxy 的双跳代理？

要先经过 SOCKS5 再使用 HTTP 代理，在 `netproxy.Chain` 中依次放入 `netproxy.SOCKS5` 和 `netproxy.HTTP`。这条路径对应 `curl --preproxy socks5h://… --proxy http://… --proxytunnel`。目标是明文 HTTP 时，最后一个参数尤其重要。

## curl 的参数怎样对应到 Go 代码？

把地址换成自己可用的代理和服务。下面的健康检查经过两台代理，忽略本机 curl 配置，并在这次请求中覆盖 NO_PROXY。

```sh
curl -q --fail --silent --show-error --max-time 5 --noproxy '' \
  --preproxy socks5h://127.0.0.1:1080 \
  --proxy http://proxy.internal:3128 \
  --proxytunnel http://app.internal:8080/health
```

| [curl 选项](https://curl.se/docs/manpage.html#--preproxy) | 由谁解析下一跳的域名？ |
| --- | --- |
| `--preproxy socks5h://127.0.0.1:1080` | SOCKS5 代理解析 `proxy.internal`。换成 `socks5://` 时，curl 会在本机解析这个名字。 |
| `--proxy http://proxy.internal:3128` | 第二跳接收 HTTP 代理请求。 |
| [`--proxytunnel`](https://curl.se/docs/manpage.html#--proxytunnel) | HTTP 代理处理 `CONNECT app.internal:8080` 并解析目标域名。 |

安装 `github.com/shubolab/netproxy@v0.1.1` 后，用 `TunnelClient("127.0.0.1:1080", "proxy.internal:3128")` 创建可复用的客户端。然后调用 `client.Get("http://app.internal:8080/health")`，检查错误、状态码和响应内容，最后关闭响应体。

```go
package route

import (
	"net/http"
	"time"

	"github.com/shubolab/netproxy"
)

func TunnelClient(socksAddr, httpAddr string) *http.Client {
	d := netproxy.Chain(
		netproxy.SOCKS5{Addr: socksAddr},
		netproxy.HTTP{Addr: httpAddr},
	)
	return &http.Client{
		Transport: &http.Transport{DialContext: d.DialContext},
		Timeout:   5 * time.Second,
	}
}
```

## 为什么代理收到的是 GET？

目标使用明文 HTTP 时，curl 可以向 HTTP 代理发送带完整 URL 的 GET。上面的 Go 代理链总会建立 CONNECT 隧道，所以对照时要加 `--proxytunnel`。如果希望保留完整 URL 的转发方式，可以将 HTTP 代理交给 `http.Transport.Proxy`，让 `DialContext` 只包含 SOCKS5 一跳，详见 [HTTP 客户端配置](http-client.md)。

## 怎么在同一条本地路径上对比两个客户端？

安装 curl 后，在检出 v0.1.1 的仓库根目录执行下方命令。无须外部代理或数据库。

```sh
go test -count=1 -v -run '^TestCurlPreproxy$' ./examples/chain
```

[对照测试](https://github.com/shubolab/netproxy/blob/v0.1.1/examples/chain/preproxy_test.go)让每一跳只认识一个目标，分别用 curl 和 Go 访问 `app.invalid`，要求两次都读到 `ok`。请检查这个测试本身是否显示 PASS。找不到 curl 时会显示 SKIP。其他应用协议可以直接复用 [TCP 拨号器](chain.md)。
