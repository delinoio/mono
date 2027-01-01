// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { planMerge } from "./merge-plan.mjs";

function layer(n, changes) {
  return {
    url: `https://github.com/org/repo/pull/${n}`,
    head: String(n).repeat(40),
    headBranch: `layer-${n}`,
    baseBranch: n === 1 ? "main" : `layer-${n - 1}`,
    state: "open",
    isDraft: false,
    autoMergeEnabled: false,
    mergePending: false,
    autoMergeAllowed: true,
    ci: "passed",
    codex: "passed",
    independent: "not-required",
    highRisk: false,
    codspeed: "passed",
    mergeability: "clean",
    unresolved: [],
    ...changes,
  };
}

function single(changes) {
  return planMerge({ stack: false, layers: [layer(1, changes)] })[0];
}

function stack(...changes) {
  return planMerge({
    stack: true,
    layers: changes.map((fields, i) => layer(i + 1, fields)),
  });
}

test("check the authorized destination and each immediate stack parent", () => {
  const bottom = layer(1, { baseBranch: "release" });
  const verdicts = (...layers) =>
    planMerge({
      authorizedBase: "release",
      stack: layers.length > 1,
      layers,
    }).map((p) => p.verdict);

  assert.deepEqual(verdicts(bottom), ["merge"]);
  assert.deepEqual(verdicts(bottom, layer(2)), ["merge", "merge"]);
  assert.deepEqual(verdicts(bottom, layer(2, { baseBranch: "release" })), [
    "merge",
    "hold",
  ]);
  assert.deepEqual(verdicts(layer(1)), ["hold"]);
  assert.equal(single({ baseBranch: "release" }).verdict, "hold");
});

test("an authorized non-main base never allows auto-merge", () => {
  const plan = (changes) =>
    planMerge({
      authorizedBase: "release",
      stack: false,
      layers: [layer(1, { baseBranch: "release", ...changes })],
    })[0];
  assert.equal(plan({ ci: "pending" }).verdict, "wait");
  assert.equal(plan({ mergeability: "pending" }).verdict, "wait");
  assert.equal(plan({ autoMergeEnabled: true }).disableAutoMerge, true);
  assert.equal(
    plan({ ci: "pending", autoMergeEnabled: true }).disableAutoMerge,
    true,
  );
});

test("only pending host checks allow auto-merge on a standalone PR", () => {
  assert.equal(single().verdict, "merge");
  for (const changes of [{ ci: "pending" }, { mergeability: "pending" }])
    assert.equal(single(changes).verdict, "auto_merge");
  for (const changes of [
    { autoMergeAllowed: false },
    { autoMergeEnabled: true },
    { codex: "pending" },
    { independent: "pending", highRisk: true },
    { codspeed: "pending" },
  ])
    assert.equal(single({ ci: "pending", ...changes }).verdict, "wait");
  assert.equal(stack({ ci: "pending" })[0].verdict, "wait");
});

test("never submit a second request for a pending merge or its stack", () => {
  assert.equal(single({ mergePending: true }).verdict, "wait");
  assert.equal(single({ mergePending: true, ci: "pending" }).verdict, "wait");
  assert.deepEqual(
    stack({}, { mergePending: true }).map((p) => p.verdict),
    ["stack_wait", "wait"],
  );
  const failed = single({
    mergePending: true,
    autoMergeEnabled: true,
    codex: "failed",
  });
  assert.equal(failed.disableAutoMerge, true);
  assert.equal(failed.verdict, "wait");
});

test("disable unsafe auto-merge and fail closed on incomplete evidence", () => {
  for (const changes of [
    { ci: "unknown" },
    { mergePending: undefined },
    { codspeed: undefined },
    { codex: "not-required" },
    { highRisk: true },
    { unresolved: null },
    { mergeability: "unknown" },
    { head: "short" },
  ]) {
    const result = single({ ...changes, autoMergeEnabled: true });
    assert.equal(result.verdict, "error");
    assert.equal(result.disableAutoMerge, true);
  }
  assert.equal(
    single({ autoMergeEnabled: true, codex: "pending" }).disableAutoMerge,
    true,
  );
  assert.equal(
    single({ autoMergeEnabled: true, ci: "pending" }).disableAutoMerge,
    false,
  );
  assert.equal(
    single({ highRisk: true, independent: "passed" }).verdict,
    "merge",
  );
});

