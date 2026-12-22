// SPDX-License-Identifier: Apache-2.0
// The HTTP probe stub that preflight fixtures preload with `node --import`.
// Preflight sends HEAD requests to fixed loopback ports (443, 80, 1355 and the
// recorded or requested port). A fixture must never reach a listener of the
// developer's machine or of a parallel test run on one of them, so the stub
// replaces `http.request` before the preflight starts. Every port refuses the
// connection unless `FAKE_PORTLESS_PROBE` (a JSON object that maps a port to
// "portless", "unrelated", "silent" or "refused") says otherwise.
//
// The stub also replaces the Windows `netstat` lookup of the preflight. Its
// table is empty unless `FAKE_PORTLESS_NETSTAT` (a JSON object that maps a
// local address to the listening PID, or the string "failing") says otherwise.
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

export const fakeProbe = `
import assert from "node:assert/strict";
import childProcess from "node:child_process";
import { EventEmitter } from "node:events";
import fs from "node:fs";
import http from "node:http";
import https from "node:https";
import { syncBuiltinESMExports } from "node:module";
import { basename, dirname, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
const execFile = childProcess.execFile;
const fakeExecFile = (...args) => execFile(...args);
fakeExecFile[promisify.custom] = async (file, args, options) => {
  if (basename(file) !== "netstat.exe") {
    return execFile[promisify.custom](file, args, options);
  }
  assert.deepEqual(args, ["-ano", "-p", "tcp"]);
  const table = JSON.parse(process.env.FAKE_PORTLESS_NETSTAT ?? "{}");
  if (table === "failing") throw new Error("netstat failed");
  // The state column is translated, as on a localized Windows.
  const rows = Object.entries(table).map(
    ([address, pid]) => \`  TCP    \${address}    0.0.0.0:0    ABH\u00d6REN    \${pid}\`,
  );
  return { stdout: ["", ...rows, ""].join("\\r\\n"), stderr: "" };
};
childProcess.execFile = fakeExecFile;
const fixtureRoot = dirname(fileURLToPath(import.meta.url));
const lstat = fs.lstatSync;
fs.lstatSync = (path, options) => {
  const stat = lstat(path, options);
  if (!stat) return stat;
  // TMPDIR can live in a group-writable checkout. Only fixture-owned paths
  // use their actual permissions in these tests.
  if (fixtureRoot.startsWith(path + sep)) stat.mode &= ~0o022;
  return stat;
};
const fakeRequest = (options, onResponse) => {
  if (process.env.FAKE_PORTLESS_PROBE_PORT) {
    assert.equal(options.port, Number(process.env.FAKE_PORTLESS_PROBE_PORT));
  }
  assert.equal(options.hostname, "127.0.0.1");
  assert.equal(options.method, "HEAD");
  const socket = new EventEmitter();
  socket.destroy = () => {};
  socket.end = () => queueMicrotask(() => {
    const probe = JSON.parse(process.env.FAKE_PORTLESS_PROBE ?? "{}")[options.port] ?? "refused";
    if (probe === "refused") {
      socket.emit("error", new Error("ECONNREFUSED"));
    } else if (probe === "silent") {
      // Accept the TCP connection and never send response headers.
      const tcp = new EventEmitter();
      tcp.connecting = true;
      socket.emit("socket", tcp);
      tcp.emit("connect");
    } else {
      onResponse({ headers: probe === "portless" ? { "x-portless": "1" } : {} });
    }
  });
  return socket;
};
// The CA verification of an older same-state proxy uses https.request.
http.request = fakeRequest;
https.request = fakeRequest;
syncBuiltinESMExports();
`;

// The `node` arguments that preload the stub of a fixture directory.
export function probeImportArgs(dir) {
  return ["--import", pathToFileURL(join(dir, "probe.mjs")).href];
}

// Writes the stub into the fixture directory.
export function installProbeStub(dir) {
  writeFileSync(join(dir, "probe.mjs"), fakeProbe);
}
