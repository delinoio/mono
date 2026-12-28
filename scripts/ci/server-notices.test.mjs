// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for `scripts/ci/server-notices.sh`, the third-party license bundle
// of the server container images, against a temporary Go module whose
// dependencies are local `replace` directories (no network, no module cache).
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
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

const script = fileURLToPath(new URL("./server-notices.sh", import.meta.url));
const hasTool = (name) =>
  spawnSync("sh", ["-c", `command -v ${name}`]).status === 0;
const skip =
  process.platform === "win32"
    ? "the server image scripts run on Linux"
    : !hasTool("go")
      ? "go is not installed"
      : false;

function write(path, content) {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
}

// The command always imports lib and otherlib. Go selects targetamd64 or
// targetarm64 by filename suffix. The Windows and CGO imports have no license
// files, so including either fails notice collection.
function fixture(options = {}) {
  const dir = mkdtempSync(join(tmpdir(), "server-notices-"));
  write(
    join(dir, "go.mod"),
    [
      "module example.com/app",
      "",
      "go 1.21",
      "",
      "require (",
      "\texample.com/lib v1.2.3",
      "\texample.com/otherlib v0.0.1",
      "\texample.com/targetamd64 v0.0.1",
      "\texample.com/targetarm64 v0.0.1",
      "\texample.com/windowsonly v0.0.1",
      "\texample.com/cgoonly v0.0.1",
      ")",
      "",
      'replace example.com/lib => "./[cache]/lib"',
      'replace example.com/otherlib => "./[cache]/otherlib"',
      'replace example.com/targetamd64 => "./[cache]/targetamd64"',
      'replace example.com/targetarm64 => "./[cache]/targetarm64"',
      'replace example.com/windowsonly => "./[cache]/windowsonly"',
      'replace example.com/cgoonly => "./[cache]/cgoonly"',
      "",
    ].join("\n"),
  );
  write(
    join(dir, "cmd/app/main.go"),
    [
      "package main",
      "",
      'import _ "example.com/lib"',
      'import _ "example.com/otherlib"',
      "",
      "func main() {}",
      "",
    ].join("\n"),
  );
  write(
    join(dir, "cmd/app/module_amd64.go"),
    'package main\n\nimport _ "example.com/targetamd64"\n',
  );
  write(
    join(dir, "cmd/app/module_arm64.go"),
    'package main\n\nimport _ "example.com/targetarm64"\n',
  );
  write(
    join(dir, "cmd/app/windows.go"),
    '//go:build windows\n\npackage main\n\nimport _ "example.com/windowsonly"\n',
  );
  write(
    join(dir, "cmd/app/cgo.go"),
    '//go:build cgo\n\npackage main\n\nimport _ "example.com/cgoonly"\n',
  );
  for (const name of [
    "lib",
    "otherlib",
    "targetamd64",
    "targetarm64",
    "windowsonly",
    "cgoonly",
  ]) {
    write(
      join(dir, "[cache]", name, "go.mod"),
      `module example.com/${name}\n\ngo 1.21\n`,
    );
    write(join(dir, "[cache]", name, `${name}.go`), `package ${name}\n`);
  }
  if (options.license !== false) {
    write(join(dir, "[cache]/lib/LICENSE"), "Fixture license text\n");
    write(
      join(dir, "[cache]/lib/LiCeNsEs/extra.txt"),
      "Extra fixture license text\n",
    );
    write(join(dir, "[cache]/lib/NOTICE.md"), "Fixture notice text\n");
    // No linked package is in this directory: not part of the bundle.
    write(join(dir, "[cache]/lib/a/b/LICENSE"), "Too deep license text\n");
  }
  if (options.nestedOnly) {
    // A name that starts like a license file is not one below the module root.
    write(join(dir, "[cache]/lib/notice-tools/helper.go"), "package tools\n");
    write(join(dir, "[cache]/lib/license-docs/guide.md"), "A guide\n");
  }
  write(join(dir, "[cache]/otherlib/LICENSE"), "Other fixture license text\n");
  write(
    join(dir, "[cache]/targetamd64/LICENSE"),
    "AMD64 fixture license text\n",
  );
  write(
    join(dir, "[cache]/targetarm64/LICENSE"),
    "ARM64 fixture license text\n",
  );
  return dir;
}

