---
"@apps/console": patch
---

Link the originating OwnSand sandbox in a sandbox action notification that completes after the user leaves its page, so the notification cannot be mistaken for a change to the sandbox currently shown. The link uses the mounted sandbox URL and no router context, so the notification still renders after a switch to another product.
