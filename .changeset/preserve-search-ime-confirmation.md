---
"@apps/delino-docs": patch
"@apps/delino-site": patch
---

Keep Search open when Enter confirms an input method composition. Safari reports that Enter as key code 229 with `isComposing` false, and Search no longer opens the selected result for it.
