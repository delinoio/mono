// SPDX-License-Identifier: Apache-2.0
//
// Tests for `check-pending-changesets.sh` against a stubbed `gh`.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { delimiter } from "node:path";
import test from "node:test";
import {
  baseEnv,
  blobA,
  blobNew,
  changeset,
  changesetTree,
  changesetTrees,
  comparePath,
  compareResponse,
  guard,
  guardFixture,
  invalidChangesetPlans,
  invalidPlanFile,
  jobs,
  jobPages,
  mainBranch,
  mainBranchResponse,
  mainSha,
  mainTreeResponse,
  plannedSha,
  rootSha,
  rootTree,
  runGuard,
  runHistoryAtLimit,
  runHistoryLimitError,
  runPage,
  runPages,
  runs,
  scratch,
  skip,
  stubGh,
  treeEntry,
  treeResponse,
  treeSha,
  trees,
  writeChangesetPlan,
} from "./deploy-fixtures.mjs";

// Stale-plan diagnostics name the Changesets paths literally, so the expected
// patterns escape every period. An unescaped period would also accept
// diagnostics that name a different path.
const staleChangedA = /plan is stale: \.changeset\/a\.md changed on main/;
const staleReleasedA = /plan is stale: \.changeset\/a\.md is no longer on main/;
const staleMissingDirectory =
  /plan is stale: the \.changeset directory is no longer on main/;

function requestedPages(args, endpoint) {
  return args
    .split("\n")
    .map((path) => new URL(path, "https://api.github.com/"))
    .filter((url) => url.pathname === endpoint)
    .map((url) => url.searchParams.get("page"));
}

const forbiddenPlanLookups = (args) =>
  args
    .split("\n")
    .filter(
      (line) =>
        line.startsWith("repos/owner/repo/compare/") ||
        line.startsWith(`${trees}/`),
    );

test("guard passes a current plan", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"], [6, "completed"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /The plan is current/);
});

test(
  "guard parses successful API responses that also have diagnostics",
  { skip },
  (t) => {
    const stderr = "GitHub CLI notice on stderr";
    const result = runGuard(
      t,
      {
        "repos/owner/repo/actions/workflows/deploy.yml/runs": [
          { ...runPage([[8, "completed", "cancelled"]]), stderr },
          { ...runPage([[7, "in_progress"]]), stderr },
        ],
        "repos/owner/repo/actions/runs/1008/jobs": [
          { body: { jobs: [{ started_at: null }] }, stderr },
          { body: { jobs: [] }, stderr },
        ],
        [mainBranch]: [{ ...mainBranchResponse(), stderr }],
        [comparePath()]: [{ ...compareResponse(), stderr }],
        [rootTree]: [{ ...mainTreeResponse(), stderr }],
        [changesetTree]: [
          { ...treeResponse(treeSha, [treeEntry("a.md", blobA)]), stderr },
        ],
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.args, /branch=main&per_page=100&page=2/);
    assert.match(result.args, /filter=all&per_page=100&page=2/);
    assert.match(
      result.stdout,
      /Ignoring run #8: no job of any attempt started/,
    );
    assert.match(result.stdout, /The plan is current/);
  },
);

test("guard ignores a newer run that waits in the queue", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([8, "pending"], [7, "in_progress"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
});

test("guard stops a rerun after a newer run started", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([9, "completed"], [8, "pending"], [7, "completed"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1);
  assert.match(
    result.stdout,
    /plan is stale: run #9 .* started after this run #7/,
  );
});

test("guard stops a rerun after a newer run is in progress", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([8, "in_progress"], [7, "in_progress"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(
    result.stdout,
    /plan is stale: run #8 .* started after this run #7/,
  );
});

test("guard ignores a newer run cancelled in the queue", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs(
        [9, "pending"],
        [8, "completed", "cancelled"],
        [7, "in_progress"],
      ),
      ...jobs(8),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /Ignoring run #8/);
});

test(
  "guard stops a rerun after a newer run was cancelled mid-deploy",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "completed", "cancelled"], [7, "completed", "failure"]),
        // The started job is not the first job on the page, so a selector that
        // reads only the first job would miss it.
        ...jobs(8, null, "2026-11-18T00:00:00Z"),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1);
    assert.match(
      result.stdout,
      /plan is stale: run #8 .* started after this run #7/,
    );
    // The jobs of every attempt count, not only the latest attempt.
    assert.match(result.args, /actions\/runs\/1008\/jobs\?filter=all&/);
  },
);

