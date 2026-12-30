# Billing troubleshooting

This page lists the Delino Accounts messages and the OwnSand billing messages, with their causes and solutions.

## Sign-in

| Message                                                             | Cause                                              | Solution                                                                               |
| ------------------------------------------------------------------- | -------------------------------------------------- | -------------------------------------------------------------------------------------- |
| `Sign-in is unavailable because your browser blocks local storage.` | The browser blocks the storage that sign-in needs. | Allow site data for the site, or use another browser profile.                          |
| `Sign-in did not start. Check your connection and try again.`       | The sign-in service did not answer.                | Check the network and content blockers, and try again.                                 |
| `The sign-in could not be completed. Sign in again.`                | The sign-in was interrupted or is too old.         | Select **Sign in with Delino** again. Open an invitation link again after you sign in. |
| `Your session ended. Sign in again.`                                | The session is no longer valid.                    | Sign in again.                                                                         |

## Invitations

| Message                                                                                                                                                                                    | Cause                                                                | Solution                                                                                                                        |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `the invitation was sent to another email address`                                                                                                                                         | The primary email address of your account is not the invited one.    | Sign in with the correct account, or ask for an invitation to your address.                                                     |
| `the invitation is no longer valid`                                                                                                                                                        | The invitation expired, was revoked or was already used.             | Ask an owner or admin for a new invitation.                                                                                     |
| `the caller is already a member of the billing account`                                                                                                                                    | You accepted an invitation before.                                   | Open **Billing** to see the billing account.                                                                                    |
| `This page needs the link from an invitation email.`                                                                                                                                       | The address does not contain the invitation.                         | Open the full link from the email.                                                                                              |
| `a pending invitation for this email address already exists`                                                                                                                               | You already invited this address.                                    | Wait, or select **Revoke** and invite the person again.                                                                         |
| `too many invitations; try again later`                                                                                                                                                    | More than 30 invitations from you, or 5 to one address, in 24 hours. | Wait until 24 hours have passed since the earlier invitations.                                                                  |
| `We could not confirm that the invitation to <email address> was sent. If the address is in the pending list, revoke that invitation before you invite the address again.` when you invite | The server could not confirm that it sent the email.                 | Look at **Pending invitations**. If the invitation is there, ask the person to check their email, or revoke it. Then try again. |

## Subscription and payments

| Message or problem                                                                          | Cause                                                                                                           | Solution                                                                                   |
| ------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| The status stays **Waiting for payment**                                                    | The checkout was closed, or Paddle did not confirm the payment yet.                                             | Select **Continue checkout**, or wait if you already paid.                                 |
| `the billing account already has a subscription`                                            | The page shows an old status.                                                                                   | Reload the page.                                                                           |
| The subscription is **Active**, but there is no credit                                      | Paddle confirms the credit separately.                                                                          | Wait a few minutes and reload the page. A fully discounted payment adds no credit.         |
| **Top up** is not available, `Top-ups need an active subscription.`                         | The subscription is not active.                                                                                 | Start the subscription, or fix the payment method.                                         |
| `the payment provider rejected the top-up`                                                  | Paddle could not charge the payment method.                                                                     | Check the payment method, and try again.                                                   |
| `a payment on the billing account is disputed; you can top up after the dispute is decided` | A chargeback of an earlier payment is still open.                                                               | Wait for the bank's decision. After that, top-ups are possible again.                      |
| `The payment result is unknown. Retry this top-up to check its result.`                     | Paddle did not answer in time.                                                                                  | Select **Retry top-up**. It does not charge you twice.                                     |
| `The safe retry period has ended.`                                                          | More than 24 hours have passed since the first attempt.                                                         | Check **Invoices** first. Then select **Make another top-up** if the payment is not there. |
| `This top-up can no longer be retried, and the retry started no charge.`                    | The first request never reached Delino, or the retry arrived after the 24-hour period.                          | Check **Invoices**. If the payment is not there, select **Make another top-up**.           |
| Automatic top-up is off, but you turned it on                                               | Two automatic top-ups in a row failed.                                                                          | Fix the payment method, and turn on automatic top-up again.                                |
| No automatic top-up although the balance is low                                             | The monthly cap is reached, the subscription is not active, or no usage charge occurred after you turned it on. | Compare **Monthly cap usage** with the cap. Add credit with a manual top-up now.           |
| `the transaction has no invoice yet`                                                        | Paddle did not create the PDF yet.                                                                              | Try again later.                                                                           |
| `Enter a credit amount, for example 25,000.`                                                | The amount contains text or an invalid separator.                                                               | Enter a multiple of 10 credits, for example `25,000`.                                      |

## Members and deletion

| Message                                                               | Cause                                                           | Solution                                                                       |
| --------------------------------------------------------------------- | --------------------------------------------------------------- | ------------------------------------------------------------------------------ |
| `the caller's role in the billing account does not allow this action` | Your role changed or does not allow this action.                | Ask the owner or an admin. See [Roles](/guide/accounts-billing/members#roles). |
| `This item was not found, or you no longer have access to it.`        | The billing account was deleted, or you are no longer a member. | Ask an owner or admin for an invitation.                                       |
| `a billing account that owes $0.01 or more cannot be deleted`         | The billing account has debt.                                   | Add credit until it owes less than $0.01 (10 credits).                         |
| `a billing account with linked organizations cannot be deleted`       | An organization is still linked.                                | [Unlink each organization](/guide/accounts-billing#change-link).               |
| `a top-up payment is still awaiting confirmation`                     | Paddle did not confirm a top-up yet.                            | Wait for the confirmation, and try again.                                      |

## OwnSand organizations

If billing does not allow an action, OwnSand rejects it with one of these messages. The command-line tool and the SDKs show the text in the second column, which ends with the address of Delino Accounts. Do not send the same request again until you have fixed the billing problem.

| Message in the console starts with                                     | Message in the CLI and the SDKs starts with | Cause                                                                | Solution                                                                                                                       |
| ---------------------------------------------------------------------- | ------------------------------------------- | -------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `No billing account is linked to this organization.`                   | `billing account required`                  | No billing account is linked.                                        | The owner of the organization [links a billing account](/guide/accounts-billing#set-up-billing).                               |
| `The linked billing account has no active subscription or no balance.` | `billing blocked`                           | The subscription is not active, or the balance is 0 credits or less. | [Recover the billing account](/guide/accounts-billing/non-payment#recover).                                                    |
| `This organization is suspended`                                       | `billing suspended`                         | The organization was blocked for 3 days.                             | [Recover the billing account](/guide/accounts-billing/non-payment#recover). OwnSand then resumes the sandboxes that it paused. |

These messages can appear when you link a billing account in the console:

| Message                                                      | Cause                                              | Solution                                                 |
| ------------------------------------------------------------ | -------------------------------------------------- | -------------------------------------------------------- |
| `You are not an owner or admin of any billing account.`      | You have no billing account that you can link.     | Create a billing account, or ask for the **Admin** role. |
| `the organization is linked to another billing account`      | Each organization has at most one billing account. | Unlink the current billing account first.                |
| `OwnSand is not available right now. Try again in a moment.` | OwnSand could not confirm the link.                | Wait a minute and link the same billing account again.   |

If you cannot find the usage of an organization, check the month (UTC) and wait 10 minutes. Usage from before you linked the billing account does not appear, and you do not pay for it.

If none of these solutions helps, [get help](/guide/getting-started#get-help). For a payment problem, include the transaction ID, but do not include invoices or payment details.
