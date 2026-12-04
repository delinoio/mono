---
"sandrun-cli": patch
---

Validate every argument of `sandrun help` and `sandrun version` before they print usage, so an extra operand, an unknown flag, a missing flag value or an invalid `--output` value after `-h` or `--help` exits with status 2. Stop offering `json` in the `--output` help of `sandrun mcp`, and name `--output json` in the usage error that it already returns.
