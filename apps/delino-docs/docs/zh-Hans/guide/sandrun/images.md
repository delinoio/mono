# 运行器镜像

运行器从 OwnSand 镜像启动。镜像必须包含工作所需的工具，因为每个运行器启动时都会创建一个新沙箱，工作结束后 SandRun 会将其删除。

运行器配置文件有两种可选的镜像来源：

- **客户机操作系统的 OwnSand 基础镜像**：你在设备上安装的镜像。
- **OwnSand 模板**：安装好工具后保存的沙箱磁盘。

你为 OwnSand 构建的 Linux 基础镜像仅包含 BusyBox。它足以用于测试开发会话，但无法满足 GitHub Actions 作业、智能体会话或常规构建的需求。请先[提供更大的 Linux 镜像](/zh-Hans/guide/ownsand/larger-linux-image)，例如 Debian 或 Ubuntu 镜像。然后通过模板添加所需的工具。

## 各类工作的要求

所有运行器都需要访问互联网。SandRun 创建的每个沙箱都允许出站网络访问。

| 工作类型            | 镜像必须包含                                                                                                                               | 缺失时由 SandRun 安装                                   |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------- |
| GitHub Actions 作业 | `/bin/sh`、`curl` 或 `wget`、支持 gzip 的 `tar`、`sha256sum` 或 `shasum`。在 Linux 上：GitHub Actions 运行器支持的发行版及其软件包管理器。 | 安装在 `/opt/actions-runner` 中的 GitHub Actions 运行器 |
| Cursor              | `/bin/sh`、`curl`、`bash`                                                                                                                  | Cursor CLI（`agent`）                                   |
| Devin               | `/bin/sh`、`git`、`curl`、`bash`                                                                                                           | Devin CLI（`devin`）                                    |
| 开发会话            | `/bin/sh`、`tar`、`xargs` 以及项目所需的工具                                                                                               | 不安装任何程序                                          |

- 如果镜像的 `/opt/actions-runner` 中已有 GitHub Actions 运行器，SandRun 会直接使用它。对于位于 `PATH` 或 `~/.local/bin` 中的 `agent` 和 `devin`，也是如此。
- SandRun 会在每次运行器启动时安装这些程序。如果镜像中已包含这些程序，运行器的启动速度会更快，也无需依赖下载。
- 只有当 SandRun 必须安装智能体程序时，智能体才需要 `curl` 和 `bash`。供应商提供的安装程序还会使用 `tar`、`mktemp` 和 `sha256sum` 等常用命令。
- Cursor 启动时不需要 `git`，但其智能体需要使用 `git` 克隆仓库。
- 对于 GitHub Actions，GitHub 支持的 Linux 发行版包括 Debian 10、Ubuntu 20.04、Fedora 29 和 Red Hat Enterprise Linux 8 或更高版本。Alpine Linux 不在支持列表中。

## 运行器的特性

- 在 Linux 和 macOS 客户机中，命令、作业和会话均以 `root` 身份运行。某些工具（例如 Homebrew）拒绝以 `root` 身份运行。请在脚本中使用其他用户身份运行这些工具。
- Linux 客户机没有 `systemd` 等服务管理器。安装的服务不会自动启动。请在作业或会话中启动服务。
- SandRun 不会安装或启动 Docker。GitHub Actions 的容器作业、服务容器和 Docker 操作都需要 Docker，因此除非你已使用自己的镜像测试过这些功能，否则请勿使用。
- 镜像的架构必须与设备匹配。`amd64` 模板无法在 `arm64` 设备上运行。

## 创建模板

你需要使用 [OwnSand CLI](/zh-Hans/guide/ownsand) 或 OwnSand 控制台，并准备一个 OwnSand API 密钥。以下命令使用 Debian 或 Ubuntu 基础镜像。

1. 创建沙箱。在满足需求的前提下，尽量使用最小的磁盘，因为运行器配置文件指定的磁盘不能小于模板的磁盘。

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. 安装工具。此示例添加了智能体和 C 或 C++ 构建所需的工具。

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. 可选：安装智能体程序，以加快运行器的启动速度。此示例安装 Cursor CLI。

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsS https://cursor.com/install | bash'
   ```

4. 保存快照并复制其 ID。重复执行第二条命令，直到状态变为 `SNAPSHOT_STATE_READY`。

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. 如果有多台设备用于此项工作，请导出快照。如果不导出，只有存有该快照的设备才能从中启动运行器。

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand 对导出的快照收取存储费用。导出的快照可用于操作系统和架构相同的设备。

6. 创建模板，并从输出中复制其 ID：

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. 删除沙箱：

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. 在 SandRun 控制台中创建或编辑运行器配置文件。在**来源**中选择 **OwnSand 模板**，然后输入**模板 ID**。

连接处于活动状态时，SandRun 会在你保存配置文件时检查模板。如果模板不存在或客户机操作系统不匹配，SandRun 会拒绝该模板。

**警告：** 使用模板的每个作业或会话都可以访问模板中的所有内容。请勿在模板中保存长期有效的凭据。如果某个工具需要凭据，请使用权限尽可能小的凭据。

## macOS 模板

- 先在 Mac 上构建 macOS 基础镜像。[OwnSand 指南](/zh-Hans/guide/ownsand)介绍了具体方法。
- 一台 Mac 最多可同时运行两个 macOS 沙箱。这是 Apple 的限制，非 SandRun 创建的沙箱也计入其中。
- OwnSand 最多只能同时运行一个具有相同 macOS 来源的沙箱。从同一个 macOS 沙箱创建的所有沙箱和模板都具有相同的来源。因此，使用 macOS 模板的配置文件一次只能运行一个运行器，即使你有多台 Mac 也是如此。
- 创建模板后，请删除源沙箱。只要源沙箱仍然存在，就无法从该模板启动任何运行器。

要同时运行两个 macOS 运行器，请使用基础镜像作为来源，或从另一个沙箱创建第二个模板，并在第二个配置文件中使用该模板。

## 更新镜像

1. 使用 `ownsand sandbox create --template <template-id>` 从当前模板创建沙箱。
2. 更新工具，保存新快照并创建新模板。
3. 更改运行器配置文件中的**模板 ID**。

已启动的运行器继续使用旧镜像。新运行器使用新镜像。最后一个使用旧镜像的运行器结束运行后，请在 OwnSand 中删除旧模板及其快照。

## 测试镜像

如果运行器启动失败，SandRun 会将其删除，因此你无法对其进行检查。请改在 OwnSand 中测试镜像。从模板创建一个沙箱，为其分配与配置文件相同的资源，然后运行工作所需的命令：

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

该命令会输出各个工具的路径、系统架构和 GitHub 的 HTTP 状态。如果某个工具的路径未显示，说明你需要安装该工具。
