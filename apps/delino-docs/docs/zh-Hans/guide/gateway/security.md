# 安全与数据

本页介绍网关存储哪些数据、哪些数据会发送到网关外部，以及如何更换各类凭据。

## 网关存储的数据

状态存储在 PostgreSQL 表 `delino_gateway_state` 中。表 `delino_gateway_documents` 包含 models.dev 公开目录的副本。网关在将内容写入数据库之前，使用 AES-256-GCM 和安装密钥对其进行加密。没有 `MASTER_KEY` 的数据库管理员无法读取这些内容。

| 数据                                           | 存储方式                                   | 保留期限                  |
| ---------------------------------------------- | ------------------------------------------ | ------------------------- |
| 配置、组织、电子邮件地址和角色                 | 随状态一起加密                             | 直至更改                  |
| 密码                                           | 经过 600,000 次迭代的 PBKDF2-SHA256 哈希值 | 直至重置                  |
| 提供商密钥                                     | 针对单个工作区进行二次加密                 | 直至撤销                  |
| 自有账号：套餐、用量以及你声明账号属于你的记录 | 随状态一起加密                             | 直至移除账号              |
| 虚拟密钥、会话、服务令牌和一次性令牌           | 仅存储 SHA-256 摘要                        | 密钥：永久。会话：12 小时 |
| 请求详情：路由、状态、时间、令牌数和费用       | 随状态一起加密                             | 30 天                     |
| 包含标签和客户 ID 的用量记录                   | 随状态一起加密                             | 365 天                    |
| 审计日志                                       | 随状态一起加密                             | 365 天                    |
| 文件、批处理任务、视频和已存储响应的 ID        | 随状态一起加密                             | 直至过期或被删除          |

可在[设置](/zh-Hans/guide/gateway/settings)中更改保留期限。

## 网关不存储的数据

