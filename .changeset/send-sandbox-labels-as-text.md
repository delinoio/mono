---
"ownsand-api": patch
---

Send the sandbox labels of a create request to the database as text instead of a byte slice. Previously, a connection that uses the simple query protocol rendered the byte slice as a bytea hex literal, and the insert failed with an invalid JSON error. The stored labels do not change.
