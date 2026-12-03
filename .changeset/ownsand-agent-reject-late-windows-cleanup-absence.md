---
"ownsand-agent": patch
---

Reject an absent answer that arrives after the Windows setup cleanup deadline, an earlier build deadline or a build cancellation. The cleanup now fails with `ErrSetupCleanup` and names the phase and path.
