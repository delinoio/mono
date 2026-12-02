---
"ownsand-api": patch
---

Re-read the source snapshot location after the device locks in CreateSandbox. A create from an exported snapshot now imports it first when a concurrent state report detached the local copy.
