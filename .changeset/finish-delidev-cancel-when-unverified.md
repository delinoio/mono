---
"@apps/delidev": patch
---

Finish a canceled DeliDev packaging or cold-cache CLI build when the process shutdown cannot be verified, even if the CLI or Cargo is still open. The wrapper now keeps the staging or build directory, prints its path, returns the signal status (`143` or `130`) and exits without waiting for the surviving process.
