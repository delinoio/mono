---
"delino-cli": patch
---

Print the help of `delino ownsand sandbox exec --help <sandbox-id> <command> ...` and exit with 0 when the guest arguments after the first command word look like a flag, such as `--output yaml` or `--env`. Before, the CLI applied them to its own flags and exited with 2.
