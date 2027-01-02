# 设置计算机

在 macOS 或 Windows 上使用**我的计算机**运行任务，您可以选择是否使用聊天功能。如果您无法运行 Linux 虚拟机或此计算机已属于其他组织，请选择**仅聊天**。此选择不会影响现有的 OwnSand 服务及其作业。Linux 版应用没有**我的计算机**。它提供聊天、记忆、任务和简报，但无法设置计算机。

## 准备组织

1. 登录 [Delino Console](https://console.delino.io)。选择您希望使用其设备运行任务的组织。其他 OwnSand 成员也可以使用这些计算资源。
2. 确认您在该组织中有权访问 OwnSand、SandRun 和 SandCrew。SandRun [使用该组织的 OwnSand 设备](/zh-Hans/guide/sandrun/ownsand-link)，因此无需连接两者。设置过程不会创建团队。
3. 请所有者[关联结算账户](/zh-Hans/guide/accounts-billing#set-up-billing)。在 [Delino Accounts](https://accounts.delino.io) 中检查订阅，并确认余额大于零。设备必须由 OwnSand 所有者或管理员注册。

## 测试计算机

请手动选择组织。按照提示安装或修复 OwnSand。接受资源限制前，请先确认各项限额。新设备的默认限额为 2 个 vCPU、4,096 MiB 内存和 32 GiB 磁盘空间。设置程序会准备 Linux 镜像，并在此计算机上启动一个临时沙箱。请等待测试完成。

设置程序使用 `lino-assistant` Linux 开发会话配置文件，该配置文件允许出站网络连接，且不设最长存续时间。如果您有权限，设置程序会自动在 SandCrew 中允许使用 `lino-assistant`；否则，请让 SandCrew 所有者或管理员允许该配置文件。请在 SandCrew 中关联您自己的[智能体凭据](/zh-Hans/guide/sandcrew/setup)。如果设置中断，请先检查所选组织、设备状态、镜像和配置文件，然后重试。请勿替换无关的设备注册信息。

## 暂停或移除

暂停设备可阻止设备接收新任务，但不会停止[特定任务](/zh-Hans/guide/lino/tasks)。移除 Lino 后，OwnSand 默认会继续运行。卸载服务前，请先查看受影响的任务和本地数据，只有在确定要将其移除时才确认卸载。
