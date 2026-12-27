# byoa

## 0.2.5

### Patch Changes

- e621fb7: Reject an approval request of a Codex subagent whose run already ended, instead of showing it to, or auto-approving it in, an unrelated active run.
- ec424ec: Exit with code 2 instead of 1 when `byoa run --agent`, `byoa login` or `byoa logout` names an unknown agent. The error text does not change.

## 0.2.4

### Patch Changes

- 81d6742: Show `INFO` as the default log level in `byoa serve --help`, which showed `WARN`, and describe `--agent-path` more clearly.

## 0.2.3

### Patch Changes

- 9646fc9: Continue a session whose ID has 257 to 1024 bytes. `byoa` reported such an ID, but `start_run` and `run --session` rejected it as malformed.
- f76a9b0: Reword the messages for a failed turn and a failed logout. `codex failed the turn` and `claude failed the turn` are now `codex could not complete the turn` and `claude could not complete the turn`.
- 9646fc9: Do not show an unchanged line as removed and added again in the diff of a text replacement.
- c80ead8: Allow trusted services to start scoped sessions for one user and enforce read-only sessions from the first turn.

## 0.2.2

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.

## 0.2.1

### Patch Changes

- 4e92a5e: Do not write an ACP request or notification that reaches the writer after the connection closed. The call now reports the closed connection.

## 0.2.0

### Minor Changes

- 48be7d4: Move the public Go packages of BYOA to `github.com/delinoio/mono/go/byoa`. The import path `github.com/delinoio/mono/oss/byoa` no longer exists. Go programs that import `agent`, `codex`, `claude`, `acp` or `serve` must change the path. The exported API and the `byoa` command stay the same.

### Patch Changes

- 48be7d4: Move the `byoa` command, the BYOA npm packages and the Tauri plugin to the repository directories for their kind. The names of the packages, the command, the crate and the release files stay the same.
- c27377f: Make the command help easier to read.
- cbd9ebd: Share the BYOA ACP client and approval policy with SandCrew guests. Use BYOA to limit unchanged context in restart diffs.

## 0.1.0

### Minor Changes

- 1a12423: Add the `byoa` command. It finds Codex, Claude Code, Grok Build, Antigravity CLI and OpenCode, logs in to them, runs them in a terminal and serves them to an application with `byoa serve --stdio`.
