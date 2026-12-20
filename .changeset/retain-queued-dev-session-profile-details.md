---
"@servers/sandrun-api": patch
---

Keep the profile name, guest OS and workspace path of a dev session that was canceled while queued after its runner profile is deleted. `CreateDevSession` now stores them on the request, and migration `00029_dev_session_profile_snapshot.sql` fills them for existing dev sessions whose profile still exists.
