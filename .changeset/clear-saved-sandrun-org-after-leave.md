---
"sandrun-cli": patch
---

Clear the saved organization of `sandrun org use` after a successful `sandrun org delete` or `sandrun member leave` of that organization. The cleanup runs under the credential store lock, so a concurrent `sandrun org use` of a different organization stays saved.
