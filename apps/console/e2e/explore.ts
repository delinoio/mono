// SPDX-License-Identifier: Apache-2.0
import { codex } from "@e2e-dev/acp";
import { resolve } from "node:path";
import { explore } from "e2e/runner";
import { openBrowser } from "./browser.ts";
import { config, root } from "./config.ts";
import scenarios from "./scenarios.json" with { type: "json" };
import { qa } from "./state.ts";

const goals: Record<string, Record<string, string>> = scenarios;
if (process.env.CI) throw new Error("Console QA is local only.");
const [area, scenario, cwd, model, reasoningEffort] = process.argv.slice(3);
if (!Object.hasOwn(goals, scenario) || !Object.hasOwn(goals[scenario], area))
  throw new Error("Unknown QA scenario");
const label = `${area}/${scenario}`;
if (!model || !reasoningEffort)
  throw new Error("Missing Bug Bash model or reasoning effort");
await using resources = new AsyncDisposableStack();
const endpoint = await openBrowser(resources);
const url =
  area === "accounts"
    ? qa.accounts + "/billing"
    : qa.console + "/acme/" + (area === "console" ? "" : area);
const result = await explore({
  cwd: root,
  session: "alice",
  goal:
    goals[scenario][area] +
    " Focus on two short checks. For history checks, use Back and reopen links through the UI. The agent has no browser Forward action. Report only observed reproducible UX problems. Finish once you have tested the goal.",
  maxSteps: 5,
  timeoutMs: 300000,
  onEvent(event) {
    if (event.type !== "explore") return;
    if (event.progress.phase === "step-started")
      console.log(label, event.progress.step.index, event.progress.step.title);
    if (event.progress.phase === "finding") process.send?.(event.progress);
  },
  config: {
    ...config(endpoint, url, resolve(cwd, area, scenario)),
    agents: {
      default: {
        executor: codex({
          model,
          reasoningEffort,
          system:
            "Write findings and summaries in English. Use only this local QA console and its linked local Accounts application. The user is signed in. Do not sign out, follow external links, enter credentials, send mail, make purchases or start workers. External services and compute are intentionally offline.",
          env: {
            CODEX_API_KEY: "",
            OPENAI_API_KEY: "",
            DEFAULT_AUTH_REQUEST: "",
          },
        }),
      },
    },
  },
});
console.log(
  label,
  result.status,
  result.explore.ended,
  result.explore.steps.length,
  "steps",
  result.explore.findings.length,
  "findings",
);
process.exitCode = result.exitCode;
