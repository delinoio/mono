# 快速入门

本指南介绍如何在您的计算机上启动网关，并通过模拟提供商发送请求。模拟提供商返回固定的响应，因此不需要提供商账号，也不会产生费用。

## 开始之前

- [安装](/zh-Hans/guide/gateway/installation) `delino-gateway`。
- 安装 `curl` 和 `jq`。
- 准备一个空的 PostgreSQL 数据库。用于测试时，使用容器即可：

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  此数据库允许无密码连接。请仅将其用于本次测试。

本页中的命令适用于 Bash。

## 启动网关

1. 在第一个终端中，设置数据库 URL 和新的安装实例密钥：

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   请保持此终端打开。如果使用其他密钥重新启动网关，网关将无法读取数据库。

2. 创建所有者账号。密码长度必须为 12 到 1024 字节。

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. 启动服务器：

   ```bash
   delino-gateway serve
   ```

   终端会显示 `gateway started address=127.0.0.1:8080`。

## 在控制台中配置模拟模型

1. 打开 `http://127.0.0.1:8080`。使用 `owner@example.org` 和您的密码登录。登录后会打开**概览**页面。
2. 打开**提供商**，选择**添加模拟提供商**。输入名称 `demo`，然后选择**添加模拟提供商**。
3. 打开**别名**，选择**绑定别名**。输入以下值，然后选择**绑定别名**：

   | 字段                       | 值        |
   | -------------------------- | --------- |
   | **别名名称**               | `coding`  |
   | **提供商名称**             | `demo`    |
   | **上游模型**               | `demo-v1` |
   | **上下文限制（Token 数）** | `8192`    |
   | **此模型免费**             | 已选中    |

4. 打开**虚拟密钥**，选择**签发虚拟密钥**。输入名称 `local-demo`，然后选择**签发虚拟密钥**。
5. **请立即复制令牌**对话框会显示令牌。请立即复制，网关不会再次显示它。

下一节用命令行工具完成相同的步骤。两种方法任选其一。

## 使用 CLI 配置模拟模型

1. 在第二个终端中登录。以下命令会将会话信息保存在环境变量中。

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. 添加提供商和别名。每条命令都会输出已保存的对象。

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. 签发虚拟密钥，并将令牌保存在变量中：

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   如果您已在控制台中创建密钥，请改用以下命令，并粘贴令牌：

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## 发送请求

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

模拟提供商返回以下响应：

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

虽然应用发送的是 `coding`，但响应中的模型是 `demo-v1`。

## 查看请求

在控制台中，打开**请求**并选择该请求。页面会显示别名、选定的模型、状态以及每次尝试的详情。

使用 CLI 列出请求：

```bash
delino-gateway rpc request.list
```

该请求也会作为模拟流量显示在指标中。**用量**页面仍为空，因为网关不会记录模拟请求的用量或费用。

## 无需修改应用即可更换模型

将同一别名绑定到另一个模型，然后再次发送相同的请求：

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

现在，响应中包含 `"model":"demo-v2"`。

## 清理

1. 会话将在 12 小时后过期。如需提前结束会话，请在控制台中选择**退出登录**。对于第二个终端中的会话，请使用 `delino-gateway rpc session.list` 和 `session.revoke`。
2. 清除终端中的凭据：

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. 在第一个终端中，按 Ctrl+C 停止服务器。
4. 如果使用了测试数据库，请将其移除：

   ```sh
   docker rm -f gateway-db
   ```

## 后续步骤

- [提供商和密钥](/zh-Hans/guide/gateway/providers)介绍如何连接真实的提供商。
- [连接应用程序](/zh-Hans/guide/gateway/applications)介绍 SDK 的配置方法。
- [连接编程智能体](/zh-Hans/guide/gateway/applications#coding-agents)介绍如何配置 Claude Code、Codex 或 OpenCode。
- [策略和预算](/zh-Hans/guide/gateway/policies)介绍如何在产生费用之前设置限制。
