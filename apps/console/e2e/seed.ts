// SPDX-License-Identifier: Apache-2.0
import { resolve } from "node:path";
import { run } from "e2e/runner";
import { openBrowser } from "./browser.ts";
import { config, root } from "./config.ts";
import { dir, qa } from "./state.ts";

await using resources = new AsyncDisposableStack();
const endpoint = await openBrowser(resources);
const result = await run({
  cwd: root,
  config: config(endpoint, qa.console, resolve(dir, "seed")),
});
for (const error of result.report.run.errors) console.error(error.message);
for (const test of result.report.run.results) {
  console.log(test.status, test.titlePath.join(" › "));
  for (const attempt of test.attempts) {
    if (attempt.error) console.error(attempt.error.message);
  }
}
for (const group of result.report.run.serialGroups) {
  for (const attempt of group.attempts) {
    if (attempt.error) console.error(attempt.error.message);
    for (const member of attempt.members) {
      if (member.error) console.error(member.error.message);
    }
  }
}
process.exitCode = result.exitCode;
