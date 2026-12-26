---
"delino-cli": minor
---

Add the `delino` command. It replaces the separate `ownsand` command, which gets no new release.

- Run `delino ownsand <command>` in place of `ownsand <command>`.
- Use `--output` in place of `--format`.
- Sign in with `delino login`. One sign-in covers every service. `DELINO_LOGTO_ENDPOINT`, `DELINO_LOGTO_APP_ID` and `DELINO_CONFIG_DIR` replace the `OWNSAND_LOGTO_*` variables and `OWNSAND_CONFIG_DIR`.
- `OWNSAND_API_KEY`, `OWNSAND_API_URL`, `OWNSAND_ORG` and `OWNSAND_TRANSPORT` keep their meaning.
