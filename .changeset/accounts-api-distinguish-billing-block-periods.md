---
"@servers/accounts-api": patch
---

Queue a separate blocked or suspended notice for each block period of an organization link, also when a genuine recovery is followed by a block with the same start time. The deduplication key of a block that follows a recovery now ends with the recovery sequence; the key of the first block period is unchanged, and a pending notice that an older version queued without the sequence for a later block is still delivered while its block is current. During a rolling deploy, an older replica abandons the notice of a second or later block period as an invalid key.
