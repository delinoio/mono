---
"ownsand-cli": patch
---

`ownsand login` and `ownsand logout` now reject an operand that accompanies `-h` or `--help` (for example `ownsand login --help -- extra`) with a usage error and exit status 2, and they write no help. Help without an operand still exits with 0.
