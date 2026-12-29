// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { isWorkspaceCli } from "../../../../scripts/ci/workspace-node.mjs";

// One live snapshot per standalone PR or verified stack, in base-to-tip order.
// The caller owns target selection, live reads and all writes.
function assess(pr, allowAutoMerge) {
  if (["closed", "merged"].includes(pr.state)) return ["skip", pr.state];
  if (pr.state !== "open") return ["error", "state"];
  if (pr.isDraft === true) return ["hold", "draft"];
  const statuses = ["passed", "pending", "failed"];
  const fields = {
    head: typeof pr.head === "string" && /^[a-f0-9]{40}$/.test(pr.head),
    headBranch: typeof pr.headBranch === "string" && pr.headBranch.length > 0,
    baseBranch: typeof pr.baseBranch === "string" && pr.baseBranch.length > 0,
    isDraft: pr.isDraft === false,
    autoMergeEnabled: typeof pr.autoMergeEnabled === "boolean",
    mergePending: typeof pr.mergePending === "boolean",
    ci: statuses.includes(pr.ci),
    codex: statuses.includes(pr.codex) || pr.codex === "quota",
    codspeed: statuses.includes(pr.codspeed) || pr.codspeed === "review",
    highRisk: typeof pr.highRisk === "boolean",
    independent:
      statuses.includes(pr.independent) ||
      (pr.highRisk === false && pr.independent === "not-required"),
    unresolved: Array.isArray(pr.unresolved),
    mergeability: ["clean", "pending", "conflict"].includes(pr.mergeability),
  };
  const missing = Object.keys(fields).filter((key) => !fields[key]);
  if (
    pr.codex === "quota" &&
    fields.head &&
    fields.headBranch &&
    fields.baseBranch &&
    fields.isDraft &&
    fields.autoMergeEnabled &&
    fields.mergePending &&
    fields.highRisk
  )
    return ["wait", "quota", ...missing];
  if (missing.length) return ["error", ...missing];
  const checks = ["ci", "codex", "codspeed", "independent", "mergeability"];
  const failures = checks.filter((key) =>
    ["failed", "conflict"].includes(pr[key]),
  );
  if (pr.unresolved.length) failures.push("unresolved");
  if (failures.length) return ["repair", ...failures];

  const pending = checks.filter((key) => pr[key] === "pending");
  if (pr.codspeed === "review")
    return pending.length
      ? ["wait", ...pending]
      : ["review_codspeed", "codspeed"];
  if (!pending.length) return ["merge"];
  if (
    allowAutoMerge &&
    !pr.autoMergeEnabled &&
    pr.autoMergeAllowed === true &&
    pending.every((key) => key === "ci" || key === "mergeability")
  )
    return ["auto_merge", ...pending];
  return ["wait", ...pending];
}

export function planMerge({ stack, layers, authorizedBase = "main" }) {
  if (
    typeof stack !== "boolean" ||
    !Array.isArray(layers) ||
    !layers.length ||
    (!stack && layers.length !== 1)
  )
    throw new Error("Expected one standalone PR or a stack");
  const pendingMerge = layers.some((pr) => pr.mergePending === true);
  const urls = new Set();
  let repository;
  const allowAutoMerge = !stack && authorizedBase === "main";
  let base = authorizedBase;
  let blocked = false;
  let repairing = false;
  const plan = layers.map((pr) => {
    const { url, head } = pr;
    const repo = /^https:\/\/github\.com\/([\w.-]+\/[\w.-]+)\/pull\/[1-9]\d*$/
      .exec(url)?.[1]
      .toLowerCase();
    if (!repo || (repository && repo !== repository))
      throw new Error("Expected canonical PR URLs from one repository");
    repository = repo;
    if (urls.has(url.toLowerCase())) throw new Error("Duplicate PR URL");
    urls.add(url.toLowerCase());
    let [verdict, ...reasons] = assess(pr, allowAutoMerge);
    if (verdict !== "skip") {
      if (blocked || (pr.baseBranch && pr.baseBranch !== base)) {
        verdict = "hold";
        reasons = [blocked ? "lower layer" : "base"];
      }
      if (verdict === "wait" && pr.codex === "quota") repairing = true;
      if (verdict === "repair") {
        if (repairing) verdict = "repair_deferred";
        repairing = true;
      }
      if (verdict === "hold") blocked = true;
      base = pr.headBranch;
    }
    const safeToKeep =
      allowAutoMerge &&
      (verdict === "merge" ||
        (verdict === "wait" &&
          pr.codspeed === "passed" &&
          reasons.every((key) => key === "ci" || key === "mergeability")));
    const disableAutoMerge =
      pr.autoMergeEnabled === true && verdict !== "skip" && !safeToKeep;
    // Reconcile a queued request before another merge or a repair can
    // change any layer. Keep the decision to disable unsafe auto-merge.
    if (pendingMerge && verdict !== "skip") {
      verdict = pr.mergePending ? "wait" : "stack_wait";
      reasons.unshift("merge pending");
    }
    return { url, head, verdict, reasons, disableAutoMerge };
  });

  // A repair or pending check can still let the entire stack land together.
  // Only a permanent boundary allows the ready prefix below it to land alone.
  const blocker = plan.find((p) => !["merge", "skip"].includes(p.verdict));
  if (!pendingMerge && stack && blocker && blocker.verdict !== "hold") {
    for (const p of plan) {
      if (p.verdict !== "merge") continue;
      p.verdict = "stack_wait";
      p.reasons = [blocker.url];
    }
  }
  return plan;
}

if (isWorkspaceCli(import.meta)) {
  try {
    console.log(JSON.stringify(planMerge(JSON.parse(readFileSync(0, "utf8")))));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
