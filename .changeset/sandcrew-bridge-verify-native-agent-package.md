---
"@servers/sandcrew-api": patch
---

Install the optional native agent package of `sandcrew-bridge` even when npm omits optional dependencies, and reinstall an adapter cache that lacks the native package of the target at its locked version instead of reusing it.
