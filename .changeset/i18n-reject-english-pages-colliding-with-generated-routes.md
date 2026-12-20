---
"delino-i18n": patch
---

Reject an English page whose document route equals the route of a generated locale page, such as `ko/index.md` and the generated Korean home `/ko`, so `check` and `translate` fail with `Duplicate document route` that names both pages instead of merging the routes silently.