test("only a complete regression report with no other blockers goes to review", () => {
  assert.equal(single({ codspeed: "review" }).verdict, "review_codspeed");
  assert.equal(single({ codspeed: "review", ci: "pending" }).verdict, "wait");
  for (const changes of [
    { ci: "failed" },
    { codspeed: "failed" },
    { independent: "failed" },
    { unresolved: ["thread"] },
    { mergeability: "conflict" },
  ]) {
    const result = single({ autoMergeEnabled: true, ...changes });
    assert.equal(result.verdict, "repair");
    assert.ok(result.reasons.length);
    assert.equal(result.disableAutoMerge, true);
  }
});

test("plan a single contiguous merge and defer repairs above the first failure", () => {
  const verdicts = (...changes) => stack(...changes).map((p) => p.verdict);
  assert.deepEqual(verdicts({}, {}, {}), ["merge", "merge", "merge"]);
  assert.deepEqual(verdicts({}, { ci: "pending" }, {}), [
    "stack_wait",
    "wait",
    "stack_wait",
  ]);
  assert.deepEqual(verdicts({}, { ci: "failed" }, { codex: "failed" }), [
    "stack_wait",
    "repair",
    "repair_deferred",
  ]);
  assert.deepEqual(verdicts({}, { isDraft: true }, {}), [
    "merge",
    "hold",
    "hold",
  ]);
  assert.deepEqual(verdicts({ baseBranch: "other" }, {}), ["hold", "hold"]);
  assert.deepEqual(verdicts({ state: "merged" }, {}), ["skip", "hold"]);
  assert.equal(single({ state: "closed" }).verdict, "skip");
  assert.throws(() => stack({}, { url: layer(1).url }), /Duplicate/);
  assert.throws(
    () => stack({}, { url: layer(2).url.replace("org", "other") }),
    /repository/,
  );
  assert.throws(
    () => planMerge({ stack: false, layers: [layer(1), layer(2)] }),
    /standalone/,
  );
});

test("review quota does not block merges, auto-merge or repairs", () => {
  assert.equal(single({ codex: "quota" }).verdict, "merge");
  const autoMerge = single({
    codex: "quota",
    ci: "pending",
    autoMergeAllowed: true,
  });
  assert.equal(autoMerge.verdict, "auto_merge");
  assert.equal(autoMerge.disableAutoMerge, false);
  const keepAuto = single({
    codex: "quota",
    ci: "pending",
    autoMergeEnabled: true,
  });
  assert.equal(keepAuto.verdict, "wait");
  assert.equal(keepAuto.disableAutoMerge, false);
  const repair = single({
    codex: "quota",
    autoMergeEnabled: true,
    ci: "failed",
  });
  assert.equal(repair.verdict, "repair");
  assert.deepEqual(repair.reasons, ["ci"]);
  assert.equal(repair.disableAutoMerge, true);
  assert.equal(single({ codex: "failed" }).verdict, "repair");
});

test("review quota still enforces other checks, stacks and validation", () => {
  const [lower, upper] = stack(
    { codex: "quota", ci: "passed" },
    { independent: "failed" },
  );
  assert.equal(lower.verdict, "stack_wait");
  assert.equal(upper.verdict, "repair");
  assert.equal(
    single({ codex: "quota", codspeed: "unknown" }).verdict,
    "error",
  );
  assert.equal(single({ codex: "quota", head: "bad" }).verdict, "error");
  assert.equal(single({ codex: "quota", baseBranch: "other" }).verdict, "hold");
});

test("missing AI commit trailers block merge and disable unsafe auto-merge", () => {
  assert.equal(single({ trailers: "passed" }).verdict, "merge");
  const missing = single({ trailers: "failed", autoMergeEnabled: true });
  assert.equal(missing.verdict, "repair");
  assert.deepEqual(missing.reasons, ["trailers"]);
  assert.equal(missing.disableAutoMerge, true);
  const bad = single({ trailers: "pending", autoMergeEnabled: true });
  assert.equal(bad.verdict, "error");
  assert.deepEqual(bad.reasons, ["trailers"]);
  assert.equal(bad.disableAutoMerge, true);
});
