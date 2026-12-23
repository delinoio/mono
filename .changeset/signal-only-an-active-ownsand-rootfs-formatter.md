---
"ownsand-agent": patch
---

Canceling an OwnSand root file system build now signals only the build's own formatter. A canceled build whose formatter already exited can no longer signal an unrelated process that reused the formatter's process ID.
