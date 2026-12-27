// SPDX-License-Identifier: Apache-2.0

// Development environment launcher. A package `dev` script runs its
// development command through this launcher:
//
//   node ../../scripts/dev/with-infisical.mjs --path=/<folder> -- <command> [args...]
//
// When the repository root has an Infisical project configuration
// (`.infisical.yaml`, which `infisical init` creates and Git ignores), the
// launcher fetches the variables of the `dev`
// environment in the package's folder with
//
//   infisical export --env=dev --path=<folder> --format=json ...
//
// and starts the command with those variables added over the inherited
// environment. `--env=dev` is fixed: a default environment or a Git-branch
// mapping in the local project configuration cannot select another
// environment. Without a project configuration, the launcher starts the
// command directly with the inherited environment, so a checkout without
// Infisical access (for example an external contributor's) keeps working.
// When the configuration exists, injection is required: a missing CLI, a
// missing login or a failed fetch stops startup and the command does not run.
// The fetch never receives the `INFISICAL_*` or `TOKEN` variables of the
// shell, so the linked project and the CLI login apply; see exportEnvironment.
//
// Why `export` and not `infisical run`: `infisical run` keeps running as the
// parent of the command and forwards every signal that it receives to it. In a
// terminal, Ctrl-C reaches the whole foreground process group, so the command
// would receive SIGINT twice (directly and through the CLI), and a server
// development launcher aborts its graceful drain on the second signal. Moving
// the command into its own process group avoids the duplicate, but then
// Turborepo's forced stop of a task (SIGKILL to the task's process group)
// misses the command and leaves it running with its port. With `export`, the
// CLI exits before the command starts, so the command stays in the task's
// process group like a command that a package script starts directly.
//
// Signals: the launcher does not forward signals. The command is in the same
// process group and receives terminal and process-group signals itself. The
// launcher records SIGINT, SIGTERM, SIGQUIT and SIGHUP instead of exiting, so
// it waits for the command to finish its shutdown and exits with the
// command's status. A signal that arrives before the command starts (for
// example during the fetch) prevents the start. A signal sent only to the
// launcher's process ID does not reach the command; signal the process group.
//
// Start gate (POSIX): a group signal that arrives after the last check but
// before the command exists reaches the launcher only, and Node.js runs its
// listener later. The launcher therefore starts a shell that waits on file
// descriptor 3, handles the signals that it received, and then releases the
// shell, which replaces itself with the command (`exec`). A group signal ends
// the waiting shell, or reaches the command once, in the same process.
//
// Child processes use explicit argument arrays and `shell: false`, so the
// command must be an executable on PATH. The gate shell receives the command
// as separate arguments and never parses them. On Windows a `node_modules/.bin`
// shim is a `.cmd` file that `shell: false` cannot start; package scripts
// therefore run JavaScript tools as `node <package bin file>`.
//
// The launcher logs structured records on stderr. It never logs variable
// names or values, and the fetched values never leave the launcher's memory
// except as the command's environment.
import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { constants } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
// Workaround: import the namespace instead of `parseArgs`. Node.js before
// 18.3 lacks that export, and a missing named export fails at link time,
// before workspace-node.mjs can print the unsupported-runtime diagnostic.
// Applies to every `node:util` import in the workspace commands. Remove it
// only when the guard runs ahead of all imports or the Node.js baseline
// includes `parseArgs` for every runtime that can reach the guard.
import * as nodeUtil from "node:util";
import { isWorkspaceCli } from "../ci/workspace-node.mjs";

// How the development command receives its environment.
export const InjectionMode = Object.freeze({
  // Through `infisical export` with the root project configuration.
  Infisical: "infisical",
  // Directly, with the inherited environment only.
  Direct: "direct",
});

// Project configuration file names that the launcher reads. The launcher
// does not read the `.infisical.json` file of older CLI versions.
export const ProjectConfigFile = Object.freeze({
  Yaml: ".infisical.yaml",
});

// The only Infisical environment that development commands read.
export const DevelopmentEnvironment = "dev";

// Reasons for which the launcher stops before the command starts.
export const FailureReason = Object.freeze({
  CliMissing: "infisical_cli_missing",
  FetchFailed: "infisical_fetch_failed",
  OutputInvalid: "infisical_output_invalid",
  Interrupted: "infisical_fetch_interrupted",
});

// Names that the launcher never takes from Infisical, so that a development
// folder cannot replace the process's own search path, home or terminal
// settings. The list matches the reserved names of `infisical run`.
const ReservedNames = new Set([
  "HOME",
  "PATH",
  "PS1",
  "PS2",
  "PWD",
  "EDITOR",
  "XAUTHORITY",
  "USER",
  "TERM",
  "TERMINFO",
  "SHELL",
  "MAIL",
]);
const ReservedPrefixes = ["XDG_", "LC_"];

