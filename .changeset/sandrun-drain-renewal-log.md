---
"@servers/sandrun-api": patch
---

Write the warnings of a failed or refused lease renewal during the shutdown drain in the background, so a blocked log sink cannot hold the lease worker past its shutdown deadline or delay the public HTTP drain.
