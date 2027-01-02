# Organization

An organization has one member list for all products. OwnSand manages the devices and sandboxes, and SandRun manages runner profiles and integrations. SandRun uses the OwnSand devices in the same organization, so you do not need to share an OwnSand API key with it.

## Roles

Member management, ownership transfer and organization deletion are organization-level actions in [Delino Console](https://console.delino.io).

| Action                                                                           | Owner | Admin | Member   |
| -------------------------------------------------------------------------------- | ----- | ----- | -------- |
| See members, profiles, integrations, requests, runners, devices and audit events | Yes   | Yes   | Yes      |
| Create dev sessions and personal API keys                                        | Yes   | Yes   | Yes      |
| Run commands and copy files in a dev session                                     | Own   | Own   | Own      |
| Pause and resume a dev session                                                   | Own   | Own   | Own      |
| Delete a dev session                                                             | All   | All   | Own only |
| Cancel requests and delete runners                                               | Yes   | Yes   | No       |
| Change runner profiles                                                           | Yes   | Yes   | No       |
| Manage GitHub installations                                                      | Yes   | Yes   | No       |
| Change the dev session limit                                                     | Yes   | Yes   | No       |
| Transfer ownership, and delete the organization                                  | Yes   | No    | No       |

The owner has admin access to every product. For everyone else, including organization admins, the owner grants access to each product under **Settings** → **Permissions**.

## Invite a member

In **Settings** → **Members**, a team owner or admin enters the person's email address and shares the invitation link. The recipient must sign in with that verified primary email address and accept within 7 days.

## Change a role or remove a member

Manage team members in [Delino Console](https://console.delino.io) under **Settings** → **Members**. Only the owner can appoint admins or transfer ownership. An admin can remove ordinary members.

When a person leaves or is removed, SandRun immediately does the following:

- It revokes the person's personal API keys in this organization.
- It ends the person's dev sessions and deletes their sandboxes.

Other work, runner profiles and integrations stay in place.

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

**Audit events** shows changes in the organization, newest first. All members can read them. SandRun keeps them for 90 days. Each event shows the time, the action, the person, the target and, where relevant, the affected user. For actions with an API key, it also shows the key. When another Delino service, such as SandCrew or SandFlow, acted for the person, the event also shows the client ID of that service.

SandRun records these actions:

- changes to settings and GitHub installations
- changes to runner profiles
- requests that a user canceled and runners that a user deleted
- creating and revoking personal API keys
- creating, pausing, resuming and deleting dev sessions

SandRun does not record the commands or file transfers of dev sessions. Audit events never contain credentials, commands, output or files.

## Transfer ownership

Under **Settings** → **Members**, the owner can transfer ownership of a team to another member. The former owner becomes an organization admin. Check product access after the transfer.

## Delete the organization

Only the owner can delete a team under **Settings** → **Members**. This permanently removes access to the organization across all products. You cannot delete a personal organization separately.

In each GitHub organization, uninstall the SandRun GitHub App. SandRun cannot uninstall it.

## Next steps

- [Security and data](/guide/sandrun/security)
- [Use OwnSand devices](/guide/sandrun/ownsand-link)
