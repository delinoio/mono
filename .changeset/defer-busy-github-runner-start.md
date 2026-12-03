---
"sandrun-api": patch
---

Keep the sandbox and the job of a GitHub runner whose registration GitHub refuses to remove during a start retry because the runner took a job. The retry no longer fails the start, deletes the sandbox or sends a second runner program, and the delayed `in_progress` and `completed` events settle the existing runner. Cleanup after a failed start keeps the sandbox of a busy runner until the registration disappears or the give-up time passes.
