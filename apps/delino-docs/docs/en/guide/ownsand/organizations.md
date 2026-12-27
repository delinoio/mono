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
| See the balance and usage                                   | Yes   | Yes   | No     | No      |
| Link and unlink a billing account                           | Yes   | No    | No     | No      |
| Transfer ownership, delete the organization                 | Yes   | No    | No     | No      |

The owner has admin access to every product. For everyone else, including organization admins, the owner grants access to each product under **Settings** → **Permissions**.

Sandboxes, snapshots and templates belong to the organization, not to the person who created them. Any member can use and delete them. If people must not see each other's sandboxes, use separate organizations.

## Invite a member {#invite}

In **Settings** → **Members**, a team owner or admin enters the member’s email address and shares the invitation link. The recipient must sign in with that verified primary email address and accept within 7 days.

## Change or remove a member {#members}

Manage team members in [Delino Console](https://console.delino.io) under **Settings** → **Members**. Only the owner can appoint admins or transfer ownership. An admin can remove ordinary members.

When you remove a member:

- the person immediately loses access to the organization, and open connections to sandboxes end,
- pending invitations from this person are revoked,
- the person's sandboxes keep running,
- API keys and enrollment tokens that the person created keep working. Revoke any keys that the person knows.

## API keys {#api-keys}

Programs, CI jobs and the CLI use an API key. A key belongs to the organization, not to a person. It can use devices, sandboxes, snapshots and templates. It cannot manage members, devices or other keys.

1. In the console, open **API keys**, and select **Create API key**.
2. Enter a name that tells you which program uses the key, and select **Create key**.
3. Copy the key. It starts with `osk_`. The console shows it only once.
4. Store it in the secret store of the program, and supply it as `OWNSAND_API_KEY`.

A key does not expire, and you cannot limit its permissions. Use a separate key for each program so that you can replace one without affecting the others.

To replace a key:

1. Create a new key, and give it to the program.
2. Make sure that the program works with the new key.
3. Select **Revoke** next to the old key, and confirm. Programs that use the old key stop working immediately.

You cannot restore a revoked key.

## Settings of the organization {#settings}

| Tab in **Settings**  | Content                                                                                           |
| -------------------- | ------------------------------------------------------------------------------------------------- |
| **General & Policy** | Organization ID, your role, and the [agent version policy](/guide/ownsand/manage-devices#updates) |
| **Billing & Usage**  | Billing account, balance and this month's usage. For owners and admins                            |

### Transfer the ownership

Under **Settings** → **Members**, the owner can transfer the team to another member. The former owner becomes an organization admin. Check product access after the transfer.

**Warning:** Transferring ownership unlinks the billing account. The organization is blocked until the new owner links a billing account. After 3 days without a link, OwnSand pauses the running sandboxes.

### Delete the organization

Only the owner can delete a team under **Settings** → **Members**. This permanently removes access to the organization across all products. You cannot delete a personal organization separately.

## Audit events {#audit}

OwnSand records changes to members, invitations, devices, enrollment tokens, API keys and policies, as well as when sandboxes start and end. It keeps these records for 90 days. They do not contain commands, output, files or labels. In this version, no page, command or API shows them.

## Next steps

- [Security and data](/guide/ownsand/security): how OwnSand stores credentials.
- [Accounts and billing](/guide/accounts-billing): billing accounts and prices.
