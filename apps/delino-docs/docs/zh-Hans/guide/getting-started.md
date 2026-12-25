# 快速入门

请先选择适合您任务的产品，然后准备账户和硬件。

## 选择产品

| 任务                                       | 产品                                                                               |
| ------------------------------------------ | ---------------------------------------------------------------------------------- |
| 通过一个端点发送模型请求                   | [Delino Gateway](/zh-Hans/guide/gateway)                                           |
| 在您的设备上创建隔离的沙箱                 | [OwnSand](/zh-Hans/guide/ownsand)                                                  |
| 在设备上运行 CI 作业、编码智能体或开发会话 | 先使用 [OwnSand](/zh-Hans/guide/ownsand)，再使用 [SandRun](/zh-Hans/guide/sandrun) |

## 检查要求

| 产品           | Delino 账户 | 账单账户     | 其他要求                                |
| -------------- | ----------- | ------------ | --------------------------------------- |
| Delino Gateway | 不需要      | 不需要       | 一台 Linux 主机和一个 PostgreSQL 数据库 |
| OwnSand        | 需要        | 需要         | 一台支持硬件虚拟化的设备                |
| SandRun        | 需要        | 通过 OwnSand | 一个至少有一台设备的 OwnSand 组织       |

[账户与计费](/zh-Hans/guide/accounts-billing)介绍了账单账户和价格。

## 登录

1. 打开 [OwnSand 控制台](https://ownsand.delino.io)或 [SandRun 控制台](https://sandrun.delino.io)。
2. 选择**使用 Delino 登录**。两个控制台使用同一个账户。
3. 创建组织。如果管理员邀请了您，请改为打开邀请链接。

## 下载命令行工具

每个工具在 GitHub 上都有各自的发行版：

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [OwnSand CLI](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [OwnSand 设备代理](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

从同一个发行版下载适用于您操作系统的文件和 `SHA256SUMS`。在 Linux 上，请在使用前校验下载的文件：

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## 获取帮助

如需报告问题，请[创建 GitHub issue](https://github.com/delinoio/mono/issues/new)。请注明版本、预期结果和实际结果。请勿包含凭据或私密数据。
