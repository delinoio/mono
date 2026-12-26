// SPDX-License-Identifier: Apache-2.0
//
// Tests `scripts/protos.sh generate` and `check` with fake generators in a
// throwaway Git repository. The tests cover replacement, drift, and binding
// preservation when a generator or a file listing fails.
import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  statSync,
  lstatSync,
  readlinkSync,
  existsSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join, relative, sep } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { fakeGo, pauseFunction } from "./protos-fake-go.mjs";

const repositoryRoot = fileURLToPath(new URL("../..", import.meta.url));
const protosScript = join(repositoryRoot, "scripts", "protos.sh");

// The script is bash and CI runs it on Linux only.
const skip = process.platform === "win32" && "scripts/protos.sh needs bash";

// Emit the first result from the real listing, then fail. Both phases use
// the same ordering so check can encounter identical partial lists.
const fakeFind = `#!/usr/bin/env bash
set -euo pipefail
export PATH="$FAKE_FIND_PATH"
phase=""
case "$PWD" in
  "\${FAKE_PROTOS_DIR%/*}") phase="existing" ;;
  "$TMPDIR"/*) phase="staged" ;;
esac
target=""
case "$1" in
  protos) target="go" ;;
  protos/delino/accounts) target="delino/accounts" ;;
esac
if [[ -n "$phase" && -n "$target" && "\${@: -1}" != "-delete" ]] &&
  [[ "\${FAKE_FIND_FAIL:-}" == "$phase:$target" || "\${FAKE_FIND_FAIL:-}" == "both:$target" ]]; then
  files="$(find "$@" | LC_ALL=C sort)"
  printf '%s\\n' "\${files%%$'\\n'*}"
  exit 7
fi
exec find "$@"
`;

// Fake `cp` with three failure injections. Other copies run the real cp.
// - $FAKE_CP_FAIL fails once with an out-of-space error when the destination
//   ends with it and lies under protos/. The marker file makes the failure
//   one-shot so the rollback copies can succeed. When $FAKE_CP_FAIL_STICKY is
//   set, every matching copy fails, which also fails the rollback copies.
// - $FAKE_CP_FAIL_RESTORE fails every copy out of the backup tree whose
//   destination ends with it and lies under protos/, so only the restore
//   fails.
// - $FAKE_CP_SIGNAL_PUBLISH (a destination under protos/) and
//   $FAKE_CP_SIGNAL_BACKUP (a destination in the backup tree) send SIGTERM to
//   the generator shell once, when the destination ends with the value, and
//   then return success without copying. The shell handles the signal after
//   this command returns, as it does for a signal from outside.
// - $FAKE_CP_SIGNAL_RESTORE names a signal. The first copy out of the backup
//   tree into protos/ runs and then sends that signal to the generator shell.
const fakeCp = `#!/usr/bin/env bash
set -euo pipefail
dest="\${@: -1}"
source_arg="\${@: -2:1}"
if [[ -n "\${FAKE_CP_FAIL:-}" && "$dest" == "$FAKE_PROTOS_DIR"/*"$FAKE_CP_FAIL" ]] &&
  [[ -n "\${FAKE_CP_FAIL_STICKY:-}" || ! -e "$FAKE_CP_MARKER" ]]; then
  : > "$FAKE_CP_MARKER"
  echo "cp: error writing '$dest': No space left on device" >&2
  exit 1
fi
if [[ -n "\${FAKE_CP_FAIL_RESTORE:-}" && "$dest" == "$FAKE_PROTOS_DIR"/*"$FAKE_CP_FAIL_RESTORE" &&
  "$source_arg" == */backup/* ]]; then
  echo "cp: error writing '$dest': Input/output error" >&2
  exit 1
fi
if [[ ! -e "$FAKE_CP_MARKER" ]] &&
  { [[ -n "\${FAKE_CP_SIGNAL_PUBLISH:-}" && "$dest" == "$FAKE_PROTOS_DIR"/*"$FAKE_CP_SIGNAL_PUBLISH" ]] ||
    [[ -n "\${FAKE_CP_SIGNAL_BACKUP:-}" && "$dest" == */backup/*"$FAKE_CP_SIGNAL_BACKUP" ]]; }; then
  : > "$FAKE_CP_MARKER"
  kill -TERM "$PPID"
  exit 0
fi
if [[ -n "\${FAKE_CP_SIGNAL_RESTORE:-}" && "$dest" == "$FAKE_PROTOS_DIR"/* &&
  "$source_arg" == */backup/* && ! -e "$FAKE_CP_MARKER.restore-signal" ]]; then
  : > "$FAKE_CP_MARKER.restore-signal"
  PATH="$FAKE_FIND_PATH" cp "$@"
  kill -s "$FAKE_CP_SIGNAL_RESTORE" "$PPID"
  exit 0
fi
export PATH="$FAKE_FIND_PATH"
exec cp "$@"
`;

// Fake `cat`. The first read of the lock's `pid` file by a run with the gate
// FAKE_CAT_PAUSE_PID pauses after the read and before the shell receives the
// value, which is between the owner check and the takeover of a stale lock.
const fakeCat = `#!/usr/bin/env bash
set -euo pipefail
export PATH="$FAKE_FIND_PATH"
${pauseFunction}
if [[ -n "\${FAKE_CAT_PAUSE_PID:-}" && "\${@: -1}" == */protos-generate.lock/pid &&
  ! -e "$FAKE_CAT_PAUSE_PID.reached" ]]; then
  content="$(cat "$@")"
  pause "$FAKE_CAT_PAUSE_PID"
  printf '%s\\n' "$content"
  exit 0
fi
exec cat "$@"
`;

function write(file, content) {
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, content);
}

function packageDirectory(pkg) {
  return join("protos", "delino", pkg);
}

const tsPackages = [
  "ownsand",
  "accounts",
  "gateway",
  "sandrun",
  "sandcrew",
  "byoa",
  "sandflow",
  "lino",
];

function listingParent(t, symlinked) {
  const dir = mkdtempSync(
    join(realpathSync(tmpdir()), "protos-generate-parent-"),
  );
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const parent = join(dir, "parent [with 'quotes']");
  mkdirSync(parent);
  if (symlinked) {
    const link = join(dir, "parent-link");
    symlinkSync(parent, link);
    return link;
  }
  return parent;
}

