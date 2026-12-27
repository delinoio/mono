---
title: Privacy and hardware
description: Where your data stays across Lino and Delino developer tools, and how Delino separates permissions and hardware control.
sidebar: false
outline: false
---

# Privacy and hardware boundaries

Delino software is designed around a straightforward rule: keep your execution and sensitive data on machines you control, and make every permission boundary explicit.

## Where your data stays

| Data                                                    | Where it stays                                                                                                                                                             |
| ------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Lino saved notes, links, files, and generated documents | Stored by Delino under your signed-in account, with access limited to that account. Deleting a memory removes its content, notes, inference, and links in one transaction. |
| Lino background task execution                          | Runs inside a temporary read-only sandbox on your OwnSand device. Sandboxes have no access to your desktop or other local files.                                           |
| OwnSand sandbox disks and local snapshots               | Stay on the device that runs the sandbox. A snapshot leaves your device only if you explicitly export it.                                                                  |
| Command output and sandbox file transfers               | Sent directly between your computer and your device when the network allows it; otherwise forwarded by a Delino relay without storage.                                     |
| Self-hosted Delino Gateway database, keys, and logs     | Stay entirely inside your own Delino Gateway installation.                                                                                                                 |
| BYOA agent prompts and sessions                         | Stay on the user’s computer and with the agent’s own model provider. Delino receives nothing.                                                                              |
| Billing accounts, credit, and invoices                  | Managed in [Delino Accounts](https://accounts.delino.io). Polar processes payments and holds payment details.                                                              |

## Explicit boundaries in Lino

- **Saving never triggers hidden work:** Saving a note, file, or link stores the original without fetching the URL or starting an AI task.
- **Read-only by design:** Lino runs model turns inside a read-only sandbox. It cannot control your desktop, modify your local apps, make purchases, or send external messages on your behalf.
- **Provenance stays visible:** Original files, your personal notes, and Lino’s interpretations are stored separately, and briefings link back to the evidence they relied on.
- **No local data is removed silently:** Uninstalling Lino Desktop keeps an existing OwnSand service intact by default, and removing OwnSand always shows the affected local data first.

## Security and transparency

- [Delino Docs](https://docs.delino.io) has public guides for Delino Gateway, OwnSand, SandRun, and BYOA by Delino.
- Source code and release checksums (`SHA256SUMS`) are published on [GitHub](https://github.com/delinoio/mono).

Learn more [about Delino](/about), explore [Lino](/lino), or view [Developer tools](/developers).
