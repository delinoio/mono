# Organization

An organization in SandRun has its own members, keys, settings and history. You manage them in the [SandRun console](https://sandrun.delino.io).

## Roles

| Action                                                                           | Owner | Admin | Member   |
| -------------------------------------------------------------------------------- | ----- | ----- | -------- |
| See members, profiles, integrations, requests, runners, devices and audit events | Yes   | Yes   | Yes      |
| Create dev sessions and personal API keys                                        | Yes   | Yes   | Yes      |
| Run commands and copy files in a dev session                                     | Own   | Own   | Own      |
| Delete a dev session                                                             | All   | All   | Own only |
| Cancel requests and delete runners                                               | Yes   | Yes   | No       |
| Change runner profiles                                                           | Yes   | Yes   | No       |
| Change the OwnSand link, GitHub installations and agent integrations             | Yes   | Yes   | No       |
| Invite and remove members, and change roles                                      | Yes   | Yes   | No       |
| Change the dev session limit                                                     | Yes   | Yes   | No       |
| Transfer the ownership, and delete the organization                              | Yes   | No    | No       |

Each organization has exactly one owner. The role in OwnSand has no effect on the role in SandRun.

Nobody can read a saved credential. The console shows only when it was set.

## Invite a member

1. Open **Members** and select **Invite someone**.
2. Select the **Role**: **Admin** or **Member**. Select **Create link**.
3. Copy the link and send it to the person. The console shows the link only once.

The link works for one person and for 7 days. The person opens it, signs in with a Delino account and selects **Join organization**. SandRun sends no email.

To cancel an invitation, select **Revoke** in the list of pending invitations. SandRun also revokes the pending invitations of a person who leaves, or who is no longer an admin or owner.

## Change a role or remove a member

On the **Members** page, select a role in the row of the member, or select **Remove**. To leave the organization yourself, select **Leave organization**.

When a person leaves or is removed, SandRun immediately does the following:

- It revokes the personal API keys and the pending invitations of the person in this organization.
- It ends the dev sessions of the person and deletes their sandboxes.

Runner profiles, integrations and other work do not change. If the person knew the OwnSand API key or a vendor credential, replace it.

The owner cannot leave and cannot be removed. Transfer the ownership first.

## Personal API keys

A personal API key lets a program use dev sessions as you, for example the [CLI](/guide/sandrun/cli) or the [MCP server](/guide/sandrun/mcp). It works only for dev sessions in one organization. It cannot read or change other data.

1. Open **API keys** and select **Create API key**.
2. Enter a name with at most 64 characters, for example the name of the computer.
3. Select 30 days, 90 days, 365 days or **Never** in **Expires after**. The default is 90 days.
4. Select **Create key**, and copy the key. The console shows it only once.

You see only your own keys. An admin cannot see or revoke the keys of other members, but the removal of a member revokes all keys of that member. The list shows when each key was last used.

To replace a key, create a new key, change your programs, and then select **Revoke** for the old one. Programs cannot use a revoked key.

## Limit the dev sessions of each user

By default, a member can create any number of dev sessions. To set a limit, open **Settings**, enter a number in **Limit per user** and select **Save limit**. The limit counts sessions that are queued, starting or running. A lower limit does not end existing sessions. To remove the limit, clear the field and save.

## Audit events

**Audit events** shows the changes in the organization, newest first. All members can read them. SandRun keeps them for 90 days. Each event has the time, the action, the person, the target and, if necessary, the affected user. For actions with an API key, it also shows the key.

SandRun records these actions:

- the creation and deletion of the organization, a transfer of the ownership and changes of the settings
- invitations, new members, role changes and removals
- changes of the OwnSand link, GitHub installations, agent integrations and their credentials
- changes of runner profiles
- requests that a user canceled and runners that a user deleted
- the creation and revocation of personal API keys
- the creation and deletion of dev sessions

SandRun does not record the commands and file transfers of dev sessions. Audit events never contain credentials, commands, output or files.

## Transfer the ownership

1. The new owner must be a member of the organization.
2. Open **Settings**, select the person in **New owner**, and select **Transfer**.

You become an admin. Only the new owner can give the ownership back.

## Delete the organization

**Warning:** You cannot undo this action. SandRun cancels all waiting requests, deletes all runners and removes all members, keys, integrations and profiles.

1. Open **Settings** and select **Delete organization**.
2. In each GitHub organization, uninstall the SandRun GitHub App. SandRun cannot uninstall it.
3. Revoke the OwnSand API key in the OwnSand console, and the vendor credentials at the vendors.

If a device is offline or a vendor does not answer, the deletion can fail because SandRun must first delete the sandboxes and give back the sessions. Try again later.

The OwnSand organization, its devices and its templates do not change.

## Next steps

- [Security and data](/guide/sandrun/security)
- [OwnSand link](/guide/sandrun/ownsand-link)
