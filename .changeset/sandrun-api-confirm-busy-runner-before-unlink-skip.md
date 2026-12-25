---
"@servers/sandrun-api": patch
---

Keep the GitHub installation link when a runner removal fails with a `422` that GitHub's busy flag does not confirm. Unlink now returns `unavailable` for such a failure and skips an idle runner only when GitHub reports it busy.
