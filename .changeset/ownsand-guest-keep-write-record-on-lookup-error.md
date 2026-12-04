---
"ownsand-agent": patch
---

On Linux and macOS guests, `ownsand-guest` keeps the write cleanup record, the reservation and the staging link when the lookup after the publication rename fails with an error other than absence, such as a transient I/O error. The finish still succeeds and the destination keeps its bytes. A later sweep or a restart removes the staging link. Before, the record and reservation were removed and the staging link stayed behind with no record.
