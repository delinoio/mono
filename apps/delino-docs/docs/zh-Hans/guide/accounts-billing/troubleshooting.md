# 结算问题排查

本页列出 Delino Accounts 的消息和 OwnSand 的结算相关消息，并说明原因和解决方法。

## 登录

| 消息                                                                | 原因                             | 解决方法                                                 |
| ------------------------------------------------------------------- | -------------------------------- | -------------------------------------------------------- |
| `Sign-in is unavailable because your browser blocks local storage.` | 浏览器阻止了登录所需的本地存储。 | 允许该网站存储网站数据，或使用其他浏览器配置文件。       |
| `Sign-in did not start. Check your connection and try again.`       | 登录服务未响应。                 | 检查网络连接和内容拦截工具，然后重试。                   |
| `The sign-in could not be completed. Sign in again.`                | 登录过程中断或已超时。           | 再次选择**使用 Delino 登录**。登录后，重新打开邀请链接。 |
| `Your session ended. Sign in again.`                                | 会话已失效。                     | 重新登录。                                               |

## 邀请

| 消息                                                                                                                                                                                      | 原因                                                                  | 解决方法                                                                           |
| ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| `the invitation was sent to another email address`                                                                                                                                        | 您账户的主电子邮件地址与受邀地址不一致。                              | 使用正确的账户登录，或请对方将邀请发送到您的电子邮件地址。                         |
| `the invitation is no longer valid`                                                                                                                                                       | 邀请已过期、已被撤销或已被使用。                                      | 请所有者或管理员发送新邀请。                                                       |
| `the caller is already a member of the billing account`                                                                                                                                   | 您之前已接受过邀请。                                                  | 打开**账单**，查看结算账户。                                                       |
| `This page needs the link from an invitation email.`                                                                                                                                      | 当前网址中不包含邀请信息。                                            | 打开邮件中的完整链接。                                                             |
| `a pending invitation for this email address already exists`                                                                                                                              | 您已向此地址发送过邀请。                                              | 等待对方接受邀请，或选择**撤销**后重新邀请对方。                                   |
| `too many invitations; try again later`                                                                                                                                                   | 您在 24 小时内发送了超过 30 份邀请，或向同一地址发送了超过 5 份邀请。 | 等到距之前发送邀请的时间满 24 小时后再试。                                         |
| 发送邀请时出现 `We could not confirm that the invitation to <email address> was sent. If the address is in the pending list, revoke that invitation before you invite the address again.` | 服务器无法确认邮件是否已发送。                                        | 查看**待接受的邀请**。如果其中有该邀请，请让对方查收邮件，或撤销该邀请。然后重试。 |

## 订阅和付款

| 消息或问题                                                                                                                      | 原因                                                                                                       | 解决方法                                                                                                   |
| ------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| 状态一直为**待付款**                                                                                                            | 结账页面已关闭，或 Paddle 尚未确认付款。                                                                   | 选择**继续结账**。如果已付款，请稍候。                                                                     |
| `the billing account already has a subscription`                                                                                | 页面显示的是旧状态。                                                                                       | 重新加载页面。                                                                                             |
| 订阅状态为**生效中**，但没有额度                                                                                                | Paddle 会单独确认额度。                                                                                    | 等待几分钟后重新加载页面。全额折扣的付款不会增加额度。                                                     |
| **充值**不可用，出现 `Top-ups need an active subscription.`                                                                     | 订阅未生效。                                                                                               | 开通订阅，或修正付款方式。                                                                                 |
| `the payment provider rejected the top-up`                                                                                      | Paddle 未能通过该付款方式扣款。                                                                            | 检查付款方式，然后重试。                                                                                   |
| `a payment on the billing account is disputed; you can top up after the dispute is decided`                                     | 之前某笔付款的拒付仍在处理中。                                                                             | 等待银行作出裁定，之后即可充值。                                                                           |
| `new billing accounts are limited to 100,000 credits per top-up until 14 days after their first paid charge`                    | 结算账户距离首次记录的付费额度发放尚未满 14 天，或已记录的额度发放存在未结争议或未撤销拒付。               | 输入不超过 100,000 点额度的金额，或等到无未结争议且无未撤销拒付的情况下满 14 天后再试。                    |
| `new billing accounts are limited to 200,000 credits in monthly top-ups until 14 days after their first paid charge`            | 本自然月（UTC）的手动和自动充值合计将超出 200,000 点额度的新账户每月上限。                                 | 输入剩余每月上限以内的较小金额，等到下一个 UTC 月份，或等到无未结争议且无未撤销拒付的情况下满 14 天。      |
| `new billing accounts are limited to 100,000 credits per automatic top-up until 14 days after their first paid charge`          | 您在适用新账户上限期间尝试以超过 100,000 点额度的充值金额开启自动充值。                                    | 在无未结争议且无未撤销拒付的情况下满 14 天之前，请将**充值金额（点）**设为不超过 100,000。                 |
| `new billing accounts are limited to a 200,000-credit monthly automatic top-up cap until 14 days after their first paid charge` | 您在适用新账户上限期间尝试以超过 200,000 点额度的每月上限开启自动充值。                                    | 在无未结争议且无未撤销拒付的情况下满 14 天之前，请将**每月上限（点）**设为不超过 200,000。                 |
| `The payment result is unknown. Retry this top-up to check its result.`                                                         | Paddle 未及时响应。                                                                                        | 选择**重试充值**。此操作不会重复扣款。                                                                     |
| `The safe retry period has ended.`                                                                                              | 距首次尝试已超过 24 小时。                                                                                 | 先查看**发票**。如果其中没有这笔付款，请选择**再充值一笔**。                                               |
| `This top-up can no longer be retried, and the retry started no charge.`                                                        | 首次请求从未送达 Delino，或重试请求在 24 小时期限之后才送达。                                              | 查看**发票**。如果其中没有这笔付款，请选择**再充值一笔**。                                                 |
| 已开启自动充值，但该功能处于关闭状态                                                                                            | 自动充值连续两次失败。                                                                                     | 修正付款方式，然后重新开启自动充值。                                                                       |
| 余额较低，但未自动充值                                                                                                          | 已达到每月上限、订阅未生效、开启自动充值后尚未产生用量费用、存在阻止充值的未结争议，或适用新账户充值上限。 | 将**每月上限使用情况**与上限进行比较，检查是否存在未结争议或新账户上限；如果允许，请先手动充值以增加额度。 |
| `the transaction has no invoice yet`                                                                                            | Paddle 尚未生成 PDF 文件。                                                                                 | 请稍后重试。                                                                                               |
| `Enter a credit amount, for example 25,000.`                                                                                    | 金额包含文字或无效的分隔符。                                                                               | 请按 10 点额度的倍数输入，例如 `25,000`。                                                                  |

