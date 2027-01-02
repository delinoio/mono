---
title: Privacy and hardware
description: Where your data stays across Lino and Delino developer tools, and how Delino separates permissions and hardware control.
sidebar: false
outline: false
---

# Privacy and hardware boundaries

Running a sandbox on your machine keeps its disk local. It does not mean every record stays on that machine. Delino services store the information needed to coordinate your work, and model providers process the requests you send to them.

## Where your data stays

| Data                                                    | Where it stays                                                                                                                                                                                                                                                                                                                          |
| ------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Lino saved notes, links, files, and generated documents | Originals and generated documents are kept in Delino's hosted storage under your signed-in account, with access limited to that account. Deleting a memory removes its content, notes, inference, and links all at once.                                                                                                                |
| Lino conversations, tasks, and assistant state          | Assistant state is kept in Delino's hosted storage. The model provider you select processes Lino’s requests to the model. Depending on the request, this includes your messages, recent conversation and task summaries, and metadata, text excerpts, and extracted text (such as a screenshot transcription) from your saved material. |
| Lino background task execution                          | Runs inside a temporary read-only sandbox on your OwnSand device. Sandboxes have no access to your desktop or other local files.                                                                                                                                                                                                        |
| OwnSand sandbox disks and local snapshots               | Stay on the device that runs the sandbox. A snapshot leaves your device only if you explicitly export it.                                                                                                                                                                                                                               |
| OwnSand command output and sandbox file transfers       | Sent directly between your computer and your device when the network allows it; otherwise forwarded by a Delino relay without storage.                                                                                                                                                                                                  |
| SandRun jobs and dev sessions                           | SandRun manages the queue and session status. The work runs in virtual machines on your OwnSand devices.                                                                                                                                                                                                                                |
| SandCrew agent conversations                            | SandCrew stores the session transcript. The agent runs in a sandbox and sends requests to the selected model provider.                                                                                                                                                                                                                  |
| SandFlow workflows                                      | SandFlow stores workflow definitions, triggers, memory revisions, and run history, including approvals and step results.                                                                                                                                                                                                                |
| Self-hosted Delino Gateway database, keys, and logs     | Stay entirely inside your own Delino Gateway installation.                                                                                                                                                                                                                                                                              |
| Gateway Cloud                                           | The hosted service stores workspace settings, encrypted provider credentials, request metadata, usage records, and audit logs.                                                                                                                                                                                                          |
| BYOA agent prompts and sessions                         | Stay on the user’s computer and with the agent’s own model provider. Delino receives nothing.                                                                                                                                                                                                                                           |
| Billing accounts, credit, and invoices                  | Managed in [Delino Accounts](https://accounts.delino.io). Paddle processes payments and holds payment details.                                                                                                                                                                                                                          |

## Access across products

[Delino Accounts](https://accounts.delino.io) manages organization membership and product roles. Signing in to Delino Console or DeliDev does not grant access to every product. The Delino CLI uses a separate API key for each service. Each service checks your permissions before it returns data.

## Explicit boundaries in Lino

- **Saving never triggers hidden work:** Saving a note, file, or link stores the original without fetching the URL or starting an AI task.
- **Read-only by design:** Lino does its AI work inside a read-only sandbox. It cannot control your desktop, modify your local apps, make purchases, or send external messages on your behalf.
- **Provenance stays visible:** Original files, your personal notes, and Lino’s interpretations are stored separately, and briefings link back to the evidence they relied on.
- **No local data is removed silently:** Uninstalling Lino Desktop keeps an existing OwnSand service intact by default, and removing OwnSand always shows the affected local data first.

## Security and transparency

- [Delino Docs](https://docs.delino.io) has public guides for Lino and the Delino developer tools.
- Source code and release checksums (`SHA256SUMS`) are published on [GitHub](https://github.com/delinoio/mono).
- To report an issue or ask a question, email [support@delino.io](mailto:support@delino.io).

Learn more [about Delino](/about), explore [Lino](/lino), or view [Developer tools](/developers).