// Makes lib link a package in a nested directory. The directory of that package
// and its parent directory have a license file.
function linkNestedPackage(dir) {
  const lib = join(dir, "[cache]/lib");
  write(
    join(lib, "lib.go"),
    'package lib\n\nimport _ "example.com/lib/internal/json/decode"\n',
  );
  write(join(lib, "internal/json/decode/decode.go"), "package decode\n");
  write(join(lib, "internal/json/decode/PATENTS"), "Nested patents text\n");
  write(join(lib, "internal/json/LICENSE"), "Nested license text\n");
}

function run(dir, args, env = {}) {
  return spawnSync("bash", [script, ...args], {
    cwd: dir,
    encoding: "utf8",
    env: {
      ...process.env,
      GOTOOLCHAIN: "local",
      GOFLAGS: "",
      GOWORK: "off",
      ...env,
    },
  });
}

test(
  "writes the license files of the linked modules for linux/amd64 without CGO",
  { skip },
  (t) => {
    const dir = fixture();
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    // The caller's environment must not change which modules link.
    const result = run(dir, ["app", "./cmd/app", out], {
      GOOS: "windows",
      GOARCH: "arm64",
      CGO_ENABLED: "1",
    });
    assert.equal(result.status, 0, result.stderr);
    const bundle = readFileSync(out, "utf8");
    assert.match(bundle, /^Third-party licenses of app\n/);
    assert.deepEqual(
      Array.from(
        bundle.matchAll(/^(example\.com\/[^\n]+)\n=+\n\n([^\n]+)$/gm),
        ([, header, text]) => [header, text],
      ),
      [
        ["example.com/lib v1.2.3: LICENSE", "Fixture license text"],
        [
          "example.com/lib v1.2.3: LiCeNsEs/extra.txt",
          "Extra fixture license text",
        ],
        ["example.com/lib v1.2.3: NOTICE.md", "Fixture notice text"],
        ["example.com/otherlib v0.0.1: LICENSE", "Other fixture license text"],
        [
          "example.com/targetamd64 v0.0.1: LICENSE",
          "AMD64 fixture license text",
        ],
      ],
    );
    assert.doesNotMatch(bundle, /Too deep license text/);
    assert.doesNotMatch(bundle, /targetarm64|windowsonly|cgoonly/);
    assert.match(result.stderr, /licenses of 3 third-party modules of app/);
  },
);

for (const { stage, tool, partialOutput, diagnostic } of [
  {
    stage: "module sort",
    tool: "sort",
    partialOutput: [
      '[[ "$1" == -u && $# == 2 ]] || exec sort "$@"',
      "sort \"$@\" | awk 'NF && !printed { print; printed = 1 }'",
    ],
    diagnostic: /Cannot sort the Go modules that app links/,
  },
  {
    stage: "license search",
    tool: "find",
    partialOutput: [
      '[[ "$PWD" == */lib ]] || exec find "$@"',
      'printf "%s\\0" "$1/LICENSE"',
    ],
    diagnostic:
      /Cannot find license files for example\.com\/lib v1\.2\.3 that app links/,
  },
  {
    stage: "nested directory sort",
    tool: "sort",
    partialOutput: [
      '[[ "$1" == -u && $# == 1 ]] || exec sort "$@"',
      "sort \"$@\" | awk 'NF && !printed { print; printed = 1 }'",
    ],
    diagnostic:
      /Cannot find nested license files for example\.com\/lib v1\.2\.3 that app links/,
  },
  {
    // The search of the package directory below this one succeeds.
    stage: "nested license search",
    tool: "find",
    partialOutput: ['[[ "$1" == ./internal/json ]] || exec find "$@"'],
    diagnostic:
      /Cannot find nested license files for example\.com\/lib v1\.2\.3 that app links/,
  },
  {
    stage: "license path sort",
    tool: "sort",
    partialOutput: [
      '[[ "$1" == -z ]] || exec sort "$@"',
      'sort "$@" | { IFS= read -r -d "" path && printf "%s\\0" "$path"; }',
    ],
    diagnostic:
      /Cannot sort license paths for example\.com\/lib v1\.2\.3 that app links/,
  },
]) {
  test(`fails when the ${stage} emits partial results`, { skip }, (t) => {
    const dir = fixture();
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    linkNestedPackage(dir);
    const shimDir = join(dir, "bin");
    mkdirSync(shimDir);
    writeFileSync(
      join(shimDir, tool),
      [
        "#!/usr/bin/env bash",
        'export PATH="${PATH#*:}"',
        ...partialOutput,
        "exit 1",
        "",
      ].join("\n"),
      { mode: 0o755 },
    );
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const env = { PATH: [shimDir, process.env.PATH].join(delimiter) };
    for (const existing of [false, true]) {
      if (existing) write(out, "Existing bundle\n");
      const result = run(dir, ["app", "./cmd/app", out], env);
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, diagnostic);
      if (existing) {
        assert.equal(readFileSync(out, "utf8"), "Existing bundle\n");
      } else {
        assert.equal(existsSync(out), false);
      }
    }
  });
}

