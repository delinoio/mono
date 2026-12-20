---
"@servers/ownsand-api": patch
---

Return the stored `join_time` from `AcceptInvitation`. The response used the clock reading, which has nanosecond precision, while `ListMembers` and `UpdateMemberRole` return the microsecond value that the database keeps, so the same membership showed two different join times.
