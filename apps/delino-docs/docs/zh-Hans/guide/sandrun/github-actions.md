# GitHub Actions

SandRun 在您的设备上运行 GitHub Actions 工作流中的作业。当 GitHub 将带有 SandRun 标签的作业加入队列时，SandRun 会启动一个新沙箱，将其注册为仅运行一个作业的自托管运行器，并在作业结束后删除该沙箱。

## 开始之前

您需要具备以下条件：

- 在 github.com 上拥有一个 GitHub 组织，以及一个对该组织具有管理员访问权限（例如组织所有者）的 GitHub 账号。SandRun 仅为此类账号连接该组织。不支持个人账号和 GitHub Enterprise Server。
- Delino 组织的 SandRun 管理员权限，以及该组织中的 OwnSand 设备。请参阅[使用 OwnSand 设备](/zh-Hans/guide/sandrun/ownsand-link)。
- 一个满足 [GitHub Actions 作业要求](/zh-Hans/guide/sandrun/images)的镜像。BusyBox 基础镜像不满足这些要求。
- 一个订阅有效、有可用预付额度并已关联您的 Delino 组织的结算账户。每个在 SandRun 运行器上启动的作业收取 5 积分。请参阅[设置结算](/zh-Hans/guide/accounts-billing#set-up-billing)。

## 连接 GitHub 组织

1. 在 [SandRun 控制台](https://console.delino.io/products/sandrun)中，打开**集成**并选择**连接 GitHub**。
2. 在 GitHub 中，选择组织。选择所有仓库，或仅选择需要由 SandRun 运行作业的仓库。安装应用并批准请求。
3. GitHub 会跳转回 SandRun 控制台，控制台会关联该应用安装。如果控制台提示您选择组织，请选择开始操作时所在的 SandRun 组织，然后选择**关联安装**。

**集成**页面的 **GitHub** 部分会显示该组织及其运行器组，组织状态为**正常**。

通过**连接 GitHub** 打开的链接仅可使用一次，有效期为 10 分钟。如果链接已失效，请从**集成**页面重新开始操作。一个 GitHub 组织只能关联一个 SandRun 组织。一个 SandRun 组织可以连接多个 GitHub 组织。

该应用具有以下权限：

| 权限                     | 用途                                                               |
| ------------------------ | ------------------------------------------------------------------ |
| 组织，自托管运行器：写入 | 创建和移除运行器、列出运行器组，以及在连接时检查您的管理员访问权限 |
| 仓库，Actions：读取      | 在作业加入队列、开始或结束时接收事件                               |
| 仓库，元数据：读取       | GitHub 要求所有应用都具有此权限                                    |

该应用无法读取您的代码。与其他运行器上的作业一样，作业通过自己的 `GITHUB_TOKEN` 获取仓库访问权限。

## 选择仓库

只有同时满足以下两个条件，作业才会在 SandRun 中运行：

- GitHub App 已安装到该仓库。否则，SandRun 无法收到该作业的相关事件。您可以在 GitHub 的应用设置中更改所选仓库。
- 运行器组允许该仓库使用组内的运行器。除非您选择其他组，否则 SandRun 会将运行器注册到 **Default** 组。

要使用其他运行器组，请先在 GitHub 中创建该组。只有 GitHub 的 Team 和 Enterprise 套餐允许创建更多运行器组。然后打开**集成**，选择**更改运行器组**并选择相应的组。更改后启动的运行器会使用新组。

## 创建运行器配置

1. 打开**运行器配置**并选择**创建运行器配置**。
2. 将**工作负载类型**设为 **GitHub 作业**，然后填写其他字段。有关各字段的说明，请参阅[运行器配置](/zh-Hans/guide/sandrun/profiles)。
3. 保存配置。列表中会显示用于 `runs-on` 的标签及其复制按钮。

标签由 `sandrun-` 和配置名称组成。请将**最大 TTL**设置得比耗时最长的作业更长。沙箱一旦达到此时限，即使作业尚未完成也会停止。

## 在工作流中使用标签

以名为 `linux-build` 的配置为例：

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  test:
    runs-on: sandrun-linux-build
    timeout-minutes: 60
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

`runs-on` 的使用规则：

- 必须且只能使用一个 SandRun 标签。可以添加 `self-hosted`，例如 `runs-on: [self-hosted, sandrun-linux-build]`。
- 不要添加其他标签，例如 `linux` 或 `x64`。SandRun 会忽略带有这些标签的作业，作业会一直在 GitHub 中排队。
- 标签必须对应现有配置的名称。SandRun 会忽略所有其他名称。

要在两个系统上运行同一个作业，请在矩阵中使用这些标签：

```yaml
jobs:
  build:
    strategy:
      matrix:
        runner: [sandrun-linux-build, sandrun-macos-build]
    runs-on: ${{ matrix.runner }}
    steps:
      - uses: actions/checkout@v6
      - run: ./build.sh
```

## 作业运行时的状态变化

1. GitHub 将作业显示为排队中。SandRun 的**概览**和**请求**页面会显示一个状态为**排队中**的请求，以及仓库和作业名称。
2. SandRun 创建沙箱并启动运行器程序。**运行器**页面会依次显示**创建中**、**准备中**和**等待任务**。如果镜像中没有运行器程序，首次启动会耗时更长，因为 SandRun 需要安装该程序。
3. GitHub 将作业分配给运行器。请求状态变为**运行中**，运行器状态变为**忙碌**。运行器在 GitHub 中的名称由 `sandrun-` 和运行器 ID 组成。
4. 作业结束。无论作业成功还是失败，请求状态都会变为**已结束**，结束原因为**已完成**。您可以在 GitHub 中查看作业日志和结果。

为作业选择运行器的是 GitHub，而不是 SandRun。当两个带有相同标签的作业都在等待时，SandRun 为其中一个作业启动的运行器可能会接到另一个作业。SandRun 会为每个等待中的作业启动一个运行器，因此每个作业都能分配到运行器。

## 取消、时限和重新运行

| 事件                                  | 结果                                                                                                                                               |
| ------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| 您在作业等待时取消工作流              | 请求以状态**已取消**结束。SandRun 会移除不再需要的运行器。                                                                                         |
| 您在作业运行时取消工作流              | GitHub 会停止运行器上的作业。SandRun 会删除沙箱。                                                                                                  |
| 作业达到 `timeout-minutes` 指定的时限 | GitHub 会取消作业。GitHub 的默认时限为 360 分钟。                                                                                                  |
| 请求的等待时间超过**最长排队时间**    | 请求以状态**已过期**结束。SandRun 不会为该请求启动运行器，但作业会继续在 GitHub 中排队，直到有运行器接到该作业，或 GitHub 在 24 小时后终止该作业。 |
| 管理员对等待中的请求选择**取消**      | 与上面的情况相同：作业会继续在 GitHub 中排队。请同时在 GitHub 中取消工作流。                                                                       |
| 沙箱达到**最大 TTL**，或设备失联      | 运行器消失。GitHub 与运行器断开连接后，会将作业标记为失败。                                                                                        |
| 您重新运行作业                        | GitHub 会创建一个新作业，因此 SandRun 会创建一个新请求和一个新沙箱。                                                                               |

## 在作业之间共享数据

每个作业都在新沙箱中启动。上一个作业的文件、容器和工具缓存均不可用。要在作业之间保留数据，请使用以下方法：

- 使用 `actions/cache` 和 `actions/upload-artifact` 将数据保存在 GitHub 中。
- 使用[模板](/zh-Hans/guide/sandrun/images)预置所有作业都需要的工具和依赖项。

## 需要额外设置的功能

- **容器作业、服务容器和 Docker 操作：** GitHub 仅在装有 Docker 的 Linux 系统上支持这些功能。SandRun 不会安装或启动 Docker。除非您已用自己的镜像测试过，否则请勿使用。
- **环境设置操作**（例如 `actions/setup-node`）会在每个作业中下载工具。将工具安装到镜像中可以节省这部分时间。
- **macOS 上的 Homebrew：** 作业以 `root` 身份运行，而 Homebrew 拒绝以 `root` 身份运行。请将软件包安装到镜像中。
- **Windows 作业：** 暂不支持。

## 公共仓库和分支仓库

**警告：** 来自分支仓库的拉取请求可以在自托管运行器上运行自己的代码。每个作业都使用一个新的虚拟机，无法连接到您的本地网络，但可以使用您的设备资源并访问互联网。GitHub 建议仅对私有仓库使用自托管运行器。

- GitHub 中的每个运行器组都有一项允许公共仓库使用该组的设置。除非您愿意承担风险，否则请保持关闭。
- 在 GitHub 组织的 Actions 设置中，要求来自外部贡献者的工作流必须经过审批。
- 不要将密钥等机密信息放入镜像中。作业中的所有代码都能读取这些信息。

## 暂停、卸载或断开连接

- 在 GitHub 中暂停应用后，应用安装的状态会变为**已暂停**。SandRun 会取消该应用安装下等待中的请求，并忽略新作业，直到您重新启用应用。
- 在 GitHub 中卸载应用后，应用安装的状态会变为**已删除**。选择**取消关联**即可将其从列表中移除。
- 在**集成**页面选择**取消关联**后，SandRun 会取消等待中的请求并删除等待中的运行器。忙碌的运行器上的作业仍可在 GitHub 中完成，但 SandRun 不再显示这些作业。应用仍安装在 GitHub 中。

要重新连接同一个 GitHub 组织，请先在 GitHub 中卸载应用，然后选择**连接 GitHub**。

如果您重命名了 GitHub 组织，而新运行器无法启动，请取消关联该应用安装，然后重新连接。

## 后续步骤

- [运行器镜像](/zh-Hans/guide/sandrun/images)
- [队列和运行器](/zh-Hans/guide/sandrun/queue)
- [故障排查](/zh-Hans/guide/sandrun/troubleshooting)
