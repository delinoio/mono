---
"ownsand-cli": patch
---

Report an interrupted `sandbox exec` as running in the sandbox only after the `started` event arrived, and as unconfirmed when the interrupt came earlier, instead of claiming that the command keeps running in every case.