// An environment variable name that a POSIX shell and Node.js both accept.
const VariableName = /^[A-Za-z_][A-Za-z0-9_]*$/;

// Upper bound of the CLI output that the launcher reads.
const MaxExportBytes = 16 * 1024 * 1024;
const ExportTermGraceMs = 5_000;
const ExportKillGraceMs = 1_000;
// How long a stop signal waits before it terminates a running export. A
// terminal signal reaches the whole process group, so the export usually
// exits by itself within this time; the launcher then does not signal it.
const ExportSignalGraceMs = 250;

const StopSignal = Object.freeze({
  Interrupt: "SIGINT",
  Terminate: "SIGTERM",
  Quit: "SIGQUIT",
  HangUp: "SIGHUP",
});
const signalExitCode = (signal) => 128 + constants.signals[signal];

// The program of the start gate. It reports on descriptor 3 that it is ready,
// waits for one line there, closes the descriptor and replaces itself with the
// command. A closed descriptor without a line prevents the start. A subshell
// reads the line, so that the variable that holds it never replaces an
// exported variable of the same name in the command's environment. The gate
// exits with the status of the subshell, which is 1 at the end of the input
// and the signal status when a signal ends the wait.
// Workaround: Bash ignores SIGQUIT itself, so the trap ends the waiting gate
// with the SIGQUIT status. Resetting it restores the default for the command.
// Applies to a `/bin/bash` or Bash-based `/bin/sh` gate. Remove it only with
// the shell gate.
export const StartGateScript = [
  `trap 'exit ${signalExitCode(StopSignal.Quit)}' QUIT`,
  "printf . >&3",
  "(IFS= read -r release) <&3 || exit $?",
  "trap - QUIT",
  "exec 3<&-",
  'exec "$@"',
].join("; ");
// `$0` of the gate, which prefixes the shell's own messages.
export const StartGateName = "dev-env-start";

// The shell of the start gate and its options. Bash keeps environment names
// that are not shell identifiers, which dash drops. `-p` ignores `BASH_ENV`
// and imported functions, and `--norc` ignores the file that Bash reads when
// its standard input is a socket.
export function startGateShell() {
  return existsSync("/bin/bash") ? ["/bin/bash", "--norc", "-p"] : ["/bin/sh"];
}

// Exit status for invalid launcher arguments, as for other usage errors.
const UsageExitCode = 2;

const repositoryRoot = resolve(
  dirname(fileURLToPath(import.meta.url)),
  "../..",
);

const log = (record) => console.error(JSON.stringify(record));

class UsageError extends Error {}

class LaunchFailure extends Error {
  constructor(reason, message) {
    super(message);
    this.reason = reason;
  }
}

// A folder path is absolute, has no empty, `.` or `..` segment except the root
// itself, and contains only printable characters without whitespace.
function validFolder(path) {
  if (path === "/") return true;
  if (!path.startsWith("/") || /[\s\p{Cc}\\]/u.test(path)) return false;
  return path
    .slice(1)
    .split("/")
    .every((segment) => segment !== "" && segment !== "." && segment !== "..");
}

// Parses `--path=<folder> -- <command> [args...]`.
export function parseArguments(argv) {
  let tokens;
  try {
    ({ tokens } = nodeUtil.parseArgs({
      args: argv,
      options: { path: { type: "string" } },
      allowPositionals: true,
      tokens: true,
    }));
  } catch (error) {
    throw new UsageError(error.message, { cause: error });
  }

  const separator = tokens.findIndex(
    ({ kind }) => kind === "option-terminator",
  );
  if (separator === -1) {
    throw new UsageError("expected `--` before the development command");
  }
  const command = tokens.slice(separator + 1).map(({ value }) => value);
  if (command.length === 0) {
    throw new UsageError("expected a development command after `--`");
  }
  const [pathOption, extra] = tokens.slice(0, separator);
  if (pathOption === undefined) {
    throw new UsageError(
      "expected --path=<folder>, the package's Infisical folder",
    );
  }
  const unexpected = pathOption.inlineValue === true ? extra : pathOption;
  if (unexpected !== undefined) {
    throw new UsageError(
      `unexpected launcher argument ${JSON.stringify(argv[unexpected.index])}`,
    );
  }
  const folder = pathOption.value;
  if (!validFolder(folder)) {
    throw new UsageError(
      `invalid Infisical folder ${JSON.stringify(folder)}; use an absolute path such as /servers/accounts-api`,
    );
  }
  return { folder, command };
}

