---
"@apps/sandrun": minor
"@delino/sandrun-protos": minor
"@servers/sandrun-api": minor
"sandrun-cli": minor
"sandrun-sdk": minor
---

Pause and resume a dev session. The session owner calls `PauseDevSession` and `ResumeDevSession`, runs `sandrun session pause` and `sandrun session resume`, or uses the console. A paused session keeps its files and its running commands, and a resume waits in the queue for free capacity on the device that holds the session. When the maximum queue wait of the resume ends, the session is paused again. `GetDevSession` and `ListDevSessions` report `paused_at`, `resume_queued_at` and the state of the device. Paused sessions count toward the per-user dev session limit. A session whose saved state a device cannot restore ends with `RESTORE_FAILED`.
