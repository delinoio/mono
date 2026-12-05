---
"ownsand-agent": patch
---

On Linux and macOS guests, `ownsand-guest` now reports `EXEC_FAILURE_REASON_PERMISSION_DENIED` when an exec request names a program without a path separator, the `PATH` search finds a file with that name that the helper cannot execute, and no later `PATH` directory holds an executable one. It no longer reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND` for this case. A later executable match still runs, and a program that no directory holds still reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND`.
