# 使用 OwnSand 设备

SandRun 使用同一组织中的 OwnSand 设备。您无需向 SandRun 提供 OwnSand API 密钥。

请登录 [Delino Console](https://console.delino.io)。系统会自动创建您的个人组织。 请选择拥有设备的组织。

所有者拥有所有产品的管理权限。对于包括组织管理员在内的其他成员，所有者需在**设置** → **权限**中逐个授予产品访问权限。

1. [OwnSand](/zh-Hans/guide/ownsand/quickstart) → [计费](/zh-Hans/guide/accounts-billing)
2. **SandRun** → **概览**. 检查设备池.

## SandRun 如何使用设备

- OwnSand 为每个运行器选择设备。SandRun 无法按名称选择设备。
- SandRun 会统计 OwnSand 组织中所有沙箱的资源用量，包括由用户或其他程序创建的沙箱。SandRun 绝不会删除并非由它创建的沙箱。
- 您可以在 OwnSand 控制台中更改设备限制和 vCPU 超配设置。SandRun 会在**概览**页面的**设备池**中显示这些设置。
- 在 OwnSand 中，运行器的沙箱带有 `sandrun.organization-id`、`sandrun.runner-id` 和 `sandrun.runner-profile-id` 标签。

**警告：**OwnSand 组织的成员可以在所有沙箱中运行命令，包括 SandRun 运行器的沙箱。请仅向有权查看所有任务内容的人员授予 OwnSand 访问权限。

## 后续步骤

- [运行器镜像](/zh-Hans/guide/sandrun/images)
- [运行器配置](/zh-Hans/guide/sandrun/profiles)
