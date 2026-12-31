# Backup and upgrade

There are two types of backup. A database backup saves the whole installation. A workspace archive saves the configuration and usage of one workspace, so that you can restore or move it.

|                  | Database backup       | Workspace archive                                             |
| ---------------- | --------------------- | ------------------------------------------------------------- |
| Made with        | PostgreSQL tools      | The console or `backup.create`                                |
| Contains         | The entire state      | Configuration, usage records, budgets and roles               |
| Does not contain | The installation key  | Usable provider keys, virtual keys, sessions and requests     |
| Encrypted with   | The installation key  | A password that you choose                                    |
| Use              | Recovering the server | Fixing an error in one workspace, moving to another workspace |

## Back up the installation {#database}

1. Make a backup of the PostgreSQL database every day, for example with `pg_dump`. The state is in the table `delino_gateway_state`, and its content is encrypted.
2. Keep `MASTER_KEY` in a different place. The backup is useless without the key, and the key gives access to the backup's content.

### Recover the installation {#disaster}

A database backup is a snapshot of the past. It does not know which keys you revoked, which requests ran or which costs occurred after it was made.

1. Restore the database, and keep the gateway unavailable to applications.
2. Start one gateway process with the same `MASTER_KEY`. Check `GET /readyz`.
3. Repeat the revocations of keys, roles and service accounts that you made after the backup.
4. Compare the usage with the providers' records, and adjust the budgets for the missing cost.
5. Send a request through a mock alias. Then make the gateway available.

## Archive a workspace {#archive}

You need both `view` and `manage_keys` permissions. The password must be 12 to 1024 bytes long. The archive cannot be opened without it.

If a backup job uses a service account without `view`, use `service.create` to create a replacement with `view` and `manage_keys`. Update `DELINO_GATEWAY_TOKEN` in the job and verify that it can create an archive. Before you revoke the old account, move any other programs that use its token and replace any virtual keys that it owns.

In the console, open **Configuration**, select **Create backup** and enter a password. Copy the value of `Archive`.

With the CLI:

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

The file contains the archive as Base64 text. It does not contain the password. The provider keys in the archive are also encrypted with the installation key, and a restore never uses them.

An archive can have up to 63 MiB of Base64 text. For a workspace with more data, `backup.create` fails with the code `resource_exhausted` and the message `archive_too_large`. Make a [database backup](#database) instead.

## Restore a workspace {#restore}

A restore needs the `manage` and `manage_keys` permissions. It has two steps, a preview and a confirmation.

A `backup.restore` request can have up to 64 MiB, which holds every archive that `backup.create` returns. The gateway refuses a larger request with the code `resource_exhausted` and changes nothing.

In the console, open the **Import & Backups** tab and select **Preview restore**. Enter the password and the archive, review the changes and select **Restore backup**.

With the CLI:

```bash
preview="$(printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json '{Password: ., Archive: $backup[0].Archive}' |
  delino-gateway rpc backup.restore --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'

confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json --arg confirm "$confirmation" \
    '{Password: ., Archive: $backup[0].Archive, Confirmation: $confirm}' |
  delino-gateway rpc backup.restore --input -
unset backup_password
```

In the same workspace, a restore has these effects:

- The configuration in the archive replaces the current configuration.
- The usage records in the archive are added to the current records.
- Roles, virtual keys, budget counters and active reservations do not change.
- Routes that use a provider key that was replaced or revoked after the backup are removed. Bind them again.
- Other people's [pools](/guide/gateway/account-pools#pool) stay as they are now. If another person's pool was removed after the backup, neither the pool nor its routes are restored.
- The restore fails if a current provider key belongs to a provider that the archive does not contain or that has a different base URL there. Revoke this key first.

If another person changes the workspace between the two steps, the gateway refuses the confirmation, and you need to create a new preview. A wrong password returns the code `invalid_argument`.

### Move a workspace {#move}

You can restore an archive into another workspace, even in a different installation.

1. Stop the traffic to the old workspace, and [settle](/guide/gateway/usage#settle) all uncertain requests. An archive with open reservations or unpriced requests cannot be moved.
2. Create the archive.
3. Create a new workspace. It must have no providers, aliases, provider keys or usage.
4. Restore the archive in the new workspace. Add `SourceWorkspace` with the ID of the old workspace to both steps. The console has the field **Source workspace ID for an empty destination**.
5. Add the provider keys, bind the routes and issue new virtual keys. The archive does not contain them.

The restore also moves the settled budget costs. By default, it does not move roles. To copy roles, use a new team that has only its default workspace, and add `GrantMappings` to both steps:

```json
[
  {
    "SourceUser": "<old-user-id>",
    "SourceScope": "<old-team-or-organization-id>",
    "Role": "member",
    "User": "<new-user-id>"
  }
]
```

The person must already have an account in the new installation, and must not have access to the new team.

## Upgrade {#upgrade}

Compatibility between preview versions is not guaranteed. Read the [release](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) notes first.

Version 0.9.0 and later check the stored routing, account and monitoring records at startup, and do not start if a record is incomplete or invalid. Before you upgrade from an earlier version, [settle all uncertain requests](/guide/gateway/usage#settle).

1. Write down the current version with `delino-gateway version` and keep the old executable or image.
2. Make a database backup.
3. Test the new version with a copy of the database on a separate host.
4. Stop **all** gateway processes. Never run two versions against the same database at the same time.
5. Install the new version and start it with the same settings.
6. Check `GET /readyz`, sign in to the console, and send a request through a mock alias. Then send one request to a real provider.

If the new version does not work, stop it and start the old version. If the new version changed the stored state so that the old version cannot start, restore the database backup and follow [Recover the installation](#disaster).

## Next steps

- [Security and data](/guide/gateway/security) describes what the state contains.
