# 备份与升级

备份有两种类型。数据库备份保存整个安装实例的状态。工作区归档保存单个工作区的配置和用量，以便恢复或迁移它。

|          | 数据库备份      | 工作区归档                                 |
| -------- | --------------- | ------------------------------------------ |
| 创建方式 | PostgreSQL 工具 | 控制台或 `backup.create`                   |
| 包含     | 完整状态        | 配置、用量记录、预算和角色                 |
| 不包含   | 安装实例密钥    | 可用的提供商密钥、虚拟密钥、会话和请求     |
| 加密方式 | 安装实例密钥    | 您设置的密码                               |
| 用途     | 恢复服务器      | 修复单个工作区中的错误、迁移到另一个工作区 |

## 备份安装实例 {#database}

1. 每天备份 PostgreSQL 数据库，例如使用 `pg_dump`。状态保存在 `delino_gateway_state` 表中，表中的内容已加密。
2. 将 `MASTER_KEY` 存放在其他位置。没有密钥，备份就毫无用处；而有了密钥，就能访问备份内容。

### 恢复安装实例 {#disaster}

数据库备份反映的是过去某一时刻的状态。它不包含备份后吊销了哪些密钥、执行了哪些请求以及产生了哪些费用的信息。

1. 恢复数据库，暂时不要让应用程序访问网关。
2. 使用相同的 `MASTER_KEY` 启动一个网关进程。检查 `GET /readyz`。
3. 重新吊销备份后吊销过的密钥、角色和服务账号。
4. 将用量与提供商的记录进行核对，并根据缺失的费用调整预算。
5. 通过模拟别名发送一个请求，然后重新开放网关。

## 归档工作区 {#archive}

您需要同时拥有 `view` 和 `manage_keys` 权限。密码长度为 12 到 1024 字节。没有密码就无法打开归档。

如果备份任务使用的服务账号没有 `view` 权限，请使用 `service.create` 创建具有 `view` 和 `manage_keys` 权限的新账号。更新备份任务的 `DELINO_GATEWAY_TOKEN`，并验证任务能否创建归档。吊销旧账号之前，请迁移使用其令牌的其他程序，并替换该账号拥有的虚拟密钥。

在控制台中，打开**配置**，选择**创建备份**并输入密码。复制 `Archive` 的值。

使用 CLI：

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

文件以 Base64 文本形式保存归档，不包含密码。归档中的提供商密钥还使用安装实例密钥进行了加密，恢复时绝不会使用这些密钥。

归档的 Base64 文本上限为 63 MiB。如果工作区的数据超出此范围，`backup.create` 会失败，返回代码 `resource_exhausted` 和消息 `archive_too_large`。请改为进行[数据库备份](#database)。

## 恢复工作区 {#restore}

恢复需要 `manage` 和 `manage_keys` 权限。恢复分为两步：预览和确认。

`backup.restore` 请求的大小上限为 64 MiB，可以容纳 `backup.create` 返回的任何归档。网关会以代码 `resource_exhausted` 拒绝更大的请求，并且不做任何更改。

在控制台中，打开**导入与备份**选项卡，选择**预览恢复**。输入密码和归档内容，检查更改，然后选择**恢复备份**。

使用 CLI：

```bash
preview="$(printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json '{Password: ., Archive: $backup[0].Archive}' |
  delino-gateway rpc backup.restore --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'

confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json --arg confirm "$confirmation" \
    '{Password: ., Archive: $backup[0].Archive, Confirmation: $confirm}' |
  delino-gateway rpc backup.restore --input -
unset backup_password
```

在原工作区中恢复会产生以下效果：

- 归档中的配置会替换当前配置。
- 归档中的用量记录会追加到当前记录中。
- 角色、虚拟密钥、预算计数器和有效的预留额度保持不变。
- 如果某个提供商密钥在备份后被替换或吊销，使用该密钥的路由就会被移除。请重新绑定这些路由。
- 其他人的[账号池](/zh-Hans/guide/gateway/account-pools#pool)保持当前状态。如果其他人的账号池在备份后被删除，该账号池以及指向它的路由都不会恢复。
- 如果当前某个提供商密钥所属的提供商不在归档中，或者该提供商在归档中的基础 URL 不同，恢复就会失败。请先吊销该密钥。

如果其他人在这两个步骤之间更改了工作区，网关会拒绝确认。请重新预览。密码错误时会返回错误代码 `invalid_argument`。

### 迁移工作区 {#move}

您可以将归档恢复到另一个工作区，即使该工作区位于另一个安装实例中也可以。

1. 停止向原工作区发送流量，并[结算](/zh-Hans/guide/gateway/usage#settle)所有结果不确定的请求。如果归档中包含尚未结清的预留额度或没有价格的请求，就无法迁移。
2. 创建归档。
3. 创建一个新工作区。该工作区不得有任何提供商、别名、提供商密钥或用量。
4. 在新工作区中恢复归档。在两个步骤中都添加 `SourceWorkspace`，将其值设为原工作区的 ID。控制台中提供了**源工作区 ID（用于空的目标工作区）** 字段。
5. 添加提供商密钥、绑定路由并签发新的虚拟密钥。归档中不包含这些内容。

恢复时还会一并迁移各项预算中已结算的费用。默认情况下不会迁移任何角色。如需复制角色，请使用一个仅有默认工作区的新团队，并在两个步骤中都添加 `GrantMappings`：

```json
[
  {
    "SourceUser": "<old-user-id>",
    "SourceScope": "<old-team-or-organization-id>",
    "Role": "member",
    "User": "<new-user-id>"
  }
]
```

该用户必须已在新安装实例中拥有账号，且尚无权访问新团队。

## 升级 {#upgrade}

预览版之间不保证兼容。请先阅读[发行说明](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)。

0.9.0 及更高版本会在启动时检查已存储的路由、账号和监控记录，如果有记录不完整或无效，则不会启动。从更早的版本升级之前，请先[结算所有结果不确定的请求](/zh-Hans/guide/gateway/usage#settle)。

1. 使用 `delino-gateway version` 查看并记下当前版本，保留旧版可执行文件或镜像。
2. 备份数据库。
3. 在单独的主机上使用数据库副本测试新版本。
4. 停止**所有**网关进程。不要让两个版本同时使用同一个数据库。
5. 安装新版本，并使用相同的设置启动它。
6. 检查 `GET /readyz`，登录控制台，然后通过模拟别名发送一个请求。接着向真实的提供商发送一个请求。

如果新版本无法正常运行，请停止新版本并启动旧版本。如果新版本更改了存储的状态，导致旧版本无法启动，请恢复数据库备份，并按照[恢复安装实例](#disaster)中的步骤操作。

## 后续步骤

- [安全与数据](/zh-Hans/guide/gateway/security)介绍了状态中包含的内容。
