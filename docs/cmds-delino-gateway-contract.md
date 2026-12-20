# Delino Gateway Operator command

## Scope

The operator command lives in `cmds/delino-gateway/`.

## Runtime and Language

Go. Ship one binary with the embedded console and server. Changesets versions the private, release-only `delino-gateway` package for [distribution](packages-delino-gateway-contract.md).

## Users and Operators

Installation owners, people and CI service accounts.

## Interfaces and Contracts

Serve the installation, bootstrap its first owner locally once, then invoke the same versioned management operations as the console. Offer JSON and readable text output.

## Storage

Read the installation configuration locally for bootstrap and serve. Do not persist personal or service credentials by default.

## Security

Read secrets outside command arguments. Do not send inference credentials as management authority.

## Logging

Use structured stderr events and sanitized request identifiers. Reserve stdout for requested results.

## Build and Test

Run `go test ./...` and exercise bootstrap and management against a clean installation. Follow the [source installation steps](../gateway/README.md#start-a-local-installation) to build the React console and include it with `-tags=gateway_console`. Untagged builds support the CLI and API alone.

## Dependencies and Integrations

Gateway, embedded console and Connect client.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
