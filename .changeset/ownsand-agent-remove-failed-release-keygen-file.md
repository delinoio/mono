---
"ownsand-agent": patch
---

Remove the key file that `release-manifest keygen` created when it fails to write or close it, so a retry no longer fails with `file exists`. A pre-existing output file stays untouched, and a failed cleanup is reported together with the write error.
