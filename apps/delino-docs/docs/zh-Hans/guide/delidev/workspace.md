# 在 DeliDev 中工作

## 回复智能体

**收件箱**列出需要您提供输入、正在暂停或已暂停的 SandCrew 会话。打开会话即可阅读消息、查看工具调用和文件更改，并响应待处理的权限请求。发送消息或提交审批决定即可[恢复已暂停的会话](/zh-Hans/guide/sandcrew/sessions)。智能体等待权限审批时，您也可以选择**停止**。

**会话**仅显示您的会话。选择**新建会话**，选择 Claude Code 或 OpenAI Codex 以及一个允许使用的配置文件，然后输入第一条消息。DeliDev 启动会话时会启用自动审批。请先[检查沙箱可以读取哪些内容](/zh-Hans/guide/sandcrew/secrets)。如果没有可用的配置文件，请参阅 [SandCrew 设置指南](/zh-Hans/guide/sandcrew/setup)。

## 查看运行记录

打开**运行记录**即可查看 SandRun 请求，包括已结束的请求。要取消排队中的请求，请选中该请求并确认取消。这样可阻止 SandRun 为该请求分配运行器。如果是 GitHub Actions 作业，还需在 GitHub 中取消该作业。请参阅[管理队列](/zh-Hans/guide/sandrun/queue)。

## 管理沙箱

打开**环境**即可查看设备和 [OwnSand 沙箱](/zh-Hans/guide/ownsand/sandboxes)。选择运行中的沙箱可将其暂停，选择已暂停的沙箱可将其恢复。请在**会话**中管理编程会话，而不是在沙箱列表中管理。

## 查找未显示的组织

请核对您的账户，并请组织所有者授予您访问该视图所需的[产品权限](/zh-Hans/guide/getting-started/console)。从工作区打开 Delino Console 时，您会进入所选组织。如果未选择组织，点击产品链接会打开您的个人组织。如果看到的团队与预期不符，请检查浏览器中登录的账户。
