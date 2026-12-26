// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import {
  lstatSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmdirSync,
  statSync,
} from "node:fs";
import { createRequire } from "node:module";
import { basename, dirname, isAbsolute, join, sep } from "node:path";
import { fileURLToPath } from "node:url";

const require = createRequire(import.meta.url);
const gitExecutable = process.platform === "win32" ? "git.exe" : "git";

function git(args, missingStatus) {
  const result = spawnSync(gitExecutable, args, { encoding: "utf8" });
  if (result.error) {
    throw result.error;
  }
  if (result.status === missingStatus) {
    return null;
  }
  if (result.status !== 0) {
    throw new Error(result.stderr.trim() || `git ${args.join(" ")} failed`);
  }
  return result.stdout;
}

function realPath(path) {
  try {
    return realpathSync.native(path);
  } catch (error) {
    if (error.code !== "ENOENT" && error.code !== "ENOTDIR") {
      throw error;
    }
    return null;
  }
}

function comparableHooksPath(path) {
  // Resolve symlinks before interpreting ".." in an existing path. For a
  // missing hooks directory, resolve its parent and keep the final component.
  const existingPath = realPath(path);
  if (existingPath !== null) {
    return { path: existingPath, exists: true };
  }
  while (basename(path) === ".") {
    path = dirname(path);
  }
  const parent = realPath(dirname(path));
  return parent === null
    ? null
    : { path: join(parent, basename(path)), exists: false };
}

function isSharedHooksPath(configured, shared) {
  if (configured === null || shared === null) {
    return false;
  }
  if (configured.path === shared.path) {
    return true;
  }

  const parent = dirname(shared.path);
  if (
    configured.exists ||
    shared.exists ||
    dirname(configured.path) !== parent ||
    !/^[Hh][Oo][Oo][Kk][Ss]$/.test(basename(configured.path))
  ) {
    return false;
  }

  // Neither leaf exists for realpath to resolve. Probe the common parent
  // because case sensitivity can differ between directories on the same host.
  const probe = mkdtempSync(join(parent, "lefthook-case-"));
  try {
    const entry = lstatSync(probe, { bigint: true });
    const alias = lstatSync(join(parent, basename(probe).toUpperCase()), {
      bigint: true,
      throwIfNoEntry: false,
    });
    return alias?.dev === entry.dev && alias.ino === entry.ino;
  } finally {
    rmdirSync(probe);
  }
}

// Lefthook generates every hook from one template. Match whole lines of that
// template, so a custom hook that only mentions "LEFTHOOK" in a comment or
// string is not mistaken for a generated hook. The template ends with the call
// line, so that line must be unchanged and only blank space can follow it. The
// lines do not depend on the Lefthook version or its install path.
const generatedHookLines = [
  /^if \[ "\$LEFTHOOK" = "0" \]; then$/m,
  /^call_lefthook\(\)$/m,
  /\ncall_lefthook run "pre-commit" "\$@"\s*$/,
];

function isLefthookGeneratedHook(content) {
  const text = content.replace(/\r\n/g, "\n");
  return generatedHookLines.every((line) => line.test(text));
}

function protectHookBackup(hooksPath) {
  const hook = join(hooksPath, "pre-commit");
  const backup = `${hook}.old`;
  if (
    lstatSync(backup, { throwIfNoEntry: false }) &&
    statSync(hook, { throwIfNoEntry: false })?.isFile() &&
    !isLefthookGeneratedHook(readFileSync(hook, "utf8"))
  ) {
    throw new Error(
      `Refusing to install Lefthook: ${hook} is not managed by Lefthook and ${backup} already exists.\n` +
        "Move or merge one of the two files, then run pnpm run prepare again.",
    );
  }
}

function workTreeRoot() {
  try {
    if (git(["rev-parse", "--is-inside-work-tree"], 128)?.trim() === "true") {
      return git(["rev-parse", "--show-toplevel"]).replace(/\r?\n$/, "");
    }
    return null;
  } catch (error) {
    if (error.code !== "ENOENT") {
      throw error;
    }
    return null;
  }
}

function install() {
  const projectRoot = realpathSync.native(
    fileURLToPath(new URL("..", import.meta.url)),
  );
  const repoRoot = workTreeRoot();

  // An archive below another worktree does not own that worktree's Git hooks.
  if (repoRoot === null || realpathSync.native(repoRoot) !== projectRoot) {
    console.log("Git metadata is unavailable; skipping Lefthook installation.");
    return 0;
  }

  const args = ["install"];
  const configuredPath = git(
    ["config", "--null", "--path", "--get", "core.hooksPath"],
    1,
  )?.slice(0, -1);
  if (configuredPath) {
    const commonDir = git([
      "rev-parse",
      "--path-format=absolute",
      "--git-common-dir",
    ]).replace(/\r?\n$/, "");
    const absolutePath = isAbsolute(configuredPath)
      ? configuredPath
      : `${repoRoot}${sep}${configuredPath}`;
    const hooksPath = comparableHooksPath(absolutePath);

    if (
      isSharedHooksPath(
        hooksPath,
        comparableHooksPath(join(commonDir, "hooks")),
      )
    ) {
      // Lefthook rejects a configured hooks path even when it points to Git's
      // shared hooks directory. Force only for that directory and check the
      // pre-commit backup because force bypasses Lefthook's overwrite guard.
      // Remove this branch when Lefthook handles the shared path safely.
      protectHookBackup(hooksPath.path);
      args.push("--force");
    }
  }

  const { getExePath } = require("lefthook/get-exe.js");
  const result = spawnSync(getExePath(), args, { stdio: "inherit" });
  if (result.error) {
    throw result.error;
  }
  if (result.signal) {
    throw new Error(`Lefthook stopped with signal ${result.signal}`);
  }
  return result.status;
}

try {
  process.exitCode = install();
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
