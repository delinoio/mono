# Delino Gateway

Delino Gateway is a self-hosted AI gateway. Your applications send model requests to one endpoint, with a key and a model name that you define. The gateway selects the provider, adds the provider credential, applies your limits and records the cost.

**Delino Gateway is a development preview.** Interfaces can change between versions. Start with a mock provider, and set limits before you use a provider that charges you.

## Who it is for

- **Application developers** call one endpoint with the SDK of OpenAI, Anthropic or Gemini. They do not handle provider credentials.
- **Platform teams** change the model, the provider or the credential behind a name, without a change to the applications.
- **Budget owners** set limits for a workspace, a customer, a key or an agent run, and see the cost of each request.
- **Subscribers** use several of their own AI subscriptions through one model name, and see what is left in each one.

## How it works

One executable, `delino-gateway`, contains the server, the web console and the command-line tool. It keeps its state in PostgreSQL.

1. An application sends a request with a virtual key and the name of an alias.
2. The gateway checks the key, the policies and the budgets.
3. It selects a route of the alias, and sends the request to the provider in its original format.
4. If the provider fails before the response starts, the gateway can try the next route.
5. The gateway returns the response, and records the attempts, the tokens and the cost. It does not store the prompt or the response, unless you turn on the result cache.

The gateway forwards the native request format of the provider. It does not convert an OpenAI request into an Anthropic or Gemini request.

## Concepts

| Concept          | Meaning                                                                                                       |
| ---------------- | ------------------------------------------------------------------------------------------------------------- |
| **Installation** | One database with its installation key. One or more gateway processes use it.                                 |
| **Organization** | The top level for access. It contains teams.                                                                  |
| **Team**         | A group of people with roles. It contains workspaces.                                                         |
| **Workspace**    | The unit of configuration. Providers, aliases, keys, policies and usage belong to one workspace.              |
| **Provider**     | An upstream API endpoint and the API paths that you permit. A mock provider needs no account and has no cost. |
| **Provider key** | The credential of an upstream account. It stays in the gateway.                                               |
| **Alias**        | The model name that applications send. It has one or more routes.                                             |
| **Route**        | One provider, one provider key and one upstream model, with its price and features.                           |
| **Pool**         | Several provider accounts of one person. A route can use a pool instead of one provider key.                  |
| **Virtual key**  | The token that an application uses for inference. It works in one workspace.                                  |
| **Policy**       | Access rules, limits and content rules for a workspace, a virtual key or a customer.                          |
| **Run**          | One agent execution. Requests with its ID share its limits, and you can stop it.                              |

An inference token and a management token are different. A virtual key cannot change the configuration. A personal session or a service account cannot send inference requests.

## Supported platforms

- The releases contain Linux executables for `amd64` and `arm64`, and a container image for both architectures.
- For other systems, [build the gateway from the source](/guide/gateway/installation#build).
- The gateway needs a PostgreSQL database.

## Current limits

- The installation stores its state in one encrypted database row. All write operations wait for each other. The time of each operation increases with the retained data. Test with your own load and retention before you use the gateway in production.
- `GET /v1/models` returns the list of one provider, not the list of your aliases.
- A mock provider does not support Realtime connections.
- After three consecutive failures, the gateway stops the use of a model. It uses the model again only after a successful health probe, and the probes are off by default. See [Health and recovery](/guide/gateway/routing#health).
- There is no compatibility guarantee for earlier versions.

## Find a page for your task

Set up the gateway:

- [Install the gateway](/guide/gateway/installation), or use [Docker Compose](/guide/gateway/docker-compose)
- [Quickstart](/guide/gateway/quickstart): from an empty database to the first request, without a provider account
- [Providers and keys](/guide/gateway/providers): connect a real provider
- [Aliases and routing](/guide/gateway/routing): prices, fallback, health and routing rules
- [Pools of your own accounts](/guide/gateway/account-pools): several subscriptions behind one alias

Give access and set limits:

- [Virtual keys](/guide/gateway/virtual-keys)
- [Policies and budgets](/guide/gateway/policies)
- [Users and access](/guide/gateway/access)
- [Agent runs](/guide/gateway/agent-runs)

Use and examine it:

- [Connect an application](/guide/gateway/applications), or a coding agent such as Claude Code, Codex or OpenCode
- [Inference API](/guide/gateway/inference-api)
- [Usage and costs](/guide/gateway/usage)
- [Requests and monitoring](/guide/gateway/monitoring)

Operate it:

- [Operate with an AI agent](/guide/gateway/ai-agents): MCP server, permissions and approvals
- [Workspace configuration](/guide/gateway/configuration): YAML, rollback, cache and shadow traffic
- [Deployment](/guide/gateway/deployment)
- [Backup and upgrade](/guide/gateway/backup-upgrade)
- [Security and data](/guide/gateway/security)
- [Troubleshooting](/guide/gateway/troubleshooting)

Find a detail:

- [Command reference](/guide/gateway/cli)
- [Settings reference](/guide/gateway/settings)

## Gateway Cloud

[Gateway Cloud](/guide/gateway/cloud) is a hosted preview. Delino can run the gateway for you, or you can manage the policy of your own installation from the cloud.

## License

Delino Gateway uses the Apache License 2.0. The [source code](https://github.com/delinoio/mono/tree/main/oss/gateway) is public.
