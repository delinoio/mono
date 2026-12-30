// SPDX-License-Identifier: Apache-2.0
import { resolve } from "node:path";
import { runGoal } from "./goal.ts";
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
  area === "accounts" ? qa.accounts + "/billing" : qa.console + "/orgs/acme/";
const entry =
  area === "console" || area === "accounts"
    ? ""
    : `First click the ${area === "gateway" ? "Gateway Cloud" : area} product link in the Acme catalog. `;
await runGoal({
  root,
  area: label,
  model,
  reasoningEffort,
  session: "alice",
  goal:
    entry +
    goals[scenario][area] +
    " Focus on two short checks. Use Back only after navigating through a link from a known page. Reopen links through the UI; there is no Forward action. Verify visible errors with a screenshot: a status announcement alone does not prove an error is still displayed. Report only observed reproducible UX problems. Finish once you have tested the goal.",
  config: config(endpoint, url, resolve(cwd, area, scenario)),
  system:
    "Use only this local QA console and its linked local Accounts application. The user is signed in. Do not sign out, follow external links, enter credentials, send mail, make purchases or start workers. External services and compute are intentionally offline.",
});
