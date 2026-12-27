// SPDX-License-Identifier: Apache-2.0
import { codex } from "@e2e-dev/acp";
import { resolve } from "node:path";
import { explore } from "e2e/runner";
import { openBrowser } from "./browser.ts";
import { config, root } from "./config.ts";
import { qa } from "./state.ts";

const goals: Record<string, string> = {
  console:
    "Switch between the personal and Acme organizations. Inspect the catalog, membership, product permissions and billing link. Check organization context after back navigation without changing roles.",
  accounts:
    "Open billing accounts and try creating a local billing account with invalid then valid input. Verify navigation to the new account and back. No checkout or top-up.",
  ownsand:
    "Explore the Acme sandbox and device lists. Test new sandbox input validation and cancellation without starting compute.",
  sandrun:
    "Inspect runner profiles and queue navigation. Try creating a local profile with invalid then corrected settings. Avoid GitHub setup and running jobs.",
  sandcrew:
    "Explore sessions, filters and new session validation in Acme. Check back navigation and cancellation without starting a job.",
  sandflow:
    "Create a local workflow draft, check validation and edits across navigation or reload. Do not execute it.",
  gateway:
    "Check Gateway Cloud navigation, configuration validation and empty lists in Acme. Do not enter any provider keys or send requests to models.",
};
if (process.env.CI) throw new Error("Console QA is local only.");
const [area, cwd, model, reasoningEffort] = process.argv.slice(3);
if (!Object.hasOwn(goals, area)) throw new Error("Unknown QA area");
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
    goals[area] +
    " Focus on two short checks. For history checks, use Back and reopen links through the UI. The agent has no browser Forward action. Report only observed reproducible UX problems. Finish once you have tested the goal.",
  maxSteps: 5,
  timeoutMs: 300000,
  onEvent(event) {
    if (event.type === "explore" && event.progress.phase === "step-started")
      console.log(area, event.progress.step.index, event.progress.step.title);
  },
  config: {
    ...config(endpoint, url, resolve(cwd, area)),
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
  area,
  result.status,
  result.explore.ended,
  result.explore.steps.length,
  "steps",
  result.explore.findings.length,
  "findings",
);
process.exitCode = result.exitCode;
