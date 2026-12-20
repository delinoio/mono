---
"@apps/delidev": patch
---

Stop the cold-cache Linux Tauri CLI build when the wrapper receives SIGINT or SIGTERM. The wrapper stops Cargo and its descendants, removes the incomplete build directory and exits with the signal status. A later run rebuilds and publishes the CLI.
