# 虚拟密钥

虚拟密钥是应用程序用于发送推理请求的令牌。它仅在一个工作区内有效。您可以限制、轮换和吊销虚拟密钥，而无需更改提供商密钥。

要签发、轮换或派生密钥，您需要在工作区中拥有 `manage` 和 `use` 权限。要修改或吊销密钥，只需拥有 `manage` 权限。

## 签发密钥

在控制台中，打开**虚拟密钥**，选择**签发虚拟密钥**。输入名称和可选的限制条件，然后选择**签发虚拟密钥**。

使用 CLI：

```bash
printf '%s\n' '{
  "Name": "checkout-service",
  "Models": ["<upstream-model>"],
  "MicroUSD": 50000000,
  "ExpiresAt": "2027-06-30T00:00:00Z"
}' | delino-gateway rpc key.issue --input - --json
```

结果包含 `KeyID`、`VersionID` 和 `Token`。网关仅存储令牌的摘要，因此请立即复制。令牌以 `dgv_` 开头。

| 字段        | 控制台标签                                    | 含义                                                      |
| ----------- | --------------------------------------------- | --------------------------------------------------------- |
| `Name`      | **名称**                                      | 便于识别的名称。                                          |
| `Owner`     | **服务账号 ID**                               | 拥有该密钥的用户或服务账号。默认为您本人。                |
| `ExpiresAt` | **过期时间**                                  | 有效期的结束时间，采用 RFC 3339 格式。默认永不过期。      |
| `Models`    | **模型，以逗号分隔；不授予任何权限则填 []**   | 允许使用的模型。                                          |
| `Providers` | **提供商，以逗号分隔；不授予任何权限则填 []** | 允许使用的提供商。                                        |
| `Requests`  | **请求上限**                                  | 密钥整个生命周期内的最大请求数。                          |
| `Tokens`    | **Token 上限**                                | 密钥整个生命周期内的最大 Token 数。                       |
| `MicroUSD`  | **预算（micro-USD）**                         | 密钥整个生命周期内的最高费用。1 美元等于 1000000 微美元。 |

- `Models` 比对的是提供商处的模型 ID，而不是别名。如果在此列表中填写别名，该密钥将无法使用该别名。
- 如果省略 `Models` 或 `Providers`，密钥不会增加限制。空列表表示一律不允许。
- 上限为零表示不设上限。上限永不重置。如需设置每日、每周或每月预算，请使用[策略](/zh-Hans/guide/gateway/policies#budgets)。

只有当密钥所有者在工作区中拥有 `use` 权限时，密钥才有效。如果所有者离开团队，使用该密钥发送的请求将收到状态码 403。对于应用程序，请使用[服务账号](/zh-Hans/guide/gateway/access#service-accounts)作为密钥所有者。该服务账号需要拥有 `use` 权限。

要使用您的[自有账号](/zh-Hans/guide/gateway/account-pools)，请自行签发和轮换密钥。由他人为您签发、轮换或派生的密钥无法使用这些账号。

## 修改密钥

在密钥所在行选择**编辑**。使用 CLI 时，传入 `KeyID` 和要修改的字段：

```bash
printf '%s\n' '{"KeyID":"<key-id>","MicroUSD":80000000}' |
  delino-gateway rpc key.update --input -
```

省略的字段保留原值。新值从下一个请求开始生效。您无法修改已吊销的密钥、已过期的密钥或临时密钥。

要为单个密钥设置速率限制、访问规则和内容规则，请设置[密钥策略](/zh-Hans/guide/gateway/policies)。

## 轮换密钥 {#rotate}

轮换会为同一密钥创建新令牌。密钥 ID、限制条件和已记录的用量保持不变。

1. 在密钥所在行选择**轮换**。输入重叠期（以秒为单位），在此期间旧令牌仍然有效。使用 CLI：

   ```bash
   printf '%s\n' '{"KeyID":"<key-id>","OverlapSeconds":3600}' |
     delino-gateway rpc key.rotate --input - --json
   ```

2. 将新令牌复制到应用程序中。
3. 在**虚拟密钥**中或使用 `key.list` 检查新版本是否已有 `LastUsed` 时间。

**警告：**如果不设置重叠期，旧令牌将立即失效。

要提前结束重叠期，请仅吊销旧版本：

```bash
printf '%s\n' '{"KeyID":"<key-id>","VersionID":"<old-version-id>"}' |
  delino-gateway rpc key.revoke --input -
```

### 计划轮换 {#schedule}

网关可以在指定时间轮换密钥，并将新令牌写入密钥存储。运维人员需在 [`SECRET_STORES` 设置](/zh-Hans/guide/gateway/settings#secret-stores)中注册目标存储，并将用途设为 `delivery`。

在控制台中，选择密钥所在行的**查看**，然后选择**计划轮换**。使用 CLI：

```bash
printf '%s\n' '{
  "KeyID": "<key-id>",
  "At": "2027-01-15T03:00:00Z",
  "Destination": "<store-ref>",
  "OverlapSeconds": 86400
}' | delino-gateway rpc key.schedule --input -
```

`key.list` 显示轮换状态：

| 状态          | 含义                                                           |
| ------------- | -------------------------------------------------------------- |
| `scheduled`   | 尚未到达预定时间。                                             |
| `unconfirmed` | 网关已开始交付，但尚未收到确认。新令牌尚不可用。               |
| `delivered`   | 密钥存储已确认收到新令牌。新令牌已生效，旧令牌的重叠期已开始。 |
| `failed`      | 交付失败。旧令牌仍然有效，新令牌不可用。                       |
| `cancelled`   | 有人取消了轮换，或密钥已失效。                                 |

网关绝不会重复发送同一令牌。如果状态为 `failed`，请解决存储问题，然后重新计划轮换。如果状态一直为 `unconfirmed`，请先选择**取消轮换**或使用 `key.cancel` 取消轮换。此时存储中的值无效，因此请轮换密钥并保存新令牌。

## 吊销密钥

在密钥所在行选择**吊销**。使用 CLI：

```bash
printf '%s\n' '{"KeyID":"<key-id>"}' | delino-gateway rpc key.revoke --input -
```

该密钥的所有令牌及其所有临时密钥都会立即失效，使用它们发送的请求将收到状态码 401。吊销操作无法撤销。密钥仍会保留在列表中，其用量记录也仍可查看。

## 临时密钥 {#ephemeral}

临时密钥是虚拟密钥的子密钥。对于短期任务，请用它代替父密钥。临时密钥的令牌以 `dge_` 开头。

在控制台中，选择密钥所在行的**查看**，然后选择**签发临时密钥**。使用 CLI：

```bash
printf '%s\n' '{
  "KeyID": "<parent-key-id>",
  "ExpiresAt": "2027-01-15T04:00:00Z",
  "Requests": 100
}' | delino-gateway rpc key.derive --input - --json
```

- `ExpiresAt` 为必填项，且不得晚于父密钥的过期时间。
- 子密钥允许使用的模型或提供商不能超出父密钥允许的范围。
- 子密钥的用量也计入父密钥的用量上限。
- 如果指定 `RunID`，密钥仅在一次[智能体运行](/zh-Hans/guide/gateway/agent-runs)中有效。
- 您不能修改或轮换临时密钥，也不能从临时密钥派生其他密钥。您可以吊销临时密钥。

## 后续步骤

- [连接应用程序](/zh-Hans/guide/gateway/applications)介绍了应将令牌放在何处。
- [策略和预算](/zh-Hans/guide/gateway/policies)介绍了如何添加速率限制和预算。
