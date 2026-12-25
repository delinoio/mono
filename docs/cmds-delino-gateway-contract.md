# Delino Gateway Operator command

## Scope

The operator command lives in `oss/gateway/cmd/delino-gateway/`.

## Runtime and Language

Go. Ship one binary with the embedded console and server. Changesets versions the private, release-only `delino-gateway` package for [distribution](packages-delino-gateway-contract.md).

## Users and Operators

Installation owners, people and CI service accounts.

## Interfaces and Contracts

Serve the installation, bootstrap its first owner locally once, then invoke the same versioned management operations as the console. Offer JSON and readable text output. A `-h`, `--help` or `--version` flag that follows a command prints the help or the version and does not run that command: it sends no request, opens no installation database, starts no server and reads no password or input. Unknown options are still rejected.

The optional `cloud` commands target the [Cloud API](servers-gateway-api-contract.md). Register a native Logto application with device authorization and offline access. `cloud login` requests `gateway:manage` for `https://gateway.api.delino.io`. It prints the verification instructions on stderr and returns the short-lived access token on stdout. Discard the refresh token after the resource exchange. Configure the tenant and application with `DELINO_GATEWAY_LOGTO_ENDPOINT` and `DELINO_GATEWAY_LOGTO_APP_ID`.

Use `DELINO_GATEWAY_CLOUD_TOKEN` only for Cloud. Cloud defaults to the resource URL and accepts an explicit `--url`. It ignores local server and token settings. Use `cloud rpc` for hosted management and `cloud register`, `list`, `get`, `publish`, `rotate` and `revoke` for Hybrid. See the [Cloud guide](../oss/gateway/CLOUD.md).

`setup claude-code|codex|opencode` points a coding agent at a gateway alias. It supports Linux and macOS. Use only configuration that the client documents, in its user-level file. Refuse a directory inside a Git repository. Keep unrelated settings, comments and formatting, compare the decoded result with the intended change before a write, replace the file atomically and never write over a concurrent change. Store the virtual key with mode 0600 in a separate file that the client reads through its documented helper or file reference. Store the undo record and the first backup next to it. When a write fails, restore the previous key file, undo record and backup, and name an issued key that is not in use. `--undo` restores only values that still equal what the command wrote. It keeps the key file while a remaining setting refers to it. `--issue-key` calls `key.issue` once per client and address, with a name from the client and the host. `--dry-run` writes nothing and issues no key. Never print a key or a previous value.

## Storage

Read the installation configuration locally for bootstrap and serve. Do not persist personal or service credentials by default.

## Security

Read secrets outside command arguments. Do not send inference credentials as management authority.

## Logging

Use structured stderr events and sanitized request identifiers. Reserve stdout for requested results.

## Build and Test

Run `go test ./...` and exercise bootstrap and management against a clean installation. Follow the [source installation steps](../oss/gateway/README.md#start-a-local-installation) to build the React console and include it with `-tags=gateway_console`. Untagged builds support the CLI and API alone.

## Dependencies and Integrations

Gateway, embedded console and Connect client.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