test("guard reads further pages until it reaches this run", { skip }, (t) => {
  const cancelled = Array.from({ length: 100 }, (_, i) => [
    110 - i,
    "completed",
    "cancelled",
  ]);
  const jobsOfCancelled = Object.assign({}, ...cancelled.map(([n]) => jobs(n)));
  const result = runGuard(
    t,
    {
      ...runPages(cancelled, [
        [8, "completed", "failure"],
        [7, "in_progress"],
      ]),
      ...jobsOfCancelled,
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(
    result.stdout,
    /plan is stale: run #8 .* started after this run #7/,
  );
  assert.deepEqual(
    requestedPages(
      result.args,
      "/repos/owner/repo/actions/workflows/deploy.yml/runs",
    ),
    ["1", "2"],
  );
});

test(
  "guard rejects incomplete workflow run history in both modes",
  { skip },
  (t) => {
    for (const runsOnly of [false, true]) {
      const result = runGuard(
        t,
        {
          ...runHistoryAtLimit(),
          ...changeset("a", blobA),
        },
        { a: blobA },
        { runsOnly },
      );
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(result.stdout, runHistoryLimitError);
      assert.match(result.stdout, /Ignoring run #9/);
      assert.match(result.stdout, /Ignoring run #8/);
      assert.deepEqual(forbiddenPlanLookups(result.args), []);
    }
  },
);

test(
  "guard accepts a boundary at the workflow run history limit",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runHistoryAtLimit([6, "completed", "success"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /The plan is current/);
  },
);

test(
  "guard accepts shorter workflow run history without a boundary",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "pending"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /The plan is current/);
  },
);

test(
  "guard reports a stale plan when jobs confirm a newer run at the history limit",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runHistoryAtLimit(),
        ...jobs(8, "2026-11-18T00:00:00Z"),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /plan is stale: run #8 .* started after this run #7/,
    );
    assert.doesNotMatch(result.stdout, runHistoryLimitError);
  },
);

test("guard lists only runs on main", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.args, /runs\?branch=main&/);
});

test(
  "guard stops a rerun while a newer deployed run waits to rerun",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "queued", null, 2], [7, "in_progress"]),
        ...jobs(8, "2026-11-18T00:00:00Z"),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /plan is stale: run #8 .* started after this run #7/,
    );
  },
);

test(
  "guard ignores a queued rerun in which no job ever started",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "pending", null, 2], [7, "in_progress"]),
        ...jobs(8),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /Ignoring run #8/);
  },
);