// Returns the project configuration file that the CLI would read from `root`,
// or null.
export function projectConfigFile(root) {
  return (
    Object.values(ProjectConfigFile).find((name) =>
      existsSync(join(root, name)),
    ) ?? null
  );
}

// Variables that configure the CLI's own logging. The servers use `LOG_LEVEL`
// for their logs, so a shell value such as `LOG_LEVEL=debug` must not make the
// CLI log debug records, and `LOG_DESTINATION=stdout` would mix its logs into
// the JSON output. The CLI reads `LOG_LEVEL` before it parses its flags, so the
// launcher removes these variables from the CLI's environment and also passes
// the logging flags.
const CliLoggingVariables = ["LOG_LEVEL", "LOG_DESTINATION", "LOG_FORMAT"];

// Windows compares environment variable names without regard to case, and a
// child process receives one value per name. JavaScript objects compare keys
// exactly, so a platform-aware key makes `Path` and `PATH` one name on win32
// while POSIX keeps differently cased names distinct.
function nameKey(name, platform) {
  return platform === "win32" ? name.toUpperCase() : name;
}

// Variables that select the CLI's project, account or instance: the
// `INFISICAL_*` variables and the legacy `TOKEN`. The CLI prefers them over the
// project configuration and the user's login. Turbo strict mode removes them
// from task environments, so a direct package launch removes them too, and both
// launches resolve the linked project.
const CliSelectorPrefix = "INFISICAL_";
const CliTokenVariable = "TOKEN";

// Environment of the CLI (the fetch and the root login check): the inherited
// environment without the CLI logging and selector variables. The development
// command still receives them. On win32 the variables match without regard to
// case, because Windows treats `Log_Level` as `LOG_LEVEL`; elsewhere only the
// uppercase spellings are removed.
export function exportEnvironment(env, platform = process.platform) {
  const removed = new Set(
    [...CliLoggingVariables, CliTokenVariable].map((name) =>
      nameKey(name, platform),
    ),
  );
  return Object.fromEntries(
    Object.entries(env).filter(([name]) => {
      const key = nameKey(name, platform);
      return !removed.has(key) && !key.startsWith(CliSelectorPrefix);
    }),
  );
}

// Environment of the development command: the inherited environment with the
// Infisical values added over it, as `infisical run` does. On win32 an
// inherited name that differs from an Infisical name only by case is removed
// first. Otherwise both spellings would reach the child, and Windows keeps
// only the first one in sorted order, which can be the stale inherited value.
// Other inherited variables stay untouched.
export function mergeEnvironment(
  inherited,
  injected,
  platform = process.platform,
) {
  const injectedKeys = new Set(
    Object.keys(injected).map((name) => nameKey(name, platform)),
  );
  // `Object.fromEntries` and spread define own data properties, so a variable
  // named `__proto__` stays an own property like in `parseExport`.
  return {
    ...Object.fromEntries(
      Object.entries(inherited).filter(
        ([name]) => !injectedKeys.has(nameKey(name, platform)),
      ),
    ),
    ...injected,
  };
}

// Arguments of the fetch.
export function exportArguments(folder) {
  return [
    "export",
    `--env=${DevelopmentEnvironment}`,
    `--path=${folder}`,
    "--format=json",
    "--silent",
    "--log-level=warn",
    "--log-destination=stderr",
  ];
}

// Converts the JSON output of `infisical export` (an array of objects with
// string `key` and `value` fields) into variables. Reserved names and names
// that are not valid variable names are skipped and only counted. On win32 the
// reserved names and prefixes match without regard to case, so a fetched
// `path` cannot replace the inherited `Path`, and entries that differ only by
// case are one variable.
export function parseExport(output, platform = process.platform) {
  let entries;
  try {
    entries = JSON.parse(output);
  } catch {
    throw new LaunchFailure(
      FailureReason.OutputInvalid,
      "infisical export did not print JSON",
    );
  }
  if (!Array.isArray(entries)) {
    throw new LaunchFailure(
      FailureReason.OutputInvalid,
      "infisical export did not print a JSON array",
    );
  }
  // Accepted entries stay in a map and become own data properties at the end.
  // Assigning `variables[entry.key]` on an object literal would invoke the
  // `Object.prototype.__proto__` setter for the valid name `__proto__` and
  // silently drop the variable instead of creating an own property.
  const accepted = new Map();
  let reserved = 0;
  let invalid = 0;
  for (const entry of entries) {
    if (
      entry === null ||
      typeof entry !== "object" ||
      typeof entry.key !== "string" ||
      typeof entry.value !== "string"
    ) {
      throw new LaunchFailure(
        FailureReason.OutputInvalid,
        "infisical export printed an entry without a string key and value",
      );
    }
    const key = nameKey(entry.key, platform);
    if (
      ReservedNames.has(key) ||
      ReservedPrefixes.some((prefix) => key.startsWith(prefix))
    ) {
      reserved += 1;
    } else if (!VariableName.test(entry.key) || entry.value.includes("\0")) {
      invalid += 1;
    } else {
      // A later entry with the same name replaces an earlier one, including
      // its spelling. The map keeps the position of the first entry.
      accepted.set(key, [entry.key, entry.value]);
    }
  }
  return {
    variables: Object.fromEntries(accepted.values()),
    reserved,
    invalid,
  };
}