## 成员和删除

| 消息                                                                  | 原因                                       | 解决方法                                                                          |
| --------------------------------------------------------------------- | ------------------------------------------ | --------------------------------------------------------------------------------- |
| `the caller's role in the billing account does not allow this action` | 您的角色已变更，或当前角色不允许此操作。   | 请联系所有者或管理员。参阅[角色](/zh-Hans/guide/accounts-billing/members#roles)。 |
| `This item was not found, or you no longer have access to it.`        | 结算账户已删除，或您已不再是该账户的成员。 | 请所有者或管理员向您发送邀请。                                                    |
| `a billing account that owes $0.01 or more cannot be deleted`         | 结算账户有欠款。                           | 充值，直至欠款少于 $0.01（10 点额度）。                                           |
| `a billing account with linked organizations cannot be deleted`       | 仍有关联的组织。                           | [逐一解除各组织的关联](/zh-Hans/guide/accounts-billing#change-link)。             |
| `a top-up payment is still awaiting confirmation`                     | Paddle 尚未确认一笔充值付款。              | 等待付款确认后重试。                                                              |

## OwnSand 组织

如果结算状态不允许执行某项操作，OwnSand 会拒绝该操作并显示以下消息之一。命令行工具和 SDK 显示的消息以第二列中的文本开头，以 Delino Accounts 的网址结尾。在解决结算问题之前，请勿重复发送同一请求。

| 控制台消息的开头                                                       | CLI 和 SDK 消息的开头      | 原因                                                | 解决方法                                                                                                          |
| ---------------------------------------------------------------------- | -------------------------- | --------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `No billing account is linked to this organization.`                   | `billing account required` | 未关联结算账户。                                    | 由组织所有者[关联结算账户](/zh-Hans/guide/accounts-billing#set-up-billing)。                                      |
| `The linked billing account has no active subscription or no balance.` | `billing blocked`          | 订阅未生效，或余额小于或等于 0 点额度。             | [恢复结算账户](/zh-Hans/guide/accounts-billing/non-payment#recover)。                                             |
| `This organization is suspended`                                       | `billing suspended`        | 组织已被封锁 3 天，或在 30 天内再次解除了结算关联。 | [恢复结算账户](/zh-Hans/guide/accounts-billing/non-payment#recover)。随后，OwnSand 会恢复运行之前由其暂停的沙箱。 |

在 Delino Accounts 中关联组织时，请查看以下消息。

| 消息                                                    | 原因                               | 解决方法                   |
| ------------------------------------------------------- | ---------------------------------- | -------------------------- |
| `the organization is linked to another billing account` | 每个组织最多只能关联一个结算账户。 | 先解除当前结算账户的关联。 |

如果找不到某个组织的用量，请检查所选月份（UTC），并等待 10 分钟。关联结算账户之前产生的用量不会显示，您也无需为这些用量付费。

如果上述方法均无法解决问题，请发送电子邮件至 [support@delino.io](mailto:support@delino.io)，或参阅[获取帮助](/zh-Hans/guide/getting-started#get-help)。付款问题请提供交易 ID，但不要提供发票或付款详情。
