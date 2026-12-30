# 部署

本页介绍如何为团队部署服务器，涵盖 TLS、网络、服务管理器、副本和进程监控。请先完成[安装](/zh-Hans/guide/gateway/installation)中的步骤。

## 要求

- 一个供网关独占使用的 PostgreSQL 数据库。如果数据库位于另一台主机上，请使用启用证书验证的 TLS：在 `DATABASE_URL` 中添加 `sslmode=verify-full`。
- 一个负责终止 TLS 连接的反向代理或负载均衡器。网关本身仅提供 HTTP 服务。
- 一个用于存储 `MASTER_KEY`、数据库密码和集成令牌的密钥管理器。

## 在网关前配置 TLS {#tls}

网关默认监听 `127.0.0.1:8080`，因此同一台主机上的代理可以访问网关。如果代理位于另一台主机上，请设置 `ADDR`，例如设为 `:8080`，并在防火墙中仅允许该代理访问。

仅对外开放以下路径：

| 路径                                    | 使用者                                                                                  |
| --------------------------------------- | --------------------------------------------------------------------------------------- |
| `/v1/`、`/v1beta/`、`/api/v1/`          | 应用程序                                                                                |
| `/`、`/console/`                        | 控制台用户                                                                              |
| `/delino.gateway.v1.ManagementService/` | 控制台、CLI 和服务账号                                                                  |
| `/status`                               | 如果您[公开状态信息](/zh-Hans/guide/gateway/monitoring#public-status)，则任何人均可访问 |
| `/llms.txt`                             | AI 智能体。固定的公开文本，不包含有关您的安装实例的数据                                 |

请勿对外开放 `/metrics`、`/livez` 和 `/readyz`。这些路径无需身份验证即可访问。

以下是 Caddy 的配置示例。它会获取证书，且不会对外开放上述私有路径：

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

请按照以下规则配置代理：

- 不要缓冲响应。流式数据必须立即传送到客户端。如果使用 Realtime，请允许 WebSocket 连接。
- 将代理的超时时间设为长于[网关的超时时间](/zh-Hans/guide/gateway/inference-api#limits)。
- 如果应用程序会发送文件或图片，请允许最大为 64 MiB 的请求体。
- 不要将请求体、响应体、查询字符串或 `Authorization`、`X-Api-Key` 和 `X-Goog-Api-Key` 请求头写入日志。
- 如果需要限制客户端的来源网络，请在代理中配置。推理请求的 IP 规则使用[代理地址](/zh-Hans/guide/gateway/policies#access)。

在高于 0.7.4 的版本中，对于密码登录、接受邀请和密码恢复，网关分别按邮箱地址或票据以及客户端 IP 统计尝试次数。默认情况下，网关不按 IP 统计来自环回地址的连接。如果代理通过非环回连接访问网关，例如代理运行在 Docker Compose 部署的宿主机上，请设置 `TRUSTED_PROXY=true`。否则，使用该代理的所有用户将共享同一个 IP 的尝试限额。只允许可信代理访问网关的监听地址。请配置代理，将已验证的客户端 IP 写入 `X-Forwarded-For` 的最后一项。

管理 API 和推理 API 可以使用不同的主机名或网络。例如，可以向应用程序开放推理路径，而其他路径仅在办公网络内开放。

网关需要通过出站 HTTPS 连接访问提供商，以及您配置的密钥存储、Webhook 和身份提供商。除非您设置了 `MODELS_DEV_URL`，否则网关还会从 `https://models.dev` 读取公开的[模型目录](/zh-Hans/guide/gateway/providers#models)。

## 作为服务运行

以下是一个 systemd 单元示例。请创建系统用户 `delino-gateway`，并将配置以每行一个 `NAME=value` 的格式写入 `/etc/delino-gateway/env`，将文件权限设为 `0600`。JSON 值请用单引号括起来。

```ini
[Unit]
Description=Delino Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=delino-gateway
EnvironmentFile=/etc/delino-gateway/env
ExecStart=/usr/local/bin/delino-gateway serve
Restart=on-failure
TimeoutStopSec=45

[Install]
WantedBy=multi-user.target
```

如果使用容器，请通过平台的密钥管理功能提供配置。容器无需挂载卷。

## 停止网关 {#stop}

收到 SIGTERM 或 SIGINT 信号后，网关会拒绝新连接，并留出 15 秒让正在处理的请求完成。尚未发送到提供商的请求会收到状态码 503。

15 秒后，网关会取消剩余请求，将其记录为 `uncertain`，并以状态码 1 退出。请[结算这些请求](/zh-Hans/guide/gateway/usage#settle)。如果所有请求均在规定时间内完成，则退出状态码为 0。

请为进程预留至少 35 秒的退出时间，然后再由服务管理器强制终止进程：

- systemd：`TimeoutStopSec=45`。
- Docker：`docker stop -t 35 <container>`。默认的 10 秒太短。
- Kubernetes：`terminationGracePeriodSeconds: 45`。

## 运行多个进程 {#replicas}

可以使用同一个数据库运行多个网关进程。所有进程共享预算、推理速率限制、会话和队列。在高于 0.7.4 的版本中，密码相关操作的尝试次数由各进程单独统计，并在进程重启时清零。每个进程按邮箱地址或票据以及客户端 IP 分别限制尝试次数，最近 15 分钟内的失败次数与正在处理的次数之和最多为 10 次。网关拒绝尝试时会返回 HTTP 429 和 `Retry-After` 响应头。

- 所有进程都应使用相同的版本、`DATABASE_URL`、`MASTER_KEY` 和配置。密钥存储和 Webhook 是按进程配置的，因此配置不一致会导致部分请求出错。
- 负载均衡器无需启用会话亲和性。
- 从每个进程的 `/metrics` 采集指标。

增加进程数可以提高可用性，但不会提高每秒写入操作数，因为所有进程都写入数据库中的同一行。每个推理请求都会触发多次写入操作，保留的请求、用量记录和审计条目越多，每次写入耗时就越长。如果网关变慢，请缩短 [`REQUEST_TTL`、`USAGE_TTL` 和 `AUDIT_TTL`](/zh-Hans/guide/gateway/settings)，并在接近实际的负载下测试。

## 检查进程健康状态 {#health}

| 端点          | 成功状态码 | 用途                                                                                             |
| ------------- | ---------- | ------------------------------------------------------------------------------------------------ |
| `GET /livez`  | 204        | 进程正在运行。用于判断是否需要重启。                                                             |
| `GET /readyz` | 204        | 网关可以读取数据库，并且在使用 Hybrid 时具有有效的策略。供负载均衡器使用。失败时返回状态码 503。 |

提供商的状态不会影响这些结果。[请求与监控](/zh-Hans/guide/gateway/monitoring)介绍了指标、追踪和告警。

## 生产环境检查清单

1. `MASTER_KEY` 已存入密钥管理器，并与数据库备份分开存放。
2. 数据库每天备份，且已测试过[恢复](/zh-Hans/guide/gateway/backup-upgrade#disaster)操作。
3. 已启用 TLS，且 `/metrics` 未对外开放。
4. 工作区已设置[预算](/zh-Hans/guide/gateway/policies#budgets)，且每个虚拟密钥都已设置限制。
5. 对提供模型列表的提供商，已启用[健康探测](/zh-Hans/guide/gateway/routing#health)。在 0.7.1 及更早版本中，还为其他提供商设置了 `Failures`。
6. 团队能够收到预算和事件[告警](/zh-Hans/guide/gateway/monitoring#alerts)。
7. 应用程序不会对结果不确定的请求自动[重试](/zh-Hans/guide/gateway/applications#retries)。

## 移除网关 {#removal}

1. 将应用程序切换到其他端点，并吊销虚拟密钥。
2. 在各提供商处吊销相应的提供商密钥。
3. 停止网关，并删除可执行文件或容器镜像。
4. 如果不再需要用量和审计记录，请删除数据库及其备份。然后删除安装实例密钥。

## 后续步骤

- [备份与升级](/zh-Hans/guide/gateway/backup-upgrade)
- [设置参考](/zh-Hans/guide/gateway/settings)