let received = null;

// Stops the running `infisical export`, or is null when none runs.
// fetchVariables registers it and clears it when the export settles.
let cancelActiveExport = null;

// Records the first stop signal. The handlers also keep the launcher alive,
// so that it waits for the command, which receives the same group signal.
// The first signal during the export also starts the bounded shutdown of the
// export; the command has not started then, so nothing else would end it.
function installSignalRecording() {
  const handlers = Object.values(StopSignal).map((signal) => {
    const handler = () => {
      const first = received === null;
      received ??= signal;
      log({ event: "dev_env_signal", signal });
      if (first) cancelActiveExport?.();
    };
    process.on(signal, handler);
    return [signal, handler];
  });
  return () => {
    for (const [signal, handler] of handlers) process.off(signal, handler);
  };
}

// Resolves with the exit status of a child: its exit code, or the shell
// convention for a fatal signal.
function exitStatus(code, signal) {
  return code ?? (signal ? signalExitCode(signal) : 1);
}

// Runs `infisical export` in the repository root, where the CLI finds the
// project configuration, and resolves with its standard output. A stop signal
// during the export rejects with an `Interrupted` failure after a bounded
// shutdown of the CLI, so the caller can exit with the signal status.
function fetchVariables(folder) {
  return new Promise((resolvePromise, reject) => {
    const child = spawn("infisical", exportArguments(folder), {
      cwd: repositoryRoot,
      env: exportEnvironment(process.env),
      // Package tasks cannot answer terminal prompts. The CLI can still open
      // a browser, so root dev checks the session before starting Turbo.
      stdio: ["ignore", "pipe", "inherit"],
      shell: false,
    });
    const chunks = [];
    let size = 0;
    // Set once the launcher stops the export itself (overflow or signal).
    // The first reason wins; later events no longer change the outcome.
    let stopping = false;
    let shutdownTimer;
    // Completes the shutdown at once; set while the export is stopping.
    let finishStop = null;
    const signalExport = (signal) => {
      try {
        child.kill(signal);
      } catch {
        // Signal errors do not change the diagnostic or the deadline.
      }
    };
    // Stops the export: SIGTERM after `delayMs`, SIGKILL after the term
    // grace, and a rejection with `failure` once the CLI exited or the kill
    // grace ended. A descendant can hold stdout open after the CLI exits, so
    // the pipe is destroyed instead of waited for.
    const stopExport = (failure, delayMs) => {
      if (stopping) return;
      stopping = true;
      chunks.length = 0;
      const finish = () => {
        finishStop = null;
        clearTimeout(shutdownTimer);
        child.off("exit", finish);
        child.stdout.destroy();
        child.unref();
        reject(failure);
      };
      finishStop = finish;
      // The last data event can follow the exit of the CLI, and a CLI that
      // failed to start never exits.
      if (
        child.exitCode !== null ||
        child.signalCode !== null ||
        child.pid === undefined
      ) {
        finish();
        return;
      }
      child.once("exit", finish);
      const terminate = () => {
        shutdownTimer = setTimeout(() => {
          shutdownTimer = setTimeout(finish, ExportKillGraceMs);
          signalExport("SIGKILL");
        }, ExportTermGraceMs);
        signalExport("SIGTERM");
      };
      if (delayMs > 0) shutdownTimer = setTimeout(terminate, delayMs);
      else terminate();
    };
    const stopForSignal = () =>
      stopExport(
        new LaunchFailure(
          FailureReason.Interrupted,
          "infisical export was interrupted by a stop signal",
        ),
        ExportSignalGraceMs,
      );
    cancelActiveExport = stopForSignal;
    // A signal that arrived before the export started also stops it.
    if (received) stopForSignal();

    child.stdout.on("data", (chunk) => {
      if (stopping) return;
      size += chunk.length;
      if (size <= MaxExportBytes) {
        chunks.push(chunk);
        return;
      }
      stopExport(
        new LaunchFailure(
          FailureReason.OutputInvalid,
          `infisical export printed more than ${MaxExportBytes} bytes`,
        ),
        0,
      );
    });
    child.on("error", (error) => {
      // A failed kill can emit an error on either shutdown attempt.
      if (stopping) {
        // A CLI that never started has no exit to wait for.
        if (child.pid === undefined) finishStop?.();
        return;
      }
      reject(
        error.code === "ENOENT"
          ? new LaunchFailure(
              FailureReason.CliMissing,
              "The Infisical CLI is not on PATH. Install it, or remove the local project configuration to run without Infisical.",
            )
          : error,
      );
    });
    child.once("close", (code, signal) => {
      if (stopping) return;
      if (code !== 0) {
        reject(
          new LaunchFailure(
            FailureReason.FetchFailed,
            `infisical export exited with status ${exitStatus(code, signal)}; run \`infisical login\` or check access to the development project`,
          ),
        );
      } else {
        resolvePromise(Buffer.concat(chunks).toString("utf8"));
      }
    });
  }).finally(() => {
    cancelActiveExport = null;
  });
}

