# Delino CLI

[下载并检查可执行文件](/zh-Hans/guide/getting-started/downloads)，然后打开一个新终端。以下命令无需凭据：

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## 根据任务选择密钥

- [OwnSand 命令](/zh-Hans/guide/ownsand/cli#sign-in)使用 `OWNSAND_API_KEY` 中的个人密钥或组织密钥。请将 `OWNSAND_ORG` 设为组织 ID，而不是组织在 URL 中使用的名称。运行 `delino ownsand device list` 进行测试。
- [SandRun 命令](/zh-Hans/guide/sandrun/cli)使用 `SANDRUN_API_KEY` 中的个人密钥来访问开发会话。请将 `SANDRUN_ORG` 设为组织 ID。运行 `delino sandrun session profiles` 进行测试。请使用控制台执行管理操作。
- [SandCrew 命令](/zh-Hans/guide/sandcrew)使用 `SANDCREW_API_KEY` 和 `SANDCREW_ORG`。
- [SandFlow 命令](/zh-Hans/guide/sandflow)使用 `SANDFLOW_API_KEY` 和 `SANDFLOW_ORG`。
- [Delino MCP 服务器](/zh-Hans/guide/sandrun/mcp)（`delino mcp`）提供 Gateway（默认只读）及已配置的 Sand 服务。它使用各服务的 API 密钥（或对 Sand 服务使用 `delino login`，对 Gateway 使用 Gateway 凭据），并支持通过 `delino mcp install` 注册受支持的客户端。

请勿将密钥粘贴到命令行中。请[在不回显的情况下读取密钥](/zh-Hans/guide/getting-started/downloads#access)，或通过自动化系统的机密存储提供密钥。一个产品的密钥不能用于授权访问其他产品。

## 通用命令

`delino login` 要求租户和应用程序均已注册。发布的文件不包含默认注册信息。如果您看到有关缺少租户端点或应用程序 ID 的错误，请使用密钥或 [Delino Console](/zh-Hans/guide/getting-started/console)。

如果您已有已注册的 Logto 租户和应用程序，可通过 `DELINO_LOGTO_ENDPOINT` 和 `DELINO_LOGTO_APP_ID` 指定要使用的注册信息。请按照 `delino login` 提供的指引在浏览器中完成操作。`delino whoami` 会离线读取已保存的登录信息，不会验证 API 密钥或当前的访问权限。`delino logout` 会删除登录信息并尝试撤销此次登录，但不会撤销 API 密钥。请在签发密钥的产品中撤销这些密钥。

编写脚本时，可以尝试使用 `delino version --output json`。通用命令支持在命令名后添加以下选项：`--output text` 或 `--output json`、`--no-color`、`--verbose` 和 `--help`。结果写入标准输出。提示、警告和错误写入标准错误。退出码 0 表示成功，1 表示失败，2 表示用法错误，130 表示操作中断。各产品的命令有各自的选项和退出码。
