# Project: lino

## Goal

Give a person one assistant that remembers shared material, watches for changes and explains decisions with evidence.

## Project ID

`lino`

## Domain Ownership Map

- `apps/lino/`
- `apps/lino/src-tauri/`
- `servers/lino-api/`
- `protos/delino/lino/`

## Domain Contract Documents

- [protos-lino-api-contract](protos-lino-api-contract.md)
- [servers-lino-api-foundation](servers-lino-api-foundation.md)
- [servers-lino-assistant](servers-lino-assistant.md)
- [servers-lino-memory](servers-lino-memory.md)
- [apps-lino-foundation](apps-lino-foundation.md)
- [apps-lino-desktop](apps-lino-desktop.md)
- [apps-lino-onboarding](apps-lino-onboarding.md)

## Cross-Domain Invariants

The Go API also serves an installable mobile capture page under `/share/`. Keeping its static files and upload RPC on one origin avoids cross-origin file transfers. Its separate Logto scope permits an explicit save without granting read access to the assistant history.

Lino uses a Tauri native shell on Linux, macOS, Windows, iOS and Android. Linux uses CEF and the other hosts use the system webview. Only macOS and Windows can install and manage OwnSand or configure execution. Mobile users can use the assistant without setting up a computer on the phone. The Go service at `https://lino.api.delino.io` owns durable work and verifies the Logto identity. The assistant runs only in a sandbox and has no control of the desktop. Discovery, delegation and external actions must respect the owner's distinct permissions and spending limits.

OwnSand remains an independent system service. One device belongs to at most one organization. A different registration permits chat only. Delino Accounts retains the existing OwnSand subscription and balance requirements. Users never need to copy a device token.

For bounded private originals, Postgres keeps bytes with owner-scoped metadata so deletion and edits share a transaction. Larger objects require signed R2 transfers with the same owner checks before raising this limit. Private text retrieval uses the owner's records directly to avoid exporting personal material to a shared index. Any future AI index must enforce the same deletion and isolation rules.

## Change Policy

Update the affected contracts, bindings and consumers together when identity, dispatch, persistence or the wire protocol changes.

## References

- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [OwnSand](project-ownsand.md)
- [SandRun](project-sandrun.md)
- [SandCrew](project-sandcrew.md)
