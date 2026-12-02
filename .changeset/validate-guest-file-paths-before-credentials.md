---
"ownsand-cli": patch
---

`ownsand file read` and `ownsand file write` now check the guest path before they load credentials or open a local file. Before, a relative guest path without credentials reported a credential error instead of the usage error. Now the command exits with status 2 and the absolute-path message in both cases.
