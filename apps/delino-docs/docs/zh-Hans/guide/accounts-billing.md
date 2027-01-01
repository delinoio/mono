# 账户与结算

您可以使用一个 Delino 账户访问所有由 Delino 托管的服务，并在 [Delino Accounts](https://accounts.delino.io) 中管理结算账户、预付额度和发票。

## 基本概念

- 同一个 Delino 账户用于在 [Delino Console](https://console.delino.io) 和 [Delino Accounts](https://accounts.delino.io) 中识别您的身份。
- 一个组织在所有产品中共用一份成员列表。OwnSand 管理设备和沙箱，SandRun 管理运行器配置文件和集成。
- **结算账户**存有预付点数（1 美元可购买 1,000 点），并有自己的成员。它为您关联到该账户的组织支付费用。
- **预付额度**是您预先支付的金额。关联组织产生的使用费用会从中扣除。

结算账户有自己的成员和角色，与组织的成员和角色相互独立。团队成员只有在您邀请他们加入结算账户后才能看到该账户。

一个结算账户可以为多个组织支付费用。每个组织将 OwnSand、SandRun、SandFlow 和 Gateway Cloud 关联到同一个账户。

## 收费项目

| 产品                    | Delino 收取的费用                                                                                                           |
| ----------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| OwnSand                 | 中继流量、导出快照的存储和 API 调用费用。请参阅[价格与用量](/zh-Hans/guide/accounts-billing/prices)。                       |
| SandRun                 | 每个在 SandRun 运行器上启动的 CI 作业收取 5 点。OwnSand 另行收费。                                                          |
| SandCrew 和 SandFlow    | 每个成功执行的 SandFlow 命令、智能体、后续消息、沙箱配置、沙箱执行或快照步骤收取 1 点。OwnSand 和模型提供商也可能收取费用。 |
| Gateway Cloud           | 每次成功的[模型请求](/zh-Hans/guide/gateway/cloud)收取 0.1 点。您直接向提供商支付费用。                                     |
| SandFlow 运行历史记录   | 成功和已取消的运行记录归档到 R2 后，每 GiB 每月收取 30 点。                                                                 |
| 自托管的 Delino Gateway | 不收费。无需结算账户。                                                                                                      |

[DeliDev](/zh-Hans/guide/delidev) 使用所选组织的服务。[Lino 计算机设置](/zh-Hans/guide/lino/computer)也会使用 OwnSand。开始工作前，请确认所选组织。您无需为每个应用单独设置结算账户。

结算账户需要每月 10 美元的订阅。每次付款最多可获得 10,000 点，因此您可以将订阅费用于支付使用费用。不提供免费套餐或试用。

价格不含税。Paddle 是登记商户，负责处理付款、加收税款和开具发票。

## 设置结算 {#set-up-billing}

您需要一个 Delino 账户。要关联组织，您必须是该组织的所有者，同时也是结算账户的所有者或管理员。

1. 登录 [Delino Accounts](https://accounts.delino.io)，打开**账单**。
2. 选择**创建结算账户**，输入名称，然后选择**创建**。系统会打开新结算账户的页面，您将成为该账户的所有者。
3. 在**概览**中，选择**开通订阅**。在 Paddle 结账页面完成付款。
4. 等待订阅状态变为**有效**。Paddle 确认付款后，页面会自动更新。预付额度会显示在**余额**中，有时会在状态变更后稍晚显示。
5. 对于 OwnSand、SandRun、SandFlow 和 Gateway Cloud，请在结算账户中打开**组织**。输入组织短标识（slug），然后选择**关联服务**。此操作会同时关联这四项服务。启动新的付费任务需要有效的订阅和可用的预付额度。

如果只关联了部分服务，请重复第 5 步以添加其余服务。如果其他账户正在为某项服务付费，请先让该账户的所有者或管理员取消关联。

在 [OwnSand 控制台](https://console.delino.io/products/ownsand)中打开组织，依次打开**设置**和**计费与用量**。产品链接默认打开您的个人组织。要与团队协作，请先在 Delino Console 中选择团队的组织，然后从该组织中打开产品。

此时，**计费与用量**会显示**有效**状态、结算账户名称和余额。在 Delino Accounts 中，该组织会出现在**组织**列表中。

如果组织显示**此组织已受限**，则表示结算账户没有有效订阅或预付额度已用完。请参阅[余额耗尽时](/zh-Hans/guide/accounts-billing/non-payment)。

## 更改或解除关联 {#change-link}

对于 OwnSand、SandRun、SandFlow 和 Gateway Cloud，请在 Delino Accounts 中打开**组织**。在转让或删除团队之前，请输入组织短标识（slug），然后选择**取消关联服务**。要更换付款账户，请从新的结算账户关联这些服务。

结算账户的所有者或管理员可以取消组织关联。此操作会取消该组织与此账户的所有关联。

OwnSand 会立即限制该组织。如果距上次解除关联还未满 30 天就再次解除结算账户关联，组织将立即被暂停。其他情况下，结算状态正常的组织有 72 小时的宽限期。

更换前产生的用量仍计入原结算账户。

新所有者必须关联自己拥有的结算账户，或自己担任管理员的结算账户。

## 本节页面

| 任务                                               | 页面                                                            |
| -------------------------------------------------- | --------------------------------------------------------------- |
| 登录、更改语言                                     | [Delino 账户](/zh-Hans/guide/accounts-billing/account)          |
| 邀请成员、更改角色、转让或删除结算账户             | [成员与角色](/zh-Hans/guide/accounts-billing/members)           |
| 开始或取消订阅、充值、查看发票                     | [订阅与预付额度](/zh-Hans/guide/accounts-billing/credit)        |
| 估算费用、查看每月用量                             | [价格与用量](/zh-Hans/guide/accounts-billing/prices)            |
| 了解预付额度用完后哪些服务会停止，以及如何恢复服务 | [余额耗尽时](/zh-Hans/guide/accounts-billing/non-payment)       |
| 查找错误消息的原因                                 | [结算问题排查](/zh-Hans/guide/accounts-billing/troubleshooting) |
