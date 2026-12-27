# Docker Compose

`delino-gateway init` 会为单台主机生成一个完整的安装实例，包括 PostgreSQL、网关和随机生成的安装实例密钥。如果您没有 PostgreSQL 服务器，请使用此命令。

## 开始之前

- 安装带有 Compose 2 或更高版本的 Docker，以及 Bash。
- [安装可执行文件](/zh-Hans/guide/gateway/installation#archive)，或按照下一节的说明使用容器镜像。需要 0.3.0 或更高版本。

## 创建安装实例 {#create}

1. 生成文件。此命令会创建目录 `delino-gateway`：

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   如果没有可执行文件（例如在 macOS 上），请使用容器镜像运行相同的命令：

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. 启动服务并等待网关就绪：

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. 创建所有者账号，只需执行一次。密码长度必须为 12 至 1024 字节。

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. 打开 `http://127.0.0.1:8080` 并登录。

AI 智能体可以执行前两个步骤，但不得读取 `.env` 文件。密码必须由人手动输入。

## 文件 {#files}

| 文件           | 内容                                                             |
| -------------- | ---------------------------------------------------------------- |
| `compose.yaml` | PostgreSQL 和与命令版本相同的网关镜像。网关监听 `127.0.0.1`。    |
| `.env`         | 随机生成的安装实例密钥和数据库密码。只有当前用户可以读取此文件。 |
| `.gitignore`   | 让 Git 忽略 `.env`。                                             |

**警告：** 请在密钥管理器中保存一份 `.env` 的副本，并与数据库备份分开存放。如果丢失此文件，任何人都将无法再读取已存储的数据。

`init` 绝不会覆盖已有文件。如果安装实例已存在，命令会列出其中的文件。如果 `compose.yaml` 和 `.env` 中只有一个存在，命令会停止执行并提示您恢复另一个文件。如果目录中存在其他 Compose 项目，或 `.gitignore` 没有排除 `.env`，命令也会停止执行。

## 选项 {#options}

| 选项            | 默认值             | 说明                                                               |
| --------------- | ------------------ | ------------------------------------------------------------------ |
| `--image <ref>` | 已发布的同版本镜像 | 网关镜像。如果使用从源代码自行构建的可执行文件，则必须指定此选项。 |
| `--port <port>` | `8080`             | `127.0.0.1` 上的端口。                                             |
| `--dry-run`     | 关闭               | 显示文件名、镜像和地址，不写入任何内容。                           |
| `--json`        | 关闭               | 以 JSON 格式输出结果。结果中不包含机密信息。                       |

## 管理安装实例 {#operate}

请在包含 `compose.yaml` 的目录中运行以下命令。

- **设置：** 将其他[设置](/zh-Hans/guide/gateway/settings)（例如 `REQUEST_TTL`）添加到 `gateway` 服务的 `environment` 映射中。首次启动后，请勿更改 `MASTER_KEY`、数据库密码或项目的 `name`。
- **备份：** 备份数据库，并将备份文件与 `.env` 分开存放。恢复时两者缺一不可。

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **升级：** 阅读[升级](/zh-Hans/guide/gateway/backup-upgrade#upgrade)说明并做好备份。然后更改 `gateway` 服务的镜像标签，并运行 `docker compose up -d --wait`。保持 PostgreSQL 的主版本不变。
- **远程访问：** 网关端口仅接受来自本机的连接。请在网关前部署 [TLS 端点](/zh-Hans/guide/gateway/deployment#tls)。PostgreSQL 没有对外开放的端口。
- **移除：** `docker compose down` 会保留数据。`docker compose down --volumes` 会永久删除数据库。

## 后续步骤

- 按照[快速入门](/zh-Hans/guide/gateway/quickstart)配置模拟模型并发送第一个请求。从控制台或 CLI 对应的章节开始。
- 按照[提供商和密钥](/zh-Hans/guide/gateway/providers)连接真实的提供商。
- 通过[自有账号池](/zh-Hans/guide/gateway/account-pools)连接您的 AI 订阅。
- 按照[使用 AI 智能体运维](/zh-Hans/guide/gateway/ai-agents)让智能体管理安装实例。
