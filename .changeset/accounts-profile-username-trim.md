---
"@apps/accounts": patch
---

Trim the Profile username with the same white space as the API server (the set of Go's `strings.TrimSpace`), so surrounding U+0085 is accepted and U+FEFF is rejected before sending the update.
