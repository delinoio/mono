---
"ownsand-cli": patch
---

`ownsand sandbox create` no longer polls `GetSandbox` when the create reply is already `FAILED` or `DELETED`, as for an idempotent replay of an ended sandbox. It prints the received record with its state and end reason and exits with status 1 for `FAILED` and 0 for `DELETED`. Before, the extra read ran first, and a failing read hid the record.
