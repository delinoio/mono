# OwnSand 关联

一个 SandRun 组织使用一个 OwnSand 组织的设备运行任务。OwnSand 关联通过 OwnSand API 密钥连接这两个组织。

一个 OwnSand 组织只能关联一个 SandRun 组织。两个组织的成员相互独立：SandRun 成员无需拥有 OwnSand 账号。

## 开始之前

- 您必须是 SandRun 组织的所有者或管理员。
- 您需要一个至少有一台设备和一个结算账户的 OwnSand 组织。[OwnSand 快速入门](/zh-Hans/guide/ownsand/quickstart)介绍了如何设置这两项。
- API 密钥必须由 OwnSand 组织的所有者或管理员创建。同一 OwnSand 组织的所有 API 密钥都具有相同的权限，因此无需选择权限。

为 SandRun 单独创建一个密钥。这样，撤销该密钥时就不会影响其他程序。

## 建立关联

1. 在 [OwnSand 控制台](https://ownsand.delino.io)中，打开 **API 密钥**，选择**创建 API 密钥**。复制密钥。
2. 复制 OwnSand 组织的 ID。它是 OwnSand 控制台地址中 `/orgs/` 后面的 UUID。
3. 在 [SandRun 控制台](https://sandrun.delino.io)中，打开**集成**，选择**关联 OwnSand**。
4. 输入 **OwnSand 组织 ID** 和 **OwnSand API 密钥**，然后选择**关联**。

SandRun 会先使用该密钥调用 OwnSand。如果 OwnSand 拒绝该密钥，或者该密钥属于其他组织，SandRun 不会保存任何信息，并会显示错误。

当关联状态为**有效**时，SandRun 会为等待中的请求启动运行器，**概览**页面也会显示设备。

## 关联状态

| 状态     | 含义                                                                         |
| -------- | ---------------------------------------------------------------------------- |
| **有效** | SandRun 可以创建沙箱。                                                       |
| **无效** | OwnSand 拒绝了已保存的密钥，例如该密钥已被撤销。SandRun 不会启动任何运行器。 |

当关联状态为**无效**时，所有页面都会显示**运行器无法启动**的消息。新请求和等待中的请求会留在队列中，直到达到各自的最长排队等待时间。更换密钥即可让运行器重新启动。

## 更换 API 密钥

如果密钥已被撤销，或知晓密钥的人员离职，请更换密钥。您也可以定期更换密钥。

1. 在 OwnSand 控制台中创建新密钥。
2. 在 SandRun 控制台中，打开**集成**，选择**替换 API 密钥**。输入新密钥，然后选择**替换密钥**。
3. 确认关联状态为**有效**。
4. 在 OwnSand 控制台中撤销旧密钥。

请按上述顺序操作。更换密钥时，正在运行的任务会继续执行。如果先撤销旧密钥，开发会话中的命令执行和文件传输都会失败，直到您输入新密钥。

您无法通过这种方式更改关联的 OwnSand 组织。如需使用其他 OwnSand 组织，请先解除关联，再建立新关联。

## 解除关联

**警告：**此操作会停止该组织的所有任务。SandRun 会终止所有排队中、启动中和运行中的请求，并删除所有运行器和已保存的 API 密钥。

1. 打开**集成**，选择**解除关联**。确认操作。
2. 在 OwnSand 控制台中撤销 SandRun 使用的 API 密钥。

SandRun 会先删除沙箱，再解除关联。如果有设备离线，解除关联可能会失败，并显示等待删除的消息。请在设备上线后重试。

运行器配置和 GitHub 应用安装都会保留。使用模板的配置仍会保留原 OwnSand 组织的模板 ID，因此请在使用新关联之前修改这些配置。

## SandRun 如何使用设备

- OwnSand 为每个运行器选择设备。SandRun 无法按名称选择设备。
- SandRun 会统计 OwnSand 组织中所有沙箱的资源用量，包括由用户或其他程序创建的沙箱。SandRun 绝不会删除并非由它创建的沙箱。
- 您可以在 OwnSand 控制台中更改设备限制和 vCPU 超配设置。SandRun 会在**概览**页面的**设备池**中显示这些设置。
- 在 OwnSand 中，运行器的沙箱带有 `sandrun.organization-id`、`sandrun.runner-id` 和 `sandrun.runner-profile-id` 标签。

**警告：**OwnSand 组织的成员可以在所有沙箱中运行命令，包括 SandRun 运行器的沙箱。请仅向有权查看所有任务内容的人员授予 OwnSand 访问权限。

## 后续步骤

- [运行器镜像](/zh-Hans/guide/sandrun/images)
- [运行器配置](/zh-Hans/guide/sandrun/profiles)