- 网关不存储提示词、响应、文件或工具参数。唯一的例外是[结果缓存](/zh-Hans/guide/gateway/configuration#cache)，该功能默认关闭，启用后会存储加密的响应。
- 日志、指标和追踪记录包含请求 ID、状态码和持续时间，不包含具体内容、令牌或提供商的错误文本。
- 网关不会向 Delino 发送任何遥测数据。

标签、客户 ID 和会话 ID 来自你的应用。请勿在其中包含个人数据或机密信息。会话 ID 仅以摘要形式存储。

## 发送到网关外部的数据

| 目标                                     | 数据                                                                                                                      |
| ---------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| 模型提供商                               | 请求正文、少量[协议标头](/zh-Hans/guide/gateway/inference-api#request-headers)和提供商密钥。                              |
| 第二个模型提供商                         | 部分请求的副本，仅在启用[影子流量](/zh-Hans/guide/gateway/configuration#shadow)时发送。                                   |
| 机密存储服务                             | 获取已注册机密的请求，以及轮换后的虚拟密钥。                                                                              |
| models.dev                               | 每天一次请求公开模型目录，不包含有关你的安装实例的数据。可通过 [`MODELS_DEV_URL`](/zh-Hans/guide/gateway/settings) 停止。 |
| OpenCode Go 和 MiniMax M Plan 的用量 API | 使用你的提供商密钥查询套餐用量的请求，仅针对你的[自有账号](/zh-Hans/guide/gateway/account-pools#windows)。                |
| Webhook                                  | 事件数据：工作区 ID、作用域、规则和数值。                                                                                 |
| OTLP 收集器                              | 每个请求对应一个包含请求 ID 的 Span。                                                                                     |
| Gateway Cloud 混合模式                   | 已发布的策略、状态和每小时汇总数据。请参阅[数据列表](/zh-Hans/guide/gateway/cloud#hybrid-data)。                          |

提供商按照自己的条款和保留政策处理输入数据。发送客户数据之前，请先查看这些条款和政策。[区域和保留期限](/zh-Hans/guide/gateway/policies#access)访问规则仅比较你输入的值。

在[托管推理](/zh-Hans/guide/gateway/cloud#hosted)模式下，请求会经过 Delino 的服务器。这些服务器遵循相同的存储规则，安装密钥由 Delino 保管。

## 网关的安全防护

- 虚拟密钥与管理令牌相互独立。使用虚拟密钥的应用无法读取或更改配置。
- 如果价格未知、功能未知、模型信息过时或缺少权限，网关会拒绝请求，而不会发起调用。
- 网关仅将提供商密钥发送到已注册的基础 URL，且不会跟随重定向。
- [自有账号](/zh-Hans/guide/gateway/account-pools#rules)只响应其所有者的虚拟密钥。管理员也无法使用。
- 使用 [MCP 服务器](/zh-Hans/guide/gateway/ai-agents)的 AI 智能体绝不会获得提供商密钥。
- 控制台将会话保存在脚本无法读取的 Cookie 中（设置了 `HttpOnly`、`SameSite=Strict`，并在使用 HTTPS 时设置 `Secure`）。控制台不使用任何外部服务器。
- 允许或阻止工具调用仅代表对模型请求的判定。执行工具的程序必须再次检查权限。

你需要负责配置 TLS、限制对 `/metrics` 的访问、管理数据库访问权限以及管理机密管理器。请参阅[部署](/zh-Hans/guide/gateway/deployment)。

## 更换凭据 {#rotate}

| 凭据                           | 前缀         | 更换方法                                                                                                   |
| ------------------------------ | ------------ | ---------------------------------------------------------------------------------------------------------- |
| 虚拟密钥                       | `dgv_`       | [轮换密钥](/zh-Hans/guide/gateway/virtual-keys#rotate)，必要时设置新旧密钥同时有效的过渡期。               |
| 临时密钥                       | `dge_`       | 撤销原密钥并签发新密钥。                                                                                   |
| 提供商密钥                     | 由提供商决定 | 使用相同的名称[保存新机密](/zh-Hans/guide/gateway/providers#rotate)。                                      |
| 自有账号的提供商密钥           | 由提供商决定 | 使用 `delino-gateway account reconnect`。请参阅[自有账号池](/zh-Hans/guide/gateway/account-pools#manage)。 |
| 服务账号令牌                   | `dgsa_`      | 创建新的服务账号并撤销旧账号。                                                                             |
| 个人会话                       | `dgs_`       | 在**我的会话**中撤销该会话，然后重新登录。                                                                 |
| 密码                           | 无           | 由安装实例的所有者[创建恢复令牌](/zh-Hans/guide/gateway/access)。                                          |
| 混合模式令牌和签名密钥         | `dgh_`       | 运行 `delino-gateway cloud rotate`。请参阅 [Gateway Cloud](/zh-Hans/guide/gateway/cloud#hybrid)。          |
| Webhook 机密、机密存储服务令牌 | 无           | 更改每个进程的设置，然后重启网关。                                                                         |
| 数据库密码                     | 无           | 在 PostgreSQL 和 `DATABASE_URL` 中更改密码，然后重启网关。                                                 |
| 安装密钥 `MASTER_KEY`          | 无           | 无法更换。请创建新的安装实例并[迁移工作区](/zh-Hans/guide/gateway/backup-upgrade#move)。                   |

## 凭据泄露时的处理方法

1. 立即撤销凭据。如果是提供商密钥，请先在提供商处撤销。
2. 打开**健康状况**，然后打开**审计日志**，检查是否有你不熟悉的操作。如果是虚拟密钥，请查看其请求和费用。
3. 如果某次智能体运行使用了该凭据，请[停止此次运行](/zh-Hans/guide/gateway/agent-runs#stop)及其进程。
4. 签发新凭据，仅授予必要的权限并设置必要的限额。

如果 `MASTER_KEY` 和数据库副本同时泄露，他人就能读取所有提供商密钥和完整状态。请撤销所有提供商密钥，并创建新的安装实例。

## 报告安全问题

请勿创建公开议题。[在 GitHub 上提交私密报告](https://github.com/delinoio/mono/security/advisories/new)。

## 后续步骤

- [用户与访问权限](/zh-Hans/guide/gateway/access)介绍角色和服务账号。
- [部署](/zh-Hans/guide/gateway/deployment)提供生产环境检查清单。
