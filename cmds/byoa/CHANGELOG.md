# byoa

## 0.3.2

### Patch Changes

- 70dad84: Require host opt-in for permanent Codex command prefix approvals. Show the full prefix and explain that the rule allows extra arguments across all Codex sessions and projects.

## 0.3.1

### Patch Changes

- 91ed28a: Reject Codex command approval requests that close without an answer, even when Codex lists a reject option before an allow option. The reply never asks Codex to store an execpolicy amendment.
- 275283e: Fail the pending ACP call when a reply has a missing or unsupported `jsonrpc` version, so a malformed `session/prompt` reply ends the turn with one protocol error and queued prompts can start.

## 0.3.0

### Minor Changes

- 9def2c5: Use final filesystem paths for the Windows working-directory policy so that junctions and distinct directory names are checked against the permitted trees.

  Previously working Windows SMB mappings can be rejected if Windows cannot normalize their paths. Before upgrading, ask the SMB administrator to grant the Windows account that runs `byoa` list and read access to the required ancestor folders in the UNC path. If that access cannot be granted, ask the administrator to share the working directory directly. Map a drive to that share and update both `--allow-dir` and the requested working directory to use the new mapping.

### Patch Changes

- 1c6ef35: Show ACP execute tool working directories and warn when they are outside the run directory.
- 33bef17: Treat redirected null devices as non-terminals when deciding whether `byoa run` can ask permission questions or print color.
- ce62e4e: Show requested Codex access before the agent's reason so it stays visible when the reason is shortened. Decline requests with access descriptions over 32 KiB without prompting.

  Preserve the line break between requested access and the agent's reason in React permission cards.

- 271d28d: Keep a BYOA request ID reserved until its final response or error is queued, so a duplicate cannot start while the original request is finishing.
- 89446b7: Apply the run directory policy before probing unpermitted Windows UNC and device volumes or accessing the filesystem with an empty policy. Return the same error for missing paths, files, and directories outside the policy.
- 98bc387: Wait for a Codex or ACP process to exit after a failed initialization before returning the error, starting a replacement or completing shutdown.
- 7b7c79a: Include the selected ACP permission option ID even when the ID is empty. SandCrew bridge replies use this encoding for automatic approvals.
- d61a5d6: Reword the help for `byoa status --json`. In the React components, the message for a login that is already in progress no longer says that another window is logging in.

## 0.2.6

### Patch Changes

- fb6e9fd: Codex approvals show the full command or the input being sent to an existing terminal. Pipelines and multiline scripts stay visible even when Codex supplies a shorter description.
- 8185e7b: A run that asks for permission with OpenCode 1 now keeps the rules of your `OPENCODE_PERMISSION` value and adds the rules of `byoa`, which have priority. Before, `byoa` replaced your value. A value that is not a valid permission configuration now fails the run.
- a1aa33c: `byoa run` no longer answers the first permission request with a line that you typed before the question.
- 22edd25: The log events for the start and the end of an agent process now carry the version of the agent. The `version` value is empty when the version is unknown.
- b4e6741: `byoa` now ignores a program in the current directory and continues to search the rest of `PATH`. Before, a relative or empty `PATH` entry with such a program hid all later entries, so `byoa` could report an installed agent as not installed or select another copy.
- e0446af: Show tool inputs, notebook cell changes, and replace-all behavior in Claude Code permission requests. List the rules and directories that an always-allow choice grants for the run. Omit the choice when Claude Code suppresses it or the full label cannot fit.
- fcd8d69: Read the current OpenCode version before starting each asking process so a launcher that switches versions gets the correct permission rules. Reject versions that cannot be identified or configured to ask.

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
