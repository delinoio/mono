---
"@servers/sandrun-api": patch
---

Bound the wait of the development launcher for a phase process group that stays live after `SIGKILL`. The launcher now fails with status 1 and a `sandrun_api_dev_group_still_live` record, keeps the build directory and starts no further phase.
