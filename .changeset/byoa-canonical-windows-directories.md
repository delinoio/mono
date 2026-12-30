---
"byoa": patch
---

Use final filesystem paths for the Windows working-directory policy so that junctions and distinct directory names are checked against the permitted trees.

Windows must be able to return a normalized path for a mapped network working directory. Some SMB shares require list and read access to the ancestor directories in the share.
