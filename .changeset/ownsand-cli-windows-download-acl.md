---
"ownsand-cli": patch
---

On Windows, `file read --to` over an existing file now creates its temporary file with the access control list of that file. A local user whom the file denies can no longer open the temporary file while the download prepares it.