test("guard reports a rewound main as stale", { skip }, (t) => {
  for (const compare of ["behind", "diverged"]) {
    const result = runGuard(
      t,
      {
        [comparePath()]: [compareResponse(compare)],
        ...runs([7, "in_progress"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, compare);
    assert.match(result.stdout, /main no longer contains the planned revision/);
  }
});

test("guard reads every jobs page of a cancelled newer run", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([8, "completed", "cancelled"], [7, "in_progress"]),
      ...jobPages(8, Array(100).fill(null), ["2026-11-18T00:00:00Z"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /plan is stale: run #8/);
  assert.deepEqual(
    requestedPages(result.args, "/repos/owner/repo/actions/runs/1008/jobs"),
    ["1", "2"],
  );
});

// Include valid JSON with invalid IDs, SHAs, revisions, and subsets.

test(
  "guard rejects missing or invalid plan metadata in both modes",
  { skip },
  (t) => {
    for (const contents of invalidChangesetPlans(
      plannedSha,
      { a: blobA },
      "a",
    )) {
      const planFile = invalidPlanFile(t, contents);
      for (const runsOnly of [false, true]) {
        const result = runGuard(t, {}, null, { runsOnly, planFile });
        assert.equal(result.status, 1, String(contents));
        assert.match(
          result.stdout,
          /CHANGESET_PLAN_FILE is missing|Invalid changeset plan/,
        );
        assert.deepEqual(result.calls, {});
      }
    }
  },
);

test("guard annotates an unset or malformed run number", { skip }, (t) => {
  for (const runNumber of [undefined, "", "abc"]) {
    const dir = scratch(t);
    const bin = stubGh(dir, {});
    const env = {
      ...baseEnv,
      PATH: `${bin}${delimiter}${baseEnv.PATH}`,
      CHANGESET_PLAN_FILE: writeChangesetPlan(dir, plannedSha, { a: blobA }),
      REPOSITORY: "owner/repo",
      WORKFLOW: "deploy.yml",
      SHA: plannedSha,
      GH_TOKEN: "token",
      CHECK_RETRY_DELAY: "0",
    };
    // baseEnv spreads process.env, so remove an inherited run number.
    delete env.GITHUB_RUN_NUMBER;
    if (runNumber !== undefined) env.GITHUB_RUN_NUMBER = runNumber;
    const result = spawnSync("bash", [guard], { encoding: "utf8", env });
    const label = `run number ${JSON.stringify(runNumber) ?? "unset"}`;
    assert.equal(result.status, 1, label);
    assert.equal(
      result.stdout,
      `::error::GITHUB_RUN_NUMBER is not a number: ${runNumber ?? ""}\n`,
      label,
    );
    assert.doesNotMatch(result.stderr, /unbound variable/, label);
  }
});

test(
  "guard bounds repeated reads with more than 1,000 changesets",
  { skip },
  (t) => {
    const ids = Array.from({ length: 1086 }, (_, i) => `c${i}`);
    const blobs = Object.fromEntries(ids.map((id) => [id, blobA]));
    const run = guardFixture(
      t,
      {
        ...runs([7, "in_progress"]),
        ...changesetTrees([
          treeEntry("README.md", blobNew),
          treeEntry("nested", blobNew, "tree"),
          ...ids.map((id) => treeEntry(`${id}.md`, blobA)),
        ]),
      },
      blobs,
    );
    const requests = [
      "repos/owner/repo/actions/workflows/deploy.yml/runs?branch=main&per_page=100&page=1",
      mainBranch,
      `${comparePath()}?per_page=100`,
      rootTree,
      changesetTree,
      mainBranch,
    ];
    for (let count = 1; count <= 11; count++) {
      const result = run();
      assert.equal(result.status, 0, result.stdout + result.stderr);
      assert.match(result.stdout, /all 1086 planned changesets are unchanged/);
      assert.deepEqual(
        result.args.trim().split("\n"),
        Array.from({ length: count }, () => requests).flat(),
      );
    }
  },
);

test("guard resolves main again on the next check", { skip }, (t) => {
  const nextSha = "2".repeat(40);
  const nextRootSha = "f".repeat(40);
  const nextRootTree = `${trees}/${nextRootSha}`;
  const otherTree = `${trees}/${blobNew}`;
  const run = guardFixture(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [mainBranch]: [
        mainBranchResponse(),
        mainBranchResponse(),
        mainBranchResponse(nextSha, nextRootSha),
      ],
      [comparePath(plannedSha, nextSha)]: [
        compareResponse("ahead", nextRootSha),
      ],
      [nextRootTree]: [mainTreeResponse(blobNew, nextRootSha)],
      [otherTree]: [treeResponse(blobNew, [treeEntry("a.md", blobNew)])],
    },
    { a: blobA },
  );
  const current = run();
  assert.equal(current.status, 0, current.stdout + current.stderr);
  const stale = run();
  assert.equal(stale.status, 1, stale.stdout + stale.stderr);
  assert.match(stale.stdout, staleChangedA);
  assert.deepEqual(
    stale.args
      .trim()
      .split("\n")
      .filter((path) => path.startsWith(trees)),
    [rootTree, changesetTree, nextRootTree, otherTree],
  );
  // Each run compares the planned revision with the head of main it resolved
  // for that run. The second compare must use the refreshed head, not repeat
  // the first one (the stub repeats the last response per path, so the
  // responses alone cannot tell the two heads apart).
  assert.deepEqual(
    stale.args
      .trim()
      .split("\n")
      .filter((path) => path.includes("/compare/")),
    [
      `${comparePath()}?per_page=100`,
      `${comparePath(plannedSha, nextSha)}?per_page=100`,
    ],
  );
});

test(
  "guard checks the new tip when main moves during verification",
  { skip },
  (t) => {
    const nextSha = "2".repeat(40);
    const nextRootSha = "3".repeat(40);
    const nextRootTree = `${trees}/${nextRootSha}`;
    const otherTree = `${trees}/${blobNew}`;
    for (const [compare, blob, message] of [
      ["ahead", blobA, /The plan is current/],
      ["ahead", blobNew, staleChangedA],
      // A rewrite of main during the verification.
      ["diverged", blobA, /main no longer contains the planned revision/],
    ]) {
      const result = runGuard(
        t,
        {
          ...runs([7, "in_progress"]),
          ...changeset("a", blobA),
          [mainBranch]: [
            mainBranchResponse(),
            mainBranchResponse(nextSha, nextRootSha),
          ],
          [comparePath(plannedSha, nextSha)]: [
            compareResponse(compare, nextRootSha),
          ],
          [nextRootTree]: [mainTreeResponse(blobNew, nextRootSha)],
          [otherTree]: [treeResponse(blobNew, [treeEntry("a.md", blob)])],
        },
        { a: blobA },
      );
      const isCurrent = compare === "ahead" && blob === blobA;
      assert.equal(
        result.status,
        isCurrent ? 0 : 1,
        result.stdout + result.stderr,
      );
      assert.match(result.stdout, /main moved during verification/);
      assert.match(result.stdout, message);
      if (isCurrent) {
        // The second round reads everything from the new tip.
        assert.deepEqual(result.args.trim().split("\n").slice(1), [
          mainBranch,
          `${comparePath()}?per_page=100`,
          rootTree,
          changesetTree,
          mainBranch,
          `${comparePath(plannedSha, nextSha)}?per_page=100`,
          nextRootTree,
          otherTree,
          mainBranch,
        ]);
      } else {
        assert.doesNotMatch(result.stdout, /The plan is current/);
      }
    }
  },
);

test("guard stops when main moves during every check", { skip }, (t) => {
  const tips = Array.from({ length: 11 }, (_, i) =>
    (i + 16).toString(16).repeat(20),
  );
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [mainBranch]: tips.map((tip) => mainBranchResponse(tip)),
      ...Object.fromEntries(
        tips.map((tip) => [comparePath(plannedSha, tip), [compareResponse()]]),
      ),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /main moved during each of 10 checks/);
  assert.doesNotMatch(result.stdout, /The plan is (current|stale)/);
  assert.equal(result.calls[mainBranch], 11);
});

test("guard requires valid main branch responses", { skip }, (t) => {
  for (const [responses, expectedCalls] of [
    [[mainBranchResponse("main")], 1],
    [[mainBranchResponse(mainSha, "invalid")], 1],
    [[{ raw: "{} {}" }], 1],
    [[mainBranchResponse(), { body: {} }], 2],
    [[mainBranchResponse(), { error: "gh: Not Found (HTTP 404)" }], 2],
  ]) {
    const result = runGuard(
      t,
      {
        ...runs([7, "in_progress"]),
        ...changeset("a", blobA),
        [mainBranch]: responses,
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /Could not read the main branch/);
    assert.doesNotMatch(result.stdout, /The plan is current/);
    assert.equal(result.calls[mainBranch], expectedCalls);
    if (expectedCalls === 1)
      assert.equal(result.calls[comparePath()], undefined);
  }
});

test("guard skips revision verification in runs-only mode", { skip }, (t) => {
  const result = runGuard(
    t,
    { ...runs([7, "in_progress"]) },
    { a: blobA },
    { runsOnly: true },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /No newer run/);
  assert.deepEqual(result.args.trim().split("\n"), [
    "repos/owner/repo/actions/workflows/deploy.yml/runs?branch=main&per_page=100&page=1",
  ]);
});

test(
  "guard rejects invalid responses from either tree lookup",
  { skip },
  (t) => {
    for (const [path, sha, lookup] of [
      [rootTree, rootSha, /root tree on main/],
      [changesetTree, treeSha, /\.changeset tree on main/],
    ]) {
      const entry = treeEntry(".changeset", treeSha, "tree");
      for (const [response, message] of [
        [{ raw: "invalid JSON" }, /parse error/],
        [{ raw: "{} {}" }, /expected one Git tree object/],
        [{ body: [] }, /expected one Git tree object/],
        [{ body: { sha, tree: [] } }, /invalid Git tree response/],
        [
          { body: { sha, tree: {}, truncated: false } },
          /invalid Git tree response/,
        ],
        [{ body: { sha, tree: [], truncated: true } }, /Git tree is truncated/],
        [treeResponse("invalid", []), /invalid Git tree response/],
        [treeResponse(blobNew, []), /Git tree SHA does not match/],
        [
          treeResponse(sha, [treeEntry("nested/file.md", blobA)]),
          /invalid Git tree entry/,
        ],
        [
          treeResponse(sha, [{ ...entry, sha: null }]),
          /invalid Git tree entry/,
        ],
        [
          treeResponse(sha, [{ ...entry, type: null }]),
          /invalid Git tree entry/,
        ],
        [treeResponse(sha, [entry, entry]), /duplicate Git tree paths/],
      ]) {
        const result = runGuard(
          t,
          {
            ...runs([7, "in_progress"]),
            ...changeset("a", blobA),
            [path]: [response],
          },
          { a: blobA },
        );
        assert.equal(result.status, 1, result.stdout + result.stderr);
        assert.match(result.stdout, /Could not read/);
        assert.match(result.stdout, lookup);
        assert.match(result.stdout, message);
        assert.doesNotMatch(result.stdout, /plan is stale/);
        assert.equal(result.calls[path], 1);
      }
    }
  },
);

test("guard reports a missing changeset directory as stale", { skip }, (t) => {
  for (const entries of [[], [treeEntry(".changeset", blobA)]]) {
    const result = runGuard(
      t,
      {
        ...runs([7, "in_progress"]),
        [rootTree]: [treeResponse(rootSha, entries)],
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, staleMissingDirectory);
    assert.equal(result.calls[rootTree], 1);
    // The stub answers an unconfigured path with 404 before it counts the
    // call, so `result.calls` cannot show a request for the missing directory.
    // The request log lists every tree request the guard made.
    assert.deepEqual(
      result.args.split("\n").filter((path) => path.startsWith(`${trees}/`)),
      [rootTree],
    );
  }
});

test(
  "guard stops an upload after main changed the Changesets settings",
  { skip },
  (t) => {
    const baseRootSha = "9".repeat(40);
    const baseTreeSha = "8".repeat(40);
    const config = (sha) => treeEntry("config.json", sha);
    const pre = (sha) => treeEntry("pre.json", sha);
    for (const [planned, current, message] of [
      [
        [config(blobA)],
        [config(blobNew)],
        /settings since the plan \(\.changeset\/config\.json\)/,
      ],
      [[], [pre(blobA)], /settings since the plan \(\.changeset\/pre\.json\)/],
      [[pre(blobA)], [], /settings since the plan \(\.changeset\/pre\.json\)/],
      [
        [config(blobA), pre(blobA)],
        [config(blobNew), pre(blobNew)],
        /\(\.changeset\/config\.json, \.changeset\/pre\.json\)/,
      ],
      // Another changed file, such as a later changeset, is allowed.
      [[config(blobA)], [config(blobA), treeEntry("later.md", blobNew)], null],
    ]) {
      const result = runGuard(
        t,
        {
          ...runs([7, "in_progress"]),
          ...changesetTrees([treeEntry("a.md", blobA), ...current]),
          [comparePath()]: [compareResponse("ahead", baseRootSha)],
          [`${trees}/${baseRootSha}`]: [
            mainTreeResponse(baseTreeSha, baseRootSha),
          ],
          [`${trees}/${baseTreeSha}`]: [
            treeResponse(baseTreeSha, [treeEntry("a.md", blobA), ...planned]),
          ],
        },
        { a: blobA },
      );
      assert.equal(
        result.status,
        message ? 1 : 0,
        result.stdout + result.stderr,
      );
      assert.match(result.stdout, message ?? /The plan is current/);
    }
  },
);

test("guard rejects a comparison without the planned tree", { skip }, (t) => {
  for (const body of [
    { status: "ahead" },
    { status: "ahead", base_commit: { commit: { tree: { sha: "main" } } } },
  ]) {
    const result = runGuard(
      t,
      {
        [comparePath()]: [{ body }],
        ...runs([7, "in_progress"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, JSON.stringify(body));
    assert.match(
      result.stdout,
      /Could not compare the planned revision with main: .*invalid tree SHA/,
    );
    assert.equal(result.calls[rootTree], undefined, JSON.stringify(body));
  }
});

test("guard allows other changes on main", { skip }, (t) => {
  // The trees differ, for example in a package manifest or the lockfile, but
  // both have the same `.changeset` tree.
  const baseRootSha = "9".repeat(40);
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [comparePath()]: [compareResponse("ahead", baseRootSha)],
      [`${trees}/${baseRootSha}`]: [mainTreeResponse(treeSha, baseRootSha)],
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(result.calls[changesetTree], 1);
});

test("guard reports a released changeset as stale", { skip }, (t) => {
  for (const entries of [[], [treeEntry("a.md", blobA, "tree")]]) {
    const result = runGuard(
      t,
      { ...runs([7, "in_progress"]), ...changesetTrees(entries) },
      { a: blobA },
    );
    assert.equal(result.status, 1);
    assert.match(result.stdout, staleReleasedA);
    assert.equal(result.calls[changesetTree], 1);
  }
});

test("guard reports an edited changeset as stale", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobNew),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1);
  assert.match(result.stdout, staleChangedA);
});

// The guard prints retry warnings that carry the API detail before its
// terminal `::error::Could not read <label>: <detail>` line. Check the
// terminal line itself so a warning cannot supply the detail that the
// terminal error lacks.
function assertTerminalLookupError(stdout, label, error) {
  const terminal = stdout
    .split("\n")
    .filter((line) => line.startsWith("::error::Could not read"));
  assert.deepEqual(terminal, [`::error::Could not read ${label}: ${error}`]);
}

test("guard reports lookup errors from either tree", { skip }, (t) => {
  for (const [path, label] of [
    [rootTree, "the root tree on main"],
    [changesetTree, `the .changeset tree on main (${treeSha})`],
  ]) {
    for (const [error, attempts] of [
      ["gh: Forbidden (HTTP 403)", 3],
      ["gh: Not Found (HTTP 404)", 1],
    ]) {
      const result = runGuard(
        t,
        {
          ...runs([7, "in_progress"]),
          ...changeset("a", blobA),
          [path]: [{ error }],
        },
        { a: blobA },
      );
      assert.equal(result.status, 1);
      assert.doesNotMatch(result.stdout, /plan is stale/);
      assertTerminalLookupError(result.stdout, label, error);
      assert.equal(result.calls[path], attempts);
    }
  }
});

test("guard retries a transient API error", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [changesetTree]: [
        { error: "gh: Server Error (HTTP 502)" },
        treeResponse(treeSha, [treeEntry("a.md", blobA)]),
      ],
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(result.calls[changesetTree], 2);
  // The failed attempt is a warning. Only a final failure may emit an error
  // annotation, and the guard writes annotations to stdout.
  assert.match(result.stdout, /^::warning::gh api .* \(attempt 1 of 3\)/m);
  assert.doesNotMatch(result.stdout + result.stderr, /^::error::/m);
});
