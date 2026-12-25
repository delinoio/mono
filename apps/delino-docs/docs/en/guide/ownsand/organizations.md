# Organizations and access

An organization holds devices, sandboxes, snapshots, members and API keys. Members and API keys of one organization cannot see another organization. You can be a member of more than one organization.

## Roles {#roles}

| Action                                                      | Owner | Admin | Member | API key |
| ----------------------------------------------------------- | ----- | ----- | ------ | ------- |
| Create, use, pause and delete sandboxes                     | Yes   | Yes   | Yes    | Yes     |
| Create, export and delete snapshots and templates           | Yes   | Yes   | Yes    | Yes     |
| See devices and the agent version policy                    | Yes   | Yes   | Yes    | Yes     |
| See the billing status                                      | Yes   | Yes   | Yes    | Yes     |
| See the organization and its members                        | Yes   | Yes   | Yes    | No      |
| Create enrollment tokens, set device limits, remove devices | Yes   | Yes   | No     | No      |
| Change the agent version policy                             | Yes   | Yes   | No     | No      |
| Create and revoke API keys                                  | Yes   | Yes   | No     | No      |
| Invite and remove members, change roles                     | Yes   | Yes   | No     | No      |
| See the balance and the usage                               | Yes   | Yes   | No     | No      |
| Link and unlink a billing account                           | Yes   | No    | No     | No      |
| Transfer the ownership, delete the organization             | Yes   | No    | No     | No      |

An organization has exactly one owner. An admin cannot remove the owner or change the role of the owner.

Sandboxes, snapshots and templates belong to the organization, not to the person who created them. Each member can use and delete them. If people must not see the sandboxes of each other, use separate organizations.

## Invite a member {#invite}

1. In the console, open **Members**.
2. In **Invitations**, select **Invite someone**, choose the role, and select **Create link**.
3. Copy the link, and send it to the person. The console shows it only once.
4. The person opens the link, signs in, and selects **Accept invitation**.

A link works once and for 7 days. OwnSand does not send an email and does not check who uses the link, so send it through a private channel. To cancel it, select **Revoke** in the list of pending invitations.

## Change or remove a member {#members}

In **Members**, an owner or admin changes the role in the list, or selects **Remove**. You can leave an organization with **Leave organization**. The owner must transfer the ownership first.

When you remove a member:

- the person immediately loses access to the organization. Open connections to sandboxes end,
- pending invitations from this person are revoked,
- sandboxes of the person keep running,
- API keys and enrollment tokens that the person created keep working. Revoke the keys that the person knows.

## API keys {#api-keys}

Programs, CI jobs and the CLI use an API key. A key belongs to the organization, not to a person. It can use devices, sandboxes, snapshots and templates. It cannot manage members, devices or other keys.

1. In the console, open **API keys**, and select **Create API key**.
2. Enter a name that tells you which program uses the key, and select **Create key**.
3. Copy the key. It starts with `osk_`. The console shows it only once.
4. Store it in the secret store of the program, and supply it as `OWNSAND_API_KEY`.

A key has no expiry date and no smaller set of permissions. Use one key for each program, so that you can replace one without the others.

To replace a key:

1. Create a new key, and give it to the program.
2. Make sure that the program works with the new key.
3. Select **Revoke** next to the old key, and confirm it. Programs that use the old key stop working immediately.

You cannot restore a revoked key.

## Settings of the organization {#settings}

| Tab in **Settings**  | Content                                                                                           |
| -------------------- | ------------------------------------------------------------------------------------------------- |
| **General & Policy** | Organization ID, your role, and the [agent version policy](/guide/ownsand/manage-devices#updates) |
| **Billing & Usage**  | Billing account, balance and usage of the month. For owners and admins                            |
| **Danger Zone**      | Transfer the ownership and delete the organization. For the owner                                 |

### Transfer the ownership

The new owner must already be a member. In **Danger Zone**, choose the member in **New owner**, and select **Transfer**. You become an admin.

**Warning:** The transfer removes the link to the billing account. The organization is blocked until the new owner links a billing account. After 3 days without a link, OwnSand pauses the running sandboxes.

### Delete the organization

In **Danger Zone**, select **Delete organization**. This ends all sandboxes, removes all devices, API keys and members, and deletes the exported snapshots. You cannot undo it. Unpaid usage stays on the billing account.

## Audit events {#audit}

OwnSand records changes of members, invitations, devices, enrollment tokens, API keys and policies, and the start and end of sandboxes. It keeps these records for 90 days. They do not contain commands, output, files or labels. This version has no page, command or API to read them.

## Next steps

- [Security and data](/guide/ownsand/security): how OwnSand stores credentials.
- [Accounts and billing](/guide/accounts-billing): billing accounts and prices.
