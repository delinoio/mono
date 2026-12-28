---
"@apps/console": patch
"@console/gateway-cloud": patch
"@console/ownsand": patch
"@console/sandcrew": patch
"delino-auth": patch
---

Reject an API or sign-in origin setting that has a control character in its authority, as the SandRun console already does. Before, a trailing control character could hide an empty port.
