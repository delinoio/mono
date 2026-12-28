---
"@apps/delidev": patch
---

Start the `byoa` command from a `bin` directory only when DeliDev on Linux runs from a `share/DeliDev` directory, as the Debian and RPM packages install it. Before, an app in another directory without its own `delidev-byoa` could start an unrelated file with that name, for example `/bin/delidev-byoa`. It now reports that the command is missing.
