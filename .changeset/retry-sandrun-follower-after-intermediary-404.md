---
"sandrun-api": patch
---

Keep following an established runner exec when an intermediary's HTTP 404 outlasts the OwnSand SDK recovery window. Only a `not_found` answer from OwnSand ends the follower, so the saved exec ID is attached again and its exit is recorded without starting a replacement program.
