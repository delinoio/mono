// SPDX-License-Identifier: Apache-2.0
//
// Tests that `scripts/protos.sh generate`, `check` and `breaking` remove their
// scratch directory on success and on failure, and keep the exit status of
// the failing command, when the temporary directory path contains a space and
// an apostrophe. They also check that a scratch directory that
// the script cannot enter is removed. The script runs in a throwaway Git repository with a fake
// `go` executable that stands in for `go run buf@<version>`. The breaking
// cases also check that the script passes the archived base schema to Buf.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";

const repositoryRoot = fileURLToPath(new URL("../..", import.meta.url));
const protosScript = join(repositoryRoot, "scripts", "protos.sh");

// The script is bash and CI runs it on Linux only.
const skip = process.platform === "win32" && "scripts/protos.sh needs bash";

// Exit statuses of the fake buf subcommands that FAKE_GO_FAIL selects. The
// tests expect the script to exit with exactly these statuses, so a cleanup
// trap that changes the exit status is detected.
const generateFailureStatus = 7;
const breakingFailureStatus = 9;
const comparisonFixtureErrorStatus = 10;
const unusableTmpdirStatus = 11;
const schemaPath = "delino/ownsand/v1/fixture.proto";
const baseSchema =
  'syntax = "proto3";\nmessage Fixture { string value = 1; }\n';
const headSchema = 'syntax = "proto3";\nmessage Fixture { int32 value = 1; }\n';

// Fake `go`. `lint` and `format` succeed. `breaking` checks the comparison
// tree before returning success or a simulated Buf failure. `generate` writes
// the same bindings that the fixture commits, so `check` finds no drift.
// FAKE_GO_FAIL selects the failing subcommand. Like the real Go toolchain,
// which creates its work directory under TMPDIR, every subcommand fails unless
// TMPDIR is an existing directory when seen from the protos directory that
// the script runs it from; a relative TMPDIR is resolved against that
// directory and so does not exist there.
const fakeGo = `#!/usr/bin/env bash
set -euo pipefail
shift 2
subcommand="$1"
shift
if [[ -n "\${TMPDIR:-}" && ! -d "$TMPDIR" ]]; then
  echo "fake go: creating work dir: stat $TMPDIR: no such file or directory (from $PWD)" >&2
  exit ${unusableTmpdirStatus}
fi
if [[ "$subcommand" == "generate" && "\${FAKE_GO_FAIL:-}" == "generate" ]]; then
  echo "fake go: generate failure" >&2
  exit ${generateFailureStatus}
fi
comparison_fixture_error() {
  echo "fake go: comparison fixture: $1" >&2
  exit ${comparisonFixtureErrorStatus}
}
if [[ "$subcommand" == "breaking" ]]; then
  while [[ $# -gt 0 && "$1" != "--against" ]]; do
    shift
  done
  if [[ $# -lt 2 || -z "$2" || "$2" == --* ]]; then
    comparison_fixture_error "missing --against value"
  fi
  against="$(cd -- "$2" 2>/dev/null && pwd -P)" ||
    comparison_fixture_error "--against is not a directory"
  scratch="$(cd -- "$TMPDIR" && pwd -P)"
  if [[ "$against" != "$scratch/"*/protos || ! -f "$against/buf.yaml" ]]; then
    comparison_fixture_error "--against must point to the extracted protos tree under TMPDIR"
  fi
  if [[ ! -f "$against/delino/gateway/v1/gen_pb.ts" ]]; then
    comparison_fixture_error "missing Gateway package in the comparison tree"
  fi
  if [[ "\${FAKE_GO_EXPECT_REMOVED:-}" == "1" ]]; then
    if [[ -e "$against/${schemaPath}" ]]; then
      comparison_fixture_error "retired file is still in the comparison tree"
    fi
  elif ! cmp -s "$FAKE_GO_BASE_SCHEMA" "$against/${schemaPath}"; then
    comparison_fixture_error "archived schema differs from the base schema"
  fi
  if [[ "\${FAKE_GO_FAIL:-}" == "breaking" ]]; then
    echo "fake go: breaking failure" >&2
    exit ${breakingFailureStatus}
  fi
  exit 0
fi
if [[ "$subcommand" != "generate" ]]; then
  exit 0
fi
out=""
ts=0
schemas=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --output) out="$2"; shift 2 ;;
    --template) ts=1; shift 2 ;;
    --path) schemas="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [[ "$ts" -eq 1 ]]; then
  mkdir -p "$out/$schemas/v1"
  echo "ts $schemas" > "$out/$schemas/v1/gen_pb.ts"
else
  mkdir -p "$out/delino/ownsand/v1"
  echo "go" > "$out/delino/ownsand/v1/gen.pb.go"
fi
`;

