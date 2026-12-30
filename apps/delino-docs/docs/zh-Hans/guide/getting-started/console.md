# Delino Console

登录 [Delino Console](https://console.delino.io)，选择组织并打开产品。Delino 会自动为您创建个人组织。即使您上次使用的是团队组织，以下链接也始终会打开您的个人组织：

- [OwnSand](https://console.delino.io/products/ownsand)：管理设备和沙箱。
- [SandRun](https://console.delino.io/products/sandrun)：管理运行器配置文件、GitHub Actions 和开发会话。
- [SandCrew](https://console.delino.io/products/sandcrew)：管理编程会话和智能体凭据。
- [SandFlow](https://console.delino.io/products/sandflow)：管理工作流及其运行记录。
- [Gateway Cloud](https://console.delino.io/products/gateway)：管理托管网关和混合网关。[自托管网关](/zh-Hans/guide/gateway)有独立的控制台和用户。

## 授予团队成员访问权限

1. 选择团队或点击**创建组织**。创建者将成为所有者。切换组织前，请保存您的工作。切换组织会重新加载控制台。
2. 在**设置** → **成员**中，所有者或组织管理员输入受邀人的电子邮件地址，并私下向其分享邀请链接。受邀人需使用该电子邮件地址作为已验证的主邮箱登录，并在七天内接受邀请。
3. 在**设置** → **权限**中，所有者授予受邀人所需的各项产品访问权限。只有所有者自动拥有所有产品的管理员权限。组织管理员仍需单独获得产品授权。
4. 请受邀人选择团队，然后从团队的产品目录中打开相应产品。如果找不到资源，请先检查账户、组织和授权，再决定是否创建另一个资源。

例如，您可以授予开发者 SandCrew 访问权限，让其使用获准使用的运行器。团队可以在同一组织中[准备设备和配置文件](/zh-Hans/guide/sandcrew/setup)，无需分享 OwnSand API 密钥，也无需授予设备管理权限。

## 将控制台添加到主屏幕 {#home-screen}

您可以通过浏览器的**安装**或**添加到主屏幕**菜单安装 Delino Console。即使您是从产品页面或邀请链接安装的，图标也会在独立窗口中打开控制台的起始页。安装后仍需要网络连接，并照常登录。

## 管理成员和结算

组织管理员可以邀请和移除普通成员。所有者还可以更改角色、转让所有权、重命名团队或删除团队。如果您是团队所有者，请在离开团队前转让所有权。请先了解[对 OwnSand 结算的影响](/zh-Hans/guide/ownsand/organizations)。如果 OwnSand、SandRun、SandFlow 和 Gateway Cloud 已关联到结算账户，请在转让所有权或删除团队之前[取消关联](/zh-Hans/guide/accounts-billing#change-link)。

请使用 [Delino Accounts](https://accounts.delino.io) 管理您的个人账户和结算账户。团队邀请并非[结算邀请](/zh-Hans/guide/accounts-billing/members)。仅打开结算设置并不会[关联结算账户](/zh-Hans/guide/accounts-billing#set-up-billing)。
