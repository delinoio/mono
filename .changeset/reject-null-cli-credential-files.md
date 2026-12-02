---
"ownsand-cli": patch
"sandrun-cli": patch
---

Reject a credential file that holds the JSON value `null` as an invalid file. The CLI now tells the user to run `logout` and `login` instead of treating the file as empty credentials.