// Fake `mktemp`. It delegates to the real `mktemp` and, when
// FAKE_MKTEMP_UNENTERABLE is set, removes all permissions from the directory
// that it created, so the script cannot resolve the directory to an absolute
// path. When FAKE_MKTEMP_DARWIN_DIR is set, a call without a template creates
// the directory there, as macOS `mktemp` does with the Darwin user directory
// instead of TMPDIR. FAKE_MKTEMP_LOG names a file that receives each created
// path. FAKE_MKTEMP_PATH is the PATH without the fake bin directory.
const fakeMktemp = `#!/usr/bin/env bash
set -euo pipefail
real="$(PATH="$FAKE_MKTEMP_PATH" command -v mktemp)"
if [[ -n "\${FAKE_MKTEMP_DARWIN_DIR:-}" && "$*" == "-d" ]]; then
  created="$("$real" -d "$FAKE_MKTEMP_DARWIN_DIR/tmp.XXXXXXXXXX")"
else
  created="$("$real" "$@")"
fi
if [[ -n "\${FAKE_MKTEMP_LOG:-}" ]]; then
  printf '%s\\n' "$created" >>"$FAKE_MKTEMP_LOG"
fi
if [[ -n "\${FAKE_MKTEMP_UNENTERABLE:-}" ]]; then
  chmod 000 "$created"
fi
printf '%s\\n' "$created"
`;

// Paths with a space and an apostrophe, the characters that broke the former
// single-quoted trap text.
const scratchNames = ["it's a tmp dir", "with space"];

function write(file, content) {
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, content);
}

function commitFixture(repo, env, message) {
  execFileSync("git", ["add", "."], { cwd: repo, env });
  execFileSync(
    "git",
    [
      "-c",
      "user.name=Fixture",
      "-c",
      "user.email=fixture@example.com",
      "commit",
      "--quiet",
      "-m",
      message,
    ],
    { cwd: repo, env },
  );
  return execFileSync("git", ["rev-parse", "HEAD"], {
    cwd: repo,
    env,
    encoding: "utf8",
  }).trim();
}

