# Organizations and access

An organization holds devices, sandboxes, snapshots, members and API keys. Members and API keys of one organization cannot see another organization. You can be a member of more than one organization.

## Roles {#roles}

The owner has admin access to every product. Everyone else, including organization admins, can use OwnSand only if the owner grants them access under **Settings** → **Permissions** in Delino Console. The owner selects **Admin** or **Member**. These are the roles in the table below.

| Action                                                              | Owner | Admin | Member | API key |
| ------------------------------------------------------------------- | ----- | ----- | ------ | ------- |
| Create, use, pause and delete sandboxes                             | Yes   | Yes   | Yes    | Yes     |
| Manage warm pools                                                   | Yes   | Yes   | Yes    | Yes     |
| Create, export and delete snapshots and templates                   | Yes   | Yes   | Yes    | Yes     |
| See devices and the agent version policy                            | Yes   | Yes   | Yes    | Yes     |
| See the billing status                                              | Yes   | Yes   | Yes    | Yes     |
| See the organization and its members                                | Yes   | Yes   | Yes    | No      |
| Add and remove devices, create enrollment tokens, set device limits | Yes   | Yes   | No     | No      |
| Change the agent version policy                                     | Yes   | Yes   | No     | No      |
| Create and revoke organization API keys                             | Yes   | Yes   | No     | No      |
| Create and revoke your own personal API keys                        | Yes   | Yes   | Yes    | No      |
| See the balance and usage                                           | Yes   | Yes   | No     | No      |
| Link a billing account                                              | Yes   | No    | No     | No      |
| Transfer ownership, delete the organization                         | Yes   | No    | No     | No      |

Sandboxes, snapshots and templates belong to the organization, not to the person who created them. Everyone with access to OwnSand, and every API key, can use and delete them. The exception is the sandboxes that [SandRun](/guide/sandrun) creates for its runners and dev sessions, which only SandRun can reach. If people must not see each other's sandboxes, use separate organizations.

## Invite a member {#invite}

In **Settings** → **Members**, a team owner or admin enters the person's email address and shares the invitation link. The recipient must sign in with that verified primary email address and accept within 7 days.

## Change or remove a member {#members}

Manage team members in [Delino Console](https://console.delino.io) under **Settings** → **Members**. Only the owner can appoint admins or transfer ownership. An admin can remove ordinary members.

When you remove a member:

- the person immediately loses access to the organization, and their open connections to sandboxes end shortly after,
- pending invitations from this person are revoked,
- the person's ordinary OwnSand sandboxes keep running (sandboxes created for SandCrew are deleted when their owner loses access),
- the person's personal API keys and unused enrollment tokens stop working,
- organization API keys that the person created keep working. Revoke any keys that the person knows.

## API keys {#api-keys}

Programs, CI jobs and the CLI use an API key. There are two kinds:

- An **organization key** belongs to the organization. Owners and admins manage these keys. A key keeps working after the person who created it leaves.
- A **personal key** belongs to you. Everyone with access to OwnSand can create and revoke their own. It works only while you have that access, and OwnSand revokes it when you leave the organization.

Both kinds can use sandboxes, snapshots and templates, and read devices. They cannot manage members, devices or other keys.

1. In the console, open **API keys**. Owners and admins see the organization keys first, and can select **Personal API keys** to manage their own. Members see only their personal keys.
2. Select **Create API key**.
3. Enter a name that tells you which program uses the key, and select **Create key**.
4. Copy the key. It starts with `osk_`. The console shows it only once.
5. Store it in the secret store of the program, and supply it as `OWNSAND_API_KEY`.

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

### Transfer ownership

Under **Settings** → **Members**, the owner can transfer the team to another member. The former owner becomes an organization admin and loses product access until the new owner grants it again under **Settings** → **Permissions**.

**Warning:** Before you transfer or delete a team, unlink its billing account in Delino Accounts: open **Organizations** in the billing account, enter the organization slug and select **Unlink services**. The organization is blocked until the new owner links a billing account. Removing a billing link again less than 30 days after the last removal suspends the organization immediately. Otherwise, an organization in good standing has 72 hours before suspension. When OwnSand suspends the organization, it pauses running sandboxes and rejects commands and file transfers.

### Delete the organization

Only the owner can delete a team under **Settings** → **Members**. This permanently removes access to the organization across all products. You cannot delete a personal organization separately.

## Audit events {#audit}

OwnSand records changes to devices, enrollment tokens, API keys and policies, as well as when sandboxes start and end. It keeps these records for 90 days. They do not contain commands, output, files or labels. You cannot view audit events in the console, CLI, or API in this version.

## Next steps

- [Security and data](/guide/ownsand/security): how OwnSand stores credentials.
- [Accounts and billing](/guide/accounts-billing): billing accounts and prices.
