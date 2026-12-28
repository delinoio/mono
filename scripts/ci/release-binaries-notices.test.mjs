// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for the license notices of `scripts/ci/release-binaries.sh build
// cross`: the module scan of each platform uses the cgo setting that the
// build of that platform uses, and the notices hold the licenses of every
// platform. The stubbed `go list` can return different modules for each cgo
// setting of a platform.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

import { skip } from "./fixture-release-binaries.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const script = join(root, "scripts/ci/release-binaries.sh");

function binary(name, dir, platforms, cgoPlatforms) {
  return {
    name,
    dir,
    kind: "binary",
    target: "github-release",
    version: "1.0.0",
    binary: name,
    platforms,
    cgoPlatforms,
    versionVariable: "",
    entitlements: "",
    licenseFiles: ["LICENSE"],
    manifestObjectKey: "",
    manifestPublicUrl: "",
  };
}

// `go list` answers with the module file of its platform and logs its cgo
// setting; `go build` writes a placeholder executable.
const goStub = `#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  env)
    case "$2" in
      GOROOT) echo "$STUB_DIR/goroot" ;;
      GOHOSTOS) echo freebsd ;;
      GOHOSTARCH) echo amd64 ;;
    esac ;;
  build)
    out=""
    while (( $# > 0 )); do
      if [[ "$1" == -o ]]; then out="$2"; shift; fi
      shift
    done
    printf 'binary\\n' > "$out" ;;
  list)
    printf '%s %s-%s CGO_ENABLED=%s\\n' "\${*: -1}" "$GOOS" "$GOARCH" "$CGO_ENABLED" >> "$STUB_LOG"
    modules="$STUB_DIR/go-list-$GOOS-$GOARCH"
    if [[ -f "$modules-$CGO_ENABLED.tsv" ]]; then
      cat "$modules-$CGO_ENABLED.tsv"
    else
      cat "$modules.tsv"
    fi ;;
  *) echo "unexpected go $*" >&2; exit 1 ;;
esac
`;

function write(path, content) {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
}

