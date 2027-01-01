# SandFlow

SandFlow 按顺序执行命令、与智能体对话并做出决策。如果您希望智能体选择下一步操作，请使用目标模式。如果您需要指定执行顺序或使用可供检查的决策规则，请使用 TypeScript。

## 运行第一个工作流

1. 如需处理个人事务，请打开 [SandFlow](https://console.delino.io/products/sandflow)；如需处理团队事务，请在 [Delino 控制台](https://console.delino.io)中选择团队。请向所有者申请产品访问权限。只有当组织已关联到订阅有效且有可用预付额度的结算账户时，SandFlow 才会启动运行，因此请先[设置结算](/zh-Hans/guide/accounts-billing#set-up-billing)。每个成功的命令、智能体、后续轮次、沙箱配置、沙箱执行或快照步骤收取 1 积分，归档运行历史存储每 GiB 每 730 小时收取 30 积分。使用在 OwnSand 中有可用容量的 [Linux 开发会话配置文件](/zh-Hans/guide/sandrun/profiles)。如需使用智能体，请[允许使用该配置文件并连接供应商](/zh-Hans/guide/sandcrew/setup)。
2. 选择**新建**。为工作流命名，选择目标模式，然后选择配置文件和智能体。输入“报告运行器的操作系统”作为目标，输入“仅使用 uname -s”作为约束条件。
3. 保持无人值守委派关闭，并将两个触发器都留空。选择**保存**。输入 `{}` 作为 JSON 输入，然后选择**开始运行**。
4. 打开运行记录，检查提议的操作，仅批准符合预期的命令。在时间线中查看输出。如果您拒绝提议，系统会跳过该批操作，并将决定反馈给管理器。

在所选组织中，工作流、记忆和历史记录仅您本人可见，即使是产品管理员也无法查看。工作流使用您的权限和组织的设备执行任务。关闭标签页不会停止运行。

- [编写 TypeScript 工作流](/zh-Hans/guide/sandflow/typescript)，明确定义决策和并行步骤。
- 为周期性任务[配置触发器和记忆](/zh-Hans/guide/sandflow/triggers)。
- [检查和恢复运行](/zh-Hans/guide/sandflow/runs)，避免重复执行已完成的操作。
