---
"sandrun-cli": patch
---

Do not let a concurrent `sandrun org use` save an organization again after `sandrun org delete` or `sandrun member leave` removed it. The older command now exits with an error.
