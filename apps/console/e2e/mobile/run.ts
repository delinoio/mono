// SPDX-License-Identifier: Apache-2.0
import { mobile } from "@e2e-dev/mobile";
import type { E2EConfig } from "e2e";
import { run } from "e2e/runner";
import { relative, resolve } from "node:path";
import { runGoal } from "../goal.ts";

const [app, platform, device, output, mode, model, reasoningEffort] =
  process.argv.slice(2);
if (
  process.env.CI ||
  (app !== "lino" && app !== "delidev") ||
  (platform !== "ios" && platform !== "android") ||
  !device
)
  throw new Error("Invalid local mobile target");
if (mode !== "smoke" && (!model || !reasoningEffort))
  throw new Error("Missing Bug Bash model or reasoning effort");
const root = resolve(import.meta.dirname, "../../../..");
const area = `${app}-${platform}`;
const config: E2EConfig = {
  projectId: `@apps/${app}`,
  tests: "apps/console/e2e/mobile/smoke.ts",
  output: relative(root, resolve(output, area)),
  reporters: ["list", "markdown"],
  cache: "off",
  trace: "off",
  workers: 1,
  targets: [
    {
      name: area,
      engine: mobile({ platform, device }),
      app: { bundleId: `io.delino.${app}.qa` },
    },
  ],
};
process.env.QA_MOBILE_APP = app;
const smoke = await run({
  cwd: root,
  config: { ...config, output: relative(root, resolve(output, "smoke")) },
});
if (smoke.exitCode !== 0 || mode === "smoke") {
  console.log(
    area,
    "smoke",
    smoke.exitCode === 0 ? "passed" : "failed",
    resolve(output, "smoke/summary.md"),
  );
  for (const error of smoke.report.run.errors) console.error(error.message);
  for (const result of smoke.report.run.results)
    for (const attempt of result.attempts)
      if (attempt.error) console.error(attempt.error.message);
  process.exitCode = smoke.exitCode;
} else {
  await runGoal({
    root,
    area,
    model,
    reasoningEffort,
    config,
    timeoutMs: 600000,
    system: `Stay inside the signed-in ${app} QA app on ${platform}. Use synthetic input only. Do not sign out, open other apps, select attachments, follow links outside the app, change system settings or enter credentials. The backend is simulated. Do not report missing services or unsupported mutations as bugs.`,
    goal:
      (app === "lino"
        ? "Type a short draft without pressing Enter in Chat. Check that it stays visible and unsent. Search Memories for Launch, inspect Launch plan and return to the list. Do not submit edits."
        : "Open Acme Robotics and inspect Review tests. Try the new session draft and return without starting a session. Check Inbox and Runs navigation without changing anything.") +
      " Check touch navigation and clipping. If the software keyboard appears, check for overlap and dismiss it. Otherwise note keyboard behavior as unverified in the summary and continue without changing device settings. Report only reproducible observed UX problems and finish once tested.",
  });
}
