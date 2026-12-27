# Users and access

People and programs manage the gateway with accounts that are local to your installation. They are not Delino accounts.

## Scopes

- The **installation owner** is the account that `bootstrap` created. Only this account can create organizations, create recovery tokens, see the audit log of the whole installation and see the Hybrid status. You cannot transfer this role.
- An **organization** contains teams, and a **team** contains workspaces.
- You assign a role on an organization or a team. A role on an organization applies to all its teams. If a person also has a role on a team, the team role applies there.

A workspace has no roles of its own. To separate access, use a different team.

## Roles {#roles}

| Permission     | `viewer` | `member` | `admin` | `owner` | Allows                                                                                                                |
| -------------- | -------- | -------- | ------- | ------- | --------------------------------------------------------------------------------------------------------------------- |
| `view`         | Yes      | Yes      | Yes     | Yes     | View the configuration, requests, usage and health.                                                                   |
| `use`          | No       | Yes      | Yes     | Yes     | Own a working virtual key, run simulations, use the Playground and start runs.                                        |
| `manage`       | No       | No       | Yes     | Yes     | Change aliases, policies, virtual keys, models and alerts. Read the audit log.                                        |
| `manage_keys`  | No       | No       | Yes     | Yes     | Change providers and provider keys, connect your own accounts, change your own pools, and create and restore backups. |
| `manage_roles` | No       | No       | Yes     | Yes     | Invite people and assign roles.                                                                                       |

An admin can assign only the roles `viewer` and `member`. An owner can assign all roles. You cannot change your own role, and an organization must keep at least one owner.

In versions later than 0.6.4, only a person with the `owner` role in a team can change the team memberships of an organization owner.

In the console, open **Access** to see the members, the scopes, the service accounts and your sessions. With the CLI, `identity.list` shows the organizations, teams, workspaces, people and roles that you can see, with their IDs.

## Create a team or a workspace

In **Access**, open the **Org & Workspaces** tab, and select **+ Create organization**, **+ Create team** or **+ Create workspace**. With the CLI:

```bash
printf '%s\n' '{"Name":"Research","Organization":"<organization-id>"}' |
  delino-gateway rpc team.create --input -
printf '%s\n' '{"Name":"Staging","Team":"<team-id>"}' |
  delino-gateway rpc workspace.create --input -
```

A new team contains a workspace named `Default`. In this version, you cannot rename or delete an organization, a team or a workspace.

To work in another workspace, select it in the **Workspace** list in the console, or set `DELINO_GATEWAY_WORKSPACE` or `--workspace`.

## Invite a person

1. In **Access**, select **+ Invite user**. Enter the email address, the ID of the team or organization, and the role. With the CLI:

   ```bash
   printf '%s\n' '{"Email":"dev@example.org","Scope":"<team-id>","Role":"member"}' |
     delino-gateway rpc invite --input - --json
   ```

2. The result contains an invitation token that starts with `dgi_`. The gateway sends no email. Give the token to the person over a private channel.
3. Within 24 hours, the person opens the console, selects **Accept an invitation token**, and enters the token and a password of at least 12 characters.

An invitation works only for an email address that has no account. For a person who already has one, assign a role instead.

## Change or remove a role

In the **Members & Roles** tab, use **Assign role**, **Transfer** or **Remove role** in the person's row. With the CLI:

```bash
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>","Role":"admin"}' |
  delino-gateway rpc role.bind --input -
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>"}' |
  delino-gateway rpc role.remove --input -
```

`team.transfer` moves a person to another team in one step. It needs `User`, the current team in `Scope`, the new team in `Team`, and `Role`. It fails if the person also has a role on the organization or already has access to the new team.

When a person loses the `use` permission, the virtual keys that they own stop working. Issue new keys with another owner before you remove the role.

## Service accounts {#service-accounts}

Use a service account for CI, automation, [AI agents](/guide/gateway/ai-agents) and applications.

