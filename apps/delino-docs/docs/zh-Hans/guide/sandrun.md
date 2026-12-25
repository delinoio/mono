# SandRun

SandRun 在 OwnSand 组织的设备上运行 GitHub Actions 作业、编码智能体会话和开发会话。每个作业或会话都会获得一个新的沙箱。工作结束后，SandRun 会删除该沙箱。

## 工作类型

| 工作                | 启动方式                                                 |
| ------------------- | -------------------------------------------------------- |
| GitHub Actions 作业 | 工作流作业使用运行器配置的标签。                         |
| 智能体会话          | Claude Code、Cursor 或 Devin 为会话请求运行器。          |
| 开发会话            | 成员或编码智能体创建沙箱，以便在另一个系统上构建和测试。 |

所有工作都在一个队列中等待。当设备有空闲容量时，SandRun 会先启动优先级最高的请求。

此版本的 SandRun 有以下限制：

- 运行器使用 Linux 或 macOS。Windows 运行器不可用。
- GitHub Actions 作业需要 github.com 上的 GitHub 组织。不支持个人账户的仓库。
- 智能体会话需要包含自托管运行器的供应商套餐。OpenAI Codex 会话不可用。

## 准备沙箱镜像

您为 OwnSand 构建的 Linux 基础镜像太小，不适合 SandRun 的工作。您的运行器需要包含更多软件的镜像：

- **GitHub Actions 作业和智能体会话**：使用带有软件包管理器、`curl` 或 `wget`、`tar` 和 `sha256sum` 的 Linux 发行版。运行器启动时，SandRun 会安装运行器程序。
- **开发会话**：安装项目构建和测试所需的工具。

首先，[提供更大的 Linux 镜像](/zh-Hans/guide/ownsand)。然后创建沙箱，在其中安装工具，保存快照，并从该快照创建模板。创建运行器配置时，选择 **OwnSand 模板**作为来源，并输入模板 ID。

## 设置 SandRun

1. [将设备添加到 OwnSand](/zh-Hans/guide/ownsand)。在 OwnSand 控制台的 **API 密钥**中创建密钥。
2. 登录 [SandRun 控制台](https://sandrun.delino.io)并创建组织。
3. 打开**集成**并选择**关联 OwnSand**。输入 OwnSand 组织 ID 和 API 密钥。
4. 在同一页面上，为 GitHub Actions 作业选择**连接 GitHub**，或为智能体会话选择**创建智能体集成**。开发会话两者都不需要。
5. 打开**运行器配置**并创建一个配置。它设置工作类型、操作系统、资源和优先级。

## 运行 GitHub Actions 作业

配置的标签由 `sandrun-` 加上配置名称组成。对于名为 `linux-build` 的配置，请在工作流中使用以下标签：

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

每个作业只能使用一个 SandRun 标签。您可以添加 `self-hosted`，但 SandRun 会忽略带有其他标签的作业。

## 使用开发会话

1. 为开发会话创建运行器配置。
2. 在 SandRun 控制台的 **API 密钥**中创建个人密钥。该密钥仅适用于开发会话。
3. 安装 [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)，并将密钥提供给它：

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. 创建会话，将当前目录复制到会话中，然后运行命令：

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. 下载您需要的结果，然后删除会话：

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## 连接编码智能体

SandRun CLI 包含一个 MCP 服务器。借助它，您计算机上的编码智能体可以创建开发会话、复制文件，并在另一个操作系统上运行命令。请从已设置 `SANDRUN_API_KEY` 的 shell 中启动智能体，并将以下服务器添加到智能体的 MCP 配置中：

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

配置文件的名称和格式因智能体而异。

## 费用

此版本的 SandRun 不收费。对于 SandRun 创建的沙箱，OwnSand 按其常规[使用价格](/zh-Hans/guide/accounts-billing)收费。
