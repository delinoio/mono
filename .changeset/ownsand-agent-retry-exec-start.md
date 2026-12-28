---
"ownsand-agent": patch
---

Send the exec start request again after a guest stream fails, until the guest shows the exec, so a stream that fails before delivery no longer ends the exec with `not_found`.
