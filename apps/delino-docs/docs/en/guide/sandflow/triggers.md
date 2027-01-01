# Triggers and memory

## Choose when to start

Edit a workflow and check the organization, Linux profile and agent. Leave both trigger fields empty for manual starts only. You can still start a run manually with triggers enabled.

- **Repeat every:** Enter seconds from 60 to 31,536,000 (365 days). After a delay, the scheduler groups missed intervals into one scheduled start. If any run of the workflow is running, waiting for input or approval, or paused, the scheduler records a skip and checks again at the next interval. Manual and event starts stay available while an earlier run is unfinished.
- **Start on event:** Enter a name. An authenticated `StartRun` request must match that name. Give each delivery its own request ID, a lowercase UUID v7, and reuse that ID when you retry the same delivery. This starts a run. **Send event** on the [timeline](/guide/sandflow/runs) instead answers a step in an existing run.

A schedule does not grant permission to run commands. A goal's read-only manager asks before dispatching commands or agents unless you explicitly enable unattended delegation. Review the constraints and the permissions of the delegated work first. For a script, add [approval calls](/guide/sandflow/typescript) wherever you need a decision.

## Keep context between runs

Open **Memory** and save a Markdown note, for example the date of the last report. Keep secrets out. Only goal workflows receive the note, not TypeScript workflows. Each run starts with a copy of the definition and memory. Editing them affects future runs. The goal manager reads the note and can replace it on completion if the revision has not changed.

Search **Revision history** to find an earlier value. If someone changed the revision in another tab, copy your local edits before discarding the draft, then reapply them to the new text. **Delete memory** removes all revisions. You cannot save an empty document. Existing runs keep their records.

Workflow and trigger names allow 200 UTF-8 bytes each, source 128 KiB and constraints 16 KiB. Each JSON input and memory document allows 64 KiB. Revision searches allow 512 bytes.
