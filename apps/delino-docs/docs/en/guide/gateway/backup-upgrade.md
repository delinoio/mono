# Backup and upgrade

There are two types of backup. A database backup saves the complete installation. A workspace archive saves the configuration and the usage of one workspace, so that you can restore or move it.

|                  | Database backup        | Workspace archive                                         |
| ---------------- | ---------------------- | --------------------------------------------------------- |
| Made with        | PostgreSQL tools       | The console or `backup.create`                            |
| Contains         | The complete state     | Configuration, usage records, budgets and roles           |
| Does not contain | The installation key   | Usable provider keys, virtual keys, sessions and requests |
| Encrypted with   | The installation key   | A password that you select                                |
| Use              | Recovery of the server | Error in one workspace, move to another workspace         |

## Back up the installation {#database}

1. Make a backup of the PostgreSQL database every day, for example with `pg_dump`. The state is in the table `delino_gateway_state`, and its content is encrypted.
2. Keep `MASTER_KEY` in a different place. The backup is useless without the key, and the key gives access to the content of the backup.

### Recover the installation {#disaster}

A database backup is a view of the past. It does not know which keys you revoked, which requests ran and which costs occurred after the backup.

1. Restore the database, and keep the gateway unavailable for applications.
2. Start one gateway process with the same `MASTER_KEY`. Check `GET /readyz`.
3. Repeat the revocations of keys, roles and service accounts that you made after the backup.
4. Compare the usage with the records of the providers, and adjust the budgets for the missing cost.
5. Send a request through a mock alias. Then make the gateway available.

## Archive a workspace {#archive}

You need the `manage_keys` permission. The password has 12 to 1024 bytes. The archive cannot be opened without it.

In the console, open **Configuration**, select **Create backup** and enter a password. Copy the value of `Archive`.

With the CLI:

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

The file contains the archive as Base64 text. It does not contain the password. The provider keys in the archive are also encrypted with the installation key, and a restore never uses them.

## Restore a workspace {#restore}

A restore needs the `manage` and `manage_keys` permissions. It has two steps, a preview and a confirmation.

In the console, open the **Import & Backups** tab and select **Preview restore**. Enter the password and the archive, examine the changes, and select **Restore backup**.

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

- The configuration of the archive replaces the current configuration.
- The usage records of the archive are added to the current records.
- Roles, virtual keys, budget counters and active reservations do not change.
- Routes that use a provider key which was replaced or revoked after the backup are removed. Bind them again.
- The [pools](/guide/gateway/account-pools#pool) of other people stay as they are now. If a pool of another person was removed after the backup, the pool and the routes to it do not return.
- The restore fails if a current provider key belongs to a provider that the archive does not contain, or that has another base URL there. Revoke this key first.

If another person changes the workspace between the two steps, the gateway refuses the confirmation. Make a new preview. A wrong password gives the code `invalid_argument`.

### Move a workspace {#move}

You can restore an archive into another workspace, also in another installation.

1. Stop the traffic to the old workspace, and [settle](/guide/gateway/usage#settle) all uncertain requests. An archive with open reservations or requests without a price cannot be moved.
2. Create the archive.
3. Create a new workspace. It must have no providers, aliases, provider keys or usage.
4. Restore the archive in the new workspace. Add `SourceWorkspace` with the ID of the old workspace to both steps. The console has the field **Source workspace ID for an empty destination**.
5. Add the provider keys, bind the routes and issue new virtual keys. The archive does not contain them.

The restore also moves the settled costs of the budgets. It moves no roles by default. To copy roles, use a new team with only its default workspace, and add `GrantMappings` to both steps:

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

The person must already have an account in the new installation, and no access to the new team.

## Upgrade {#upgrade}

There is no compatibility guarantee between preview versions. Read the notes of the [release](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) first.

1. Write down the current version with `delino-gateway version`, and keep the old executable or image.
2. Make a database backup.
3. Test the new version with a copy of the database, on a separate host.
4. Stop **all** gateway processes. Do not run two versions with one database at the same time.
5. Install the new version, and start it with the same settings.
6. Check `GET /readyz`, sign in to the console, and send a request through a mock alias. Then send one request to a real provider.

If the new version does not work, stop it and start the old version. If the new version changed the stored state so that the old version cannot start, restore the database backup and follow [Recover the installation](#disaster).

## Next steps

- [Security and data](/guide/gateway/security) shows what the state contains.
