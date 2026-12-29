# Triggers and memory

## Choose when to start

Edit a workflow and check the organization, Linux profile and agent. Leave both trigger fields empty for manual starts only. You can still start a run manually with triggers enabled.

- **Repeat every:** Enter seconds from 60 to 31,536,000 (365 days). After a delay, missed intervals are combined into one scheduled start. SandFlow skips and records a scheduled start if any run of that workflow is still running, waiting or paused. The workflow can start again at the next scheduled time after all its runs succeed or are cancelled. You can still start runs manually or by event while a run is unfinished.
- **Start on event:** Enter a name. An authenticated `StartRun` request must match that name. Use a unique request ID per delivery and reuse it when retrying the same delivery. This starts a run. **Send event** on the [timeline](/guide/sandflow/runs) instead answers a step in an existing run.

A schedule does not grant permission to run commands. A goal's read-only manager asks before dispatching commands or agents unless you explicitly enable unattended delegation. Review the constraints and the permissions of the delegated work first. For a script, add [approval calls](/guide/sandflow/typescript) wherever you need a decision.

## Keep context between runs

Open **Memory** and save a Markdown note, for example the date of the last report. Keep secrets out. Each run starts with a copy of the definition and memory. Editing them affects future runs. The goal manager reads the note and can replace it on completion if the revision has not changed.

Search **Revision history** to find an earlier value. If someone changed the revision in another tab, copy your local edits before discarding the draft, then reapply them to the new text. **Delete memory** removes all revisions. You cannot save an empty document. Existing runs keep their records.

Workflow and trigger names allow 200 UTF-8 bytes each, source 128 KiB and constraints 16 KiB. Each JSON input and memory document allows 64 KiB. Revision searches allow 512 bytes.