// Creates a repository with the real script, committed (old) bindings of both
// languages and every TypeScript target, and the fake go in a bin directory.
function fixture(t, { parent = tmpdir(), plugin = true } = {}) {
  // Git reports the physical checkout path, which fake find compares with PWD.
  const dir = mkdtempSync(join(realpathSync(parent), "protos-generate-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const repo = join(dir, "repo");
  const bin = join(dir, "bin");
  const scratch = join(dir, "tmp");
  mkdirSync(scratch);
  const env = isolateGitEnvironment({ ...process.env });
  env.FAKE_FIND_PATH = env.PATH;
  env.FAKE_PROTOS_DIR = join(repo, "protos");
  env.FAKE_CP_MARKER = join(dir, "cp-failed");
  env.PATH = `${bin}${delimiter}${env.PATH}`;
  env.TMPDIR = scratch;
  delete env.FAKE_GO_FAIL;
  delete env.FAKE_FIND_FAIL;
  delete env.FAKE_GO_EMPTY_TARGET;
  delete env.FAKE_GO_PAUSE_FORMAT;
  delete env.FAKE_CAT_PAUSE_PID;
  delete env.FAKE_CP_FAIL;
  delete env.FAKE_CP_FAIL_STICKY;
  delete env.FAKE_CP_FAIL_RESTORE;
  delete env.FAKE_CP_SIGNAL_PUBLISH;
  delete env.FAKE_CP_SIGNAL_BACKUP;
  delete env.FAKE_CP_SIGNAL_RESTORE;

  mkdirSync(repo);
  execFileSync("git", ["init", "--quiet", repo], { env });
  mkdirSync(join(repo, "scripts"));
  copyFileSync(protosScript, join(repo, "scripts", "protos.sh"));
  chmodSync(join(repo, "scripts", "protos.sh"), 0o755);
  write(join(repo, "protos", "buf.yaml"), "version: v2\n");
  write(join(repo, "protos", "delino", "ownsand", "v1", "a.proto"), "x\n");
  write(
    join(repo, "protos", "delino", "ownsand", "v1", "a.pb.go"),
    "old go a\n",
  );
  write(
    join(repo, "protos", "delino", "ownsand", "v1", "stale.pb.go"),
    "old go stale\n",
  );
  write(
    join(
      repo,
      "protos",
      "delino",
      "ownsand",
      "v1",
      "v1connect",
      "a.connect.go",
    ),
    "old go connect\n",
  );
  for (const pkg of tsPackages) {
    const dir = join(repo, packageDirectory(pkg));
    write(join(dir, "buf.gen.yaml"), "version: v2\n");
    write(join(dir, "package.json"), "{}\n");
    write(join(dir, "v1", "a_pb.ts"), `old ts a ${pkg}\n`);
    write(join(dir, "v1", "stale_pb.ts"), `old ts stale ${pkg}\n`);
    // Files that are not bindings: generation must keep them.
    write(join(dir, "v1", "a.proto"), "x\n");
    write(join(dir, "dist", "v1", "a_pb.ts"), `built ${pkg}\n`);
    if (plugin === true || plugin === pkg) {
      const pluginFile = join(dir, "node_modules", ".bin", "protoc-gen-es");
      write(pluginFile, "#!/bin/sh\n");
      chmodSync(pluginFile, 0o755);
    }
  }
  write(join(bin, "go"), fakeGo);
  chmodSync(join(bin, "go"), 0o755);
  write(join(bin, "cp"), fakeCp);
  chmodSync(join(bin, "cp"), 0o755);
  write(join(bin, "cat"), fakeCat);
  chmodSync(join(bin, "cat"), 0o755);
  write(join(bin, "find"), fakeFind);
  chmodSync(join(bin, "find"), 0o755);
  // This inherited plugin must lose to each package-local plugin.
  const decoy = join(bin, "protoc-gen-es");
  write(decoy, "#!/bin/sh\n");
  chmodSync(decoy, 0o755);
  return { repo, scratch, env };
}

function listFiles(dir) {
  const files = [];
  const walk = (current) => {
    for (const entry of readdirSync(current)) {
      const path = join(current, entry);
      // Do not follow links: a dangling link has no referent to stat, and a
      // linked directory is listed as the link itself.
      if (lstatSync(path).isDirectory()) {
        walk(path);
      } else {
        files.push(path);
      }
    }
  };
  walk(dir);
  return files.sort();
}

// Maps every generated file of both languages to its content.
function bindings(repo) {
  const result = new Map();
  const add = (dir, accept) => {
    for (const file of listFiles(dir)) {
      if (accept(file)) {
        result.set(
          relative(repo, file),
          lstatSync(file).isSymbolicLink()
            ? `symlink to ${readlinkSync(file)}`
            : readFileSync(file, "utf8"),
        );
      }
    }
  };
  add(join(repo, "protos"), (f) => /\.(pb|connect)\.go$/.test(f));
  for (const pkg of tsPackages) {
    const dir = join(repo, packageDirectory(pkg));
    add(
      dir,
      (file) =>
        !dirname(relative(dir, file)).split(sep).includes("node_modules"),
    );
  }
  return result;
}

function run({ repo, env }, command, extraEnv = {}) {
  return spawnSync(join(repo, "scripts", "protos.sh"), [command], {
    cwd: repo,
    env: { ...env, ...extraEnv },
    encoding: "utf8",
  });
}

// The lock directory of `generate` in the fixture repository.
function lockPath(f) {
  return join(f.repo, ".git", "protos-generate.lock");
}

function assertPreserved(f, result, diagnostic) {
  const before = bindings(f.repo);
  const run = result();
  assert.equal(run.status, 1, run.stderr);
  assert.match(run.stderr, diagnostic);
  assert.deepEqual(bindings(f.repo), before);
  // The fixture has three Go bindings and six files per TypeScript package.
  assert.equal(before.size, 3 + 6 * tsPackages.length);
  assert.deepEqual(readdirSync(f.scratch), []);
}

// Runs generate with a one-shot write failure at a destination ending in
// `failAt`, checks that every binding (and a local edit) is intact, then
// reruns without the failure and checks the complete staged set.
function assertWriteFailureRollsBack(t, failAt) {
  const f = fixture(t);
  const edited = join(f.repo, "protos", "delino", "sandcrew", "v1", "a_pb.ts");
  write(edited, "local edit\n");
  assertPreserved(
    f,
    () => run(f, "generate", { FAKE_CP_FAIL: failAt }),
    /No space left on device/,
  );
  assert.equal(readFileSync(edited, "utf8"), "local edit\n");
  assert.equal(run(f, "generate").status, 0);
  const after = bindings(f.repo);
  assert.equal(
    after.get(
      relative(
        f.repo,
        join(f.repo, "protos", "delino", "ownsand", "v1", "new.pb.go"),
      ),
    ),
    "new go\n",
  );
  for (const pkg of tsPackages) {
    const dir = join(packageDirectory(pkg), "v1");
    assert.equal(after.get(join(dir, "new_pb.ts")), `new ts delino/${pkg}\n`);
    assert.equal(after.has(join(dir, "stale_pb.ts")), false);
  }
  assert.equal(
    after.has(join("protos", "delino", "ownsand", "v1", "stale.pb.go")),
    false,
  );
}

test(
  "a failed first write restores every binding and a rerun publishes them",
  { skip },
  (t) => assertWriteFailureRollsBack(t, "new.pb.go"),
);

test(
  "a failed later TypeScript write restores every binding and a rerun publishes them",
  { skip },
  (t) => assertWriteFailureRollsBack(t, "delino/accounts/v1/new_pb.ts"),
);

// Puts a directory with a sentinel file at the staged binding path `target`
// (relative to the repository), checks that generate refuses with a
// diagnostic naming it and changes nothing, then removes the directory and
// checks that a rerun publishes the complete staged set.
function assertDirectoryTargetRefused(t, target) {
  const f = fixture(t);
  const edited = join(f.repo, "protos", "delino", "sandcrew", "v1", "a_pb.ts");
  write(edited, "local edit\n");
  const directory = join(f.repo, target);
  const sentinel = join(directory, "sentinel.txt");
  write(sentinel, "keep me\n");
  const before = bindings(f.repo);

  const refused = run(f, "generate");
  assert.equal(refused.status, 1, refused.stderr);
  assert.ok(
    refused.stderr.includes(`protos/${target.split(sep).slice(1).join("/")}`),
    refused.stderr,
  );
  assert.match(refused.stderr, /refusing to replace non-file/);
  assert.equal(statSync(directory).isDirectory(), true);
  assert.equal(readFileSync(sentinel, "utf8"), "keep me\n");
  assert.deepEqual(bindings(f.repo), before);
  assert.equal(readFileSync(edited, "utf8"), "local edit\n");
  assert.deepEqual(readdirSync(f.scratch), []);

  rmSync(directory, { recursive: true });
  const rerun = run(f, "generate");
  assert.equal(rerun.status, 0, rerun.stderr);
  const after = bindings(f.repo);
  assert.equal(
    after.get(join("protos", "delino", "ownsand", "v1", "new.pb.go")),
    "new go\n",
  );
  for (const pkg of tsPackages) {
    const dir = join(packageDirectory(pkg), "v1");
    assert.equal(after.get(join(dir, "new_pb.ts")), `new ts delino/${pkg}\n`);
    assert.equal(after.has(join(dir, "stale_pb.ts")), false);
  }
  assert.equal(
    after.has(join("protos", "delino", "ownsand", "v1", "stale.pb.go")),
    false,
  );
}

test(
  "a directory at a staged Go binding path is refused and a rerun publishes",
  { skip },
  (t) =>
    assertDirectoryTargetRefused(
      t,
      join("protos", "delino", "ownsand", "v1", "new.pb.go"),
    ),
);

test(
  "a directory at a staged later TypeScript binding path is refused and a rerun publishes",
  { skip },
  (t) =>
    assertDirectoryTargetRefused(
      t,
      join("protos", "delino", "sandcrew", "v1", "new_pb.ts"),
    ),
);

// Puts a symbolic link at the staged binding path `target` (relative to the
// repository). `kind` picks its referent: a regular file, a directory with a
// sentinel file, or nothing (a dangling link). The referent lies outside the
// bindings. Checks that generate refuses with a diagnostic naming the link,
// leaves the link, its referent and every other binding unchanged, and
// removes the scratch directory and the lock. Then removes the link and
// checks that a rerun publishes.
function assertSymlinkTargetRefused(t, target, kind) {
  const f = fixture(t);
  const edited = join(f.repo, "protos", "delino", "sandcrew", "v1", "a_pb.ts");
  write(edited, "local edit\n");
  const referent = join(dirname(f.repo), `referent-${kind}`);
  const sentinel =
    kind === "directory" ? join(referent, "sentinel.txt") : referent;
  if (kind === "file") {
    write(referent, "keep me\n");
  } else if (kind === "directory") {
    write(sentinel, "keep me\n");
  }
  const link = join(f.repo, target);
  symlinkSync(referent, link);
  const before = bindings(f.repo);

  const refused = run(f, "generate");
  assert.equal(refused.status, 1, refused.stderr);
  assert.ok(
    refused.stderr.includes(
      `symlink at protos/${target.split(sep).slice(1).join("/")}`,
    ),
    refused.stderr,
  );
  assert.match(refused.stderr, /refusing to write through the symlink/);
  assert.equal(lstatSync(link).isSymbolicLink(), true);
  assert.equal(readlinkSync(link), referent);
  if (kind !== "dangling") {
    assert.equal(readFileSync(sentinel, "utf8"), "keep me\n");
  } else {
    assert.equal(existsSync(referent), false);
  }
  assert.deepEqual(bindings(f.repo), before);
  assert.equal(readFileSync(edited, "utf8"), "local edit\n");
  assert.deepEqual(readdirSync(f.scratch), []);
  assert.equal(existsSync(lockPath(f)), false);

  rmSync(link);
  const rerun = run(f, "generate");
  assert.equal(rerun.status, 0, rerun.stderr);
  assert.equal(
    bindings(f.repo).get(
      join("protos", "delino", "ownsand", "v1", "new.pb.go"),
    ),
    "new go\n",
  );
}

for (const kind of ["file", "directory", "dangling"]) {
  test(
    `a ${kind} symlink at a staged Go binding path is refused and left unchanged`,
    { skip },
    (t) =>
      assertSymlinkTargetRefused(
        t,
        join("protos", "delino", "ownsand", "v1", "new.pb.go"),
        kind,
      ),
  );

  test(
    `a ${kind} symlink at a staged later TypeScript binding path is refused and left unchanged`,
    { skip },
    (t) =>
      assertSymlinkTargetRefused(
        t,
        join("protos", "delino", "sandcrew", "v1", "new_pb.ts"),
        kind,
      ),
  );
}

test(
  "a symlinked directory above a staged TypeScript binding is refused and left unchanged",
  { skip },
  (t) => {
    const f = fixture(t);
    const directory = join(f.repo, "protos", "delino", "sandcrew", "v1");
    const referent = join(dirname(f.repo), "moved-v1");
    renameSync(directory, referent);
    symlinkSync(referent, directory);
    const before = bindings(f.repo);

    const refused = run(f, "generate");
    assert.equal(refused.status, 1, refused.stderr);
    assert.ok(
      refused.stderr.includes("symlink at protos/delino/sandcrew/v1"),
      refused.stderr,
    );
    assert.equal(lstatSync(directory).isSymbolicLink(), true);
    assert.equal(readlinkSync(directory), referent);
    assert.deepEqual(readdirSync(referent).sort(), [
      "a.proto",
      "a_pb.ts",
      "stale_pb.ts",
    ]);
    assert.deepEqual(bindings(f.repo), before);
    assert.deepEqual(readdirSync(f.scratch), []);
  },
);

// A failed write whose rollback also fails must keep the backup of the
// original bindings and report where it is, and must not remove the scratch
// directory that holds it.
test(
  "a failed rollback keeps the backup and reports its location",
  { skip },
  (t) => {
    const f = fixture(t);
    const failed = run(f, "generate", {
      FAKE_CP_FAIL: ".pb.go",
      FAKE_CP_FAIL_STICKY: "1",
    });
    assert.equal(failed.status, 1, failed.stderr);
    assert.match(failed.stderr, /No space left on device/);
    assert.match(failed.stderr, /cannot restore every committed binding of go/);
    const reported = /recovery files kept at: (.+?) \(copy the files/.exec(
      failed.stderr,
    );
    assert.ok(reported, failed.stderr);
    const backup = reported[1];
    // The scratch directory holds the backup and nothing outside the report.
    assert.equal(dirname(backup).startsWith(realpathSync(f.scratch)), true);
    assert.equal(
      readFileSync(
        join(backup, "protos", "delino", "ownsand", "v1", "a.pb.go"),
        "utf8",
      ),
      "old go a\n",
    );
    assert.equal(
      readFileSync(
        join(backup, "protos", "delino", "ownsand", "v1", "stale.pb.go"),
        "utf8",
      ),
      "old go stale\n",
    );
    assert.equal(
      readFileSync(
        join(backup, "protos", "delino", "sandcrew", "v1", "a_pb.ts"),
        "utf8",
      ),
      "old ts a sandcrew\n",
    );
    assert.equal(existsSync(lockPath(f)), false);
  },
);

// The binding that the rollback tests edit locally. A Git checkout cannot
// bring its content back, so only the backup or a restore can.
function editedBinding(f) {
  const edited = join(f.repo, "protos", "delino", "sandcrew", "v1", "a_pb.ts");
  write(edited, "local edit\n");
  return edited;
}

// The report of a retained backup in the diagnostic, as a directory.
function reportedBackup(f, run) {
  const reported = /recovery files kept at: (.+?) \(copy the files/.exec(
    run.stderr,
  );
  assert.ok(reported, run.stderr);
  assert.equal(dirname(reported[1]).startsWith(realpathSync(f.scratch)), true);
  return reported[1];
}

// A write failure whose rollback fails for the edited binding must keep the
// backup with the edited bytes, and the other bindings must come back.
test(
  "a failed rollback of an edited binding keeps its edited bytes in the reported backup",
  { skip },
  (t) => {
    const f = fixture(t);
    const edited = editedBinding(f);
    const failed = run(f, "generate", {
      FAKE_CP_FAIL: "delino/sandcrew/v1/new_pb.ts",
      FAKE_CP_FAIL_RESTORE: "delino/sandcrew/v1/a_pb.ts",
    });
    assert.equal(failed.status, 1, failed.stderr);
    assert.match(failed.stderr, /No space left on device/);
    assert.match(failed.stderr, /Input\/output error/);
    assert.match(
      failed.stderr,
      /cannot restore every committed binding of delino\/sandcrew/,
    );
    const backup = reportedBackup(f, failed);
    assert.equal(
      readFileSync(
        join(backup, "protos", "delino", "sandcrew", "v1", "a_pb.ts"),
        "utf8",
      ),
      "local edit\n",
    );
    // The edited binding itself is the one that was lost.
    assert.equal(existsSync(edited), false);
    assert.equal(
      readFileSync(
        join(f.repo, "protos", "delino", "ownsand", "v1", "a.pb.go"),
        "utf8",
      ),
      "old go a\n",
    );
    assert.equal(existsSync(lockPath(f)), false);
  },
);

// A SIGTERM to the generator shell while it writes the bindings must restore
// every target, including the targets that were already replaced.
test(
  "a SIGTERM during publication restores every binding and a rerun publishes them",
  { skip },
  (t) => {
    const f = fixture(t);
    const edited = editedBinding(f);
    const before = bindings(f.repo);
    const stopped = run(f, "generate", {
      FAKE_CP_SIGNAL_PUBLISH: "delino/sandcrew/v1/new_pb.ts",
    });
    assert.equal(stopped.status, 143, stopped.stderr);
    assert.match(stopped.stderr, /restoring the committed bindings/);
    assert.doesNotMatch(stopped.stderr, /recovery files kept/);
    assert.deepEqual(bindings(f.repo), before);
    assert.equal(readFileSync(edited, "utf8"), "local edit\n");
    assert.deepEqual(readdirSync(f.scratch), []);
    assert.equal(existsSync(lockPath(f)), false);
    assert.equal(run(f, "generate").status, 0);
    assert.equal(
      bindings(f.repo).get(
        join("protos", "delino", "sandcrew", "v1", "new_pb.ts"),
      ),
      "new ts delino/sandcrew\n",
    );
  },
);

test(
  "a SIGTERM during publication that cannot restore the edited binding keeps the backup",
  { skip },
  (t) => {
    const f = fixture(t);
    const edited = editedBinding(f);
    const stopped = run(f, "generate", {
      FAKE_CP_SIGNAL_PUBLISH: "delino/sandcrew/v1/new_pb.ts",
      FAKE_CP_FAIL_RESTORE: "delino/sandcrew/v1/a_pb.ts",
    });
    assert.equal(stopped.status, 143, stopped.stderr);
    assert.match(
      stopped.stderr,
      /cannot restore every committed binding of delino\/sandcrew/,
    );
    const backup = reportedBackup(f, stopped);
    assert.equal(
      readFileSync(
        join(backup, "protos", "delino", "sandcrew", "v1", "a_pb.ts"),
        "utf8",
      ),
      "local edit\n",
    );
    assert.equal(existsSync(edited), false);
    assert.equal(
      readFileSync(
        join(f.repo, "protos", "delino", "ownsand", "v1", "a.pb.go"),
        "utf8",
      ),
      "old go a\n",
    );
    assert.equal(existsSync(lockPath(f)), false);
  },
);

// A termination signal during the rollback that follows a write failure must
// not stop the restore, or the scratch directory with the only copy of the
// local edits would go while bindings are still missing.
for (const signal of ["HUP", "INT", "TERM"]) {
  test(
    `a SIG${signal} during the rollback after a write failure still restores every binding`,
    { skip },
    (t) => {
      const f = fixture(t);
      const edited = editedBinding(f);
      assertPreserved(
        f,
        () =>
          run(f, "generate", {
            FAKE_CP_FAIL: "delino/sandcrew/v1/new_pb.ts",
            FAKE_CP_SIGNAL_RESTORE: signal,
          }),
        /No space left on device/,
      );
      assert.equal(existsSync(`${f.env.FAKE_CP_MARKER}.restore-signal`), true);
      assert.equal(readFileSync(edited, "utf8"), "local edit\n");
      assert.equal(existsSync(lockPath(f)), false);
    },
  );

  test(
    `a SIG${signal} during a rollback that cannot restore the edited binding keeps the backup`,
    { skip },
    (t) => {
      const f = fixture(t);
      editedBinding(f);
      const failed = run(f, "generate", {
        FAKE_CP_FAIL: "delino/sandcrew/v1/new_pb.ts",
        FAKE_CP_FAIL_RESTORE: "delino/sandcrew/v1/a_pb.ts",
        FAKE_CP_SIGNAL_RESTORE: signal,
      });
      assert.equal(failed.status, 1, failed.stderr);
      assert.equal(existsSync(`${f.env.FAKE_CP_MARKER}.restore-signal`), true);
      assert.match(
        failed.stderr,
        /cannot restore every committed binding of delino\/sandcrew/,
      );
      const backup = reportedBackup(f, failed);
      assert.equal(
        readFileSync(
          join(backup, "protos", "delino", "sandcrew", "v1", "a_pb.ts"),
          "utf8",
        ),
        "local edit\n",
      );
      assert.equal(existsSync(lockPath(f)), false);
    },
  );
}

// A SIGTERM before the first binding is deleted has nothing to restore: the
// working files stay as they are and the scratch directory goes.
test(
  "a SIGTERM while the backup is written leaves the bindings untouched",
  { skip },
  (t) => {
    const f = fixture(t);
    editedBinding(f);
    const before = bindings(f.repo);
    const stopped = run(f, "generate", {
      FAKE_CP_SIGNAL_BACKUP: "delino/sandrun/v1/a_pb.ts",
    });
    assert.equal(stopped.status, 143, stopped.stderr);
    assert.doesNotMatch(stopped.stderr, /restoring the committed bindings/);
    assert.deepEqual(bindings(f.repo), before);
    assert.deepEqual(readdirSync(f.scratch), []);
    assert.equal(existsSync(lockPath(f)), false);
  },
);

test(
  "a generate run refuses to start while another run holds the lock",
  { skip },
  (t) => {
    const f = fixture(t);
    const lock = lockPath(f);
    // The owner is this test process, which is running.
    write(join(lock, "pid"), `${process.pid}\n`);
    const before = bindings(f.repo);

    const refused = run(f, "generate");
    assert.equal(refused.status, 1, refused.stderr);
    assert.match(
      refused.stderr,
      /another scripts\/protos\.sh generate is running/,
    );
    assert.ok(refused.stderr.includes(`pid ${process.pid}`), refused.stderr);
    assert.deepEqual(bindings(f.repo), before);
    assert.deepEqual(readdirSync(f.scratch), []);
    // The refused run must not remove the lock that it does not own.
    assert.equal(readFileSync(join(lock, "pid"), "utf8"), `${process.pid}\n`);
  },
);

// PID 1 runs for as long as the system does. It is a live process that the test
// user cannot signal unless the tests run as root or as the user of PID 1.
function cannotSignalInit() {
  try {
    process.kill(1, 0);
    return false;
  } catch (error) {
    return error.code === "EPERM";
  }
}

for (const { label, seed } of [
  {
    label: "owner",
    seed: (lock) => write(join(lock, "pid"), "1\n"),
  },
  {
    label: "takeover owner",
    seed: (lock) => {
      write(join(lock, "pid"), "999999999\n");
      symlinkSync("1", join(lock, "takeover.1.999999999"));
    },
  },
]) {
  test(
    `a generate run refuses a live lock ${label} that it cannot signal`,
    {
      skip: skip || (!cannotSignalInit() && "the test user can signal PID 1"),
    },
    (t) => {
      const f = fixture(t);
      const lock = lockPath(f);
      seed(lock);
      const entries = readdirSync(lock).sort();
      const before = bindings(f.repo);

      const refused = run(f, "generate");
      assert.equal(refused.status, 1, refused.stderr);
      assert.match(
        refused.stderr,
        /another scripts\/protos\.sh generate is running/,
      );
      assert.ok(refused.stderr.includes(`lock: ${lock}`), refused.stderr);
      assert.ok(refused.stderr.includes("pid 1)"), refused.stderr);
      // No takeover link and no change of the lock or a binding.
      assert.deepEqual(readdirSync(lock).sort(), entries);
      assert.deepEqual(bindings(f.repo), before);
      assert.deepEqual(readdirSync(f.scratch), []);
    },
  );
}

// Fake `mkdir` and `ln`. The real command runs first. When the path is the lock
// or lies in it, $FAKE_LOCK_SIGNAL then goes to the generator shell and to this
// process, as a signal to the whole process group does. The generator has to
// keep this process from ending, or it cannot know that it created the lock.
const fakeLockTool = `#!/usr/bin/env bash
set -euo pipefail
export PATH="$FAKE_FIND_PATH"
status=0
"\${0##*/}" "$@" || status=$?
if [[ -n "\${FAKE_LOCK_SIGNAL:-}" && "\${@: -1}" == */protos-generate.lock* ]]; then
  kill -s "$FAKE_LOCK_SIGNAL" "$PPID" "$$"
fi
exit "$status"
`;

function installFakeLockTool(f, name) {
  const tool = join(dirname(f.repo), "bin", name);
  write(tool, fakeLockTool);
  chmodSync(tool, 0o755);
}

// A signal that arrives between the creation of the lock and the record of its
// owner must not leave a lock that blocks every later run.
for (const [signal, status] of [
  ["HUP", 129],
  ["INT", 130],
  ["TERM", 143],
]) {
  for (const { tool, label, seed } of [
    { tool: "mkdir", label: "creates the lock", seed: () => {} },
    { tool: "ln", label: "takes a stale lock over", seed: seedStaleLock },
  ]) {
    test(
      `a SIG${signal} while a run ${label} releases the lock`,
      { skip },
      (t) => {
        const f = fixture(t);
        installFakeLockTool(f, tool);
        seed(f);
        const before = bindings(f.repo);
        const stopped = run(f, "generate", { FAKE_LOCK_SIGNAL: signal });
        assert.equal(stopped.status, status, stopped.stderr);
        assert.equal(existsSync(lockPath(f)), false);
        assert.deepEqual(bindings(f.repo), before);
        assert.deepEqual(readdirSync(f.scratch), []);
        const rerun = run(f, "generate");
        assert.equal(rerun.status, 0, rerun.stderr);
      },
    );
  }
}

test(
  "a SIGTERM while a run is refused keeps the lock of the running owner",
  { skip },
  (t) => {
    const f = fixture(t);
    installFakeLockTool(f, "mkdir");
    const pid = join(lockPath(f), "pid");
    // The owner is this test process, which is running.
    write(pid, `${process.pid}\n`);

    const refused = run(f, "generate", { FAKE_LOCK_SIGNAL: "TERM" });
    assert.equal(refused.status, 143, refused.stderr);
    assert.equal(readFileSync(pid, "utf8"), `${process.pid}\n`);
  },
);

test(
  "a generate run takes over a stale lock and releases it",
  { skip },
  (t) => {
    const f = fixture(t);
    const lock = lockPath(f);
    // No process has this ID: it exceeds the Linux and macOS PID limits.
    write(join(lock, "pid"), "999999999\n");

    const result = run(f, "generate");
    assert.equal(result.status, 0, result.stderr);
    assert.equal(existsSync(lock), false);
  },
);

// A start-time token that no running process has, in the format of the
// generator on this platform: `proc:<clock ticks since boot>` where /proc
// exists and `ps:<lstart>` elsewhere.
const unusedStartToken = existsSync("/proc/self/stat")
  ? "proc:1"
  : "ps:Thu Jan  1 00:00:00 1970";

// An unrelated process that is running, for example the one that got the PID
// of an owner that exited.
function spawnUnrelatedProcess(t) {
  const child = spawn(process.execPath, ["-e", "setTimeout(() => {}, 60000)"], {
    stdio: "ignore",
  });
  t.after(() => child.kill("SIGKILL"));
  return child;
}

test(
  "a generate run takes over a lock whose owner PID belongs to another process",
  { skip },
  (t) => {
    const f = fixture(t);
    const lock = lockPath(f);
    const unrelated = spawnUnrelatedProcess(t);
    // The original owner exited. The system gave its PID to a process that
    // started later, so the recorded start time differs from the live one.
    write(join(lock, "start.1"), `${unusedStartToken}\n`);
    write(join(lock, "pid"), `${unrelated.pid}\n`);

    const result = run(f, "generate");
    assert.equal(result.status, 0, result.stderr);
    assert.equal(existsSync(lock), false);
    // The run must not signal the process that has the old PID.
    assert.doesNotThrow(() => process.kill(unrelated.pid, 0));
  },
);

test(
  "a generate run takes over a takeover whose owner PID belongs to another process",
  { skip },
  (t) => {
    const f = fixture(t);
    const lock = lockPath(f);
    const unrelated = spawnUnrelatedProcess(t);
    // The first owner is gone. A run took the lock over and exited, and its
    // PID now belongs to an unrelated process.
    write(join(lock, "pid"), "999999999\n");
    symlinkSync(String(unrelated.pid), join(lock, "takeover.1.999999999"));
    write(join(lock, "start.2"), `${unusedStartToken}\n`);

    const result = run(f, "generate");
    assert.equal(result.status, 0, result.stderr);
    assert.equal(existsSync(lock), false);
    assert.doesNotThrow(() => process.kill(unrelated.pid, 0));
  },
);

test(
  "a generate run takes over a reused PID that it cannot signal",
  {
    skip: skip || (!cannotSignalInit() && "the test user can signal PID 1"),
  },
  (t) => {
    const f = fixture(t);
    const lock = lockPath(f);
    // The record names a start time that PID 1 does not have, so PID 1 is not
    // the owner, although the run cannot signal it.
    const token = unusedStartToken.startsWith("proc:")
      ? "proc:999999999999"
      : unusedStartToken;
    write(join(lock, "start.1"), `${token}\n`);
    write(join(lock, "pid"), "1\n");

    const result = run(f, "generate");
    assert.equal(result.status, 0, result.stderr);
    assert.equal(existsSync(lock), false);
  },
);

test(
  "a generate run refuses a lock whose owner start time cannot be compared",
  { skip },
  (t) => {
    const f = fixture(t);
    const lock = lockPath(f);
    // The record comes from another method than this platform uses, so the
    // run cannot tell the owner from another process and keeps the lock.
    write(join(lock, "start.1"), "other:1\n");
    write(join(lock, "pid"), `${process.pid}\n`);
    const before = bindings(f.repo);

    const refused = run(f, "generate");
    assert.equal(refused.status, 1, refused.stderr);
    assert.match(
      refused.stderr,
      /another scripts\/protos\.sh generate is running/,
    );
    assert.deepEqual(bindings(f.repo), before);
    assert.equal(readFileSync(join(lock, "pid"), "utf8"), `${process.pid}\n`);
  },
);

// A pause point in a fake tool, next to the fixture repository.
function gate(f, name) {
  const path = join(dirname(f.repo), name);
  return {
    path,
    reached: `${path}.reached`,
    release: () => writeFileSync(`${path}.release`, ""),
  };
}

// Starts `generate` without waiting for it.
function start(t, f, extraEnv) {
  const child = spawn(join(f.repo, "scripts", "protos.sh"), ["generate"], {
    cwd: f.repo,
    env: { ...f.env, ...extraEnv },
    stdio: ["ignore", "ignore", "pipe"],
  });
  t.after(() => child.kill("SIGKILL"));
  let stderr = "";
  child.stderr.setEncoding("utf8");
  child.stderr.on("data", (chunk) => (stderr += chunk));
  const exited = new Promise((resolve, reject) => {
    child.on("error", reject);
    child.on("close", (status) => resolve({ status, stderr }));
  });
  return { pid: child.pid, kill: (signal) => child.kill(signal), exited };
}

// Waits until a run reaches `point` or exits. Returns the exit result, or
// undefined when the run is paused at the point.
async function reachedOrExited(run, point) {
  let result;
  run.exited.then((value) => (result = value));
  const deadline = Date.now() + 20_000;
  while (result === undefined && !existsSync(point.reached)) {
    assert.ok(Date.now() < deadline, `no run reached ${point.reached}`);
    await sleep(10);
  }
  return result;
}

async function pausedAt(run, point) {
  const result = await reachedOrExited(run, point);
  assert.equal(result, undefined, result?.stderr);
}

// A PID that no process has: it exceeds the Linux and macOS PID limits.
function seedStaleLock(f) {
  write(join(lockPath(f), "pid"), "999999999\n");
}

// Checks that `run` refuses because `owner` holds the lock, before it reaches
// the formatter.
async function assertRefused(run, format, owner) {
  const result = await reachedOrExited(run, format);
  assert.equal(existsSync(format.reached), false, "the formatter ran");
  assert.equal(result.status, 1, result.stderr);
  assert.match(
    result.stderr,
    /another scripts\/protos\.sh generate is running/,
  );
  assert.ok(result.stderr.includes(`pid ${owner})`), result.stderr);
}

// Checks that the paused winner still holds the lock and publishes.
async function assertWinnerPublishes(t, f, winner, format) {
  const third = gate(f, "third-format");
  await assertRefused(
    start(t, f, { FAKE_GO_PAUSE_FORMAT: third.path }),
    third,
    winner.pid,
  );
  format.release();
  const result = await winner.exited;
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    bindings(f.repo).get(
      join("protos", "delino", "ownsand", "v1", "new.pb.go"),
    ),
    "new go\n",
  );
  assert.equal(existsSync(lockPath(f)), false);
  assert.deepEqual(readdirSync(f.scratch), []);
}

test(
  "a run that holds the lock records its identity and a contender is refused",
  { skip },
  async (t) => {
    const f = fixture(t);
    const format = gate(f, "owner-format");
    const owner = start(t, f, { FAKE_GO_PAUSE_FORMAT: format.path });
    await pausedAt(owner, format);
    // The owner records its start time next to its PID.
    assert.match(
      readFileSync(join(lockPath(f), "start.1"), "utf8"),
      /^(proc|ps):\S/,
    );
    assert.equal(
      readFileSync(join(lockPath(f), "pid"), "utf8"),
      `${owner.pid}\n`,
    );

    await assertWinnerPublishes(t, f, owner, format);
  },
);

test(
  "only one of two runs that read the same dead owner takes the lock",
  { skip },
  async (t) => {
    const f = fixture(t);
    seedStaleLock(f);
    const [first, second] = ["first", "second"].map((name) => {
      const read = gate(f, `${name}-read`);
      const format = gate(f, `${name}-format`);
      const generator = start(t, f, {
        FAKE_CAT_PAUSE_PID: read.path,
        FAKE_GO_PAUSE_FORMAT: format.path,
      });
      return { read, format, process: generator };
    });
    await pausedAt(first.process, first.read);
    await pausedAt(second.process, second.read);

    first.read.release();
    await pausedAt(first.process, first.format);
    second.read.release();
    await assertRefused(second.process, second.format, first.process.pid);

    await assertWinnerPublishes(t, f, first.process, first.format);
  },
);

test(
  "a run that read a dead owner leaves the lock of a later run",
  { skip },
  async (t) => {
    const f = fixture(t);
    seedStaleLock(f);
    const read = gate(f, "late-read");
    const lateFormat = gate(f, "late-format");
    const late = start(t, f, {
      FAKE_CAT_PAUSE_PID: read.path,
      FAKE_GO_PAUSE_FORMAT: lateFormat.path,
    });
    await pausedAt(late, read);
    // One run takes the stale lock over and releases it, and the next run
    // creates a new lock.
    const recovered = run(f, "generate");
    assert.equal(recovered.status, 0, recovered.stderr);
    const format = gate(f, "next-format");
    const next = start(t, f, { FAKE_GO_PAUSE_FORMAT: format.path });
    await pausedAt(next, format);

    read.release();
    await assertRefused(late, lateFormat, next.pid);

    await assertWinnerPublishes(t, f, next, format);
  },
);

test(
  "a generate run recovers from a run that died after its takeover",
  { skip },
  async (t) => {
    const f = fixture(t);
    seedStaleLock(f);
    const format = gate(f, "killed-format");
    const killed = start(t, f, { FAKE_GO_PAUSE_FORMAT: format.path });
    await pausedAt(killed, format);
    // SIGKILL runs no trap, so the lock keeps the takeover of a dead owner.
    killed.kill("SIGKILL");
    format.release();
    await killed.exited;
    assert.equal(existsSync(lockPath(f)), true);

    const result = run(f, "generate");
    assert.equal(result.status, 0, result.stderr);
    assert.equal(existsSync(lockPath(f)), false);
  },
);

test(
  "a generate run does not release a lock that records another owner",
  { skip },
  async (t) => {
    const f = fixture(t);
    const format = gate(f, "format");
    const owner = start(t, f, { FAKE_GO_PAUSE_FORMAT: format.path });
    await pausedAt(owner, format);
    // Another run replaced the lock, for example after a manual removal.
    const pid = join(lockPath(f), "pid");
    writeFileSync(pid, `${process.pid}\n`);
    format.release();

    const result = await owner.exited;
    assert.equal(result.status, 0, result.stderr);
    assert.equal(readFileSync(pid, "utf8"), `${process.pid}\n`);
  },
);

test(
  "a failing Go generator preserves the Go and TypeScript bindings",
  { skip },
  (t) => {
    const f = fixture(t);
    assertPreserved(
      f,
      () => run(f, "generate", { FAKE_GO_FAIL: "go" }),
      /Go generator failure/,
    );
  },
);

test(
  "a failing second TypeScript target preserves every binding",
  { skip },
  (t) => {
    const f = fixture(t);
    assertPreserved(
      f,
      () => run(f, "generate", { FAKE_GO_FAIL: "ts-accounts" }),
      /TypeScript generator failure for delino\/accounts/,
    );
  },
);

test(
  "a missing protoc-gen-es of the accounts package preserves every binding",
  { skip },
  (t) => {
    const f = fixture(t, { plugin: "ownsand" });
    assertPreserved(
      f,
      () => run(f, "generate"),
      /delino\/accounts\/node_modules\/\.bin\/protoc-gen-es is missing/,
    );
  },
);

test(
  "a successful run replaces the bindings and removes stale files",
  { skip },
  (t) => {
    const f = fixture(t);
    const result = run(f, "generate");
    assert.equal(result.status, 0, result.stderr);
    const expected = tsPackages.flatMap((pkg) => {
      const dir = packageDirectory(pkg);
      return [
        [join(dir, "buf.gen.yaml"), "version: v2\n"],
        [join(dir, "package.json"), "{}\n"],
        [join(dir, "v1", "a.proto"), "x\n"],
        [join(dir, "dist", "v1", "a_pb.ts"), `built ${pkg}\n`],
        [join(dir, "v1", "new_pb.ts"), `new ts delino/${pkg}\n`],
      ];
    });
    assert.deepEqual(
      [...bindings(f.repo)].sort(),
      [
        ...expected,
        [join("protos", "delino", "ownsand", "v1", "new.pb.go"), "new go\n"],
        [
          join(
            "protos",
            "delino",
            "ownsand",
            "v1",
            "v1connect",
            "new.connect.go",
          ),
          "new go connect\n",
        ],
      ].sort(),
    );
    assert.deepEqual(readdirSync(f.scratch), []);
    assert.equal(existsSync(lockPath(f)), false);
    // The stale bindings of the old set are gone from every target.
    for (const stale of [
      join("protos", "delino", "ownsand", "v1", "stale.pb.go"),
      join("protos", "delino", "ownsand", "v1", "a.pb.go"),
      ...tsPackages.flatMap((pkg) => [
        join(packageDirectory(pkg), "v1", "stale_pb.ts"),
        join(packageDirectory(pkg), "v1", "a_pb.ts"),
      ]),
    ]) {
      assert.equal(existsSync(join(f.repo, stale)), false, stale);
    }
  },
);

for (const { target, label, binding, extra } of [
  {
    target: "go",
    label: "Go bindings",
    binding: "protos/delino/ownsand/v1/new.pb.go",
    extra: "zz_extra.pb.go",
  },
  {
    target: "delino/accounts",
    label: "TypeScript bindings in protos/delino/accounts",
    binding: "protos/delino/accounts/v1/new_pb.ts",
    extra: "zz_extra_pb.ts",
  },
]) {
  for (const symlinked of [false, true]) {
    const parent = symlinked ? "symlinked parent" : "physical parent";
    for (const phase of ["existing", "staged"]) {
      test(
        `generate preserves every binding when listing ${phase} ${label} fails under a ${parent}`,
        { skip },
        (t) => {
          const f = fixture(t, { parent: listingParent(t, symlinked) });
          assertPreserved(
            f,
            () => run(f, "generate", { FAKE_FIND_FAIL: `${phase}:${target}` }),
            new RegExp(`cannot list ${phase} ${label}`),
          );
        },
      );
    }

    test(
      `check rejects matching partial lists of ${label} under a ${parent}`,
      { skip },
      (t) => {
        const f = fixture(t, { parent: listingParent(t, symlinked) });
        const generated = run(f, "generate");
        assert.equal(generated.status, 0, generated.stderr);
        write(join(f.repo, dirname(binding), extra), "extra binding\n");
        const checked = run(f, "check", { FAKE_FIND_FAIL: `both:${target}` });
        assert.equal(checked.status, 1, checked.stdout);
        assert.match(
          checked.stderr,
          new RegExp(`cannot list existing ${label}`),
        );
        assert.deepEqual(readdirSync(f.scratch), []);
      },
    );
  }

  test(
    `generate preserves every binding when the generator stages no ${label}`,
    { skip },
    (t) => {
      const f = fixture(t);
      assertPreserved(
        f,
        () => run(f, "generate", { FAKE_GO_EMPTY_TARGET: target }),
        new RegExp(`no staged ${label}`),
      );
    },
  );

  test(
    `check rejects an empty ${label} staged next to an empty committed set`,
    { skip },
    (t) => {
      const f = fixture(t);
      const generated = run(f, "generate");
      assert.equal(generated.status, 0, generated.stderr);
      // Remove every committed binding of the target so that the staged and
      // committed lists are both empty and only the empty-target guard can
      // fail the check.
      const owned =
        target === "go"
          ? (file) => /\.(pb|connect)\.go$/.test(file)
          : (file) =>
              file.startsWith(`protos/${target}/`) && file.endsWith("_pb.ts");
      const removed = [...bindings(f.repo).keys()].filter(owned);
      assert.ok(removed.includes(binding), removed.join("\n"));
      for (const file of removed) {
        rmSync(join(f.repo, file));
      }
      const before = bindings(f.repo);

      const checked = run(f, "check", { FAKE_GO_EMPTY_TARGET: target });
      assert.equal(checked.status, 1, checked.stdout);
      assert.match(checked.stderr, new RegExp(`no staged ${label}`));
      assert.doesNotMatch(checked.stdout, /up to date/);
      assert.deepEqual(bindings(f.repo), before);
      assert.deepEqual(readdirSync(f.scratch), []);

      // Control: with regenerated, non-empty bindings the check still passes.
      const regenerated = run(f, "generate");
      assert.equal(regenerated.status, 0, regenerated.stderr);
      const normal = run(f, "check");
      assert.equal(normal.status, 0, normal.stderr);
    },
  );

  test(`check accepts Git CRLF conversion for ${label}`, { skip }, (t) => {
    const f = fixture(t);
    const generated = run(f, "generate");
    assert.equal(generated.status, 0, generated.stderr);

    const git = (...args) =>
      execFileSync("git", args, { cwd: f.repo, env: f.env });
    const file = join(f.repo, binding);
    const lf = readFileSync(file, "utf8");
    const crlf = lf.replaceAll("\n", "\r\n");
    git("add", "--", binding);
    git("config", "core.autocrlf", "true");
    rmSync(file);
    git("checkout-index", "--", binding);
    assert.equal(readFileSync(file, "utf8"), crlf);

    const checked = run(f, "check");
    assert.equal(checked.status, 0, checked.stderr);

    for (const changed of ["changed content\r\n", lf.slice(0, -1), lf + "\r"]) {
      write(file, changed);
      const drift = run(f, "check");
      assert.equal(drift.status, 1, drift.stderr);
      assert.ok(
        drift.stderr.includes(
          `committed binding differs from the generated output: ${binding}`,
        ),
        drift.stderr,
      );
    }

    rmSync(file);
    const missing = run(f, "check");
    assert.equal(missing.status, 1, missing.stderr);
    assert.ok(
      missing.stderr.includes(`the set of committed ${label} differs`),
      missing.stderr,
    );
  });

  test(`check compares the paths and bytes of ${label}`, { skip }, (t) => {
    const f = fixture(t);
    const generated = run(f, "generate");
    assert.equal(generated.status, 0, generated.stderr);
    const identical = run(f, "check");
    assert.equal(identical.status, 0, identical.stderr);

    const extraPath = join(f.repo, dirname(binding), extra);
    write(extraPath, "extra binding\n");
    const pathsDiffer = run(f, "check");
    assert.equal(pathsDiffer.status, 1, pathsDiffer.stdout);
    assert.match(
      pathsDiffer.stderr,
      new RegExp(`the set of committed ${label} differs`),
    );
    rmSync(extraPath);

    write(join(f.repo, binding), "changed content\n");
    const bytesDiffer = run(f, "check");
    assert.equal(bytesDiffer.status, 1, bytesDiffer.stdout);
    assert.ok(
      bytesDiffer.stderr.includes(
        `committed binding differs from the generated output: ${binding}`,
      ),
      bytesDiffer.stderr,
    );
    assert.deepEqual(readdirSync(f.scratch), []);
  });
}
