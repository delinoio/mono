# 工作区配置

工作区的所有提供商、别名和策略都包含在一份配置文档中。您可以将其导出为 YAML，在应用更改前查看更改内容，也可以回滚到之前的修订版本。某些设置只能在此文档中配置。

文档不包含任何机密信息。提供商密钥和虚拟密钥不在其中。

## 在控制台中更改配置

1. 打开**配置**。**声明式工作区 YAML** 卡片显示当前文档。选择**复制 YAML**，然后在编辑器中编辑文本。
2. 选择**预览 YAML**，粘贴文本，然后再次选择**预览 YAML**。网关会检查文档并列出发生更改的路径。
3. 逐一检查所有路径，然后选择**应用修订版本**。

应用和回滚配置都需要 `manage` 和 `manage_keys` 权限。

**警告：** YAML 会替换整个配置。文本中未包含的提供商或别名将被删除。

## 使用 CLI 更改配置

您需要安装 `jq`。JSON 是有效的 YAML，因此您可以直接编辑 `config.get` 的输出。

1. 保存当前配置，然后编辑文件：

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. 预览更改：

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. 使用预览时获得的确认值应用同一个文件：

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

如果预览后文件或当前生效的配置发生了变化，网关会拒绝该确认值，并返回错误代码 `failed_precondition`。请重新预览。

## 示例

此文档包含一个模拟提供商、一个别名、10 美元的每日预算和一个队列：

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

文档须遵循以下规则：

- 文档必须是单个 YAML 映射，大小不超过 1 MiB，且不能包含锚点、别名、自定义标签或重复名称。
- 提供商或别名的 `Name` 必须与其映射键相同。
- 不接受未知字段，也不接受名称像机密信息的字段，例如 `api_key`。
- 如果提供商已有提供商密钥，则不能删除该提供商或更改其 `BaseURL`。请先吊销密钥。

## 工作区设置 {#settings}

