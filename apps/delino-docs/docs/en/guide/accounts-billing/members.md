# Members and roles

A billing account has one owner and can have more members. The members of a billing account are independent of the members of the organizations that it pays for.

## Create a billing account

1. In [Delino Accounts](https://accounts.delino.io), open **Billing** and select **Create billing account**.
2. Enter a name with 1 to 100 characters. The name does not have to be unique.
3. Select **Create**.

You become the owner. A new billing account has no credit, and it cannot pay for usage until you [start the subscription](/guide/accounts-billing/credit#start). You can create more than one billing account, but each one needs its own subscription.

Owners and admins can change the name in **Settings**.

## Roles {#roles}

| Action                                                                            | Owner | Admin | Viewer |
| --------------------------------------------------------------------------------- | ----- | ----- | ------ |
| Read the balance, credit, ledger, usage, subscription, settings and organizations | Yes   | Yes   | Yes    |
| See the members                                                                   | Yes   | Yes   | Yes    |
| Open the invoices                                                                 | Yes   | Yes   | No     |
| Start, cancel and resume the subscription                                         | Yes   | Yes   | No     |
| Add credit, and change automatic top-up and the low-balance alert                 | Yes   | Yes   | No     |
| Link an organization that they own                                                | Yes   | Yes   | No     |
| Change the name                                                                   | Yes   | Yes   | No     |
| Invite people, change roles, and remove admins and viewers                        | Yes   | Yes   | No     |
| Leave the billing account                                                         | No    | Yes   | Yes    |
| Transfer the ownership                                                            | Yes   | No    | No     |
| Delete the billing account                                                        | Yes   | No    | No     |

Owners and admins also receive the [billing emails](/guide/accounts-billing/credit#emails).

## Invite a person {#invite}

1. Open the billing account, and then **Members**.
2. Select **Invite by email**.
3. Enter the email address. It must be the primary email address of the Delino account that the person will use.
4. Select the role, **Viewer** or **Admin**, and select **Send invitation**.

The person gets an email with a link. The invitation appears in **Pending invitations** until the person accepts it.

- The link works once and expires after 7 days.
- An email address can have only one pending invitation for each billing account.
- You can create at most 30 invitations in 24 hours. One email address can receive at most 5 invitations in 24 hours. These limits count the invitations to all billing accounts, also the invitations that you revoked.

To cancel an invitation, select **Revoke** next to it. To send a new link to the same person, revoke the pending invitation first.

## Accept an invitation {#accept}

1. Open the link in the invitation email.
2. Select **Sign in to accept**, and sign in with the email address that received the invitation.
3. Select **Accept invitation**.

The billing account opens. If you signed in with an account that has another email address, sign out, open the link again and use the correct account.

## Change a role or remove a member

In **Members**, owners and admins can select **Admin** or **Viewer** for each other member. The change applies immediately. To remove a person, select **Remove** and then **Remove member**.

A change of the members does not change the linked organizations. They stay linked, also when the person who linked them leaves.

Nobody can change the role of the owner or remove the owner.

## Leave a billing account {#leave}

Admins and viewers can select **Leave billing account** in **Members**. You lose the access immediately. An owner or admin can invite you again. The owner must transfer the ownership first.

## Transfer the ownership {#transfer}

1. Invite the new owner, if this person is not a member yet.
2. In **Members**, select **Make owner** next to the person, and then **Transfer ownership**.

The person becomes the owner immediately, and you become an admin. Only the new owner can give the ownership back to you.

## Delete a billing account {#delete}

**Warning:** Deletion cannot be undone. The subscription ends immediately, and Delino does not refund the remaining credit.

Only the owner can delete a billing account. These conditions must be true:

- The balance is $0 or more.
- No organization is linked. Unlink each organization in the OwnSand console: open **Settings**, then **Billing & Usage**, and select **Unlink billing account**. OwnSand blocks an organization that has no billing account.
- No top-up waits for the confirmation of its payment.

To delete the billing account, open **Settings**, select **Delete billing account** and confirm. All members lose the access, and the pending invitations stop working. Download the invoices that you need before you delete the billing account, because its pages are not available after that.

## Next steps

- [Start the subscription](/guide/accounts-billing/credit#start).
- [Link an organization](/guide/accounts-billing#set-up-billing).
