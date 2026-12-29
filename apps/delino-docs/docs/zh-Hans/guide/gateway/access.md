# 用户和访问权限

用户和程序通过当前安装实例的账号管理网关。这些账号是安装实例的本地账号，不是 Delino 账号。

## 作用域

- **安装实例所有者**是由 `bootstrap` 创建的账号。只有此账号可以创建组织、创建恢复令牌、查看整个安装实例的审计日志以及查看 Hybrid 状态。此角色不可转让。
- **组织**包含团队，**团队**包含工作区。
- 您可以在组织或团队级别分配角色。组织级角色适用于该组织的所有团队。如果用户在某个团队中也有角色，则在该团队中以团队级角色为准。

工作区没有独立的角色。如需隔离访问权限，请使用不同的团队。

## 角色 {#roles}

| 权限           | `viewer` | `member` | `admin` | `owner` | 允许的操作                                                |
| -------------- | -------- | -------- | ------- | ------- | --------------------------------------------------------- |
| `view`         | 是       | 是       | 是      | 是      | 查看配置、请求、用量和健康状态。                          |
| `use`          | 否       | 是       | 是      | 是      | 拥有可用的虚拟密钥、执行模拟、使用 Playground、启动运行。 |
| `manage`       | 否       | 否       | 是      | 是      | 更改别名、策略、虚拟密钥、模型和告警。查看审计日志。      |
| `manage_keys`  | 否       | 否       | 是      | 是      | 更改提供商和提供商密钥、连接自有账号并更改自有账号池。    |
| `manage_roles` | 否       | 否       | 是      | 是      | 邀请用户和分配角色。                                      |

`backup.create` 需要 `view` 和 `manage_keys` 权限。`backup.restore` 需要 `manage` 和 `manage_keys` 权限。

管理员只能分配 `viewer` 和 `member` 角色。所有者可以分配所有角色。您不能更改自己的角色，且组织必须至少保留一名所有者。

在高于 0.6.4 的版本中，只有在团队中拥有 `owner` 角色的人员才能更改组织所有者的团队成员身份。

在控制台中，打开**访问管理**，即可查看成员、作用域、服务账号和您的会话。使用 CLI 时，`identity.list` 会显示您有权查看的组织、团队、工作区、用户和角色，以及它们的 ID。

## 创建团队或工作区

在**访问管理**中，打开**组织与工作区**选项卡，选择 **+ 创建组织**、**+ 创建团队**或 **+ 创建工作区**。使用 CLI：

```bash
printf '%s\n' '{"Name":"Research","Organization":"<organization-id>"}' |
  delino-gateway rpc team.create --input -
printf '%s\n' '{"Name":"Staging","Team":"<team-id>"}' |
  delino-gateway rpc workspace.create --input -
```

新团队包含一个名为 `Default` 的工作区。在此版本中，您无法重命名或删除组织、团队或工作区。

如需切换到其他工作区，请在控制台的**工作区**列表中选择相应的工作区，或设置 `DELINO_GATEWAY_WORKSPACE` 或 `--workspace`。

## 邀请用户

1. 在**访问管理**中，选择 **+ 邀请用户**。输入电子邮件地址、团队或组织的 ID 以及角色。使用 CLI：

   ```bash
   printf '%s\n' '{"Email":"dev@example.org","Scope":"<team-id>","Role":"member"}' |
     delino-gateway rpc invite --input - --json
   ```

2. 返回结果中包含一个以 `dgi_` 开头的邀请令牌。网关不会发送电子邮件。请通过私密渠道将令牌交给受邀用户。
3. 受邀用户需在 24 小时内打开控制台，选择**使用邀请令牌接受邀请**，然后输入令牌和长度为 12 到 1024 字节的密码。

邀请仅适用于尚无账号的电子邮件地址。如果用户已有账号，请直接为其分配角色。

## 更改或移除角色

在**成员与角色**选项卡中，使用用户所在行的**分配角色**、**转移**或**移除角色**。使用 CLI：

```bash
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>","Role":"admin"}' |
  delino-gateway rpc role.bind --input -
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>"}' |
  delino-gateway rpc role.remove --input -
```

`team.transfer` 可一步将用户转移到另一个团队，需要提供 `User`、`Scope`（当前团队）、`Team`（新团队）和 `Role`。如果用户同时拥有组织级角色或已有新团队的访问权限，转移将失败。

当用户失去 `use` 权限时，该用户拥有的虚拟密钥将停止工作。移除角色之前，请先签发由其他所有者持有的新密钥。

## 服务账号 {#service-accounts}

对于 CI、自动化任务、[AI 智能体](/zh-Hans/guide/gateway/ai-agents)和应用程序，请使用服务账号。