1. In the **Service accounts** tab, select **+ Create service account**. With the CLI:

   ```bash
   printf '%s\n' '{
     "Name": "deploy",
     "Scope": "<team-id>",
     "Role": "admin",
     "Permissions": ["view", "use", "manage"]
   }' | delino-gateway rpc service.create --input - --json
   ```

2. Copy the token, which starts with `dgsa_`. The gateway does not show it again.
3. Pass it to the program as `DELINO_GATEWAY_TOKEN`, together with `DELINO_GATEWAY_WORKSPACE`.

- `Permissions` can contain `view`, `use`, `manage` and `manage_keys`, if both the role and you have them. Include only what the program needs. A service account cannot manage people, roles, teams, workspaces, sessions or other service accounts.
- The service account belongs to you. If you lose a permission, the service account loses it too.
- `Scope` is the ID of an organization, a team or one workspace.
- `ExpiresAt` is optional: a time such as `2027-01-31T00:00:00Z`, at most 365 days away. Without it, the token does not expire. `identity.list` shows the expiration date.
- You cannot rotate the token. To replace it, create a new service account, update the program and revoke the old one with `service.revoke` and its `ID`. Virtual keys that the old account owns stop working at the same time.

## Sessions and passwords

- A personal session lasts 12 hours. Reloading the console page does not extend it. If you signed in with a password, the console keeps the session when you reload. After an invitation, a password reset or an OIDC sign-in, reloading opens the sign-in page again.
- The **My sessions** tab lists your sessions. Select **Revoke** to end one. The CLI actions are `session.list` and `session.revoke`.
- You cannot change a password directly. The installation owner creates a recovery token with **Recover** or `recover`, which starts with `dgr_`. Within 15 minutes, the person selects **Reset password with recovery token** on the sign-in page. The reset ends all of the person's sessions and removes the OIDC link. Afterward, the person must [confirm their own accounts](/guide/gateway/account-pools#manage) again.
- While signed in, the installation owner can also create a recovery token for their own account. Without a session or the password, recovery is not possible. Keep this password in a password manager.

## Sign in with OpenID Connect {#oidc}

The operator can allow sign-in with an ID token from your identity provider:

1. Set `OIDC_ISSUER` to the HTTPS issuer, and `OIDC_CLIENT_ID` to the client ID, on every gateway process, and restart the gateway.
2. Each person signs in once with their password and links the account: in **My sessions**, select **Link OIDC** and paste an ID token. The CLI action is `oidc.link`.
3. After that, the person can select **OIDC** on the sign-in page and paste a new ID token. The CLI action is `oidc.login`.

The token must be for this client ID only, and must contain a verified email address that matches the account's address. The gateway does not redirect to the identity provider, so you must get the ID token yourself. OIDC does not create accounts.

## Audit log {#audit}

The gateway records every management operation, including read operations and refused ones, with the time, the actor, the action, the target, the outcome and the request ID. It does not record the input.

- In the console, open **Health**, and then **Audit log**. With the CLI, use `audit.list`. You need the `manage` permission.
- For the whole installation, the installation owner uses `audit.list` without a workspace:

  ```bash
  env -u DELINO_GATEWAY_WORKSPACE delino-gateway rpc audit.list --json
  ```

The gateway keeps the entries for 365 days. Use the [`AUDIT_TTL` setting](/guide/gateway/settings) to change this period.

The gateway keeps at most 1,000 entries of calls without a signed-in actor, such as failed sign-ins, and at most 1,000 entries of refused calls by signed-in actors. When a limit is reached, it removes the oldest entry of that kind. Without a workspace, `audit.list` also returns the total number of refused calls for each action and outcome, in entries with `Count`.

## Next steps

- [Virtual keys](/guide/gateway/virtual-keys) gives applications access to models.
- [Security and data](/guide/gateway/security) lists all credentials and how to rotate them.
