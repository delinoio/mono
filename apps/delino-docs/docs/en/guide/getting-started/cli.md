# Delino CLI

[Download and check the executable](/guide/getting-started/downloads), then open a new terminal. These commands need no credentials:

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## Choose the key for the task

- [OwnSand commands](/guide/ownsand/cli#sign-in) use a personal or organization key in `OWNSAND_API_KEY`. Set `OWNSAND_ORG` to the organization ID, not its URL name. Test with `delino ownsand device list`.
- [SandRun commands](/guide/sandrun/cli) use a personal key in `SANDRUN_API_KEY` for dev sessions. Set `SANDRUN_ORG` to the organization ID. Test with `delino sandrun session profiles`. Use the console for administration.
- [SandCrew commands](/guide/sandcrew) use `SANDCREW_API_KEY` and `SANDCREW_ORG`.
- [SandFlow commands](/guide/sandflow) use `SANDFLOW_API_KEY` and `SANDFLOW_ORG`.
- The [Delino MCP server](/guide/sandrun/mcp) (`delino mcp`) serves Gateway (read-only by default) and the configured Sand services. It uses each service's API key (or `delino login` for Sand services, and Gateway credentials for Gateway), and supports `delino mcp install` to register supported clients.

Do not paste a key into a command line. [Read it without echoing it](/guide/getting-started/downloads#access) or supply it through your automation system's secret store. One product's key does not authorize another product.

## Shared commands

`delino login` requires a registered tenant and application. Released files have no default registration. If you see an error about a missing tenant endpoint or application ID, use a key or [Delino Console](/guide/getting-started/console).

When you have a registered Logto tenant and application, `DELINO_LOGTO_ENDPOINT` and `DELINO_LOGTO_APP_ID` select the registration. Follow the browser instructions from `delino login`. `delino whoami` reads the saved sign-in offline. It does not test an API key or current access. `delino logout` deletes the sign-in and attempts to revoke it. It does not revoke API keys. Revoke those in the product that issued them.

For scripts, try `delino version --output json`. Shared commands take `--output text` or `--output json`, `--no-color`, `--verbose` and `--help` after the command name. Results go to standard output. Prompts, warnings and errors go to standard error. Exit codes are 0 for success, 1 for failure, 2 for incorrect usage and 130 for interruption. Product commands have their own flags and exit codes.
