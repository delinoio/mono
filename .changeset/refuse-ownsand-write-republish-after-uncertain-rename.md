---
"ownsand-agent": patch
---

Fixed a guest file write retry that could replace a newer destination. When the rename into place reports an error and the Linux or macOS guest helper cannot confirm that nothing was published, the write now fails with `not_found` (`write completion is unknown`) and is not published again. NFS can apply a rename and still report an error.
