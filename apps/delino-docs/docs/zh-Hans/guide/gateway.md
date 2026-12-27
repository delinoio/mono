# Delino Gateway

Delino Gateway 是一个自托管的 AI 网关。应用程序使用您定义的密钥和模型名称，向同一个端点发送模型请求。网关选择提供商、添加提供商凭据、执行您设置的限制并记录费用。

**Delino Gateway 目前处于开发预览阶段。** 不同版本之间的接口可能会发生变化。建议先使用模拟提供商，并在使用收费提供商之前设置限制。

## 适用人群

- **应用开发者**使用 OpenAI、Anthropic 或 Gemini 的 SDK 调用同一个端点，无需处理提供商凭据。
- **平台团队**可以更改某个名称所对应的模型、提供商或凭据，而无需修改应用程序。
- **预算负责人**可以为工作区、客户、密钥或智能体运行设置限制，并查看每个请求的费用。
- **订阅用户**可以通过一个模型名称使用自己的多个 AI 订阅，并查看每个订阅的剩余额度。

## 工作原理

服务器、Web 控制台和命令行工具都包含在同一个可执行文件 `delino-gateway` 中。网关将状态保存在 PostgreSQL 中。

1. 应用程序使用虚拟密钥和别名发送请求。
2. 网关检查密钥、策略和预算。
3. 网关从该别名的路由中选择一条，并按原始格式将请求发送给提供商。
4. 如果提供商在开始响应之前发生故障，网关可以尝试下一条路由。
5. 网关返回响应，并记录每次尝试、Token 数和费用。除非您启用结果缓存，否则网关不会存储提示词或响应。

网关按提供商的原生请求格式转发请求。它不会将 OpenAI 请求转换为 Anthropic 或 Gemini 请求。

## 概念

| 概念           | 含义                                                                           |
| -------------- | ------------------------------------------------------------------------------ |
| **安装实例**   | 一个数据库及其安装实例密钥。一个或多个网关进程可使用同一安装实例。             |
| **组织**       | 访问控制的最高层级，包含团队。                                                 |
| **团队**       | 一组拥有角色的人员，包含工作区。                                               |
| **工作区**     | 配置的基本单位。提供商、别名、密钥、策略和用量都属于某一个工作区。             |
| **提供商**     | 一个上游 API 端点以及您允许使用的 API 路径。模拟提供商无需账号，也不产生费用。 |
| **提供商密钥** | 上游账号的凭据，保留在网关中。                                                 |
| **别名**       | 应用程序发送的模型名称。每个别名有一条或多条路由。                             |
| **路由**       | 一个提供商、一个提供商密钥和一个上游模型的组合，以及相应的价格和功能。         |
| **账号池**     | 同一个人的多个提供商账号。路由可以使用账号池来代替单个提供商密钥。             |
| **虚拟密钥**   | 应用程序用于推理的令牌，仅在一个工作区内有效。                                 |
| **策略**       | 适用于工作区、虚拟密钥或客户的访问规则、限制和内容规则。                       |
| **运行**       | 智能体的一次执行。携带其 ID 的请求共用该运行的限制，您也可以停止它。           |

推理令牌和管理令牌是两种不同的令牌。虚拟密钥不能用于更改配置。个人会话或服务账号不能用于发送推理请求。

## 支持的平台

- 发布版本包含适用于 `amd64` 和 `arm64` 的 Linux 可执行文件，以及支持这两种架构的容器镜像。
- 对于其他系统，请[从源代码构建网关](/zh-Hans/guide/gateway/installation#build)。
- 网关需要一个 PostgreSQL 数据库。

## 当前限制

- 安装实例的状态存储在数据库中一行加密记录里。写入操作只能依次执行，保留的数据越多，每次操作耗时越长。在生产环境中使用网关之前，请根据实际负载和数据保留情况进行测试。
- `GET /v1/models` 返回的是某个提供商的模型列表，而不是您的别名列表。
- 模拟提供商不支持 Realtime 连接。
- 模型连续失败三次后，网关会停止使用该模型。只有在健康探测成功后，网关才会重新使用该模型，而健康探测默认处于关闭状态。请参阅[健康状态与恢复](/zh-Hans/guide/gateway/routing#health)。
- 不保证与早期版本兼容。

## 按任务查找文档

设置网关：

- [安装网关](/zh-Hans/guide/gateway/installation)，或使用 [Docker Compose](/zh-Hans/guide/gateway/docker-compose)
- [快速入门](/zh-Hans/guide/gateway/quickstart)：从空数据库开始，发送第一个请求，无需提供商账号
- [提供商和密钥](/zh-Hans/guide/gateway/providers)：接入真实提供商
- [别名与路由](/zh-Hans/guide/gateway/routing)：价格、故障回退、健康检查和路由规则
- [自有账号池](/zh-Hans/guide/gateway/account-pools)：通过一个别名使用多个订阅

授予访问权限并设置限制：

- [虚拟密钥](/zh-Hans/guide/gateway/virtual-keys)
- [策略和预算](/zh-Hans/guide/gateway/policies)
- [用户和访问权限](/zh-Hans/guide/gateway/access)
- [智能体运行](/zh-Hans/guide/gateway/agent-runs)

使用网关并查看运行情况：

- [连接应用程序](/zh-Hans/guide/gateway/applications)，或接入 Claude Code、Codex、OpenCode 等编程智能体
- [推理 API](/zh-Hans/guide/gateway/inference-api)
- [用量和费用](/zh-Hans/guide/gateway/usage)
- [请求与监控](/zh-Hans/guide/gateway/monitoring)

运维网关：

- [使用 AI 智能体运维](/zh-Hans/guide/gateway/ai-agents)：MCP 服务器、权限和批准
- [工作区配置](/zh-Hans/guide/gateway/configuration)：YAML、回滚、缓存和影子流量
- [部署](/zh-Hans/guide/gateway/deployment)
- [备份与升级](/zh-Hans/guide/gateway/backup-upgrade)
- [安全与数据](/zh-Hans/guide/gateway/security)
- [故障排查](/zh-Hans/guide/gateway/troubleshooting)

查阅详细信息：

- [命令参考](/zh-Hans/guide/gateway/cli)
- [设置参考](/zh-Hans/guide/gateway/settings)

## Gateway Cloud

[Gateway Cloud](/zh-Hans/guide/gateway/cloud) 是一项处于预览阶段的托管服务。您可以让 Delino 为您运行网关，也可以从云端管理自有安装实例的策略。

## 许可证

Delino Gateway 采用 Apache License 2.0 许可证。[源代码](https://github.com/delinoio/mono/tree/main/oss-servers/gateway)已公开。
