# Troubleshooting

Look up the text or error code that you see to find the cause and the fix.

## First checks

1. Run `byoa status` in a terminal. It shows whether `byoa` finds each agent, and the agent's version and login.
2. Start the agent itself, for example `claude` or `codex`, and send a short prompt. If this fails, the problem is in the agent.
3. In an application, read the [log of the plugin](/guide/byoa/tauri#logs).

If the agent works in the terminal but not in your application, the application probably uses a different `PATH`. See [The agent has the state "Not installed"](#not-found-in-application).

## Messages in the application

### BYOA is not installed

The plugin did not find the `byoa` executable. The log has the event `byoa_command_not_found`.

- If you set `command_path`, check that the path is absolute, that the file exists and that it is executable. The plugin does not search anywhere else.
- Check that `externalBin` in `tauri.conf.json` has the name of your sidecar, and that your Rust code uses the same name, with `.exe` on Windows.
- Without `command_path`, install `byoa` in a [directory that the plugin searches](/guide/byoa/tauri#search).

### BYOA needs an update

`byoa` and `@delino/byoa-react` use different major versions of the protocol. Update `byoa`, the plugin and the npm packages to the current release. If you ship `byoa` with your application, check that `command_path` selects this file and not an old installation.

### BYOA stopped

`byoa` did not start, or it ended. Select **Check again** to start it again. If the message comes back, look for one of these causes:

- **A permitted directory does not exist.** `byoa serve` then ends immediately with `permitted directory: the directory does not exist`. Create the directory, or allow only directories that exist.
- **A permitted directory is not absolute.** The message is `permitted directory: the path is not absolute`.
- **Windows denies access to the path of a permitted directory.** Versions of `byoa` later than 0.2.6 check the final path that Windows reports. For a network share, the Windows account can need list and read access to the parent folders of the UNC path. The message is `permitted directory: Windows denied access while resolving the final directory path`. If you cannot get this access, share the directory itself and use that share.
- **The permission is missing.** Add `byoa:default` to the window's capability, and check the window label in the capability.
- **The plugin is not registered.** Add `tauri_plugin_byoa::init` to the builder.
- **The executable is for another platform.** Check the [file for your target](/guide/byoa/distribution#files).

The log contains the message from `byoa`. You can also run the same command in a terminal: `byoa serve --stdio --allow-dir <directory>`.

### The agent has the state "Not installed" {#not-found-in-application}

The program is not in one of the [places that `byoa` searches](/guide/byoa/agents#search). A desktop application on macOS does not get your shell's `PATH`.

- Run `command -v codex` in a terminal, but with your agent's program name. If the directory is not in the list, install the agent with its official installer, or set the path with `agent_path`.
- A path that you set with `agent_path` or `--agent-path` must be absolute. If it is wrong, `byoa` reports "not installed" and does not search anywhere else.

### Version ... is too old

Run the [agent's update command](/guide/byoa/agents#install) and select **Check again**. If you have two installations, `byoa` uses the first one in `PATH`. Update that one, or select the other one with `agent_path`.

### Not logged in, although you logged in

- Select **Check again**. The list does not change on its own.
- Check that you logged in to the same installation and with the same user account of the operating system.
- An environment variable in your shell, for example an API key or another configuration directory, is not available to an application that you start from the desktop.

### The login state is unknown

The agent did not report its login state in time, or it gave an answer that `byoa` cannot read. Start the agent itself and complete its first setup. Then select **Check again**.

### Open login page does nothing

In a Tauri window, `window.open` has no effect. Pass `openUrl` to `ByoaProvider`, for example with the function from `@tauri-apps/plugin-opener`, and add the permission `opener:default`. BYOA opens only `https` pages.

### The components have no styles

Import `@delino/byoa-react/styles.css`. The unstyled components in `Agent`, `Login`, `Setup` and `Run` have no styles.

## Error codes {#error-codes}

In TypeScript, the codes are values of the enum `ErrorCode`. In the protocol, they have the prefix `ERROR_CODE_`.

| Code                       | Cause                                                                                                                                                                                                                          | Fix                                                                                                                                 |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `INTERNAL`                 | A defect in BYOA.                                                                                                                                                                                                              | [Report it](https://github.com/delinoio/mono/issues/new) with the log.                                                              |
| `INVALID_REQUEST`          | A field has an invalid value: an empty prompt, a directory that does not exist, a relative path, an unknown model, or a session that already has an active run. In the protocol, also a malformed line.                        | Check the prompt, the directory and the model. Wait for the active run.                                                             |
| `UNSUPPORTED_REQUEST`      | This version of `byoa` does not know the request.                                                                                                                                                                              | Update `byoa`.                                                                                                                      |
| `UNSUPPORTED_PROTOCOL`     | This version of `byoa` does not support the major version of the protocol.                                                                                                                                                     | Use compatible versions of `byoa` and the client.                                                                                   |
| `UNSUPPORTED_FEATURE`      | The agent does not have this login method or logout, or this version of `byoa` does not know the agent.                                                                                                                        | Use a method of `loginMethods`. Log in to Claude Code and OpenCode with their own commands.                                         |
| `NOT_FOUND`                | The session, the run, the permission request or the option does not exist.                                                                                                                                                     | For a session, use the agent and the directory of the first run, or start a new session. Ignore it for a closed permission request. |
| `LOGIN_IN_PROGRESS`        | A login or logout of the same agent is active in this connection.                                                                                                                                                              | Complete or cancel it.                                                                                                              |
| `CANCELLED`                | The user or the application cancelled the request.                                                                                                                                                                             | None.                                                                                                                               |
| `AGENT_NOT_INSTALLED`      | `byoa` did not find the program.                                                                                                                                                                                               | [Install the agent](/guide/byoa/agents#install).                                                                                    |
| `AGENT_INCOMPATIBLE`       | The program is older than the minimum version, or it is a version of OpenCode that `byoa` cannot make ask for permission.                                                                                                      | Update the agent. For a new major version of OpenCode, update `byoa`.                                                               |
| `LOGIN_REQUIRED`           | The agent is not logged in, or the login expired.                                                                                                                                                                              | Log in again.                                                                                                                       |
| `LOGIN_FAILED`             | The vendor rejected the login, or the user did not complete it in time.                                                                                                                                                        | Try again. If it fails again, log in with the agent itself to see its message.                                                      |
| `USAGE_LIMIT_REACHED`      | The plan or the API account has no usage left.                                                                                                                                                                                 | Wait until `retryTime`, when it is set, or use another agent.                                                                       |
| `DIRECTORY_NOT_ALLOWED`    | The policy does not allow the working directory. A symbolic link can point to another directory. In versions of `byoa` later than 0.2.6, a missing directory or a file outside the permitted directories also gives this code. | Allow the directory with `allow_directory`, and open a new connection.                                                              |
| `AUTO_APPROVE_NOT_ALLOWED` | The policy does not allow automatic approval.                                                                                                                                                                                  | Start the run without automatic approval, or call `allow_auto_approve()`.                                                           |
| `AGENT_FAILED`             | The agent's process failed, ended or sent data that `byoa` cannot read.                                                                                                                                                        | See [The agent failed](#agent-failed).                                                                                              |

A `ByoaError` without a code means that the connection to `byoa` ended before the answer.

## The agent failed {#agent-failed}

`byoa` discards the error output of the agent, because it can contain prompts and paths. The message of `byoa` names only the step that failed:

| Message                                                                                                              | Cause                                                                                                                           |
| -------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `<program> did not start`                                                                                            | The operating system could not start the program. Check its permissions and, for an npm installation, that `node` is available. |
| `the agent did not answer <step> in time`                                                                            | The program started but did not answer, for example because it waits for its first setup.                                       |
| `the agent rejected <step> with error <number>`                                                                      | The agent returned an error. Grok, Antigravity and OpenCode also report a usage limit this way.                                 |
| `the agent process ended during <step>`                                                                              | The program stopped, for example after a crash or an update.                                                                    |
| `claude ended without a result`                                                                                      | Claude Code stopped before the end of the turn. An invalid settings file is a possible cause.                                   |
| `codex could not complete the turn`, `claude could not complete the turn`                                            | The model request failed, for example because of a network problem.                                                             |
| `the agent ended the turn before it was complete`                                                                    | The agent stopped its turn without a result.                                                                                    |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | Correct or remove this environment variable.                                                                                    |

To find the cause, run the agent itself in the same directory with the same prompt.

BYOA does not repeat the run. Check your files before you start it again, because the agent could already have changed some of them.

## Messages of the command

| Message                                                                                   | Fix                                                                                                                                           |
| ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | Run the command that the message shows. OpenCode has a similar message.                                                                       |
| `unknown agent "<name>"`                                                                  | Use `codex`, `claude-code`, `grok`, `antigravity` or `opencode`.                                                                              |
| `must be <agent>=<path> with a known agent`                                               | Correct the value of `--agent-path`, for example `claude-code=/usr/local/bin/claude`.                                                         |
| `agy does not support this login method`                                                  | Run `byoa login antigravity` without `--device-code`.                                                                                         |
| `log out with the claude command`                                                         | Run `claude auth logout`.                                                                                                                     |
| `opencode does not support a logout`                                                      | Run `opencode auth logout`.                                                                                                                   |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | Run `byoa` in a terminal with the prompt as an argument, or read the warning about [automatic approval](/guide/byoa/runs#automatic-approval). |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | Run `byoa` in a terminal so that you can answer.                                                                                              |
| `serve needs --stdio and takes no argument`                                               | Start `byoa serve --stdio`.                                                                                                                   |

## The build fails

- **Cargo cannot select a version for `tauri`.** The plugin needs exactly `tauri` `3.0.0-alpha.7`. Set this version in `Cargo.toml`. Tauri 2 does not work.
- **npm reports a conflict for `@tauri-apps/api`.** Install `@tauri-apps/api@3.0.0-alpha.4`. The version `latest` is for Tauri 2.
- **The build reports that a resource path in `binaries/` does not exist.** Get the `byoa` file for the target that you build. Its name must end with the target.
- **Rust reports an unsupported edition or version.** Update Rust to 1.95 or later.
- **TypeScript does not find `@delino/byoa-react`.** Set `moduleResolution` to `bundler` or `nodenext`.

## Get help

[Open a GitHub issue](https://github.com/delinoio/mono/issues/new). Include the output of `byoa version`, the agent and its version, the operating system, the error code and the log. Remove account names and private data.
