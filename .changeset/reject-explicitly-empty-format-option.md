---
"ownsand-cli": patch
---

Reject an explicitly empty `--format` value (`--format=` or `--format ""`) with exit status `2` and an `unknown format ""` diagnostic, also when the command asks for help. Before, the empty value fell back to the text format. An omitted `--format` still defaults to text.
