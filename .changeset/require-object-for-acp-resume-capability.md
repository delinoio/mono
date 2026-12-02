---
"sandcrew-bridge": patch
---

The bridge now reports `resume_session` only when the agent advertises `sessionCapabilities.resume` as an object. A boolean, string, number or array value is a malformed advertisement and no longer counts as support.
