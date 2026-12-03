---
"ownsand-api": patch
---

Log a create admission deadline that passes after a successful snapshot import as a create send failure instead of an import timeout, so only an expired import flow reports `import_timeout_create_failed`.
