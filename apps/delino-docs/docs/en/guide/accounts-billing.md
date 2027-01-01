# Accounts and billing

You use one Delino account for all hosted Delino services, and you manage billing accounts, credit and invoices in [Delino Accounts](https://accounts.delino.io).

## Concepts

- One Delino account identifies you in [Delino Console](https://console.delino.io) and [Delino Accounts](https://accounts.delino.io).
- An organization has one member list across products. OwnSand manages devices and sandboxes. SandRun manages runner profiles and integrations.
- A **billing account** holds prepaid credits (1 USD buys 1,000 credits) and has its own members. It pays for the organizations that you link to it.
- **Credit** is money that you pay in advance. Usage by the linked organizations reduces it.

A billing account has its own members and roles, separate from those of organizations. A team member can see it only after you invite them to it.

One billing account can pay for multiple organizations. Each organization links OwnSand, SandRun, SandFlow and Gateway Cloud to one account.

## What costs money

| Product                     | Charge from Delino                                                                                                                                                       |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| OwnSand                     | Relay traffic, storage of exported snapshots and API calls. See [Prices and usage](/guide/accounts-billing/prices).                                                      |
| SandRun                     | 5 credits per CI job that starts on a SandRun runner. OwnSand charges separately.                                                                                        |
| SandCrew and SandFlow       | 1 credit per successful SandFlow command, agent, follow-up message, sandbox provision, sandbox exec or snapshot step. OwnSand and model provider charges can also apply. |
| Gateway Cloud               | 0.1 credit per successful [model request](/guide/gateway/cloud). You pay providers directly.                                                                             |
| SandFlow run history        | 30 credits per GiB per month for successful and cancelled runs archived in R2.                                                                                           |
| Delino Gateway, self-hosted | None. It does not need a billing account.                                                                                                                                |

[DeliDev](/guide/delidev) uses the services of the selected organization. [Lino computer setup](/guide/lino/computer) also uses OwnSand. Check the organization before starting work. You do not need a separate billing account for each app.

A billing account needs a subscription that costs $10 per month. Each payment adds up to 10,000 credits, so you can spend the subscription price on usage. There is no free tier or trial.

Prices do not include tax. Paddle is the merchant of record. It processes payments, adds tax and issues invoices.

## Set up billing {#set-up-billing}

You need a Delino account. To link an organization, you must be the owner of the organization, and an owner or admin of the billing account.

1. Sign in to [Delino Accounts](https://accounts.delino.io) and open **Billing**.
2. Select **Create billing account**, enter a name and select **Create**. The page of the new billing account opens, and you are its owner.
3. In **Overview**, select **Start subscription**. Complete the payment in the Paddle checkout.
4. Wait until the subscription shows **Active**. The page updates when Paddle confirms the payment. The credit appears in **Balance**, sometimes a short time after the status changes.
5. For OwnSand, SandRun, SandFlow and Gateway Cloud, open **Organizations** in the billing account. Enter the organization slug and select **Link services**. This links all four services together. New paid work needs an active subscription and credit.

If only some services are linked, repeat step 5 to add the others. If another account pays for a service, ask its owner or admin to unlink it first.

In the [OwnSand console](https://console.delino.io/products/ownsand), open the organization, then **Settings**, and then **Billing & Usage**. Product links open your personal organization. To work with a team, select its organization in Delino Console first, then open the product there.

**Billing & Usage** now shows the status **Active**, the name of the billing account and the balance. In Delino Accounts, the organization appears in **Organizations**.

If the organization shows **This organization is blocked**, the billing account has no active subscription or no credit. See [When credit ends](/guide/accounts-billing/non-payment).

## Change or remove the link {#change-link}

For OwnSand, SandRun, SandFlow and Gateway Cloud, open **Organizations** in Delino Accounts. Enter the organization slug and select **Unlink services** before you transfer or delete a team. To change the payer, link the services from the new billing account.

A billing account owner or admin can unlink the organization. This removes all its links to that account.

OwnSand blocks the organization immediately. Removing a billing link again less than 30 days after the last removal suspends the organization immediately. Otherwise, an organization in good standing has 72 hours before suspension.

Usage from before the change stays on the previous billing account.

The new owner must link a billing account of their own, or one where they are an admin.

## Pages in this section

| Task                                                              | Page                                                               |
| ----------------------------------------------------------------- | ------------------------------------------------------------------ |
| Sign in, change the language                                      | [Delino account](/guide/accounts-billing/account)                  |
| Invite people, change roles, transfer or delete a billing account | [Members and roles](/guide/accounts-billing/members)               |
| Start or cancel the subscription, add credit, open an invoice     | [Subscription and credit](/guide/accounts-billing/credit)          |
| Estimate a cost, read the monthly usage                           | [Prices and usage](/guide/accounts-billing/prices)                 |
| Learn what stops when there is no credit, and recover             | [When credit ends](/guide/accounts-billing/non-payment)            |
| Find the cause of an error message                                | [Billing troubleshooting](/guide/accounts-billing/troubleshooting) |
