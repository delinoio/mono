---
"ownsand-agent": patch
---

On Linux guests, `ownsand-guest` now reports `EXEC_FAILURE_REASON_OTHER` with the message `program interpreter is not available` when an exec request names a program that exists but whose script interpreter or ELF loader is missing. It no longer reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND` for this case. A program that does not exist still reports `EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND`, and the message names no path. Windows and macOS guests behave as before.
