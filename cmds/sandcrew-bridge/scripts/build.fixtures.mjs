// SPDX-License-Identifier: Apache-2.0
//
// Fixtures shared by the tests of build.mjs.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { targets } from "./build.mjs";

export const packageDir = join(dirname(fileURLToPath(import.meta.url)), "..");

// Returns a new temporary directory by its real path, which is the path that the
// build diagnostics name.
export function temporaryDirectory(t, prefix) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), prefix)));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}

// Builds a fixture package whose `go` is a fake that records the invocation,
// writes the requested binary with the invocation id and waits for a release
// file, so that tests control how builds overlap. The fake is a Node script
// behind a shebang, which Windows cannot run as `go` through execFileSync; the
// in-process lock test above covers the lock semantics on every platform.
export function overlapFixture(t) {
  const root = temporaryDirectory(t, "sandcrew-bridge-overlap-");
  const fixture = join(root, "cmds/sandcrew-bridge");
  const script = join(fixture, "scripts/build.mjs");
  const pinsDir = join(fixture, "internal/pins");
  const bin = join(root, "bin");
  const state = join(root, "state");
  for (const dir of [
    dirname(script),
    pinsDir,
    bin,
    state,
    join(root, "scripts/ci"),
  ]) {
    mkdirSync(dir, { recursive: true });
  }
  copyFileSync(join(packageDir, "scripts/build.mjs"), script);
  copyFileSync(
    join(packageDir, "../../scripts/ci/workspace-node.mjs"),
    join(root, "scripts/ci/workspace-node.mjs"),
  );
  copyFileSync(
    join(packageDir, "internal/pins/pins.json"),
    join(pinsDir, "pins.json"),
  );
  copyFileSync(join(packageDir, "../../.nvmrc"), join(root, ".nvmrc"));
  // The fake go is an extensionless CommonJS script. Node picks its module
  // type from the nearest package.json, which belongs to the repository
  // ("type": "module") when TMPDIR is inside the checkout, so pin it here.
  writeFileSync(join(bin, "package.json"), '{"type":"commonjs"}\n');
  const fakeGo = join(bin, "go");
  writeFileSync(
    fakeGo,
    `#!${process.execPath}
const fs = require("node:fs");
const path = require("node:path");
const args = process.argv.slice(2);
const output = args[args.indexOf("-o") + 1];
const id = process.env.FAKE_GO_ID;
fs.mkdirSync(process.env.FAKE_GO_STATE, { recursive: true });
fs.writeFileSync(path.join(process.env.FAKE_GO_STATE, "started-" + id), "");
const deadline = Date.now() + 30000;
while (!fs.existsSync(path.join(process.env.FAKE_GO_STATE, "release-" + id))) {
  if (Date.now() > deadline) process.exit(3);
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 20);
}
fs.writeFileSync(output, id + " " + process.env.GOOS + "-" + process.env.GOARCH);
`,
  );
  chmodSync(fakeGo, 0o755);
  const run = (id, extraArgs) => {
    const child = spawn(
      process.execPath,
      [script, "--commit", "abc", ...extraArgs],
      {
        env: {
          ...process.env,
          PATH: `${bin}${delimiter}${process.env.PATH}`,
          FAKE_GO_ID: id,
          FAKE_GO_STATE: state,
        },
      },
    );
    let stderr = "";
    child.stderr.on("data", (chunk) => (stderr += chunk));
    child.stdout.resume();
    t.after(() => child.kill());
    const exited = new Promise((done) =>
      child.on("close", (status) => done({ status, stderr })),
    );
    return { exited };
  };
  const waitFor = async (file) => {
    const deadline = Date.now() + 20000;
    while (!existsSync(join(state, file))) {
      assert.ok(Date.now() < deadline, `timed out waiting for ${file}`);
      await new Promise((done) => setTimeout(done, 20));
    }
  };
  const release = (id) => writeFileSync(join(state, `release-${id}`), "");
  return { fixture, state, run, waitFor, release };
}

export function outputFiles(out) {
  return targets.map(({ goos, goarch }) =>
    join(
      out,
      `${goos}-${goarch}`,
      goos === "windows" ? "sandcrew-bridge.exe" : "sandcrew-bridge",
    ),
  );
}