test(
  "fails with the module name when a linked module has no license file",
  { skip },
  (t) => {
    const dir = fixture({ license: false });
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const result = run(dir, ["app", "./cmd/app", out]);
    assert.notEqual(result.status, 0);
    assert.match(
      result.stderr,
      /::error::Module example\.com\/lib v1\.2\.3 that app links has no license file in /,
    );
    assert.equal(existsSync(out), false, "no partial bundle is left behind");
  },
);

test(
  "fails when the only license-like file of a module is in a nested directory",
  { skip },
  (t) => {
    const dir = fixture({ license: false, nestedOnly: true });
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const result = run(dir, ["app", "./cmd/app", out]);
    assert.notEqual(result.status, 0);
    assert.match(
      result.stderr,
      /::error::Module example\.com\/lib v1\.2\.3 that app links has no license file in /,
    );
    assert.equal(existsSync(out), false);
  },
);

test(
  "ignores directories that only have the name of a license file",
  { skip },
  (t) => {
    const dir = fixture({ nestedOnly: true });
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const result = run(dir, ["app", "./cmd/app", out]);
    assert.equal(result.status, 0, result.stderr);
    const bundle = readFileSync(out, "utf8");
    assert.match(bundle, /Fixture license text/);
    assert.match(bundle, /Extra fixture license text/);
    assert.doesNotMatch(bundle, /notice-tools|license-docs|A guide/);
  },
);

test(
  "collects the license files of linked package directories",
  { skip },
  (t) => {
    const dir = fixture();
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const lib = join(dir, "[cache]/lib");
    linkNestedPackage(dir);
    write(join(lib, "internal/json/license.go"), "package json\n");
    // No linked package is in this directory.
    write(join(lib, "internal/unused/unused.go"), "package unused\n");
    write(join(lib, "internal/unused/LICENSE"), "Unused license text\n");
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const result = run(dir, ["app", "./cmd/app", out]);
    assert.equal(result.status, 0, result.stderr);
    const bundle = readFileSync(out, "utf8");
    assert.deepEqual(
      Array.from(
        bundle.matchAll(/^example\.com\/lib v1\.2\.3: ([^\n]+)\n=+\n\n/gm),
        ([, path]) => path,
      ).sort(),
      [
        "LICENSE",
        "LiCeNsEs/extra.txt",
        "NOTICE.md",
        "internal/json/LICENSE",
        "internal/json/decode/PATENTS",
      ],
    );
    assert.match(bundle, /Nested license text\n/);
    assert.match(bundle, /Nested patents text\n/);
    assert.doesNotMatch(bundle, /Unused license text|package json/);
  },
);

