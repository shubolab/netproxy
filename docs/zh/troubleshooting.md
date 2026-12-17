# 代理链故障排查

先定位最早失败的步骤。连上首台代理、代理握手成功、应用 TLS 校验通过、数据库返回查询结果，分别说明不同阶段的状态。

## 哪一跳出了问题

以 `Chain(SOCKS5, HTTP)` 为例，`dial hop 1` 表示连首台代理就失败了。握手时的 `hop 1` 错误可能是 SOCKS5 服务无法连接 HTTP 代理。`hop 2` 的 CONNECT 错误则来自 HTTP 这一段。可以用 `errors.Is` 和 `errors.As` 检查包装的底层错误。

先核对地址。填写 `127.0.0.1:1080` 或 `[::1]:1080` 这样的主机地址和数字端口，不带 URL 协议头或账号密码。非空代理链只接受 `tcp` 网络类型。

## HTTP 407、403 或 TLS 错误

- **407** 表示代理需要认证。用 `url.UserPassword` 设置出错那一跳的 `HTTP.User`。目标服务的认证仍由应用处理。
- **403** 可能是代理策略不允许 CONNECT 到该目标。请与代理管理员确认目标主机和端口。
- **证书不受信任或主机名不匹配** 可能发生在 HTTPS 代理或目标连接上。分别检查两端的信任链和主机名。使用私有 CA 时请配置相应的根证书，保留证书验证。

如果要限制谁可以使用本地入口，设置 [`Server.Authenticate`](authentication.md)。给上游代理设置凭据只会影响出站连接。

## 内网域名无法解析

首个拨号器需要能访问第一跳。之后每台代理收到下一跳的目标地址。如果驱动先在本地解析目标，可能还没进入代理链就失败。参考 [pgx 的 LookupFunc 示例](pgx.md)，同时保留原主机名供 TLS 校验。

## 客户端超时后查询还在运行

客户端截止时间可以中断读取，但不能证明服务端已经取消查询。需要显式取消时，PostgreSQL 的第二条连接必须到达执行查询的数据库实例。[查看实验和 SQLSTATE 断言](https://shubolab.github.io/posts/pgx-proxy-cancel/)。

如果遇到 `ssh: tcpChan: deadline not supported`，请看 [SSH 指南](ssh.md)。使用[本地端口转发](forward.md)，应用就能拿到支持读写截止时间的 TCP 套接字。

## HTTP 服务关闭了，隧道还在

HTTP/1.1 CONNECT 会接管连接。启动前为 `http.Server.BaseContext` 提供一个可取消的上下文，在关闭时取消它来中断隧道转发，同时调用 `Shutdown` 处理普通 HTTP 流量。`Forward` 和 `ServeSOCKS5` 会在父 context 取消时停止监听。

## 提交可复现的问题

在 [GitHub Issue](https://github.com/shubolab/netproxy/issues/new) 中附上 `go version` 的输出、库版本、代理顺序和最小示例。内网域名请替换为占位值，移除 DSN、令牌、代理凭据与私钥。
