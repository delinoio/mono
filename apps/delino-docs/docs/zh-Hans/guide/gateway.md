# Delino Gateway

Delino Gateway 是一个自托管的 AI 网关。您的应用使用工作区密钥和模型别名调用一个端点。您可以更改别名背后的模型、提供商或凭据，而无需更改应用。

**Delino Gateway 目前是开发预览版**。请先使用模拟提供商，并在启用会产生费用的提供商之前阅读[运维指南](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md)。

## 安装网关

1. 打开 [Delino Gateway 发行版](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)页面。
2. 下载适用于 `amd64` 或 `arm64` 的 `delino-gateway-v<version>-linux-<arch>.tar.gz`。
3. 将文件与 `SHA256SUMS` 中的对应条目进行比较。
4. 解压归档文件，并将 `delino-gateway` 放入 `PATH`。

该可执行文件包含服务器、命令行工具和 Web 控制台。

## 启动网关

您需要一个专用的 PostgreSQL 数据库，以及一个可以创建表的数据库角色。

1. 将 `DATABASE_URL` 设置为数据库的连接 URL。
2. 使用 `openssl rand -base64 32` 创建安装密钥，并将其设置为 `MASTER_KEY`。请将密钥保存在密钥管理工具中。如果丢失密钥，您将无法读取已存储的数据。
3. 创建所有者并启动服务器。密码长度必须为 12 到 1024 字节。

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. 打开 `http://127.0.0.1:8080` 并登录 Web 控制台。

在允许远程访问之前，请在网关前面部署 TLS 端点。

## 发送测试请求

此示例使用模拟提供商，因此不需要提供商账户，也不会产生费用。您需要 `curl` 和 `jq`。

1. 在第二个终端中登录，并将会话保存在环境变量中：

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. 添加模拟提供商、别名 `coding` 和工作区密钥：

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. 通过兼容 OpenAI 的端点调用该别名：

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

控制台会显示该请求、所选模型以及对提供商的尝试。

## 连接提供商

网关接受 OpenAI、Anthropic 和 Gemini 的原生请求格式。要使用真实的提供商，请注册其端点和凭据，设置支出限额，然后替换别名的模拟路由。相关命令请参阅[提供商设置](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider)。调用真实的提供商可能会产生该提供商的费用。

## 使用 Gateway Cloud

Delino Gateway Cloud 是一个托管的预览版，提供两种模式：

- **托管推理**：Delino 运行网关，您提供自己的提供商凭据。
- **混合模式**：您的安装环境运行请求，您在 Gateway Cloud 中管理其策略。

您直接向模型提供商付费。在预览期间，Gateway Cloud 不收取额外费用。设置方法请参阅 [Gateway Cloud 指南](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md)。
