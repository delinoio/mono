# 安装

只需安装一个可执行文件，其中包含服务器、Web 控制台和命令行工具。你可以使用 Linux 压缩包、容器镜像或源代码进行安装。

如果你有 Docker 但没有 PostgreSQL 服务器，请改用 [Docker Compose](/zh-Hans/guide/gateway/docker-compose)。它会为你创建数据库并生成安装密钥。

## 开始之前

你需要：

- 一台配备 `amd64` 或 `arm64` 处理器的 Linux 主机，或一个能运行 Linux 容器的系统。
- 一个仅供网关使用的 PostgreSQL 数据库，以及一个能在该数据库中创建表的数据库角色。
- 用于生成安装密钥的 `openssl`。

你不需要 Delino 账号。

## 使用 Linux 压缩包安装 {#archive}

1. 打开 [Delino Gateway 发布页面](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)，选择一个版本。
2. 下载适用于 `amd64` 或 `arm64` 的 `delino-gateway-v<version>-linux-<arch>.tar.gz`，以及同一版本的 `SHA256SUMS`。
3. 校验下载的文件：

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. 解压压缩包并安装可执行文件：

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. 检查安装结果。该命令会输出版本号，例如 `Version: v0.2.1`。

   ```sh
   delino-gateway version
   ```

压缩包中还包含 `LICENSE`、`NOTICE` 和 `THIRD_PARTY_NOTICES`。如果你将可执行文件分发给他人，请保留这些文件。

## 使用容器镜像

镜像中包含相同的可执行文件。Docker 会自动选择架构。

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- 入口点为 `delino-gateway`，默认命令为 `serve`。
- 容器会监听所有网络接口的 8080 端口，因为镜像将 `ADDR` 设为 `:8080`。
- 进程以用户 ID 65532 运行，不需要可写卷。

请始终指定版本。要更改版本，请按照[升级步骤](/zh-Hans/guide/gateway/backup-upgrade#upgrade)操作。

## 从源代码构建 {#build}

对于没有预编译发行包的系统（如 macOS），请使用此方法。你需要 Git、Go 1.26.1 或更高版本、Node.js 24 和 pnpm 10.26.2。

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/delino-gateway
go install -tags=gateway_console ./oss/gateway/cmd/delino-gateway
```

将 Go 的可执行文件目录添加到 `PATH`。`go env GOPATH` 会输出该目录的父目录；可执行文件位于其下的 `bin` 目录中。

如果不指定 `-tags=gateway_console`，可执行文件将仅包含 API 和命令行工具。访问其网页时，服务器会返回状态码 503 和文本 `This Gateway build includes the API and CLI only.`。从源代码构建的可执行文件显示的版本为 `dev`。

## 生成安装密钥 {#master-key}

网关使用一个密钥（即安装密钥）加密其存储的状态数据。每个安装实例只需生成一次：

```sh
openssl rand -base64 32
```

将生成的值保存在密钥管理器中，并通过 `MASTER_KEY` 将其提供给每个网关进程。

**警告：** 如果丢失安装密钥，任何人都无法读取已存储的状态数据。网关无法为现有安装实例更换密钥。

## 创建所有者账号 {#bootstrap}

1. 从密钥管理器中获取数据库 URL 和安装密钥，并通过环境变量提供这两个值。要在 Bash 中手动输入，请运行：

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   数据库 URL 的格式为 `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`。如果数据库位于同一台主机上且不使用 TLS，请使用 `sslmode=disable`。

2. 创建所有者账号。密码长度必须为 12 到 1024 字节。

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   如果使用容器镜像，请通过管道将密码传递给同一个镜像：

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

该命令会创建数据库表、所有者账号，以及一个组织、一个团队和一个工作区，后三者均命名为 `Default`。该命令还会输出一个个人会话，这是一种凭据。上述示例会丢弃该凭据。

每个数据库只能运行一次 `bootstrap`。再次运行时，命令会失败并显示 `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login`。

## 启动服务器

```sh
delino-gateway serve
```

如果使用容器镜像：

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

服务器会将 `gateway started` 写入标准错误输出。然后访问 `http://127.0.0.1:8080`，即可打开**登录 Delino Gateway** 页面。

在容器内，`localhost` 指的是容器本身。请使用容器可以访问的数据库地址。

默认情况下，服务器仅接受来自同一台主机的连接。在允许其他主机连接之前，请阅读[部署](/zh-Hans/guide/gateway/deployment)。

## 后续步骤

- [快速入门](/zh-Hans/guide/gateway/quickstart)介绍如何发送第一个请求。
- [设置参考](/zh-Hans/guide/gateway/settings)列出了所有环境变量。
