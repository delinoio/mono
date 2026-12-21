// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { repeat, Runner, testCommands } from "./flaky-test.mjs";

test("repeat launches 20 independent commands and propagates the first failure", (t) => {
  t.mock.method(console, "log", () => {});
  const commands = [
    { cwd: "apps/example", args: ["node", "--test", "./a.test.js"] },
  ];
  const calls = [];
  repeat(commands, (...args) => calls.push(args));
  assert.equal(calls.length, 20);
  assert.deepEqual(calls[19], [
    "node",
    ["--test", "./a.test.js"],
    { cwd: "apps/example", stdio: "inherit" },
  ]);
  let attempts = 0;
  assert.throws(
    () =>
      repeat(commands, () => {
        if (++attempts === 4) throw new Error("failed test");
      }),
    /failed test/,
  );
  assert.equal(attempts, 4);
});

test("each selected command runs in all 20 rounds across ten batches", (t) => {
  const commands = [
    { cwd: ".", args: ["node", "--test", "./a.test.js"] },
    { cwd: "apps/example", args: ["pnpm", "exec", "e2e", "run"] },
  ];
  const rounds = new Map(commands.map(({ cwd }) => [cwd, []]));
  t.mock.method(console, "log", (line) => {
    const { cwd, round } = JSON.parse(line);
    rounds.get(cwd).push(round);
  });
  for (let batch = 1; batch <= 10; batch++) {
    const execute = t.mock.fn();
    repeat(commands, execute, `${batch}/10`);
    assert.equal(execute.mock.callCount(), 2 * commands.length);
  }
  for (const actual of rounds.values()) {
    assert.deepEqual(
      actual,
      Array.from({ length: 20 }, (_, i) => i + 1),
    );
  }
});

test("invalid batches cannot silently skip changed tests", () => {
  for (const batch of ["", "2", "0/4", "1/0", "5/4", "1/21", "1/4/5"]) {
    assert.throws(() => repeat([], undefined, batch), /Invalid test batch/);
  }
});

test("repeat uses package-local test runners without Turbo result caches or retries", () => {
  const packages = [{ dir: "apps/a" }, { dir: "packages/b" }];
  const tests = new Map([
    [
      Runner.Node,
      ["scripts/ci/test case.test.mjs", "packages/b/cli/one.test.mjs"],
    ],
    [Runner.Rstest, ["apps/a/src/a.test.ts", "apps/a/src/b.test.tsx"]],
    [Runner.Browser, ["apps/a/e2e/page.e2e.ts"]],
    [Runner.Rust, ["src/a.rs", "src/b.rs"]],
  ]);
  assert.deepEqual(testCommands(tests, packages, false), [
    {
      cwd: ".",
      args: [process.execPath, "--test", "./scripts/ci/test case.test.mjs"],
    },
    {
      cwd: "packages/b",
      args: [process.execPath, "--test", "./cli/one.test.mjs"],
    },
    {
      cwd: "apps/a",
      args: [
        "pnpm",
        "exec",
        "rstest",
        "run",
        "--retry",
        "0",
        "./src/a.test.ts",
        "./src/b.test.tsx",
      ],
    },
    {
      cwd: "apps/a",
      args: [
        "pnpm",
        "exec",
        "e2e",
        "run",
        "--retries",
        "0",
        "--no-cache",
        "--exclude-tag",
        "agent",
        "--pass-with-no-tests",
        "./e2e/page.e2e.ts",
      ],
    },
    { cwd: ".", args: ["cargo", "test", "--workspace", "--locked"] },
  ]);
  assert.ok(
    !testCommands(tests, packages, true)[3].args.includes("--exclude-tag"),
  );
});
