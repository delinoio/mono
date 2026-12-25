// SPDX-License-Identifier: FSL-1.1-ALv2

// Stage a per-build Go overlay so parallel tests never see partial binaries.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { buildPlan } from "../../../cmds/sandcrew-bridge/scripts/build.mjs";

const root = resolve(import.meta.dirname, "..");
const temp = mkdtempSync(join(resolve(tmpdir()), "sandcrew-build-"));
const out = join(temp, "bridge");
const version = JSON.parse(
  readFileSync(join(root, "package.json"), "utf8"),
).version;
const run = (command, args) =>
  execFileSync(command, args, { cwd: root, stdio: "inherit", shell: false });
try {
  const commit = execFileSync("git", ["rev-parse", "HEAD"], {
    cwd: root,
    encoding: "utf8",
  }).trim();
  run("pnpm", [
    "--dir",
    "../../cmds/sandcrew-bridge",
    "run",
    "build:binaries",
    "--out",
    out,
    "--version",
    version,
    "--commit",
    commit,
  ]);
  const manifest = {};
  const Replace = {};
  const virtual = join(root, "internal/bridgedist/binaries");
  for (const { target, output } of buildPlan({ out, version, commit })) {
    manifest[target] = createHash("sha256")
      .update(readFileSync(output))
      .digest("hex");
    Replace[join(virtual, target)] = output;
  }
  const index = join(temp, "manifest.json");
  writeFileSync(index, JSON.stringify(manifest));
  Replace[join(virtual, "manifest.json")] = index;
  const overlay = join(temp, "overlay.json");
  writeFileSync(overlay, JSON.stringify({ Replace }));
  run("go", [
    "build",
    "-buildvcs=false",
    "-tags=sandcrew_release",
    "-overlay",
    overlay,
    "-o",
    "dist/sandcrew-api",
    "./cmd/sandcrew-api",
  ]);
  const notices = join(root, "dist/bridge-licenses");
  mkdirSync(notices, { recursive: true });
  for (const file of ["LICENSE-APACHE", "NOTICE"])
    copyFileSync(resolve(root, "../..", file), join(notices, file));
  run("bash", [
    "../../scripts/ci/server-notices.sh",
    "sandcrew-bridge",
    "../../cmds/sandcrew-bridge",
    join(notices, "THIRD-PARTY-LICENSES.txt"),
  ]);
} finally {
  rmSync(temp, { recursive: true, force: true });
}
