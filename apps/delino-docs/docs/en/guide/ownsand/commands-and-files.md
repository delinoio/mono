# Commands and files

You work with a running sandbox through commands and file operations. This page shows how to do this with the CLI. The [Go SDK](/guide/ownsand/go-sdk) can do the same. The console does not show command output or files.

The commands need an [API key](/guide/ownsand/organizations#api-keys) in `OWNSAND_API_KEY` and the organization ID in `OWNSAND_ORG`.

## Run a command {#run-a-command}

```sh
delino ownsand sandbox exec <sandbox-id> -- uname -a
```

Everything after `--` is the program and its arguments. The CLI writes the command's output to its own standard output and standard error, and exits with the command's exit code.

If the sandbox is paused, `sandbox exec` does not fail. It says so on standard error and waits until you resume the sandbox. Press Ctrl+C to stop waiting. A command that is already running when you pause the sandbox continues after you resume it, and the CLI might show no message during the pause.

OwnSand does not start a shell. To use pipes, variables or more than one command, start a shell yourself:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

In a Windows sandbox:

```sh
delino ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### Options

| Flag                   | Default                       | Meaning                                                       |
| ---------------------- | ----------------------------- | ------------------------------------------------------------- |
| `--env <name>=<value>` | none                          | Environment variable for the command. You can repeat the flag |
| `--cwd <directory>`    | Directory of the guest helper | Working directory. In a Linux sandbox, the default is `/`     |
| `--timeout <duration>` | no limit                      | Stop the command after this time, for example `10m`           |
| `--output json`        | `text`                        | Write one JSON object for each event                          |
| `--binary`             | off                           | With `--output json`, write the output as Base64              |

Put the flags before the sandbox ID or directly after it, and before `--`.

Other users of your computer who can list processes can see `--env` values. For a secret, write a file with mode `0600` into the sandbox and read it in the command.

### What a command can use

- **User:** `root` in Linux and macOS sandboxes, and `LocalSystem` in Windows sandboxes.
- **Environment:** In a Linux sandbox, `PATH` contains the usual system directories, and `HOME` is `/root`. In an image whose guest helper is from agent version 0.4.3 or earlier, `HOME` is `/`. There, use `--env HOME=/root` for programs that keep files in the home directory.
- **Input:** A command gets no standard input and no terminal. Programs that ask questions do not work. Use options that answer the questions automatically, such as `apt-get install -y`.
- **Size:** The command, its environment variables and its working directory can take up at most 256 KiB in total. If a script is longer, write it to a file first.

### Commands that run for a long time

The command runs on the device, independently of the connection. If the connection breaks, the CLI reconnects and continues the output.

- Ctrl+C ends only the CLI. The command keeps running in the sandbox. To stop a command, use `--timeout`, or stop its process with a second command.
- The CLI cannot attach to a command that it started earlier. The SDK can do this.
- When the timeout is reached, OwnSand asks the processes in a Linux or macOS sandbox to stop, and kills them 10 seconds later. In a Windows sandbox, it ends them immediately.
- The device keeps the last 8 MiB of standard output and of standard error, so that the CLI can catch up after a broken connection. If the CLI misses more output than that, it prints `warning: output was lost`. If the output is large, write it to a file in the sandbox and read the file.

To start a process that keeps running after the command ends, put it in the background and send its output to a file:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### Exit status {#exit-status}

| Status       | Meaning                                                                     |
| ------------ | --------------------------------------------------------------------------- |
| `0` to `255` | Exit code of the command                                                    |
| `124`        | The timeout stopped the command                                             |
| `125`        | The sandbox ended before the command                                        |
| `127`        | The command could not start, for example because the program does not exist |
| `128` + n    | Signal n ended the command                                                  |
| `130`        | You pressed Ctrl+C                                                          |
| `255`        | The connection failed, or output was lost. The command may have run         |

A command can return the same numbers itself. For an unambiguous result in a script, use the JSON output.

### JSON output

```sh
delino ownsand sandbox exec --output json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

The last line is the result: `exited`, `failed`, `sandbox_ended` or `data_path_error`. With `--output json`, the exit status is 0 for every complete result, even if the command failed. Read `exit_code` from the last line. The status is 255 if the connection failed or output was lost.

## Copy files {#copy-files}

Copy a file into the sandbox:

```sh
delino ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

Copy a file from the sandbox:

```sh
delino ownsand file read <sandbox-id> /root/result.json --to result.json
```

Without `--from` and `--to`, the CLI uses standard input and standard output:

```sh
tar -cz src | delino ownsand file write <sandbox-id> /root/src.tar.gz
delino ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

There is no command to copy a directory. Pack it with `tar`, as in this example.

Rules:

- The path in the sandbox must be absolute, such as `/root/file` or `C:\work\file`.
- The parent directory must exist. Create it with a command first.
- `file write` replaces an existing file. The new content appears in one step at the end, so a program never reads a partial file. If the transfer stops, the old file stays.
- `--mode` sets the permissions as an octal number. The default is `0644`. For a secret, use `--mode 0600`. Windows sandboxes ignore the mode.
- `file read` reads regular files only. The sandbox makes a private copy of the file first, so you always get one consistent version, but the sandbox needs free disk space of the same size.
- `file read --to` replaces the local file only after the transfer is complete.

## Direct connection and relay {#transport}

The CLI first tries a direct, encrypted connection to the device. If the networks do not allow one within about 10 seconds, the CLI uses Delino's relay. The relay forwards the data without storing it, but its use is [billed](/guide/accounts-billing/prices).

`--transport`, or the variable `OWNSAND_TRANSPORT`, changes this:

| Value          | Effect                                                            |
| -------------- | ----------------------------------------------------------------- |
| `auto`         | Direct connection first, then the relay. This is the default      |
| `peer-to-peer` | Direct connection only. The operation fails if it is not possible |
| `relay`        | Relay only                                                        |

To see which connection a command used, add `--verbose`, or read `transport` in the JSON result. [Networking](/guide/ownsand/networking) lists the firewall rules for direct connections.

## Next steps

- [Command-line tool](/guide/ownsand/cli): all commands and variables.
- [Go SDK](/guide/ownsand/go-sdk): the same operations in a program.
