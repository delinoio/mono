// SPDX-License-Identifier: Apache-2.0

// Starts the portless proxy once before root `pnpm dev` runs `turbo run dev`.
//
// Workaround: the `dev` script of each web app is `portless run --prefix=`,
// and `portless run` starts the proxy itself when the proxy is not running.
// `turbo run dev` starts all of these apps at the same time, so each of them
// starts its own proxy: they generate the local certificate authority into
// the same state directory at the same time and each of them asks for `sudo`
// to bind port 443 and to trust the certificate authority. Only one prompt
// can be answered, the certificate files are overwritten while other
// processes read them, and the other apps exit before they register their
// names. This script starts the proxy in the developer's terminal, before
// Turbo starts, so every app finds a running proxy and only registers its
// route. Remove the early proxy start when portless serializes concurrent
// starts from parallel `portless run` processes. Keep the state directory
// resolution while a relative override still depends on the app's cwd.
//
// The script does nothing when `PORTLESS` disables portless (the same values
// that `portless run` accepts) or when no app runs its development server
// through portless. Otherwise it runs `portless proxy start` from the pinned
// portless installation of an app. That command exits at once when the proxy
// already runs, and it reads the same `PORTLESS_*` settings as `portless run`.
// When it fails, this script prints a `portless_proxy_start_failed` record and
// exits with its status, so Turbo does not start apps that would fail.
//
// Second workaround: a proxy that an older portless started (for example a
// global installation) keeps running across `pnpm dev` runs, and `portless
// proxy start` accepts it. portless 0.15.8 watches the routes file itself, and
// portless 0.18.1 replaces that file with a rename, so after the first route
// change the old proxy never reloads its routes. It then answers 404 for every
// app that registers later and sends requests to stale ports. Before the
// start, this script therefore reads the PID of the running proxy from the
// portless state directory, finds the portless package that the process runs
// and, when its version is older than the pinned version, runs `portless proxy
// stop` from the pinned installation. The version check works only where `ps`
// is available (not on Windows), and it treats a proxy whose version it cannot
// read as current. Remove this check when the repository no longer supports a
// proxy from a portless version that watches the routes file itself, or when
// portless restarts an outdated proxy by itself.
//
// Such a proxy records no `proxy.start`, so its recorded PID can belong to a
// later process, for example the proxy of another state directory, which
// `portless proxy stop` would then signal. On Linux and macOS, the script stops
// a proxy without that record only when the state directory owns it: the
// process writes to the `proxy.log` of the directory, or the listener verifies
// with its CA.
//
// Child processes use explicit argument arrays and `shell: false` according
// to the repository environment contract.
import { execFile, spawn } from "node:child_process";
import {
  existsSync,
  lstatSync,
  readdirSync,
  readFileSync,
  readlinkSync,
  realpathSync,
} from "node:fs";
import { request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";
import { homedir } from "node:os";
import { dirname, isAbsolute, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { isWorkspaceCli } from "../ci/workspace-node.mjs";

// Values of `PORTLESS` that make `portless run` start the app without the
// proxy. They match `isPortlessSkipped` in portless 0.18.1.
const PortlessSkipValues = Object.freeze(new Set(["0", "false", "skip"]));
const DefaultProxyAddress = "127.0.0.1";
const DefaultProxyPort = 443;
const DefaultHttpProxyPort = 80;
// The port that Portless 0.18.1 checks first, for a state directory without a
// recorded `proxy.port`, when no port is requested.
const FallbackProxyPort = 1355;
const ProbeTimeoutMs = 1000;
// `netstat` reads the whole TCP table, which takes longer on a busy machine
// than a loopback probe. A lookup that fails rejects the proxy.
const NetstatTimeoutMs = 5000;
const NetstatMaxBytes = 16 * 1024 * 1024;
const execFileAsync = promisify(execFile);

const PreflightEvent = Object.freeze({
  Disabled: "portless_proxy_preflight_disabled",
  NoPortlessApp: "portless_proxy_preflight_skipped",
  Starting: "portless_proxy_start",
  Failed: "portless_proxy_start_failed",
  StateMismatch: "portless_proxy_state_mismatch",
  Outdated: "portless_proxy_outdated",
  StopFailed: "portless_proxy_stop_failed",
  OwnershipUnverified: "portless_proxy_ownership_unverified",
  ListenerLookupFailed: "portless_proxy_listener_lookup_failed",
});

const repositoryRoot = resolve(
  dirname(fileURLToPath(import.meta.url)),
  "..",
  "..",
);

function log(record) {
  console.error(JSON.stringify(record));
}

// A `dev` script that runs portless: `portless ...` directly, or the
// Infisical development launcher (`scripts/dev/with-infisical.mjs`) in front
// of the pinned portless CLI file, which the launcher starts as
// `node node_modules/portless/dist/cli.js ...` because `shell: false` cannot
// start the `.cmd` shim on Windows. See
// docs/repository-environment-contract.md#local-development-injection.
const PortlessDevScript =
  /^(?:node \.\.\/\.\.\/scripts\/dev\/with-infisical\.mjs --path=\S+ -- )?(?:portless|node node_modules\/portless\/dist\/cli\.js)(?:\s|$)/;

function readJson(path) {
  return JSON.parse(readFileSync(path, "utf8"));
}

// Returns the path of the portless CLI that the first app with a portless
// `dev` script has installed, or null when no app uses portless.
function findPortlessCli() {
  const appsDir = join(repositoryRoot, "apps");
  if (!existsSync(appsDir)) return null;
  const appNames = readdirSync(appsDir, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name)
    .sort();
  let missingInstall = null;
  for (const appName of appNames) {
    const appDir = join(appsDir, appName);
    const manifestPath = join(appDir, "package.json");
    if (!existsSync(manifestPath)) continue;
    const devScript = readJson(manifestPath).scripts?.dev;
    if (typeof devScript !== "string" || !PortlessDevScript.test(devScript)) {
      continue;
    }
    const portlessDir = join(appDir, "node_modules", "portless");
    const portlessManifestPath = join(portlessDir, "package.json");
    if (!existsSync(portlessManifestPath)) {
      missingInstall ??= appDir;
      continue;
    }
    const { bin, version } = readJson(portlessManifestPath);
    const binPath = typeof bin === "string" ? bin : bin?.portless;
    if (typeof binPath === "string") {
      return { cli: join(portlessDir, binPath), appDir, version };
    }
  }
  if (missingInstall !== null) {
    return { cli: null, appDir: missingInstall };
  }
  return null;
}

// Returns [major, minor, patch] of a version string, or null.
function parseVersion(version) {
  const match = /^(\d+)\.(\d+)\.(\d+)/.exec(String(version));
  return match === null ? null : match.slice(1, 4).map(Number);
}

function isOlderVersion(version, than) {
  const a = parseVersion(version);
  const b = parseVersion(than);
  if (a === null || b === null) return false;
  for (let i = 0; i < 3; i += 1) {
    if (a[i] !== b[i]) return a[i] < b[i];
  }
  return false;
}

// Returns the version of the portless package that contains `path`, or null.
function portlessVersionOf(path) {
  let dir;
  try {
    dir = dirname(realpathSync(path));
  } catch {
    return null;
  }
  for (;;) {
    const manifestPath = join(dir, "package.json");
    if (existsSync(manifestPath)) {
      try {
        const manifest = readJson(manifestPath);
        if (manifest.name === "portless") return manifest.version ?? null;
      } catch {
        // Not a readable manifest; continue with the parent directory.
      }
    }
    const parent = dirname(dir);
    if (parent === dir) return null;
    dir = parent;
  }
}

const ListenerKind = Object.freeze({
  Portless: "portless",
  // Another program answered the probe as an HTTP server, or broke it.
  Unrelated: "unrelated",
  Free: "free",
});

// Errors that show a bound socket whose owner is not a Portless proxy. A
// refused connection or a timeout shows no listener.
function isForeignListenerError(error) {
  const code = error?.code;
  return (
    code === "ECONNRESET" ||
    code === "EPIPE" ||
    (typeof code === "string" && code.startsWith("HPE_"))
  );
}

// Portless accepts HTTP HEAD on its HTTPS listener and marks the response.
// End the probe at the first response headers or at a fixed deadline. A
// listener that accepted the TCP connection but sent no headers by the
// deadline still holds the port, so it counts as unrelated, not free.
function probeListener(port, signal, ca) {
  return new Promise((resolve) => {
    const request = ca ? httpsRequest : httpRequest;
    const req = request(
      {
        hostname: DefaultProxyAddress,
        port,
        signal,
        method: "HEAD",
        agent: false,
        ...(ca && { ca, servername: "localhost", rejectUnauthorized: true }),
      },
      (res) =>
        finish(
          res.headers["x-portless"] === "1"
            ? ListenerKind.Portless
            : ListenerKind.Unrelated,
        ),
    );
    let connected = false;
    req.on("socket", (socket) => {
      if (socket.connecting === false) connected = true;
      else
        socket.once("connect", () => {
          connected = true;
        });
    });
    const timer = setTimeout(
      () => finish(connected ? ListenerKind.Unrelated : ListenerKind.Free),
      ProbeTimeoutMs,
    );
    function finish(kind) {
      clearTimeout(timer);
      resolve(kind);
      req.destroy();
    }
    req.on("error", (error) =>
      finish(
        isForeignListenerError(error)
          ? ListenerKind.Unrelated
          : ListenerKind.Free,
      ),
    );
    req.end();
  });
}

async function probePortless(port, signal, ca) {
  return (await probeListener(port, signal, ca)) === ListenerKind.Portless;
}

// Match the pinned CLI's parsing of port overrides.
function parsePort(value) {
  const port = value?.trim() ?? "";
  if (!/^\d+$/.test(port)) return null;
  const number = Number(port);
  return number >= 1 && number <= 65535 ? number : null;
}

// Match the pinned CLI's mode selection. An explicit PORTLESS_UNPRIVILEGED
// (even `0`) decides the privilege mode; without it the persisted
// `proxy.unprivileged` marker in the state directory does, and an unprivileged
// proxy serves plain HTTP unless PORTLESS_HTTPS is set. `persistedUnprivileged`
// is only passed for a state directory whose trusted marker was read.
function defaultHttpsMode(persistedUnprivileged = false) {
  const https = process.env.PORTLESS_HTTPS;
  const unprivilegedSetting = process.env.PORTLESS_UNPRIVILEGED;
  const unprivileged =
    unprivilegedSetting === undefined
      ? persistedUnprivileged
      : unprivilegedSetting === "1" || unprivilegedSetting === "true";
  return (
    https !== "0" && https !== "false" && (https !== undefined || !unprivileged)
  );
}

// Match Portless's state directory trust rules. A sticky ancestor such as
// /tmp can hold a directory owned by the user, but the state itself must be
// private to its owner and must not be a symlink to a different state store.
function trustedDirectory(dir, owners, ancestor = false, links = 0) {
  const parent = dirname(dir);
  if (parent !== dir && !trustedDirectory(parent, owners, true, links)) {
    return false;
  }
  const stat = lstatSync(dir);
  if (!owners.has(stat.uid)) return false;
  if (ancestor && stat.isSymbolicLink() && links < 40) {
    return trustedDirectory(
      resolve(parent, readlinkSync(dir)),
      owners,
      true,
      links + 1,
    );
  }
  return (
    stat.isDirectory() &&
    ((stat.mode & 0o022) === 0 || (ancestor && (stat.mode & 0o1000) !== 0))
  );
}

function readTrustedState(stateDir) {
  const uid = process.getuid?.();
  const owners = new Set([0, uid]);
  if (uid === 0 && /^\d+$/.test(process.env.SUDO_UID ?? "")) {
    owners.add(Number(process.env.SUDO_UID));
  }
  try {
    if (
      uid === undefined
        ? !lstatSync(stateDir).isDirectory()
        : !trustedDirectory(stateDir, owners)
    ) {
      return () => null;
    }
  } catch {
    return () => null;
  }
  return (name) => {
    const path = join(stateDir, name);
    try {
      const stat = lstatSync(path);
      if (
        stat.isFile() &&
        (uid === undefined ||
          (owners.has(stat.uid) && (stat.mode & 0o022) === 0)) &&
        stat.size <= 64 * 1024
      ) {
        return readFileSync(path, "utf8").trim();
      }
    } catch {
      // Missing state and unreadable files provide no evidence.
    }
    return null;
  };
}

async function readProbeCommand(command, args, env) {
  try {
    const { stdout } = await execFileAsync(command, args, {
      encoding: "utf8",
      env,
      shell: false,
      timeout: ProbeTimeoutMs,
    });
    return stdout;
  } catch {
    return null;
  }
}

async function proxyStartTime(pid) {
  // Portless records Linux's boot-relative start time in proxy.start and
  // uses ps with a fixed locale and time zone on other POSIX platforms.
  if (process.platform === "linux") {
    try {
      const stat = readFileSync(`/proc/${pid}/stat`, "utf8");
      const fields = stat.slice(stat.lastIndexOf(")") + 2).split(" ");
      return fields[0] === "Z" ? null : (fields[19] ?? null);
    } catch {
      return null;
    }
  }
  const output = await readProbeCommand(
    "ps",
    ["-o", "stat=", "-o", "lstart=", "-p", String(pid)],
    { ...process.env, LC_ALL: "C", TZ: "UTC" },
  );
  if (output === null) return null;
  const [status, ...start] = output.trim().split(/\s+/);
  return status.startsWith("Z") ? null : start.join(" ") || null;
}

// Whether `netstat` shows that `pid` owns the listener that takes the
// connections to 127.0.0.1 on `port`.
async function ownsWindowsListener(port, pid) {
  let output;
  try {
    // An absolute path, because Windows also searches the current directory
    // for a bare command name.
    ({ stdout: output } = await execFileAsync(
      join(process.env.SystemRoot || "C:\\Windows", "System32", "netstat.exe"),
      ["-ano", "-p", "tcp"],
      {
        encoding: "utf8",
        maxBuffer: NetstatMaxBytes,
        shell: false,
        timeout: NetstatTimeoutMs,
        windowsHide: true,
      },
    ));
  } catch (error) {
    log({
      event: PreflightEvent.ListenerLookupFailed,
      port,
      reason: error.message,
    });
    return false;
  }
  // The columns are protocol, local address, foreign address, state and PID.
  // A listening row has the foreign address 0.0.0.0:0. A localized Windows
  // translates the state, so it is not compared.
  const listeners = output
    .split(/\r?\n/)
    .map((line) => line.trim().split(/\s+/))
    .filter(([protocol, , foreign]) => {
      return protocol === "TCP" && foreign === "0.0.0.0:0";
    });
  // A socket on 127.0.0.1 takes the connections ahead of one on 0.0.0.0.
  for (const address of [`${DefaultProxyAddress}:${port}`, `0.0.0.0:${port}`]) {
    const owners = listeners.filter(([, local]) => local === address);
    if (owners.length > 0) {
      return owners.every((columns) => columns.at(-1) === String(pid));
    }
  }
  return false;
}

async function ownsListener(port, pid) {
  if (process.platform === "win32") return ownsWindowsListener(port, pid);
  const listeners = await readProbeCommand("lsof", [
    "-nP",
    "-a",
    "-p",
    String(pid),
    `-i4TCP:${port}`,
    "-sTCP:LISTEN",
    "-Fn",
  ]);
  return (
    listeners !== null &&
    listeners
      .split(/\r?\n/)
      .some((line) => line === `n127.0.0.1:${port}` || line === `n*:${port}`)
  );
}

// Whether the process writes to the `proxy.log` of the state directory. The
// Portless daemon appends its standard output and error to that file, so a
// process that does is a proxy that was started with this state directory.
async function writesProxyLog(stateDir, pid) {
  let log;
  try {
    log = realpathSync(join(stateDir, "proxy.log"));
  } catch {
    return false;
  }
  const files = await readProbeCommand("lsof", [
    "-nP",
    "-a",
    "-p",
    String(pid),
    "-d",
    "1,2",
    "-Fn",
  ]);
  return files !== null && files.split(/\r?\n/).includes(`n${log}`);
}

// Only the proxy that holds the key of this state's CA passes this probe.
async function verifiesStateCa(readState, port, signal) {
  const ca = readState("ca.pem");
  return Boolean(
    ca && (await probePortless(port, signal, ca).catch(() => false)),
  );
}

async function matchesRecordedProxy(stateDir, readState, port, pid, signal) {
  if (pid === null) return false;
  // Portless records no process start time on Windows.
  if (process.platform !== "win32") {
    const start = readState("proxy.start");
    const liveStart = await proxyStartTime(pid);
    if (signal?.aborted || liveStart === null) return false;
    if (start) return start === liveStart;
  }

  // Windows proxies and older same-state proxies have no process start time
  // record. Check the listening PID when visible, or verify HTTPS with only
  // this state's CA. On POSIX the PID can be a later process's, so it must
  // also write to this state's log.
  const listening =
    (await ownsListener(port, pid)) &&
    (process.platform === "win32" || (await writesProxyLog(stateDir, pid)));
  if (signal?.aborted) return false;
  if (listening) return true;
  return verifiesStateCa(readState, port, signal);
}

function recordedProxyPid(stateDir, readState) {
  try {
    const raw = readState
      ? readState("proxy.pid")
      : readFileSync(join(stateDir, "proxy.pid"), "utf8");
    if (readState && !/^\d+$/.test(raw)) return null;
    const pid = Number.parseInt(raw, 10);
    return Number.isSafeInteger(pid) && pid > 0 ? pid : null;
  } catch {
    return null;
  }
}

// Returns the recorded proxy's version, when its command identifies Portless.
async function findRunningProxy(pid) {
  // Windows has no `ps` that reads a process command this way.
  if (pid === null || process.platform === "win32") return null;
  const command = await readProbeCommand("ps", [
    "-o",
    "command=",
    "-p",
    String(pid),
  ]);
  if (command === null) return null;
  // The proxy runs as `node <portless cli> proxy start ...`. A path that
  // contains a space is split here, and the version stays unknown.
  for (const arg of command.trim().split(/\s+/)) {
    if (!isAbsolute(arg)) continue;
    const version = portlessVersionOf(arg);
    if (version !== null) return { pid, version };
  }
  return null;
}

async function runProxyCommand(found, command, cancellation, port = null) {
  const args = [found.cli, "proxy", command];
  if (port !== null) args.push("--port", String(port));
  const child = spawn(process.execPath, args, {
    cwd: found.appDir,
    stdio: "inherit",
    shell: false,
  });
  const relayTermination = () => {
    // Terminal Ctrl-C already reaches the child in the shared process group.
    if (cancellation.reason === "SIGTERM") child.kill("SIGTERM");
  };
  let error;
  child.once("error", (cause) => {
    error = cause;
  });
  cancellation?.addEventListener("abort", relayTermination, { once: true });
  try {
    return await new Promise((resolveResult) => {
      child.once("close", (status, signal) => {
        resolveResult({ status, signal, error });
      });
    });
  } finally {
    cancellation?.removeEventListener("abort", relayTermination);
  }
}

// Whether `portless proxy stop` can act on the recorded PID. With a
// `proxy.start` record, Portless rejects a reused PID itself. Without one it
// signals any process with that PID that listens on the port, so the state
// directory must show that it owns the process.
async function ownsStoppableProxy(stateDir, readState, port, pid, signal) {
  if (recordedProxyPid(stateDir, readState) !== pid) return false;
  if (readState("proxy.start")) return true;
  if (await writesProxyLog(stateDir, pid)) return true;
  return port !== null && (await verifiesStateCa(readState, port, signal));
}

// Stops a running proxy that is older than the pinned portless. Returns 0 when
// the script can continue with the proxy start, otherwise its exit status. A
// proxy that the state directory does not own is never stopped. It fails the
// preflight only while a Portless proxy answers on the port, because the
// pinned start would reuse that outdated proxy.
async function stopOutdatedProxy(found, stateDir, pid, signal, requestedPort) {
  const running = await findRunningProxy(pid);
  if (signal?.aborted) return 1;
  if (running === null || !isOlderVersion(running.version, found.version)) {
    return 0;
  }
  const readState = readTrustedState(stateDir);
  const port = requestedPort ?? parsePort(readState("proxy.port"));
  const owned = await ownsStoppableProxy(
    stateDir,
    readState,
    port,
    pid,
    signal,
  );
  if (signal?.aborted) return 1;
  if (!owned) {
    const answering = port !== null && (await probePortless(port, signal));
    if (signal?.aborted) return 1;
    log({
      event: PreflightEvent.OwnershipUnverified,
      pid: running.pid,
      runningVersion: running.version,
      port,
      answering,
      expectedStateDir: stateDir,
      ...(answering && {
        hint: "Stop the proxy with `portless proxy stop` from the Portless installation that started it, set PORTLESS_PORT to a free port, or set PORTLESS_STATE_DIR to the directory that the proxy uses, then rerun `pnpm dev`.",
      }),
    });
    return answering ? 1 : 0;
  }
  log({
    event: PreflightEvent.Outdated,
    pid: running.pid,
    runningVersion: running.version,
    pinnedVersion: found.version,
  });
  const result = await runProxyCommand(found, "stop", signal, requestedPort);
  if (signal?.aborted) return 1;
  if (result.error === undefined && result.status === 0) return 0;
  log({
    event: PreflightEvent.StopFailed,
    pid: running.pid,
    status: result.status,
    signal: result.signal,
    reason: result.error?.message,
    hint: `Stop the portless ${running.version} proxy from an interactive terminal with \`pnpm --filter @apps/delino-docs exec portless proxy stop\` or \`sudo kill ${running.pid}\`, then run \`pnpm dev\` again.`,
  });
  return result.status || 1;
}

async function checkProxyState(stateDir, guardPort, requestedPort, signal) {
  if (guardPort === null) return { pid: recordedProxyPid(stateDir) };
  const answering = await probePortless(guardPort, signal);
  if (signal?.aborted) return null;
  if (!answering && requestedPort === null) {
    return { pid: recordedProxyPid(stateDir) };
  }

  const readState = readTrustedState(stateDir);
  const recordedPort = parsePort(readState("proxy.port"));
  const pid = recordedProxyPid(stateDir, readState);
  if (
    requestedPort === null &&
    recordedPort !== null &&
    recordedPort !== guardPort
  ) {
    // The pinned Portless discovers its proxy from the user's state first.
    // Reuse a verified live listener at the recorded port even when an
    // unrelated Portless answers on the default port. Without that proof,
    // fall through to the fail-closed default-port guard below.
    const recordedAnswering = await probePortless(recordedPort, signal);
    if (signal?.aborted) return null;
    if (recordedAnswering) {
      const recordedMatches = await matchesRecordedProxy(
        stateDir,
        readState,
        recordedPort,
        pid,
        signal,
      );
      if (signal?.aborted) return null;
      if (recordedMatches) return { pid };
    }
  }
  if (
    requestedPort !== null &&
    recordedPort !== null &&
    recordedPort !== requestedPort
  ) {
    // A Portless that answers at the recorded port leaves the state alone
    // only when this state owns it. A stale record can point at a port that
    // an unrelated Portless now serves, and that instance must not block a
    // free requested port. This path does not check the owner on Windows, so
    // an answering proxy keeps blocking there. The start time also protects a
    // temporarily silent proxy.
    const responding = await probePortless(recordedPort, signal);
    if (signal?.aborted) return null;
    const owned =
      responding &&
      (process.platform === "win32" ||
        (await matchesRecordedProxy(
          stateDir,
          readState,
          recordedPort,
          pid,
          signal,
        )));
    if (signal?.aborted) return null;
    const start = readState("proxy.start");
    const live =
      owned || (start && pid !== null && start === (await proxyStartTime(pid)));
    if (signal?.aborted) return null;
    if (live) {
      log({
        event: PreflightEvent.StateMismatch,
        address: DefaultProxyAddress,
        port: recordedPort,
        requestedPort,
        expectedStateDir: stateDir,
        hint: `Stop the existing proxy with \`portless proxy stop --port ${recordedPort}\` using the same state directory, or set PORTLESS_STATE_DIR to a different directory.`,
      });
      return null;
    }
  }

  if (!answering) return { pid: null };
  // A requested port does not check the owner on Windows.
  const matches =
    recordedPort === guardPort &&
    ((process.platform === "win32" && requestedPort !== null) ||
      (await matchesRecordedProxy(
        stateDir,
        readState,
        guardPort,
        pid,
        signal,
      )));
  if (signal?.aborted) return null;
  if (matches) return { pid };

  log({
    event: PreflightEvent.StateMismatch,
    address: DefaultProxyAddress,
    port: guardPort,
    expectedStateDir: stateDir,
    hint: "Stop the proxy with `portless proxy stop` from the Portless installation that started it, then rerun `pnpm dev`.",
  });
  return null;
}

// Reads `proxy.port` the way the pinned Portless does: no ownership checks and
// `parseInt` semantics. Returns the port that `portless proxy start` checks
// first for a custom state directory, or null when that value is unusable.
function discoveryPortOf(stateDir) {
  let recorded = Number.NaN;
  try {
    recorded = Number.parseInt(
      readFileSync(join(stateDir, "proxy.port"), "utf8").trim(),
      10,
    );
  } catch {
    // A missing record selects the fallback port.
  }
  if (Number.isNaN(recorded)) return FallbackProxyPort;
  return recorded >= 1 && recorded <= 65535 ? recorded : null;
}

// Workaround for Portless 0.18.1 with a custom `PORTLESS_STATE_DIR` and no
// valid `PORTLESS_PORT`. `portless proxy start` first checks the port in the
// state directory's `proxy.port` (1355 without that record) and treats any
// listening socket there as the running proxy. Otherwise it starts at the mode
// default (443, or 80 for plain HTTP), where it treats any listener as the
// running proxy too. This check follows the same order and fails closed:
//   - A Portless proxy that answers on a checked port is reused only when this
//     state directory records it (port, then process start time, listening
//     PID or CA). An unused listener on the mode default does not matter then.
//   - A Portless proxy that this state does not record, or a listener that
//     does not answer as Portless, stops the preflight before Turbo. It does
//     not select the mode default for Portless: the user chooses a free port
//     with `PORTLESS_PORT` or a different state directory.
//   - Free ports start the proxy with the pinned CLI as before. A PID record
//     that the trust check rejects is ignored there too, so the outdated
//     proxy check does not act on it.
// Remove this check once the pinned CLI verifies listener ownership.
async function checkCustomStateProxy(stateDir, modeDefaultPort, signal) {
  const readState = readTrustedState(stateDir);
  const pid = recordedProxyPid(stateDir, readState);
  const discoveryPort = discoveryPortOf(stateDir);
  const ports = [discoveryPort, modeDefaultPort].filter(
    (port, index, all) => port !== null && all.indexOf(port) === index,
  );
  for (const port of ports) {
    const listener = await probeListener(port, signal);
    if (signal?.aborted) return null;
    if (listener === ListenerKind.Free) continue;
    if (listener === ListenerKind.Portless) {
      const recorded = parsePort(readState("proxy.port")) === port;
      const matches =
        recorded &&
        (await matchesRecordedProxy(stateDir, readState, port, pid, signal));
      if (signal?.aborted) return null;
      if (matches) return { pid };
      log({
        event: PreflightEvent.StateMismatch,
        address: DefaultProxyAddress,
        port,
        expectedStateDir: stateDir,
        reason: "the Portless proxy does not match the state directory",
        hint: "Stop the proxy with `portless proxy stop` from the Portless installation that started it, set PORTLESS_PORT to a free port, or set PORTLESS_STATE_DIR to the directory that the proxy uses, then rerun `pnpm dev`.",
      });
      return null;
    }
    log({
      event: PreflightEvent.StateMismatch,
      address: DefaultProxyAddress,
      port,
      expectedStateDir: stateDir,
      reason: "the listener does not answer as Portless",
      hint: "Stop the program that listens on this port, set PORTLESS_PORT to a free port, or set PORTLESS=0 to run the apps on their fixed ports, then rerun `pnpm dev`.",
    });
    return null;
  }
  // Only the trusted read: a rejected record must not select a proxy to stop.
  return { pid };
}

export async function startPortlessProxy({ signal } = {}) {
  if (signal?.aborted) return 1;
  const portlessSetting = process.env.PORTLESS;
  if (
    portlessSetting !== undefined &&
    PortlessSkipValues.has(portlessSetting)
  ) {
    log({ event: PreflightEvent.Disabled, PORTLESS: portlessSetting });
    return 0;
  }

  const found = findPortlessCli();
  if (found === null) {
    log({
      event: PreflightEvent.NoPortlessApp,
      reason: "no app runs portless",
    });
    return 0;
  }
  if (found.cli === null) {
    log({
      event: PreflightEvent.Failed,
      reason: "portless is not installed",
      app: found.appDir,
      hint: "Run `pnpm install --frozen-lockfile` at the repository root.",
    });
    return 1;
  }

  // Keep the state directory the proxy previously used from this app's cwd.
  // Set it on the launcher so the proxy and Turbo's package tasks inherit it.
  const stateOverride = process.env.PORTLESS_STATE_DIR;
  if (stateOverride && !isAbsolute(stateOverride)) {
    process.env.PORTLESS_STATE_DIR = resolve(found.appDir, stateOverride);
  }
  const stateDir =
    process.env.PORTLESS_STATE_DIR || join(homedir(), ".portless");
  const requestedPort = parsePort(process.env.PORTLESS_PORT);
  // Portless 0.18.1 can report success based on the response header alone.
  // For the default state directory the guard follows the effective mode:
  // port 443 for HTTPS, port 80 for plain HTTP (PORTLESS_UNPRIVILEGED=1,
  // PORTLESS_HTTPS=0 or a saved `proxy.unprivileged` marker). A proxy on
  // port 80 that uses another state directory would otherwise be reused while
  // app tasks register routes in this state directory.
  // Remove the state guard once the pinned CLI verifies listener ownership.
  const guardPort =
    requestedPort ??
    (!stateOverride
      ? defaultHttpsMode(
          // An empty marker file still counts: the pinned CLI checks only
          // that it exists. An untrusted state directory yields no marker.
          readTrustedState(stateDir)("proxy.unprivileged") !== null,
        )
        ? DefaultProxyPort
        : DefaultHttpProxyPort
      : null);
  // With a requested port, Portless 0.18.1 treats any listening socket on that
  // port as an existing proxy, so Turbo would start behind an unrelated
  // server. Reject a listener that does not answer as Portless before the
  // start. A custom state directory without a requested port needs the
  // discovery check in `checkCustomStateProxy` instead. Without either
  // override, the pinned start path and the default listener guard (port 443
  // in HTTPS mode, port 80 in plain HTTP mode) keep their behavior. Remove
  // this probe once the pinned CLI verifies listener ownership.
  const effectivePort = requestedPort;
  if (effectivePort !== null) {
    const listener = await probeListener(effectivePort, signal);
    if (signal?.aborted) return 1;
    if (listener === ListenerKind.Unrelated) {
      log({
        event: PreflightEvent.StateMismatch,
        address: DefaultProxyAddress,
        port: effectivePort,
        expectedStateDir: stateDir,
        reason: "the listener does not answer as Portless",
        hint: "Stop the program that listens on this port, set PORTLESS_PORT to a free port, or set PORTLESS=0 to run the apps on their fixed ports, then rerun `pnpm dev`.",
      });
      return 1;
    }
  }
  const state =
    stateOverride && requestedPort === null
      ? await checkCustomStateProxy(
          stateDir,
          defaultHttpsMode(
            // An empty marker file still counts: the pinned CLI checks only
            // that it exists. An untrusted state directory yields no marker.
            readTrustedState(stateDir)("proxy.unprivileged") !== null,
          )
            ? DefaultProxyPort
            : DefaultHttpProxyPort,
          signal,
        )
      : await checkProxyState(stateDir, guardPort, requestedPort, signal);
  if (signal?.aborted || state === null) return 1;

  const stopStatus = await stopOutdatedProxy(
    found,
    stateDir,
    state.pid,
    signal,
    requestedPort,
  );
  if (signal?.aborted) return 1;
  if (stopStatus !== 0) return stopStatus;

  log({ event: PreflightEvent.Starting, app: found.appDir });
  const result = await runProxyCommand(found, "start", signal, requestedPort);
  if (signal?.aborted) return 1;
  if (result.error !== undefined) {
    log({
      event: PreflightEvent.Failed,
      reason: result.error.message,
    });
    return 1;
  }
  if (result.status === 0) return 0;
  log({
    event: PreflightEvent.Failed,
    status: result.status,
    signal: result.signal,
    hint: "Start the proxy from an interactive terminal with `pnpm --filter @apps/delino-docs exec portless proxy start`, set PORTLESS_UNPRIVILEGED=1, or set PORTLESS=0 to run the apps on their fixed ports.",
  });
  return result.status ?? 1;
}

if (isWorkspaceCli(import.meta)) {
  process.exitCode = await startPortlessProxy();
}
