---
"sandrun-cli": patch
---

Treat `--help` and `-h` after the root flag terminator as command operands, so `sandrun -- --help` reports an unknown command instead of printing root help.
