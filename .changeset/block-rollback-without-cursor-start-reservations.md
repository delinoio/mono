---
"sandrun-api": patch
---

Label the image as supporting Cursor start reservations and reject a VPS rollback to an image without that label before it starts, so a lease handoff cannot start a second program for the same claim.
