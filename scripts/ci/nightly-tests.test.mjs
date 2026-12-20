// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./repeat-tests.sh", import.meta.url));

for (const failures of [[], [4], [1, 2, 3, 4, 5, 6, 7, 8, 9, 10]]) {
  test(`nightly suite with ${failures.length} failing rounds`, (t) => {
    const cwd = mkdtempSync(join(tmpdir(), "nightly-"));
    t.after(() => rmSync(cwd, { recursive: true, force: true }));
    const summary = join(cwd, "summary");
    const command = `
      printf '%s\\n' "$1" >> calls
      round=$(wc -l < calls)
      case " ${failures.join(" ")} " in
        *" $((round)) "*) exit 23 ;;
      esac
      exit 0
    `;
    const result = spawnSync(
      "bash",
      [script, "bash", "-c", command, "test", "two words"],
      {
        cwd,
        encoding: "utf8",
        env: {
          ...process.env,
          GITHUB_SHA: "abc123",
          GITHUB_STEP_SUMMARY: summary,
        },
      },
    );
    assert.equal(result.status, failures.length ? 1 : 0, result.stderr);
    assert.equal(
      readFileSync(join(cwd, "calls"), "utf8"),
      "two words\n".repeat(10),
    );
    const report = readFileSync(summary, "utf8");
    assert.match(report, /Revision `abc123`/);
    for (let round = 1; round <= 10; round++) {
      assert.ok(
        result.stdout.includes(`::group::Round ${round} of 10 at abc123`),
      );
      assert.ok(
        report.includes(`| ${round} | ${failures.includes(round) ? 23 : 0} |`),
      );
    }
    assert.ok(result.stdout.includes(`${failures.length} of 10 rounds failed`));
  });
}

test("nightly runner requires a command", () => {
  const result = spawnSync("bash", [script], { encoding: "utf8" });
  assert.equal(result.status, 2);
  assert.match(result.stderr, /usage:/);
});