// Resolves with the exit status of a started child, or rejects when the child
// does not start.
function completion(child) {
  return new Promise((resolvePromise, reject) => {
    child.once("error", (error) => {
      reject(error);
    });
    child.once("exit", (code, signal) => {
      resolvePromise(exitStatus(code, signal));
    });
  });
}

// Runs the development command in the launcher's process group with
// inherited standard streams and resolves with its exit status. A stop signal
// received before the command starts prevents the start.
async function runCommand(command, env) {
  if (process.platform === "win32") {
    return completion(
      spawn(command[0], command.slice(1), {
        env,
        stdio: "inherit",
        shell: false,
      }),
    );
  }
  const [shell, ...options] = startGateShell();
  const child = spawn(
    shell,
    [...options, "-c", StartGateScript, StartGateName, ...command],
    { env, stdio: ["inherit", "inherit", "inherit", "pipe"], shell: false },
  );
  const status = completion(child);
  // The pipe is missing when the shell cannot start; `status` then rejects.
  const gate = child.stdio?.[3];
  // A signal can end the gate before it reads the release.
  gate?.on("error", () => {});
  await Promise.race([
    new Promise((resolvePromise) => gate?.once("data", resolvePromise)),
    status,
  ]);
  // The signals that the gate did not receive arrived before it existed. Their
  // listeners have run after one more event loop turn.
  await new Promise((resolvePromise) => setImmediate(resolvePromise));
  if (received) {
    gate?.destroy();
    await status;
    return signalExitCode(received);
  }
  gate?.end("\n");
  return status;
}

async function main() {
  let parsed;
  try {
    parsed = parseArguments(process.argv.slice(2));
  } catch (error) {
    if (!(error instanceof UsageError)) throw error;
    log({ event: "dev_env_usage_error", error: error.message });
    return UsageExitCode;
  }
  const { folder, command } = parsed;
  const configFile = projectConfigFile(repositoryRoot);
  const mode =
    configFile === null ? InjectionMode.Direct : InjectionMode.Infisical;
  let env = process.env;
  if (mode === InjectionMode.Direct) {
    log({
      event: "dev_env_direct",
      reason: "no_infisical_project_config",
      folder,
    });
  } else {
    let fetched;
    try {
      fetched = parseExport(await fetchVariables(folder));
    } catch (error) {
      if (received) return signalExitCode(received);
      if (!(error instanceof LaunchFailure)) throw error;
      log({
        event: "dev_env_failed",
        reason: error.reason,
        error: error.message,
      });
      return 1;
    }
    // Infisical values replace inherited values of the same name, as
    // `infisical run` does; on Windows the names compare without case.
    env = mergeEnvironment(process.env, fetched.variables);
    log({
      event: "dev_env_infisical",
      environment: DevelopmentEnvironment,
      folder,
      config: configFile,
      variables: Object.keys(fetched.variables).length,
      reservedSkipped: fetched.reserved,
      invalidSkipped: fetched.invalid,
    });
  }
  // A signal before the start (for example during the fetch) was only
  // recorded; the command must not start after it.
  if (received) return signalExitCode(received);
  return runCommand(command, env);
}

// The module also exports its pure helpers for tests; run only as a script.
if (isWorkspaceCli(import.meta)) {
  const removeSignalRecording = installSignalRecording();
  try {
    process.exitCode = await main();
  } catch (error) {
    log({ event: "dev_env_failed", error: String(error) });
    process.exitCode = 1;
  } finally {
    removeSignalRecording();
  }
}