// Creates a committed repository with the real script, the bindings that the
// fake go generates, a fake protoc-gen-es per TypeScript target and the fake
// go in a bin directory. `scratch` is the TMPDIR of every script run.
// With `relativeScratch`, TMPDIR is the relative path `scratch-tmp` and the
// scratch root is that directory under the repository root, where the script
// runs.
function fixture(t, scratchName, relativeScratch = false) {
  const dir = mkdtempSync(join(tmpdir(), "protos-scratch-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const repo = join(dir, "repo");
  const bin = join(dir, "bin");
  const scratch = relativeScratch
    ? join(repo, scratchName)
    : join(dir, scratchName);
  const env = isolateGitEnvironment({ ...process.env });
  env.PATH = `${bin}${delimiter}${env.PATH}`;
  env.TMPDIR = relativeScratch ? scratchName : scratch;
  delete env.FAKE_GO_FAIL;
  delete env.FAKE_GO_EXPECT_REMOVED;

  mkdirSync(repo);
  mkdirSync(scratch, { recursive: true });
  execFileSync("git", ["init", "--quiet", repo], { env });
  mkdirSync(join(repo, "scripts"));
  copyFileSync(protosScript, join(repo, "scripts", "protos.sh"));
  chmodSync(join(repo, "scripts", "protos.sh"), 0o755);
  write(join(repo, "protos", "buf.yaml"), "version: v2\n");
  write(join(repo, "protos", schemaPath), baseSchema);
  write(join(repo, "protos", "delino", "ownsand", "v1", "gen.pb.go"), "go\n");
  for (const pkg of [
    "ownsand",
    "accounts",
    "gateway",
    "sandrun",
    "sandcrew",
    "byoa",
    "sandflow",
    "lino",
  ]) {
    const pkgDir = join(repo, "protos", "delino", pkg);
    write(join(pkgDir, "buf.gen.yaml"), "version: v2\n");
    write(join(pkgDir, "v1", "gen_pb.ts"), `ts delino/${pkg}\n`);
    const plugin = join(pkgDir, "node_modules", ".bin", "protoc-gen-es");
    write(plugin, "#!/bin/sh\n");
    chmodSync(plugin, 0o755);
  }
  write(join(bin, "go"), fakeGo);
  chmodSync(join(bin, "go"), 0o755);
  write(join(bin, "mktemp"), fakeMktemp);
  chmodSync(join(bin, "mktemp"), 0o755);
  env.FAKE_MKTEMP_PATH = process.env.PATH;
  delete env.FAKE_MKTEMP_UNENTERABLE;
  delete env.FAKE_MKTEMP_DARWIN_DIR;
  delete env.FAKE_MKTEMP_LOG;
  const baseSha = commitFixture(repo, env, "fixture base");
  return { dir, repo, scratch, env, baseSha };
}

function breakingFixture(t, scratchName, relativeScratch = false) {
  const f = fixture(t, scratchName, relativeScratch);
  f.env.FAKE_GO_BASE_SCHEMA = join(f.dir, "expected-base.proto");
  write(f.env.FAKE_GO_BASE_SCHEMA, baseSchema);
  write(join(f.repo, "protos", schemaPath), headSchema);
  commitFixture(f.repo, f.env, "change fixture schema");
  return f;
}

function run({ repo, env }, args, extraEnv = {}, cwd = repo) {
  return spawnSync(join(repo, "scripts", "protos.sh"), args, {
    cwd,
    env: { ...env, ...extraEnv },
    encoding: "utf8",
  });
}

// Runs the script and asserts the exit status, a diagnostic on stderr and an
// empty scratch directory, so the script left no temporary directory behind.
function assertRun(f, args, extraEnv, { status, stderr }) {
  const result = run(f, args, extraEnv);
  assert.equal(result.status, status, `${result.stdout}${result.stderr}`);
  assert.match(result.stderr, stderr);
  assert.doesNotMatch(result.stderr, /unexpected EOF|syntax error/);
  assert.deepEqual(readdirSync(f.scratch), []);
}

for (const scratchName of scratchNames) {
  const label = `TMPDIR "${scratchName}"`;

  test(
    `generate removes its scratch directory on success (${label})`,
    { skip },
    (t) => {
      const f = fixture(t, scratchName);
      assertRun(f, ["generate"], {}, { status: 0, stderr: /^$/ });
    },
  );

  test(
    `generate removes its scratch directory and keeps the exit status on failure (${label})`,
    { skip },
    (t) => {
      const f = fixture(t, scratchName);
      assertRun(
        f,
        ["generate"],
        { FAKE_GO_FAIL: "generate" },
        { status: generateFailureStatus, stderr: /fake go: generate failure/ },
      );
    },
  );

  test(
    `check removes its scratch directory on success (${label})`,
    { skip },
    (t) => {
      const f = fixture(t, scratchName);
      assertRun(f, ["check"], {}, { status: 0, stderr: /^$/ });
    },
  );

  test(
    `check removes its scratch directory and keeps the exit status when generation fails (${label})`,
    { skip },
    (t) => {
      const f = fixture(t, scratchName);
      assertRun(
        f,
        ["check"],
        { FAKE_GO_FAIL: "generate" },
        { status: generateFailureStatus, stderr: /fake go: generate failure/ },
      );
    },
  );

  test(
    `check removes its scratch directory and keeps the exit status on binding drift (${label})`,
    { skip },
    (t) => {
      const f = fixture(t, scratchName);
      write(
        join(f.repo, "protos", "delino", "ownsand", "v1", "gen.pb.go"),
        "drifted\n",
      );
      assertRun(
        f,
        ["check"],
        {},
        {
          status: 1,
          stderr: /committed binding differs from the generated output/,
        },
      );
    },
  );

  test(
    `breaking removes its scratch directory on success (${label})`,
    { skip },
    (t) => {
      const f = breakingFixture(t, scratchName);
      assertRun(f, ["breaking", f.baseSha], {}, { status: 0, stderr: /^$/ });
    },
  );

  test(
    `breaking removes its scratch directory and keeps the exit status on failure (${label})`,
    { skip },
    (t) => {
      const f = breakingFixture(t, scratchName);
      assertRun(
        f,
        ["breaking", f.baseSha],
        { FAKE_GO_FAIL: "breaking" },
        { status: breakingFailureStatus, stderr: /fake go: breaking failure/ },
      );
    },
  );
}

// A relative TMPDIR makes mktemp print a relative path. The script resolves it
// to an absolute path, so the generator and comparison use the directory that
// the script created and nothing is left under protos/ or the scratch root.
const relativeScratchName = "scratch-tmp";

function assertNoProtosLeftovers(f) {
  const status = execFileSync(
    "git",
    ["status", "--porcelain", "--", "protos"],
    {
      cwd: f.repo,
      env: f.env,
      encoding: "utf8",
    },
  );
  assert.equal(status, "");
}

test(
  "generate resolves a relative TMPDIR and leaves nothing behind",
  { skip },
  (t) => {
    const f = fixture(t, relativeScratchName, true);
    assertRun(f, ["generate"], {}, { status: 0, stderr: /^$/ });
    assertNoProtosLeftovers(f);
  },
);

test(
  "check resolves a relative TMPDIR and leaves nothing behind",
  { skip },
  (t) => {
    const f = fixture(t, relativeScratchName, true);
    assertRun(f, ["check"], {}, { status: 0, stderr: /^$/ });
    assertNoProtosLeftovers(f);
  },
);

test(
  "breaking resolves a relative TMPDIR and leaves nothing behind",
  { skip },
  (t) => {
    const f = breakingFixture(t, relativeScratchName, true);
    assertRun(f, ["breaking", f.baseSha], {}, { status: 0, stderr: /^$/ });
    assertNoProtosLeftovers(f);
  },
);

// A relative TMPDIR is relative to the directory that the script is started
// from, not to the repository root or to protos/.
test(
  "check resolves a relative TMPDIR against the invocation directory",
  { skip },
  (t) => {
    const f = fixture(t, relativeScratchName, true);
    const sub = join(f.repo, "sub");
    mkdirSync(sub);
    const relative = join("..", relativeScratchName);
    const result = run(f, ["check"], { TMPDIR: relative }, sub);
    assert.equal(result.status, 0, `${result.stdout}${result.stderr}`);
    assert.match(result.stderr, /^$/);
    assert.deepEqual(readdirSync(f.scratch), []);
    assertNoProtosLeftovers(f);
  },
);

// A scratch directory that mktemp created but the script cannot enter makes
// the path resolution fail. The script must exit nonzero and remove the
// directory, because the failed resolution must not drop the cleanup path.
// A process with root rights enters every directory, so the fixture cannot
// make the resolution fail for it.
const skipUnenterable =
  skip ||
  (typeof process.getuid === "function" &&
    process.getuid() === 0 &&
    "root can enter a directory without permissions");

for (const command of ["generate", "check", "breaking"]) {
  test(
    `${command} removes a scratch directory that it cannot resolve`,
    { skip: skipUnenterable },
    (t) => {
      const f =
        command === "breaking"
          ? breakingFixture(t, relativeScratchName)
          : fixture(t, relativeScratchName);
      const args = command === "breaking" ? [command, f.baseSha] : [command];
      const result = run(f, args, { FAKE_MKTEMP_UNENTERABLE: "1" });
      assert.notEqual(result.status, 0, `${result.stdout}${result.stderr}`);
      assert.deepEqual(readdirSync(f.scratch), []);
    },
  );
}

// The staging directory and the recovery copies must stay under the caller's
// TMPDIR also where `mktemp` does not read it for its own template.
for (const command of ["generate", "check", "breaking"]) {
  test(
    `${command} creates its scratch directory under TMPDIR with macOS mktemp`,
    { skip },
    (t) => {
      const f =
        command === "breaking"
          ? breakingFixture(t, scratchNames[0])
          : fixture(t, scratchNames[0]);
      const darwinDir = join(f.dir, "darwin-user-dir");
      mkdirSync(darwinDir);
      const log = join(f.dir, "mktemp.log");
      const args = command === "breaking" ? [command, f.baseSha] : [command];
      assertRun(
        f,
        args,
        { FAKE_MKTEMP_DARWIN_DIR: darwinDir, FAKE_MKTEMP_LOG: log },
        { status: 0, stderr: /^$/ },
      );
      const created = readFileSync(log, "utf8").trimEnd().split("\n");
      assert.deepEqual(
        created.map((path) => dirname(path)),
        created.map(() => f.scratch),
      );
    },
  );
}

test(
  "breaking removes only a listed file with an exact match in the base",
  { skip },
  (t) => {
    const f = breakingFixture(t, "deleted schema");
    const schema = join(f.repo, "protos", schemaPath);
    const list = join(f.repo, "protos", "production-v1-removals.txt");
    const before = execFileSync(
      "git",
      ["rev-parse", f.baseSha + ":protos/" + schemaPath],
      { cwd: f.repo, env: f.env, encoding: "utf8" },
    ).trim();
    write(list, schemaPath + " " + before + " deleted\n");
    const success = { status: 0, stderr: /^$/ };
    assertRun(f, ["breaking", f.baseSha], {}, success);
    rmSync(schema);
    assertRun(
      f,
      ["breaking", f.baseSha],
      { FAKE_GO_EXPECT_REMOVED: "1" },
      success,
    );
    write(f.env.FAKE_GO_BASE_SCHEMA, headSchema);
    assertRun(f, ["breaking", "HEAD"], {}, success);
    write(list, "delino/sandrun/v1/other.proto " + before + " deleted\n");
    write(f.env.FAKE_GO_BASE_SCHEMA, baseSchema);
    assertRun(f, ["breaking", f.baseSha], {}, success);
  },
);

test(
  "breaking accepts only the first exact production schema transition",
  { skip },
  (t) => {
    const f = breakingFixture(t, "production baseline");
    const schema = join(f.repo, "protos", schemaPath);
    const list = join(f.repo, "protos", "production-v1-removals.txt");
    const hash = (file) =>
      execFileSync("git", ["hash-object", "--no-filters", file], {
        cwd: f.repo,
        env: f.env,
        encoding: "utf8",
      }).trim();
    const approved =
      schemaPath +
      " " +
      hash(f.env.FAKE_GO_BASE_SCHEMA) +
      " " +
      hash(schema) +
      "\n";
    write(list, approved);
    const compare = (base, expected) => {
      write(f.env.FAKE_GO_BASE_SCHEMA, expected);
      assertRun(f, ["breaking", base], {}, { status: 0, stderr: /^$/ });
    };
    compare(f.baseSha, headSchema);
    write(schema, headSchema + "// unreviewed edit\n");
    compare(f.baseSha, baseSchema);
    write(schema, headSchema);
    write(
      list,
      approved.replace(hash(f.env.FAKE_GO_BASE_SCHEMA), hash(schema)),
    );
    compare(f.baseSha, baseSchema);
    write(list, approved);
    write(schema, baseSchema);
    commitFixture(f.repo, f.env, "baseline includes the production list");
    write(schema, headSchema);
    compare("HEAD", baseSchema);
  },
);