// Runs `build cross` for the binaries. `modules` maps a platform to the
// module names that its `go list` prints. Append -0 or -1 to a platform key
// to supply modules for a specific cgo setting. Every module has a license file,
// and a module that `nested` names has one more in the directory of its package.
// A module that `unversioned` names has an empty version field, like a module
// that a `replace` directive points at a local directory.
function buildCross(t, binaries, modules, nested = [], unversioned = []) {
  const dir = mkdtempSync(join(tmpdir(), "release-binaries-notices-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  write(join(dir, "bin/go"), goStub);
  chmodSync(join(dir, "bin/go"), 0o755);
  write(join(dir, "goroot/LICENSE"), "Go license\n");
  const log = join(dir, "log");
  writeFileSync(log, "");
  const summary = join(dir, "summary");
  writeFileSync(summary, "");
  for (const [platform, names] of Object.entries(modules)) {
    let rows = "";
    for (const module of names) {
      write(join(dir, "modules", module, "LICENSE"), `${module} license\n`);
      const moduleDir = join(dir, "modules", module);
      let packageDir = moduleDir;
      if (nested.includes(module)) {
        packageDir = join(moduleDir, "json");
        write(join(packageDir, "LICENSE"), `${module} json license\n`);
      }
      const version = unversioned.includes(module) ? "" : "v1.0.0";
      rows += `example.com/${module}\t${version}\t${moduleDir}\t${packageDir}\n`;
    }
    write(join(dir, `go-list-${platform}.tsv`), rows);
  }
  const out = join(dir, "out");
  const result = spawnSync("bash", [script, "build", "cross", out], {
    encoding: "utf8",
    cwd: root,
    env: {
      PATH: `${join(dir, "bin")}${delimiter}${process.env.PATH}`,
      HOME: dir,
      STUB_DIR: dir,
      STUB_LOG: log,
      BINARIES: JSON.stringify(binaries),
      RUNNER_TEMP: join(dir, "runner"),
      GITHUB_STEP_SUMMARY: summary,
    },
  });
  assert.equal(result.status, 0, result.stderr);
  const scans = readFileSync(log, "utf8").trimEnd().split("\n").sort();
  const notices = (name) =>
    readFileSync(
      join(out, "release", name, "THIRD-PARTY-LICENSES.txt"),
      "utf8",
    );
  return { scans, notices };
}

// Splits a notice into its sections. The generator wraps the heading of each
// license file in two 64-character `=` lines and puts a blank line before the
// next wrapped heading, which is not part of the license text. Text before the
// first section is the notice introduction.
const noticeSection = /\n={64}\n(\S+ \S*: [^\n]+)\n={64}\n\n/;
function parseNotices(text) {
  const parts = text.split(new RegExp(noticeSection, "g"));
  const sections = [];
  for (let index = 1; index < parts.length; index += 2) {
    sections.push({ heading: parts[index], body: parts[index + 1] });
  }
  return sections;
}

// Expected sections: one `LICENSE` file for each module, in the order of the
// sorted module list, with the license text that `buildCross` writes for it.
function expectedSections(modules) {
  return modules.map((module) => ({
    heading: `example.com/${module} v1.0.0: LICENSE`,
    body: `${module} license\n`,
  }));
}

function assertNotices(text, modules) {
  assert.deepEqual(parseNotices(text), expectedSections(modules));
}

test(
  "build cross scans only the cgo platforms of a binary with cgo",
  { skip },
  (t) => {
    const agent = binary(
      "agent",
      "cmds/agent",
      ["linux-amd64", "darwin-arm64", "windows-arm64"],
      ["darwin-arm64"],
    );
    const cli = binary("cli", "cmds/cli", ["linux-arm64", "darwin-amd64"], []);
    const everyPlatform = {
      "linux-amd64": ["common", "linux-only"],
      "darwin-arm64-0": ["common", "darwin-arm64-nocgo-only"],
      "darwin-arm64-1": ["common", "darwin-arm64-cgo-only"],
      "windows-arm64": ["common", "windows-only"],
      "linux-arm64": ["common", "cli-linux"],
      "darwin-amd64": ["common", "cli-darwin"],
    };
    const { scans, notices } = buildCross(t, [agent, cli], everyPlatform);
    assert.deepEqual(scans, [
      "./cmds/agent darwin-arm64 CGO_ENABLED=1",
      "./cmds/agent linux-amd64 CGO_ENABLED=0",
      "./cmds/agent windows-arm64 CGO_ENABLED=0",
      "./cmds/cli darwin-amd64 CGO_ENABLED=0",
      "./cmds/cli linux-arm64 CGO_ENABLED=0",
    ]);
    // The notices keep the license heading and text of every platform of the
    // binary, once for each module and in the order of the sorted module list.
    const agentNotices = notices("agent");
    assertNotices(agentNotices, [
      "common",
      "darwin-arm64-cgo-only",
      "linux-only",
      "windows-only",
    ]);
    assert.doesNotMatch(agentNotices, /darwin-arm64-nocgo-only/);
    assert.doesNotMatch(agentNotices, /cli-linux|cli-darwin/);
    assert.equal(
      agentNotices.match(/example\.com\/common v1\.0\.0: LICENSE\n/g).length,
      1,
    );
    const cliNotices = notices("cli");
    assertNotices(cliNotices, ["cli-darwin", "cli-linux", "common"]);
    assert.doesNotMatch(cliNotices, /agent|windows-only|nocgo-only/);
  },
);

test(
  "build cross scans every platform without cgo when no platform has cgo",
  { skip },
  (t) => {
    const agent = binary(
      "agent",
      "cmds/agent",
      ["linux-amd64", "darwin-arm64", "windows-arm64"],
      [],
    );
    const { scans } = buildCross(t, [agent], {
      "linux-amd64": ["a"],
      "darwin-arm64": ["a"],
      "windows-arm64": ["a"],
    });
    assert.deepEqual(scans, [
      "./cmds/agent darwin-arm64 CGO_ENABLED=0",
      "./cmds/agent linux-amd64 CGO_ENABLED=0",
      "./cmds/agent windows-arm64 CGO_ENABLED=0",
    ]);
  },
);

test(
  "build cross collects the license of a linked package directory",
  { skip },
  (t) => {
    const cli = binary("cli", "cmds/cli", ["linux-amd64"], []);
    const { notices } = buildCross(
      t,
      [cli],
      { "linux-amd64": ["common", "vendored"] },
      ["vendored"],
    );
    assert.deepEqual(parseNotices(notices("cli")), [
      ...expectedSections(["common", "vendored"]),
      {
        heading: "example.com/vendored v1.0.0: json/LICENSE",
        body: "vendored json license\n",
      },
    ]);
  },
);

test(
  "build cross reads the license of a module with an empty version",
  { skip },
  (t) => {
    const cli = binary("cli", "cmds/cli", ["linux-amd64"], []);
    const { notices } = buildCross(
      t,
      [cli],
      { "linux-amd64": ["common", "local"] },
      [],
      ["local"],
    );
    assert.deepEqual(parseNotices(notices("cli")), [
      ...expectedSections(["common"]),
      { heading: "example.com/local : LICENSE", body: "local license\n" },
    ]);
  },
);