test("fails when the dependency discovery fails", { skip }, (t) => {
  const dir = fixture();
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
  const result = run(dir, ["app", "./cmd/missing", out]);
  assert.notEqual(result.status, 0);
  assert.match(
    result.stderr,
    /::error::Cannot list the Go modules that app links/,
  );
  assert.equal(existsSync(out), false);
});

test("fails when the package links no third-party module", { skip }, (t) => {
  const dir = fixture();
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  write(join(dir, "cmd/plain/main.go"), "package main\n\nfunc main() {}\n");
  const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
  const result = run(dir, ["app", "./cmd/plain", out]);
  assert.notEqual(result.status, 0);
  assert.match(
    result.stderr,
    /::error::The Go package \.\/cmd\/plain of app links no third-party module/,
  );
  assert.equal(existsSync(out), false);
});

test("rejects a wrong argument count", { skip }, (t) => {
  const dir = fixture();
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const result = run(dir, ["app"]);
  assert.equal(result.status, 2);
  assert.match(result.stderr, /usage:/);
});

// The stubbed `go list` prints the rows of $STUB_ROWS, so a row can have an
// empty version field. A real `go list` keeps the version of a `replace`
// directory, so the Go fixture above cannot produce such a row.
function stubbedGo(rows) {
  const dir = mkdtempSync(join(tmpdir(), "server-notices-stub-"));
  write(
    join(dir, "bin/go"),
    [
      "#!/usr/bin/env bash",
      '[[ "$1" == list ]] || exit 1',
      'cat "$STUB_ROWS"',
      "",
    ].join("\n"),
  );
  chmodSync(join(dir, "bin/go"), 0o755);
  write(join(dir, "rows"), rows(dir));
  const env = {
    PATH: [join(dir, "bin"), process.env.PATH].join(delimiter),
    STUB_ROWS: join(dir, "rows"),
  };
  return { dir, env };
}

const stubSkip =
  process.platform === "win32"
    ? "the server image scripts run on Linux"
    : false;

test(
  "reads the license files of a module with an empty version",
  { skip: stubSkip },
  (t) => {
    const { dir, env } = stubbedGo(
      (dir) =>
        `example.com/local\t\t${dir}/local\t${dir}/local\n` +
        `example.com/lib\tv1.2.3\t${dir}/lib\t${dir}/lib\n`,
    );
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    write(join(dir, "local/LICENSE"), "Local license text\n");
    write(join(dir, "lib/LICENSE"), "Lib license text\n");
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const result = run(dir, ["app", "./cmd/app", out], env);
    assert.equal(result.status, 0, result.stderr);
    const bundle = readFileSync(out, "utf8");
    assert.deepEqual(
      Array.from(
        bundle.matchAll(/^(example\.com\/[^\n]+)\n=+\n\n([^\n]+)$/gm),
        ([, header, text]) => [header, text],
      ),
      [
        ["example.com/lib v1.2.3: LICENSE", "Lib license text"],
        ["example.com/local : LICENSE", "Local license text"],
      ],
    );
    assert.match(result.stderr, /licenses of 2 third-party modules of app/);
  },
);

test(
  "names a module with an empty version that has no source directory",
  { skip: stubSkip },
  (t) => {
    const { dir, env } = stubbedGo(
      (dir) => `example.com/local\t\t${dir}/missing\t${dir}/missing\n`,
    );
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const result = run(dir, ["app", "./cmd/app", out], env);
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /::error::Module example\.com\/local {2}that app links has no source directory/,
    );
    assert.equal(existsSync(out), false);
  },
);

test(
  "fails with the missing directory of a versioned module",
  { skip: stubSkip },
  (t) => {
    const { dir, env } = stubbedGo(
      (dir) => `example.com/lib\tv1.2.3\t${dir}/missing\t${dir}/missing\n`,
    );
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const out = join(dir, "out/THIRD-PARTY-LICENSES.txt");
    const result = run(dir, ["app", "./cmd/app", out], env);
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /::error::Module example\.com\/lib v1\.2\.3 that app links has no source directory/,
    );
    assert.equal(existsSync(out), false);
  },
);
