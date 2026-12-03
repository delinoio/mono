---
"ownsand-cli": patch
---

Accept a standalone `--` between a command group and its subcommand, such as `ownsand org -- create`. The CLI selects the subcommand after the `--` and treats the remaining arguments as operands.
