---
"ownsand-agent": patch
---

Preserve a directory, symlink or other entry that replaces a startup update leftover before its cleanup retry. The retry now inspects the path first: an absent path clears the record, a non-regular entry is left in place and dropped from the retry list, and an inspection error keeps the record pending and is reported.
