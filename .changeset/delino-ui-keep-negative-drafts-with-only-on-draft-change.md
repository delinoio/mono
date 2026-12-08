---
"delino-ui": patch
---

Keep a typed minus sign in a `NumberInput` with a nonnegative `min`, `validateDraftBounds` and `onDraftChange` but no `draftRef`, so typing `-1` is no longer committed as `1`.
