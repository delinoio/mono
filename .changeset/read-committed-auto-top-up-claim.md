---
"accounts-api": patch
---

The automatic top-up worker now claims a pending top-up in a READ COMMITTED transaction. Before, a database default of REPEATABLE READ could leave a claim that waited for the billing account lock on an older snapshot, so it charged a top-up after a committed settings update had disabled it.
