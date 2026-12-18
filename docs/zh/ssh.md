# Go 如何通过 SSH 跳板机连接数据库？

SSH 跳板机可以通过 `direct-tcpip` 通道连接它所在网络的 TCP 服务。使用 `sshproxy.SSH` 时，每条隧道独占一条 SSH 连接。应用也可以复用自己已经管理的 SSH 客户端。

## 验证主机密钥并建立隧道

在 Go 模块中执行 `go get github.com/shubolab/netproxy/sshproxy@v0.1.0` 安装适配器。SSH 服务端需要允许将 TCP 连接转发到目标主机和端口。

函数接收一个 SSH 签名器和 OpenSSH 的 `known_hosts` 文件路径。签名器用来证明客户端身份，主机密钥回调用来确认服务端是否可信。[完整的密钥加载示例](https://github.com/shubolab/netproxy/blob/v0.1.0/sshproxy/example_test.go)展示了如何创建签名器。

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

例如，`jump` 可以填 `jump.example.org:22`，`target` 可以填 `db.internal:5432`。`hostsFile` 需要传入 `known_hosts` 的实际路径。数据库域名由跳板机解析。拨号成功后，调用方负责关闭返回的连接。10 秒的建连时限从读取主机密钥文件之后开始，包括 SSH 握手和申请转发通道的时间。

## pgx 如何保留 TCP 截止时间并校验数据库证书？

1. 用 `net.Listen("tcp", "127.0.0.1:15432")` 监听回环地址并检查绑定错误。在独立的 goroutine 中运行 `ForwardPG`，使用可取消的长生命周期 context，并接收返回的错误。每个本地连接会建立一条新的 SSH 连接，再由跳板机访问 `db.internal:5432`。
2. [pgxpool](pgx.md) 使用连接串 `postgres://app@db.internal:15432/app?sslmode=verify-full`。保留默认 TCP 拨号器，只在这个专用连接池的 `cfg.ConnConfig.LookupFunc` 中为 `db.internal` 返回 `[]string{"127.0.0.1"}, nil`。这样实际连接的是本地端口，TLS 仍然校验数据库主机名。请准备数据库的受信任 CA。
3. 创建连接池，给 `Ping` 设置超时。此时驱动拿到能设置截止时间的本地 TCP 套接字。退出时先关闭连接池，再取消端口转发。确保只有可信的本机用户能访问监听端口。

## 确定由谁管理 SSH 连接

- **每次拨号独立建连。** 使用 `netproxy.Chain(sshproxy.SSH{...})` 时，关闭返回的连接会同时释放通道和底层 SSH 连接。如果要先经过 SOCKS5 才能访问跳板机，把 SOCKS5 [放在 SSH 这一跳之前](chain.md)。
- **复用已有 SSH 客户端。** 已有通过认证的 `*ssh.Client` 时，可以直接调用 `client.DialContext`。`netproxy.ChainFrom(client)` 会原样返回这个客户端。如果还要从跳板机连接一个 HTTP 代理，可使用 `netproxy.ChainFrom(client, netproxy.HTTP{Addr: "proxy.internal:8080"})`。客户端的关闭和断线重连由应用负责。

## 处理超时和加密范围

建连阶段可以通过 context 中止通道创建。建连成功后，[SSH 通道不支持套接字截止时间](https://github.com/golang/crypto/blob/v0.62.0/ssh/tcpip.go)。如果数据库驱动依赖读写截止时间，可以提供[本地 TCP 端口转发](forward.md)，同时在 TLS 配置中保留原始数据库主机名。SSH 加密覆盖到跳板机这一段。需要一直加密到目标服务时，请同时配置应用层 TLS。

主机密钥校验失败时，先通过可信渠道核对密钥，再决定是否更新 `known_hosts`。如果转发请求被拒绝，还应确认 SSH 服务端是否限制了目标地址。[SSH 测试](https://github.com/shubolab/netproxy/blob/v0.1.0/sshproxy/ssh_test.go)覆盖了这两种情况。
