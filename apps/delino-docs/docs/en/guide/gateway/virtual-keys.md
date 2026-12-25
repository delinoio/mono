# Virtual keys

A virtual key is the token that an application uses to send inference requests. It works in one workspace. You can limit, rotate and revoke it without a change to the provider key.

To issue, rotate or derive a key, you need the `manage` and `use` permissions in the workspace. To change or revoke a key, `manage` is sufficient.

## Issue a key

In the console, open **Virtual keys** and select **Issue virtual key**. Enter a name and the optional limits, and select **Issue virtual key**.

With the CLI:

```bash
printf '%s\n' '{
  "Name": "checkout-service",
  "Models": ["<upstream-model>"],
  "MicroUSD": 50000000,
  "ExpiresAt": "2027-06-30T00:00:00Z"
}' | delino-gateway rpc key.issue --input - --json
```

The result contains `KeyID`, `VersionID` and `Token`. The gateway stores only a digest of the token, so copy the token now. The token starts with `dgv_`.

| Field       | Console label                  | Meaning                                                                |
| ----------- | ------------------------------ | ---------------------------------------------------------------------- |
| `Name`      | **Name**                       | A name for people.                                                     |
| `Owner`     | **Service account ID**         | User or service account that owns the key. By default, you.            |
| `ExpiresAt` | **Expiration**                 | End of the validity, as an RFC 3339 time. By default, there is no end. |
| `Models`    | **Models, comma-separated**    | Permitted models.                                                      |
| `Providers` | **Providers, comma-separated** | Permitted providers.                                                   |
| `Requests`  | **Request cap**                | Maximum number of requests in the lifetime of the key.                 |
| `Tokens`    | **Token cap**                  | Maximum number of tokens in the lifetime of the key.                   |
| `MicroUSD`  | **Budget in micro-USD**        | Maximum cost in the lifetime of the key. USD 1 is 1000000.             |

- `Models` compares the model ID at the provider, not the name of the alias. A key with the alias name in this list cannot use the alias.
- If you omit `Models` or `Providers`, the key adds no restriction. An empty list permits nothing.
- A cap of zero means no cap. The caps never reset. For a daily, weekly or monthly budget, use a [policy](/guide/gateway/policies#budgets).

A key works only while its owner has the `use` permission in the workspace. If the owner leaves the team, the requests of the key get status 403. For applications, use a [service account](/guide/gateway/access#service-accounts) as the owner. The service account needs the `use` permission.

To use your [own accounts](/guide/gateway/account-pools), issue and rotate the key yourself. If another person issued, rotated or derived the key for you, it cannot use them.

## Change a key

In the row of the key, select **Edit**. With the CLI, send the `KeyID` and the fields to change:

```bash
printf '%s\n' '{"KeyID":"<key-id>","MicroUSD":80000000}' |
  delino-gateway rpc key.update --input -
```

Omitted fields keep their value. The gateway checks the new values at the next request. You cannot change a revoked key, an expired key or an ephemeral key.

For rate limits, access rules and content rules of one key, set a [key policy](/guide/gateway/policies).

## Rotate a key {#rotate}

A rotation creates a new token for the same key. The key ID, the limits and the recorded usage stay.

1. In the row of the key, select **Rotate**. Enter an overlap in seconds, during which the old token also works. With the CLI:

   ```bash
   printf '%s\n' '{"KeyID":"<key-id>","OverlapSeconds":3600}' |
     delino-gateway rpc key.rotate --input - --json
   ```

2. Copy the new token to the application.
3. Check in **Virtual keys** or with `key.list` that the new version has a `LastUsed` time.

**Warning:** Without an overlap, the old token stops immediately.

To end an overlap early, revoke only the old version:

```bash
printf '%s\n' '{"KeyID":"<key-id>","VersionID":"<old-version-id>"}' |
  delino-gateway rpc key.revoke --input -
```

### Schedule a rotation {#schedule}

The gateway can rotate a key at a given time and write the new token to a secret store. The operator registers the destination in the [`SECRET_STORES` setting](/guide/gateway/settings#secret-stores) with the purpose `delivery`.

In the console, select **Inspect** in the row of the key, and then **Schedule rotation**. With the CLI:

```bash
printf '%s\n' '{
  "KeyID": "<key-id>",
  "At": "2027-01-15T03:00:00Z",
  "Destination": "<store-ref>",
  "OverlapSeconds": 86400
}' | delino-gateway rpc key.schedule --input -
```

`key.list` shows the status of the rotation:

| Status        | Meaning                                                                                           |
| ------------- | ------------------------------------------------------------------------------------------------- |
| `scheduled`   | The time has not come.                                                                            |
| `unconfirmed` | The gateway started the delivery, and has no confirmation. The new token does not work.           |
| `delivered`   | The secret store confirmed the new token. It is active, and the overlap of the old token started. |
| `failed`      | The delivery failed. The old token still works, and the new token does not.                       |
| `cancelled`   | Somebody cancelled the rotation, or the key was no longer active.                                 |

The gateway never sends the same token a second time. After `failed`, correct the store and schedule a new rotation. If the status stays `unconfirmed`, cancel the rotation first, with **Cancel rotation** or `key.cancel`. The value in the store is then not valid: rotate the key and save the new token.

## Revoke a key

In the row of the key, select **Revoke**. With the CLI:

```bash
printf '%s\n' '{"KeyID":"<key-id>"}' | delino-gateway rpc key.revoke --input -
```

All tokens of the key and all its ephemeral keys stop immediately with status 401. You cannot undo a revocation. The key stays in the list, and its usage stays available.

## Ephemeral keys {#ephemeral}

An ephemeral key is a child of a virtual key. Give it to a short task instead of the parent key. Its token starts with `dge_`.

In the console, select **Inspect** in the row of the key, and then **Issue ephemeral key**. With the CLI:

```bash
printf '%s\n' '{
  "KeyID": "<parent-key-id>",
  "ExpiresAt": "2027-01-15T04:00:00Z",
  "Requests": 100
}' | delino-gateway rpc key.derive --input - --json
```

- `ExpiresAt` is required, and cannot be later than the expiration of the parent.
- The child cannot have more models or providers than its parent.
- The usage of the child also counts toward the limits of the parent.
- With a `RunID`, the key works only for one [agent run](/guide/gateway/agent-runs).
- You cannot change, rotate or derive from an ephemeral key. You can revoke it.

## Next steps

- [Connect an application](/guide/gateway/applications) shows where to put the token.
- [Policies and budgets](/guide/gateway/policies) adds rate limits and budgets.
