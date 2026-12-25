# Accounts and billing

You use one Delino account for all hosted Delino services. You manage billing accounts, credit and invoices in [Delino Accounts](https://accounts.delino.io). Today, OwnSand is the only service that charges for usage.

## Concepts

- A **Delino account** identifies one person. You sign in with it to Delino Accounts, the OwnSand console and the SandRun console.
- An **organization** belongs to one service. An OwnSand organization holds devices and sandboxes. A SandRun organization holds runner profiles and integrations.
- A **billing account** holds prepaid credit in US dollars and has its own members. It pays for the OwnSand organizations that are linked to it.
- **Credit** is money that you paid before the usage. The usage of the linked organizations reduces it.

These three have separate members and roles. A member of an OwnSand organization cannot see its billing account unless you also invite that person to the billing account.

One billing account can pay for more than one organization. Each organization has at most one billing account.

## What costs money

| Product                     | Charge from Delino                                                                                                  |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| OwnSand                     | Relay traffic, storage of exported snapshots and API calls. See [Prices and usage](/guide/accounts-billing/prices). |
| SandRun                     | None in this version. OwnSand charges its usual prices for the sandboxes and the API calls of SandRun.              |
| Delino Gateway, self-hosted | None. It does not need a billing account.                                                                           |

The billing account needs a subscription of $10 per month. Each payment adds up to $10 of credit, so you can spend the subscription price on usage. There is no free tier or trial.

Prices do not include tax. Paddle is the merchant of record: it processes the payments, adds the tax and issues the invoices.

## Set up billing {#set-up-billing}

You need a Delino account. To link an organization, you must be the owner of the OwnSand organization, and an owner or admin of the billing account.

1. Sign in to [Delino Accounts](https://accounts.delino.io) and open **Billing**.
2. Select **Create billing account**, enter a name and select **Create**. The page of the new billing account opens. You are its owner.
3. In **Overview**, select **Start subscription**. Complete the payment in the Paddle checkout.
4. Wait until the subscription shows **Active**. The page updates when Paddle confirms the payment. The credit appears in **Balance**, sometimes a short time after the status.
5. In the [OwnSand console](https://ownsand.delino.io), open the organization, then **Settings**, and then **Billing & Usage**.
6. Select **Link a billing account**, choose the billing account and select **Link**.

**Billing & Usage** now shows the status **Active**, the name of the billing account and the balance. In Delino Accounts, the organization appears in **Organizations**.

If the organization shows **This organization is blocked**, the billing account has no active subscription or no credit. See [When credit ends](/guide/accounts-billing/non-payment).

## Change or remove the link

An organization that has a link cannot link to another billing account. To change the billing account:

1. In the OwnSand console, open **Settings**, and then **Billing & Usage**.
2. Select **Unlink billing account** and confirm. OwnSand blocks the organization immediately.
3. Select **Link a billing account** and choose the new billing account. If it has an active subscription and credit, OwnSand removes the block.

The usage before the change stays on the former billing account.

A transfer of the organization ownership also removes the link. The new owner must link a billing account of their own, or one in which they are an admin.

## Pages in this section

| Task                                                              | Page                                                               |
| ----------------------------------------------------------------- | ------------------------------------------------------------------ |
| Sign in, change the language                                      | [Delino account](/guide/accounts-billing/account)                  |
| Invite people, change roles, transfer or delete a billing account | [Members and roles](/guide/accounts-billing/members)               |
| Start or cancel the subscription, add credit, open an invoice     | [Subscription and credit](/guide/accounts-billing/credit)          |
| Estimate a cost, read the monthly usage                           | [Prices and usage](/guide/accounts-billing/prices)                 |
| Learn what stops when there is no credit, and recover             | [When credit ends](/guide/accounts-billing/non-payment)            |
| Find the cause of an error message                                | [Billing troubleshooting](/guide/accounts-billing/troubleshooting) |
