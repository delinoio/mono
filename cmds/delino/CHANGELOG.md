# delino-cli

## 0.1.0

### Minor Changes

- 0ab710f: Add the `delino` command. It replaces the separate `ownsand` and `sandrun` commands, which get no new release.
  
  - Run `delino ownsand <command>` in place of `ownsand <command>`, and `delino sandrun <command>` in place of `sandrun <command>`. Change `sandrun mcp` in the configuration of a coding agent to `delino sandrun mcp`.
  - Use `--output` in place of `--format` of the former `ownsand` command.
  - Sign in with `delino login`. One sign-in covers every service. `DELINO_LOGTO_ENDPOINT`, `DELINO_LOGTO_APP_ID` and `DELINO_CONFIG_DIR` replace the `OWNSAND_LOGTO_*`, `SANDRUN_LOGTO_*`, `OWNSAND_CONFIG_DIR` and `SANDRUN_CONFIG_DIR` variables.
  - Run `delino sandrun org use <organization-id>` again, because the settings are in a new directory.
  - An empty `NO_COLOR` no longer turns color off in the SandRun commands.
  - The other `OWNSAND_*` and `SANDRUN_*` variables, such as `OWNSAND_API_KEY` and `SANDRUN_API_KEY`, keep their meaning.
- 356f10a: Remove vendor-initiated agent sessions from the console, CLI and SDKs. Use SandCrew for coding agents. GitHub Actions runners, dev sessions and the MCP server remain available.