| 设置                           | 默认值    | 含义                                                                                                                                               |
| ------------------------------ | --------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | 无        | 按名称组织的[提供商](/zh-Hans/guide/gateway/providers#fields)。                                                                                    |
| `Aliases`                      | 无        | 按名称组织的[别名](/zh-Hans/guide/gateway/routing#route-fields)。                                                                                  |
| `Pools`                        | 无        | 按名称组织的[自有账号池](/zh-Hans/guide/gateway/account-pools#pool)。您不能添加或更改他人的账号池。                                                |
| `DefaultAlias`                 | 无        | 用于[未指定模型的请求](/zh-Hans/guide/gateway/inference-api#model)的别名。                                                                         |
| `Policy`                       | 无        | 工作区[策略](/zh-Hans/guide/gateway/policies)。                                                                                                    |
| `Keys`, `Customers`            | 无        | 分别按虚拟密钥 ID 和客户 ID 组织的策略。                                                                                                           |
| `Queue`                        | 关闭      | 用于超出并发限制的请求的[队列](/zh-Hans/guide/gateway/policies#queue)。                                                                            |
| `Health.Failures`              | 3         | 将模型标记为[不健康](/zh-Hans/guide/gateway/routing#health)所需的连续失败次数。                                                                    |
| `Health.Recoveries`            | 1         | 将模型恢复为健康状态所需的连续成功次数。                                                                                                           |
| `Health.ProbeInterval`         | 0（关闭） | 探测间隔，单位为纳秒。                                                                                                                             |
| `Health.KeyCooldown`           | 1 分钟    | [被封禁的提供商密钥](/zh-Hans/guide/gateway/routing#blocked-keys)和[不健康模型](/zh-Hans/guide/gateway/routing#health)的基础冷却时间，单位为纳秒。 |
| `TimeoutSeconds`               | 120       | 请求的总时限，包括所有尝试。每条路由还有[自己的时限](/zh-Hans/guide/gateway/inference-api#limits)。                                                |
| `FirstSeconds`                 | 0（关闭） | 单次尝试等待首次输出的最长时间。                                                                                                                   |
| `IdleSeconds`                  | 0（关闭） | 流式传输中两次输出之间的最长间隔。                                                                                                                 |
| `StoreResults`, `CacheSeconds` | 关闭      | [结果缓存](#cache)。                                                                                                                               |
| `ResourceSeconds`              | 0（关闭） | [文件、批处理任务、视频和已存储响应](/zh-Hans/guide/gateway/inference-api#resources)的最长可访问时间。                                             |
| `ShadowAlias`, `ShadowPercent` | 关闭      | [影子流量](#shadow)。                                                                                                                              |
| `AllowUnknownPrice`            | `false`   | 允许使用未设置价格的路由。在您[结算这些请求](/zh-Hans/guide/gateway/usage#settle)之前，预算无法计入这些请求的费用。                                |

控制台和 CLI 没有其他方式可以设置 `DefaultAlias`、`Queue`、`Health`、各项时限、缓存和影子流量。请在此文档中设置这些选项。

## 历史记录和回滚 {#rollback}

每次执行 `config.apply` 或回滚都会新增一个修订版本。通过控制台表单或 `alias.set` 等操作进行的更改不会新增修订版本。如果需要完整的历史记录，请通过此文档进行所有更改。

在控制台中，打开**修订与回滚**选项卡，在某个修订版本所在的行中选择**预览回滚**，检查更改，然后选择**回滚配置**。使用 CLI 时，运行以下命令：

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

回滚会使用旧版本的内容新增一个修订版本。如果旧版本的内容不再适用，例如其所需的提供商密钥已被吊销，回滚就会失败。

## 从 LiteLLM 导入 {#litellm}

网关可以读取 LiteLLM 配置中的模型列表并提出路由建议。它不会更改任何内容。

1. 复制一份 LiteLLM 文件，并从副本中移除机密信息。
2. 在**配置**中，打开**导入与备份**选项卡，选择**检查 LiteLLM 导入**。使用 CLI 时，运行以下命令：

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. 检查 `Routes` 和 `Warnings`。导入功能会读取 `model_name`、`model`、`api_base`、`custom_llm_provider` 和 `fallbacks`。对于其他设置，导入功能只会列出，不会进行转换。
4. 添加提供商、提供商密钥和价格。然后绑定别名。

## 结果缓存 {#cache}

缓存可以直接响应相同的请求，无需调用提供商。由于缓存会存储响应，因此默认关闭。存储的数据使用安装实例密钥加密。

1. 在工作区配置中设置 `StoreResults: true`，并将 `CacheSeconds` 设为正数。
2. 为每条可以使用缓存的路由设置 `Version`。

只有满足以下所有条件，响应才会被存储：

- 操作为 `/v1/chat/completions` 或 `/v1/embeddings`，且未使用流式传输。
- 请求成功，且不是影子请求。

要命中缓存，请求体、虚拟密钥、客户、运行、标签和路由都必须相同，且配置未发生变化。命中缓存的响应包含 `X-Delino-Gateway-Cache: hit` 响应头。命中缓存不产生费用，但仍计入请求次数限制。

每次更改配置都会清空缓存。要手动清空缓存，请在**策略**中选择**清除缓存**，或使用 `cache.invalidate`。

## 影子流量 {#shadow}

影子流量会将部分请求的副本发送到第二个别名，以便使用真实输入比较模型。应用程序只会收到第一个别名的响应。

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**警告：** 影子请求是真实请求。提供商会对这些请求收费，这些请求也会计入虚拟密钥和工作区的限额。第二个提供商会看到您的用户输入的内容。

网关只会复制发送到 `/v1/chat/completions` 的纯文本聊天请求，且请求不能使用工具、图片、网页搜索或已存储的响应。两个别名必须都是真实别名，或者都是模拟别名。

要比较结果，请打开**请求**，然后打开**影子对比**，或使用 `shadow.compare`，可选择指定 `From` 和 `To` 时间。结果包含两组请求各自的请求数、成功率、平均耗时、Token 数和费用。此功能不会评判回答的质量，也不会存储影子请求的回答。

## 后续步骤

- [备份与升级](/zh-Hans/guide/gateway/backup-upgrade)介绍如何将配置与用量一起保存。
