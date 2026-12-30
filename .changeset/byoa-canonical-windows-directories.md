---
"byoa": minor
---

Use final filesystem paths for the Windows working-directory policy so that junctions and distinct directory names are checked against the permitted trees.

Previously working Windows SMB mappings can be rejected if Windows cannot normalize their paths. Before upgrading, ask the SMB administrator to grant the Windows account that runs `byoa` list and read access to the required ancestor folders in the UNC path. If that access cannot be granted, ask the administrator to share the working directory directly. Map a drive to that share and update both `--allow-dir` and the requested working directory to use the new mapping.
