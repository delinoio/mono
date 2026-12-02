---
"ownsand-cli": patch
---

`ownsand --format json sandbox exec` now writes the bytes of an incomplete UTF-8 character that it held back as replacement text when a local interrupt ends the command. Before, an interrupt dropped those bytes from the JSON output. The exit status 130 and the diagnostic are unchanged.
