# Organization

An organization in SandRun has its own members, keys, settings and history. You manage them in the [SandRun console](https://sandrun.delino.io).

## Roles

| Action                                                                           | Owner | Admin | Member   |
| -------------------------------------------------------------------------------- | ----- | ----- | -------- |
| See members, profiles, integrations, requests, runners, devices and audit events | Yes   | Yes   | Yes      |
| Create dev sessions and personal API keys                                        | Yes   | Yes   | Yes      |
| Run commands and copy files in a dev session                                     | Own   | Own   | Own      |
| Pause and resume a dev session                                                   | Own   | Own   | Own      |
| Delete a dev session                                                             | All   | All   | Own only |
| Cancel requests and delete runners                                               | Yes   | Yes   | No       |
| Change runner profiles                                                           | Yes   | Yes   | No       |
| Change the OwnSand link, GitHub installations and agent integrations             | Yes   | Yes   | No       |
| Invite and remove members, and change roles                                      | Yes   | Yes   | No       |
| Change the dev session limit                                                     | Yes   | Yes   | No       |
| Transfer ownership, and delete the organization                                  | Yes   | No    | No       |

Each organization has exactly one owner. The role in OwnSand has no effect on the role in SandRun.

Nobody can read a saved credential. The console only shows when it was set.

## Invite a member

1. Open **Members** and select **Invite someone**.
2. Select the **Role**: **Admin** or **Member**. Select **Create link**.
3. Copy the link and send it to the person you want to invite. The console shows the link only once.

The link works for one person and expires after 7 days. The person opens it, signs in with a Delino account and selects **Join organization**. SandRun does not send an email.

To cancel an invitation, select **Revoke** in the list of pending invitations. SandRun also revokes the pending invitations that a person created when that person leaves or is no longer an admin or owner.

## Change a role or remove a member

On the **Members** page, select a role in the row of the member, or select **Remove**. To leave the organization yourself, select **Leave organization**.

When a person leaves or is removed, SandRun immediately does the following:

- It revokes the person's personal API keys and pending invitations in this organization.
- It ends the person's dev sessions and deletes their sandboxes.

Runner profiles, integrations and other work are not affected. If the person knew the OwnSand API key or a vendor credential, replace it.

The owner cannot leave and cannot be removed. Transfer ownership first.

## Personal API keys

A personal API key lets a program use dev sessions as you, for example the [CLI](/guide/sandrun/cli) or the [MCP server](/guide/sandrun/mcp). It works only for dev sessions in one organization. It cannot read or change other data.

1. Open **API keys** and select **Create API key**.
2. Enter a name with at most 64 characters, for example the name of the computer.
3. Select 30 days, 90 days, 365 days or **Never** in **Expires after**. The default is 90 days.
4. Select **Create key**, and copy the key. The console shows it only once.

You see only your own keys. An admin cannot see or revoke other members' keys, but removing a member revokes all of that member's keys. The list shows when each key was last used.

To replace a key, create a new key, switch your programs to it, and then select **Revoke** for the old one. Programs cannot use a revoked key.

## Limit the dev sessions of each user

By default, a member can create any number of dev sessions. To set a limit, open **Settings**, enter a number in **Limit per user** and select **Save limit**. The limit counts all sessions that have not ended, including queued and paused ones. Lowering it does not end existing sessions. To remove the limit, clear the field and save.

## Audit events

**Audit events** shows changes in the organization, newest first. All members can read them. SandRun keeps them for 90 days. Each event shows the time, the action, the person, the target and, where relevant, the affected user. For actions with an API key, it also shows the key.

SandRun records these actions:

- creating and deleting the organization, transferring ownership and changing settings
- invitations, new members, role changes and removals
- changes to the OwnSand link, GitHub installations, agent integrations and their credentials
- changes to runner profiles
- requests that a user canceled and runners that a user deleted
- creating and revoking personal API keys
- creating and deleting dev sessions

SandRun does not record the commands or file transfers of dev sessions. Audit events never contain credentials, commands, output or files.

## Transfer the ownership

1. The new owner must be a member of the organization.
2. Open **Settings**, select the person in **New owner**, and select **Transfer**.

You become an admin. Only the new owner can transfer ownership back.

## Delete the organization

**Warning:** You cannot undo this action. SandRun cancels all waiting requests, deletes all runners and removes all members, keys, integrations and profiles.

1. Open **Settings** and select **Delete organization**.
2. In each GitHub organization, uninstall the SandRun GitHub App. SandRun cannot uninstall it.
3. Revoke the OwnSand API key in the OwnSand console, and the vendor credentials at the vendors.

If a device is offline or a vendor does not answer, the deletion can fail, because SandRun must first delete the sandboxes and return the sessions to the vendor. Try again later.

The OwnSand organization, its devices and its templates are not affected.

## Next steps

- [Security and data](/guide/sandrun/security)
- [OwnSand link](/guide/sandrun/ownsand-link)
