// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import { posix } from "node:path";
import { isWorkspaceCli } from "./workspace-node.mjs";
import { readWorkspacePackages } from "./workspace-packages.mjs";

export const repetitions = 20;
export const Runner = Object.freeze({
  Go: "go",
  Node: "node",
  Rstest: "rstest",
  Browser: "e2e",
  Rust: "rust",
});

const sdkRelay = "packages/ownsand-sdk/src/e2e.test.ts";

function runnerFor(path, source) {
  // The SDK test skips without the stack started by the Go relay harness.
  if (path === sdkRelay) return Runner.Go;
  if (path.endsWith("_test.go") && !/(^|\/)testdata\//.test(path))
    return Runner.Go;
  if (/^(?:apps\/|packages\/console-)[^/]+\/e2e\/.+\.e2e\.ts$/.test(path))
    return Runner.Browser;
  if (/\.(?:test|spec)\.[cm]?tsx?$/.test(path)) return Runner.Rstest;
  if (/\.(?:test|spec)\.[cm]?js$/.test(path)) return Runner.Node;
  if (
    path.endsWith(".rs") &&
    (/(^|\/)tests\//.test(path) || /#\s*\[\s*(?:\w+::)*test\b/.test(source()))
  )
    return Runner.Rust;
}

// Use the same comparison as the planner. A rename is a deletion and an
// addition. Read modes from the head tree to avoid following symlink targets.
export function changedTests(cwd, base, head) {
  const git = (...args) =>
    execFileSync("git", args, {
      cwd,
      encoding: "utf8",
      maxBuffer: 32 * 1024 * 1024,
    });
  const entries = git(
    "diff",
    "--raw",
    "-z",
    "--no-renames",
    "--diff-filter=AMT",
    base,
    head,
    "--",
  ).split("\0");
  const tests = new Map();
  for (let i = 0; i + 1 < entries.length; i += 2) {
    const mode = entries[i].split(" ")[1];
    if (!mode.startsWith("100")) continue;
    const path = entries[i + 1];
    const runner = runnerFor(path, () => git("show", head + ":" + path));
    if (!runner) continue;
    if (!tests.has(runner)) tests.set(runner, []);
    tests.get(runner).push(path);
  }
  return tests;
}

function goCommands(paths) {
  const files = paths.filter((path) => path !== sdkRelay);
  const packages = JSON.parse(
    execFileSync("go", ["run", "./scripts/ci/flakygo", ...files], {
      encoding: "utf8",
    }),
  );
  if (paths.includes(sdkRelay)) {
    (packages["servers/ownsand-api/e2e"] ??= []).push("TestTypeScriptSDKRelay");
  }
  return Object.entries(packages).map(([dir, names]) => ({
    cwd: ".",
    args: [
      "go",
      "test",
      "-count=1",
      "-shuffle=on",
      "-run",
      "^(" + names.join("|") + ")$",
      "./" + dir,
    ],
  }));
}

export function testCommands(tests, packages, hasModelKey) {
  const commands = [];
  for (const [runner, paths] of tests) {
    if (runner === Runner.Go) {
      commands.push(...goCommands(paths));
      continue;
    }
    if (runner === Runner.Rust) {
      // Rust unit tests live alongside production code. Cargo has no
      // source-file filter, so cover the whole workspace once per round.
      commands.push({
        cwd: ".",
        args: ["cargo", "test", "--workspace", "--locked"],
      });
      continue;
    }
    const groups = new Map();
    for (const path of paths) {
      const cwd =
        packages.find(({ dir }) => path.startsWith(dir + "/"))?.dir ?? ".";
      if (!groups.has(cwd)) groups.set(cwd, []);
      groups.get(cwd).push("./" + posix.relative(cwd, path));
    }
    for (const [cwd, files] of groups) {
      if (runner === Runner.Node) {
        commands.push({ cwd, args: [process.execPath, "--test", ...files] });
      } else if (runner === Runner.Rstest) {
        commands.push({
          cwd,
          args: ["pnpm", "exec", "rstest", "run", "--retry", "0", ...files],
        });
      } else {
        commands.push({
          cwd,
          args: [
            "pnpm",
            "exec",
            "e2e",
            "run",
            "--retries",
            "0",
            "--no-cache",
            ...(hasModelKey
              ? []
              : ["--exclude-tag", "agent", "--pass-with-no-tests"]),
            ...files,
          ],
        });
      }
    }
  }
  return commands;
}

export function repeat(commands, execute = execFileSync, batch = "1/1") {
  const match = /^(\d+)\/(\d+)$/.exec(batch);
  const index = Number(match?.[1]);
  const count = Number(match?.[2]);
  if (!(index >= 1 && index <= count && count <= repetitions)) {
    throw new Error(`Invalid test batch: ${batch}`);
  }
  const first = Math.floor(((index - 1) * repetitions) / count) + 1;
  const last = Math.floor((index * repetitions) / count);
  for (const { cwd, args } of commands) {
    for (let round = first; round <= last; round++) {
      console.log(
        JSON.stringify({ event: "flaky_test", cwd, args, round, repetitions }),
      );
      execute(args[0], args.slice(1), { cwd, stdio: "inherit" });
    }
  }
}

if (isWorkspaceCli(import.meta)) {
  const { CI_BASE, CI_HEAD, AI_GATEWAY_API_KEY } = process.env;
  const tests = changedTests(process.cwd(), CI_BASE, CI_HEAD);
  if (!tests.size)
    throw new Error("Expected changed tests in the planned comparison");
  const browser = process.argv.includes("--browser");
  for (const runner of tests.keys()) {
    if ((runner === Runner.Browser) !== browser) tests.delete(runner);
  }
  repeat(
    testCommands(
      tests,
      readWorkspacePackages(process.cwd()),
      Boolean(AI_GATEWAY_API_KEY),
    ),
    execFileSync,
    process.env.FLAKY_BATCH,
  );
}
