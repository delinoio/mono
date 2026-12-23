// SPDX-License-Identifier: Apache-2.0
//
// Cross-compiles the SandCrew guest bridge for every release target into
// dist/<target>/. The owning contract is
// docs/cmds-sandcrew-bridge-foundation.md#build-and-test. sandcrew-api embeds
// these binaries, so its build sets the version (its own package version) and
// the commit; a local build uses 0.0.0-dev and the checkout's HEAD. The
// package script is `build:binaries`, not `build`, so that the `turbo run
// build` of the CI workspace jobs does not cross-compile release binaries that
// no pull request check uses.
//
// A build holds an exclusive lock on the real directory that it writes (the
// sibling directory <out>.lock, with symbolic links resolved) from before it
// touches the output until it finishes. A second build of that directory, or of
// a directory that contains it or is inside it, fails with a diagnostic and
// leaves the output untouched, so the output never mixes binaries of two
// invocations. Builds of disjoint output directories do not block each other.
//
// Usage: node scripts/build.mjs [--out <dir>] [--version <v>] [--commit <sha>]
// SANDCREW_BRIDGE_VERSION and SANDCREW_BRIDGE_COMMIT are the defaults of
// --version and --commit.
import { execFileSync } from "node:child_process";
import {
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  readlinkSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const packageDir = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const versionPackage =
  "github.com/delinoio/mono/cmds/sandcrew-bridge/internal/version";

// The release targets; keep them equal to Targets in internal/pins/pins.go.
export const targets = [
  { goos: "linux", goarch: "amd64" },
  { goos: "linux", goarch: "arm64" },
  { goos: "darwin", goarch: "arm64" },
  { goos: "windows", goarch: "amd64" },
  { goos: "windows", goarch: "arm64" },
];

// Returns the go build invocations for the options.
export function buildPlan({ out, version, commit }) {
  const ldflags = `-s -w -X ${versionPackage}.Version=${version} -X ${versionPackage}.Commit=${commit}`;
  return targets.map(({ goos, goarch }) => {
    const binary =
      goos === "windows" ? "sandcrew-bridge.exe" : "sandcrew-bridge";
    const output = join(out, `${goos}-${goarch}`, binary);
    return {
      target: `${goos}-${goarch}`,
      output,
      args: [
        "build",
        "-buildvcs=false",
        "-trimpath",
        "-ldflags",
        ldflags,
        "-o",
        output,
        ".",
      ],
      env: { CGO_ENABLED: "0", GOOS: goos, GOARCH: goarch },
    };
  });
}

// Parses the command line. Unknown arguments fail.
export function parseArgs(argv, env) {
  const options = {
    out: join(packageDir, "dist"),
    customOut: false,
    version: env.SANDCREW_BRIDGE_VERSION || "0.0.0-dev",
    commit: env.SANDCREW_BRIDGE_COMMIT || "",
  };
  for (let i = 0; i < argv.length; i += 2) {
    const name = argv[i];
    const value = argv[i + 1];
    if (!["--out", "--version", "--commit"].includes(name)) {
      throw new Error(`build: unknown or incomplete argument ${name}`);
    }
    // A value that is absent or starts with "--" is the next option, so the
    // option before it has no value. An explicit empty --out or --version is
    // rejected too; an empty --commit stays valid and falls back to HEAD.
    if (
      value === undefined ||
      value.startsWith("--") ||
      (name !== "--commit" && value === "")
    ) {
      throw new Error(`build: missing value for ${name}`);
    }
    if (name === "--out") {
      options.out = resolve(value);
      options.customOut = true;
    } else {
      options[name.slice(2)] = value;
    }
  }
  for (const key of ["version", "commit"]) {
    // The values enter -ldflags; keep them to version and SHA characters.
    if (options[key] !== "" && !/^[0-9A-Za-z.+-]+$/.test(options[key])) {
      throw new Error(`build: invalid ${key} ${options[key]}`);
    }
  }
  return options;
}

function headCommit() {
  try {
    return execFileSync("git", ["rev-parse", "HEAD"], {
      cwd: packageDir,
      encoding: "utf8",
    }).trim();
  } catch {
    return "unknown";
  }
}

function requireMatchingNodeVersion() {
  const repositoryVersion = readFileSync(
    resolve(packageDir, "../../.nvmrc"),
    "utf8",
  ).trim();
  const pins = JSON.parse(
    readFileSync(join(packageDir, "internal/pins/pins.json"), "utf8"),
  );
  const embeddedVersion = pins.runtimes.node.version;
  if (embeddedVersion !== repositoryVersion) {
    throw new Error(
      `build: embedded Node.js version ${embeddedVersion} in pins.json does not match repository version ${repositoryVersion} in .nvmrc`,
    );
  }
}

function requireEmptyOutputDirectory(out) {
  let entries;
  try {
    entries = readdirSync(out);
  } catch (error) {
    if (error.code === "ENOENT") return;
    throw error;
  }
  if (entries.length > 0) {
    throw new Error(
      `build: output directory is not empty: ${out}. Use a new or empty directory with --out.`,
    );
  }
}

function lockOwner(lock) {
  try {
    const { pid } = JSON.parse(readFileSync(join(lock, "owner.json"), "utf8"));
    if (!Number.isInteger(pid)) return "";
    try {
      process.kill(pid, 0);
      return ` The owning build has pid ${pid} and is still running.`;
    } catch (error) {
      // EPERM means that the process exists but belongs to another user.
      if (error.code === "EPERM") {
        return ` The owning build has pid ${pid} and is still running.`;
      }
      return ` The owning build has pid ${pid}, which is no longer running.`;
    }
  } catch {
    // The owner file is written just after the lock directory is created.
    return "";
  }
}

// Returns the directory that writes to path reach: every symbolic link is
// resolved, also one whose target does not exist yet, and missing components are
// kept.
function realPath(path) {
  try {
    return realpathSync(path);
  } catch (error) {
    if (error.code !== "ENOENT") throw error;
  }
  const parent = dirname(path);
  if (parent === path) return path;
  const candidate = join(realPath(parent), basename(path));
  let target;
  try {
    target = readlinkSync(candidate);
  } catch (error) {
    // ENOENT: the component is missing. EINVAL: it is not a link.
    if (error.code === "ENOENT" || error.code === "EINVAL") return candidate;
    throw error;
  }
  return realPath(resolve(dirname(candidate), target));
}

// Returns the directory whose tree a build changes. A build that clears its
// output replaces a link in the last component instead of following it.
function outputRoot(out, { clearsOutput = false } = {}) {
  return clearsOutput
    ? join(realPath(dirname(out)), basename(out))
    : realPath(out);
}

// A build lock is a directory that is empty until its owner file is written, and
// holds only that file afterwards. Other `.lock` entries are not build locks.
function isBuildLock(path) {
  try {
    return readdirSync(path).every((name) => name === "owner.json");
  } catch (error) {
    if (error.code === "ENOENT" || error.code === "ENOTDIR") return false;
    throw error;
  }
}

// Returns the lock of a build whose output directory contains root.
function findLockAbove(root) {
  for (let dir = dirname(root); dir !== dirname(dir); dir = dirname(dir)) {
    if (isBuildLock(`${dir}.lock`)) return `${dir}.lock`;
  }
  return undefined;
}

// Returns the lock of a build whose output directory is inside dir. It does not
// follow links, because clearing dir does not follow them either.
function findLockBelow(dir) {
  let entries;
  try {
    if (!lstatSync(dir).isDirectory()) return undefined;
    entries = readdirSync(dir, { withFileTypes: true });
  } catch (error) {
    if (error.code === "ENOENT") return undefined;
    throw error;
  }
  for (const entry of entries) {
    if (!entry.isDirectory()) continue;
    const child = join(dir, entry.name);
    if (entry.name.endsWith(".lock") && isBuildLock(child)) return child;
    const found = findLockBelow(child);
    if (found) return found;
  }
  return undefined;
}

function lockedError(subject, lock) {
  return new Error(
    `build: ${subject} (lock ${lock}).${lockOwner(lock)} Wait for it to finish, or build into another directory with --out. If no build is running, delete ${lock} and retry.`,
  );
}

// Takes the exclusive build lock of an output directory and returns a function
// that releases it. mkdir without recursion is an atomic exclusive create on
// Linux, macOS and Windows, so exactly one of several overlapping builds of one
// directory wins. For nested directories, every build creates its own lock first
// and then looks for the locks of the others, so at least one of two overlapping
// builds sees the other; both can fail when they start at the same moment.
// clearsOutput is for a build that removes the whole output tree, which must
// also not run while another build writes inside it.
// A lock left behind by a killed build is not removed automatically, because
// deciding that an owner is dead cannot be made race free without an OS file
// lock; the diagnostic names the directory to delete.
export function acquireBuildLock(out, { clearsOutput = false } = {}) {
  const root = outputRoot(out, { clearsOutput });
  const lock = `${root}.lock`;
  const overlap = `another build is in progress in a directory that overlaps ${root}`;
  const refuseLockAbove = () => {
    const above = findLockAbove(root);
    if (above) throw lockedError(overlap, above);
  };
  // Check before the first write too: the lock and its parent directories would
  // otherwise appear inside the output of the outer build.
  refuseLockAbove();
  mkdirSync(dirname(lock), { recursive: true });
  try {
    mkdirSync(lock);
  } catch (error) {
    if (error.code === "EEXIST") {
      throw lockedError(`another build of ${root} is in progress`, lock);
    }
    throw error;
  }
  const release = () => rmSync(lock, { recursive: true, force: true });
  try {
    writeFileSync(
      join(lock, "owner.json"),
      JSON.stringify({ pid: process.pid }),
    );
    refuseLockAbove();
    const below = clearsOutput ? findLockBelow(root) : undefined;
    if (below) throw lockedError(overlap, below);
  } catch (error) {
    release();
    throw error;
  }
  return release;
}

function main() {
  const options = parseArgs(process.argv.slice(2), process.env);
  requireMatchingNodeVersion();
  if (options.commit === "") options.commit = headCommit();
  const clearsOutput = !options.customOut;
  // Write through the locked path, so that a link on the way to the output can
  // be removed by another build without redirecting this one.
  const out = outputRoot(options.out, { clearsOutput });
  const release = acquireBuildLock(out, { clearsOutput });
  try {
    if (options.customOut) {
      requireEmptyOutputDirectory(options.out);
      mkdirSync(out, { recursive: true });
    } else {
      rmSync(out, { recursive: true, force: true });
    }
    for (const step of buildPlan({ ...options, out })) {
      // A concurrent custom build must not reuse a target directory.
      mkdirSync(dirname(step.output), { recursive: !options.customOut });
      console.log(
        JSON.stringify({
          event: "sandcrew_bridge_build",
          target: step.target,
          version: options.version,
          commit: options.commit,
        }),
      );
      execFileSync("go", step.args, {
        cwd: packageDir,
        env: { ...process.env, ...step.env },
        stdio: "inherit",
      });
    }
  } finally {
    release();
  }
}

// import.meta.main is true for a direct and a symlinked invocation and false on
// import. Comparing resolve(process.argv[1]) with import.meta.url fails for a
// symlink because argv[1] keeps the link path while import.meta.url is the
// resolved real path, so a symlinked run would exit 0 without building.
if (import.meta.main) {
  main();
}
