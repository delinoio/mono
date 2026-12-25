# Accounts and billing

You use one Delino account for all hosted Delino services. You manage billing accounts, credit and invoices at [Delino Accounts](https://accounts.delino.io).

## Billing accounts

A billing account holds prepaid credit in US dollars. It can pay for more than one organization, and each organization has at most one billing account.

- **Subscription:** Services need an active subscription of $10 per month. Each payment adds up to $10 of credit.
- **Top-ups:** You can add $25 to $10,000 at a time. You can also turn on automatic top-ups.
- **Expiry:** Credit expires 12 months after you buy it. OwnSand usage takes the credit that expires first.
- **Tax:** Prices do not include tax. Paddle processes the payments and adds the tax.

An owner or admin of the billing account can invite other people by email.

## Set up billing

1. Sign in to [Delino Accounts](https://accounts.delino.io) and select **Create billing account**.
2. Open the billing account and start the subscription.
3. In the [OwnSand console](https://ownsand.delino.io), open **Settings**, and then **Billing & Usage**. Link the billing account. You must be the owner of the organization, and an owner or admin of the billing account.

## OwnSand prices

| Usage                                                                                | Price                    |
| ------------------------------------------------------------------------------------ | ------------------------ |
| Data that the Delino relay sends                                                     | $0.09 per GiB            |
| Storage of exported snapshots                                                        | $0.03 per GiB each month |
| API calls that start a command, read or write a file, or create or change a resource | $4.50 per million calls  |
| API calls that only get or list resources, such as devices and sandboxes             | $0.36 per million calls  |

OwnSand does not charge for devices, members or the running time of sandboxes. There is no free tier or trial. Data that goes directly between your computer and a device does not use the relay.

SandRun does not charge you in this version. A self-hosted Delino Gateway needs no billing account.

## When the credit ends

An organization needs a linked billing account, an active subscription and a balance above $0.

1. If one of these is missing, OwnSand immediately rejects new sandboxes, snapshots, templates and devices. Your running sandboxes continue.
2. After 3 days, OwnSand pauses the running sandboxes. It also rejects commands and file transfers.
3. When the balance and the subscription are correct again, OwnSand removes the limits. It resumes the sandboxes that it paused.

To check the status, run `ownsand billing status` or open **Billing & Usage** in the console.
