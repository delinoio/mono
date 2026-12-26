# Subscription and credit

A billing account pays for usage from prepaid credit. The monthly subscription adds credit, and you can add more with top-ups. You manage both in [Delino Accounts](https://accounts.delino.io) as an owner or admin of the billing account.

| Purchase         | Amount                                    | Credit                     |
| ---------------- | ----------------------------------------- | -------------------------- |
| Subscription     | $10 per month                             | Up to $10 for each payment |
| Top-up           | $25 to $10,000, in whole cents            | The full amount            |
| Automatic top-up | $25 to $10,000, in whole cents, each time | The full amount            |

Tax is added on top of these amounts and does not add credit. All prices and balances are in US dollars.

## Start the subscription {#start}

1. Open the billing account, and then **Overview**.
2. Select **Start subscription**.
3. Complete the payment in the Polar checkout. Polar saves the payment method for future payments and top-ups.

The status is **Waiting for payment** until Polar confirms the payment, and then changes to **Active**. The credit can appear a short time after that. If you closed the checkout before you paid, select **Continue checkout**.

A subscription payment adds credit for the amount that you paid, before tax and after discounts, up to $10. A fully discounted payment adds no credit.

| Status                    | Meaning                                                      | Linked organizations            |
| ------------------------- | ------------------------------------------------------------ | ------------------------------- |
| **No subscription**       | You have not started a subscription.                         | Blocked                         |
| **Waiting for payment**   | The first payment is not confirmed yet.                      | Blocked                         |
| **Active**                | The subscription is paid.                                    | Work if the balance is above $0 |
| **Subscription inactive** | The subscription is paused, or a renewal payment is overdue. | Blocked                         |
| **Canceled**              | The subscription ended. You can start a new one.             | Blocked                         |

## Cancel or resume the subscription {#cancel}

To cancel, select **Cancel subscription** in **Overview** and confirm. The subscription stays active until the end of the paid period, and the page shows **Ends on** with the date. Before that date, you can select **Resume subscription** to keep it.

After the end date, the linked organizations are blocked, even if the billing account still has credit. The credit stays in the billing account until it expires. You can use it again when you start a new subscription.

## Add credit with a top-up {#top-up}

Top-ups need an active subscription. They are charged to the payment method of the subscription.

1. In **Overview**, select **Top up**.
2. Enter an amount from $25 to $10,000 in whole cents.
3. Select **Top up** to pay.

The page confirms that Polar accepted the top-up. The credit appears in **Balance** when Polar confirms the payment.

If the page says that your bank wants you to confirm the payment, nothing has been charged yet. Select **Confirm payment**, and confirm on the Polar page that opens. The credit then appears in **Balance**. The link works for one hour. If it stops working, select **Retry top-up** to get a new one.

If the result of the payment is unknown, open **Top up** again and select **Retry top-up**. The retry checks the same top-up and does not charge you again. You can retry for 24 hours, and only while you stay on the page. After that, check **Invoices** before you select **Make another top-up**, because another top-up is a new charge.

## Set up automatic top-up {#automatic-top-up}

Automatic top-up buys credit when usage makes the balance low. It is off by default.

1. Open **Settings** of the billing account.
2. Turn on **Automatic top-up** and enter these values:

   | Setting                 | Limit                      | Effect                                                                         |
   | ----------------------- | -------------------------- | ------------------------------------------------------------------------------ |
   | **Threshold (USD)**     | At least $10               | A top-up starts when a usage charge leaves the balance below this amount.      |
   | **Top-up amount (USD)** | $25 to $10,000             | The credit that each top-up buys. Tax is added.                                |
   | **Monthly cap (USD)**   | At least the top-up amount | The maximum for all automatic top-ups in one calendar month (UTC), before tax. |

3. Select **Save**.

**Example:** The threshold is $20, the amount is $50 and the cap is $150. When a usage charge reduces the balance from $20.10 to $19.90, Delino buys $50 of credit, and the balance becomes $69.90. This can happen three times in a month. A fourth top-up would exceed the cap, so it does not start, and the balance can fall to $0 and below.

- The subscription and manual top-ups do not count toward the cap. **Monthly cap usage** shows this month's amount.
- Only one automatic top-up runs at a time.
- After 2 failed top-ups in a row, Delino turns off automatic top-up and sends an email. Fix the payment method, and then turn it on again.

## Credit expiry and usage order {#expiry}

Credit expires 12 months after you pay for it. **Credit** in **Overview** lists each purchase with the date the credit was added, the expiry date and the remaining amount.

- Usage draws on the credit that expires first.
- When credit expires, the unused part is removed from the balance. The ledger shows it as **Expired credit**.
- Owners and admins get an email in the 7 days before credit expires.

**Example:** You get $10 of credit on January 10 and buy $25 on January 20. Your usage until March is $18. It draws on the $10 from January 10 first, and then on $8 from January 20. The remaining $17 expires on January 20 of the next year.

Usage can also make the balance negative, because OwnSand reports it a few minutes after it occurs. A negative balance is debt. New credit pays the debt first. For example, with a balance of -$4 and a top-up of $25, the new balance is $21.

## Payment method {#payment-method}

Delino Accounts has no page for changing the payment method. Polar keeps it. The emails from Polar about your subscription contain a link to the Polar customer portal, where you can add a payment method and make it the default. Polar sends these emails to the person who started the subscription.

## Invoices and receipts {#invoices}

Owners and admins can open **Invoices** to see payments, newest first. Each row shows the type, the amount without tax, the date and the transaction ID. Select **Open invoice** to get the PDF file from Polar. The link works only for a short time, so open it from this page each time.

If the browser blocks the new window, the PDF opens in the current tab.

## Refunds and chargebacks {#refunds}

Credit is not refundable. This includes any credit that remains when you cancel the subscription or delete the billing account.

If a payment is refunded or charged back anyway, the credit from that purchase is removed from the balance and appears as **Refund** in the ledger. The balance can become negative, and then the linked organizations are blocked. If a chargeback is decided in Delino's favor, the credit returns as **Chargeback reversal**. While a chargeback is open, you cannot add credit with a top-up.

## Billing emails {#emails}

Owners and admins get these emails. They are in English.

| Subject                                                     | Cause                                                                       |
| ----------------------------------------------------------- | --------------------------------------------------------------------------- |
| `A Delino payment failed`                                   | A subscription renewal, a top-up or an automatic top-up failed.             |
| `Delino turned off automatic top-up`                        | Two automatic top-ups in a row failed.                                      |
| `Your Delino credit balance fell below its alert threshold` | The balance fell below the low-balance alert while automatic top-up is off. |
| `Your Delino credit expires soon`                           | Credit expires in the next 7 days.                                          |
| `A linked organization was blocked for non-payment`         | An organization is blocked. The email gives the suspension time.            |
| `A linked organization was suspended for non-payment`       | An organization was blocked for 3 days.                                     |

To change the amount of the low-balance alert, open **Settings** and enter **Alert threshold (USD)**. The default is $10, and the minimum is $0. You get one email each time the balance falls below the threshold.

## Next steps

- [Prices and usage](/guide/accounts-billing/prices) helps you estimate the credit that you need.
- [When credit ends](/guide/accounts-billing/non-payment) describes what stops and how to recover.
