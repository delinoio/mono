# 设置 SandCrew

设备、运行器配置文件和会话应使用同一个组织。SandCrew 向 SandRun 请求开发会话。SandRun 使用 OwnSand 的可用容量，无需成员复制 OwnSand API 密钥。

## 准备组织

1. 在 [Delino 控制台](/zh-Hans/guide/getting-started/console)中，选择您的个人组织或创建团队。所有者为每位用户授予 **SandCrew** 访问权限。为负责管理 SandCrew 设置的人员授予产品管理员权限。会话用户无需拥有浏览团队设备的权限。
2. 请 OwnSand 管理员[关联结算账户并添加设备](/zh-Hans/guide/ownsand/quickstart)。确认设备已在线，且有足够的可用容量来运行您需要的客户机。
3. 在 SandRun 中，为**开发会话**[创建运行器配置文件](/zh-Hans/guide/sandrun/profiles)，选择 Linux 或 macOS 客户机，且不设置最长存续时间。Windows 客户机不支持所需的仅允许出站连接的网络。GitHub Actions 配置文件无法用于运行会话。
4. 以所有者或 SandCrew 管理员身份，在 SandCrew 中打开**组织设置**。在**允许使用的运行器配置**下，选择该配置文件并保存。默认情况下，不允许运行任何配置文件。

## 连接智能体

在**设置**中添加[您的供应商凭据](/zh-Hans/guide/sandcrew/secrets)，或请 SandCrew 管理员在**组织设置**下设置共享凭据。打开**新建会话**，选择该供应商。确认该配置文件可用，且表单不再要求提供凭据。

Delino 不对 SandCrew 单独收取使用费。组织需支付 [OwnSand 使用费](/zh-Hans/guide/accounts-billing/prices)。有关模型费用，请查看您提供的供应商账户的相关条款。

## 设置空闲和保留期限

在**组织设置**中，将暂停延迟设为 1 至 1,440 之间的整数分钟（默认 10 分钟）。将已暂停会话的保留期限设为 1 至 365 之间的整数天（默认 30 天），或选择**无限期**。延迟从智能体开始等待输入时算起，智能体工作期间不计时。

缩短保留期限可能会使已暂停的会话提前结束。延长保留期限不一定会推迟已显示的删除时间。请查看会话列表，并[在该时间之前保存工作成果](/zh-Hans/guide/sandcrew/sessions)。
