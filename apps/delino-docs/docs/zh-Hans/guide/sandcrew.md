# SandCrew

SandCrew 在您组织的某台设备上使用沙箱运行 Claude Code 或 OpenAI Codex。您可以在浏览器或 [DeliDev](/zh-Hans/guide/delidev) 中发送消息、查看文件更改并回复智能体。您无需一直保持浏览器打开。

## 试用会话

1. 如果是个人使用，请打开 [SandCrew](https://console.delino.io/products/sandcrew)。如果是团队使用，请先在 [Delino 控制台](https://console.delino.io) 中选择组织。如果这是首次会话，请先[准备运行器和供应商凭据](/zh-Hans/guide/sandcrew/setup)。
2. 选择**新建会话**，选择智能体并检查运行器配置。为会话设置一个团队可见的标签。如果智能体提供多个模型或模式，请选择其中一个。
3. 将**会话机密**留空。第一条消息可以试试“创建一个名为 greeting.txt 的文件，内容为 Hello，然后向我展示更改。”启动会话。
4. 等待运行器启动。在聊天中查看工具调用和文件更改。您可以要求智能体修改，也可以选择**停止**来中断当前轮次。

**新会话会自动批准工具调用请求。** 请使用一次性工作区。其中的代码可以读取供应商凭据和所有选定的机密。在授予智能体访问其他服务的权限之前，请参阅[凭据和机密](/zh-Hans/guide/sandcrew/secrets)。

工作区初始为空。SandCrew 不会为您检出代码仓库或创建拉取请求。请告诉智能体要检出哪些内容，以及在您结束会话之前应将工作成果保存到沙箱外的什么位置。

- [管理会话](/zh-Hans/guide/sandcrew/sessions)，以更改权限、继续工作或复用会话记录。
- 如果会话无法启动或恢复，请参阅[会话故障排查](/zh-Hans/guide/sandcrew/troubleshooting)。
- [使用 SandFlow](/zh-Hans/guide/sandflow)，将智能体的工作与命令和决策结合起来。
