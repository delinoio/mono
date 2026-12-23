---
"delino-ui": patch
---

Exclude `tabIndex` from `SkeletonProps` and drop it at render time, so a decorative `Skeleton`, which is hidden from screen readers, can no longer become an empty keyboard tab stop.