1. 在**服务账号**选项卡中，选择 **+ 创建服务账号**。使用 CLI：

   ```bash
   printf '%s\n' '{
     "Name": "deploy",
     "Scope": "<team-id>",
     "Role": "admin",
     "Permissions": ["view", "use", "manage"]
   }' | delino-gateway rpc service.create --input - --json
   ```

2. 复制以 `dgsa_` 开头的令牌。网关不会再次显示该令牌。
3. 通过 `DELINO_GATEWAY_TOKEN` 将令牌提供给程序，同时设置 `DELINO_GATEWAY_WORKSPACE`。

- `Permissions` 可以包含 `view`、`use`、`manage` 和 `manage_keys`，前提是该角色和您本人都拥有相应权限。请仅选择程序所需的权限。服务账号无法管理用户、角色、团队、工作区、会话或其他服务账号。
- 服务账号归您所有。如果您失去某项权限，服务账号也会失去该权限。
- `Scope` 是组织、团队或单个工作区的 ID。
- `ExpiresAt` 为可选项，用于指定到期时间，例如 `2027-01-31T00:00:00Z`，最晚为 365 天后。如果不设置，令牌没有到期时间。`identity.list` 会显示到期时间。
- 您无法轮换令牌。如需替换令牌，请创建新的服务账号，更新程序，然后使用 `service.revoke` 和旧账号的 `ID` 吊销旧账号。旧账号拥有的虚拟密钥也会同时停止工作。

## 会话和密码

- 个人会话的有效期为 12 小时。重新加载控制台页面不会延长会话有效期。使用密码登录后，重新加载页面时控制台会保留会话。通过邀请、密码重置或 OIDC 登录后，重新加载页面会再次打开登录页。
- **我的会话**选项卡列出了您的会话。选择**吊销**可结束相应会话。对应的 CLI 操作为 `session.list` 和 `session.revoke`。
- 您无法直接更改密码。安装实例所有者可通过**恢复**或 `recover` 创建以 `dgr_` 开头的恢复令牌。用户需在 15 分钟内在登录页选择**使用恢复令牌重置密码**。重置密码会结束该用户的所有会话，并解除 OIDC 关联。之后，该用户必须[重新确认自有账号](/zh-Hans/guide/gateway/account-pools#manage)。
- 安装实例所有者在登录状态下也可以为自己的账号创建恢复令牌。如果既没有有效会话又忘记了密码，则无法恢复账号。请将此密码保存在密码管理器中。

## 使用 OpenID Connect 登录 {#oidc}

运维人员可以允许用户使用身份提供商签发的 ID 令牌登录：

1. 在每个网关进程上，将 `OIDC_ISSUER` 设置为 HTTPS 签发者地址，将 `OIDC_CLIENT_ID` 设置为客户端 ID，然后重启网关。
2. 每位用户都需要先使用密码登录一次，然后关联账号：在**我的会话**中，选择**关联 OIDC** 并粘贴 ID 令牌。对应的 CLI 操作为 `oidc.link`。
3. 之后，用户可以在登录页选择 **OIDC** 并粘贴新的 ID 令牌。对应的 CLI 操作为 `oidc.login`。

令牌必须仅面向此客户端 ID 签发，且必须包含已验证的电子邮件地址，该地址须与账号的电子邮件地址一致。网关不会重定向到身份提供商，因此您必须自行获取 ID 令牌。OIDC 不会创建账号。

## 审计日志 {#audit}

网关会记录每项管理操作，包括读取操作和被拒绝的操作。记录内容包括时间、操作主体、操作、目标、结果和请求 ID。网关不会记录输入内容。

- 在控制台中，打开**健康状态**，然后打开**审计日志**。使用 CLI 时，请使用 `audit.list`。您需要拥有 `manage` 权限。
- 如需查看整个安装实例的审计日志，安装实例所有者可在不指定工作区的情况下使用 `audit.list`：

  ```bash
  env -u DELINO_GATEWAY_WORKSPACE delino-gateway rpc audit.list --json
  ```

网关会将日志条目保留 365 天。可通过 [`AUDIT_TTL` 设置](/zh-Hans/guide/gateway/settings)更改保留时间。

对于没有已登录操作主体的调用（例如登录失败），网关最多保留 1,000 条条目；对于已登录操作主体被拒绝的调用，也最多保留 1,000 条条目。达到上限时，网关会删除该类型中最早的条目。未指定工作区时，`audit.list` 还会在带有 `Count` 的条目中返回按操作和结果统计的被拒绝调用总数。

## 后续步骤

- [虚拟密钥](/zh-Hans/guide/gateway/virtual-keys)介绍如何授予应用程序访问模型的权限。
- [安全与数据](/zh-Hans/guide/gateway/security)列出了所有凭据及其轮换方法。
