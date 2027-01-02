# When credit ends

An OwnSand organization needs a linked billing account with an active subscription and a balance above 0 credits. If one of these is missing, OwnSand limits the organization in two phases and removes the limits once the billing problem is fixed.

## Phases

| Phase         | Starts                                                                          | Effect                                                                                                   |
| ------------- | ------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| **Blocked**   | Immediately                                                                     | OwnSand rejects new sandboxes, warm pools, snapshots, templates and devices. Running sandboxes continue. |
| **Suspended** | 3 days after the block starts, or immediately on a repeat unlink within 30 days | OwnSand also pauses the running sandboxes and rejects commands and file transfers.                       |

This table shows what you can do in each phase:

| Action                                                                    | Blocked | Suspended |
| ------------------------------------------------------------------------- | ------- | --------- |
| Create or resume a sandbox                                                | No      | No        |
| Create a warm pool or increase its target size                            | No      | No        |
| Create or export a snapshot, create a template                            | No      | No        |
| Create an enrollment token, approve browser enrollment or enroll a device | No      | No        |
| Run a command, read or write a file                                       | Yes     | No        |
| Pause a sandbox                                                           | Yes     | Yes       |
| List and get resources                                                    | Yes     | Yes       |
| Delete sandboxes, snapshots and templates, remove devices                 | Yes     | Yes       |
| Change the billing link, transfer or delete the organization              | Yes     | Yes       |

- A new organization without a billing account is blocked from the moment it is created, and suspended 3 days later.
- Removing a billing link again less than 30 days after the last removal suspends the organization immediately. Otherwise, an organization in good standing has 72 hours before suspension.
- If you unlink the billing account, or link another one that also has no credit, the 3 days do not start again.
- A paused sandbox keeps its disk. If it has a maximum lifetime, that time keeps running, and OwnSand deletes the sandbox when it ends.
- OwnSand does not delete exported snapshots because of non-payment. Their storage still costs money and increases the debt. Delete the snapshots that you do not need.
- A device that is offline pauses its sandboxes when it connects again.

SandRun cannot start runners in these phases. New requests stay in the queue and start after you fix the billing problem, unless their maximum queue wait ends first.

## SandRun, SandFlow and Gateway Cloud {#shared-services}

These services share the same [link to a billing account](/guide/accounts-billing#set-up-billing) as OwnSand. While that account is blocked or suspended, or when no account is linked, they start no new paid work:

- SandRun registers no new GitHub Actions runners. Runners that are already registered can still accept jobs.
- SandFlow rejects new runs and defers execution.
- Gateway Cloud rejects new hosted model requests.

You can still read results and history, cancel work and clean up.

## Check the status

- **OwnSand console:** All members see a banner with the reason and the suspension time.
- **Delino Accounts:** **Organizations** shows **Active**, **Blocked** or **Suspended** for each organization, with the reason **No active subscription** or **No credit left**.
- **Email:** The owner and the admins of the billing account get an email when an organization is blocked and when it is suspended. No email is sent for an organization without a billing account. Owners and admins who turned off [billing notices](/guide/accounts-billing/credit#emails) do not get these emails.
- **Command line:** Run `delino ownsand billing status`. Specify the organization ID in `OWNSAND_ORG` or `--org`. The command uses the API key in `OWNSAND_API_KEY` when you set it. Otherwise, it uses the sign-in of `delino login`.

For a blocked organization, the command prints output like this:

```text
organization: 0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b
status: blocked
reason: blocked
billing account: linked
```

It also prints the start of the block and the suspension time. If no billing account is linked, the reason is `account-required`.

## Recover {#recover}

1. Find the reason in the banner of the OwnSand console.
2. Fix the problem:

   | Reason                           | Solution                                                                                                                                             |
   | -------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
   | No billing account is linked     | The owner of the organization [links a billing account](/guide/accounts-billing#set-up-billing).                                                     |
   | No subscription, or **Canceled** | An owner or admin of the billing account [starts the subscription](/guide/accounts-billing/credit#start).                                            |
   | **Subscription inactive**        | A renewal payment failed. [Fix the payment method](/guide/accounts-billing/credit#payment-method), and wait until Paddle collects the payment.       |
   | The balance is 0 credits or less | [Add credit](/guide/accounts-billing/credit#top-up) until the balance is above 0 credits. The credit pays the debt first, so buy more than the debt. |

3. Wait a few minutes. OwnSand checks the billing status every minute.

OwnSand then removes the limits and resumes the sandboxes that it paused for non-payment. It does not resume a sandbox that you paused. Sandboxes that reached their maximum lifetime in the meantime are deleted.

## Prevent an interruption

- Turn on [automatic top-up](/guide/accounts-billing/credit#automatic-top-up) with a monthly cap that is higher than your usual usage.
- If you do not use automatic top-up, set the low-balance alert to the cost of a few days of usage.
- Add a second person as an admin of the billing account, so that more than one person gets the emails and can pay.
- Before you transfer ownership of an organization, prepare a billing account for the new owner. Unlink the billing account before you transfer or delete a team.

## Next steps

- [Billing troubleshooting](/guide/accounts-billing/troubleshooting) lists the error messages.
