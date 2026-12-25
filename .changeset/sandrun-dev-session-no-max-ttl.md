---
"@apps/sandrun": minor
"@servers/sandrun-api": minor
"sandrun-cli": minor
---

Create `DEV_SESSION` runner profiles without a maximum lifetime. Leave the maximum TTL empty in the console, or omit `--max-ttl` or pass `--max-ttl none` in the CLI. The dev sessions of such a profile continue until they are deleted or their idle TTL ends, and the idle TTL is at most 7 days. `ListDevSessionProfiles` then reports no `max_ttl`. `GITHUB_JOB` and `AGENT_SESSION` profiles still require a maximum TTL.
