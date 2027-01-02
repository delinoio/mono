// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { ComparisonEvent } from "./comparison.mjs";
import { DeployTarget } from "./deploy-plan.mjs";
import { emptyTreeSha } from "./empty-comparison.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { readWorkspacePackages } from "./workspace-packages.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));

// Read the workflow's block mapping and keep duplicate event keys.
function assertWorkflowEvents(workflow) {
  const lines = workflow
    .split(/\r?\n/u)
    .filter((line) => !/^\s*(?:#|$)/u.test(line));
  const onHeader = /^(["']?)on\1:(?=$|[ \t])/u;
  const headers = lines.filter((line) => onHeader.test(line));
  assert.equal(headers.length, 1, "Expected one top-level CI on block");
  const header = headers[0];
  assert.match(
    header.replace(onHeader, ""),
    /^(?:[ \t]+(?:#.*)?)?$/u,
    "Expected CI on to use a block mapping",
  );

  const blockStart = lines.indexOf(header) + 1;
  const indent = lines[blockStart]?.match(/^ +(?=\S)/u)?.[0].length;
  assert.ok(indent, "Expected an indented CI event key");

  // The first event sets the indentation of the direct children of on.
  const events = [];
  for (const line of lines.slice(blockStart)) {
    if (!/^\s/u.test(line)) break;
    const lineIndent = line.match(/^ */u)[0].length;
    assert.ok(lineIndent >= indent, `Invalid CI on block indentation: ${line}`);
    if (lineIndent > indent) continue;
    // YAML lets a block sequence sit at its key's indentation (`schedule:` then
    // `- cron: ...`). Such an item continues the previous event key; before the
    // first key it is a sequence directly under `on` and stays rejected.
    if (events.length > 0 && /^-(?:[ \t]|$)/u.test(line.slice(indent)))
      continue;

    const key = /^(["']?)([\w-]+)\1:(?=$|[ \t])/u.exec(line.slice(indent));
    assert.ok(key, `Cannot read CI event key: ${line}`);
    events.push(key[2]);
  }
  assert.deepEqual(events.sort(), Object.values(ComparisonEvent).sort());
}

test("the trigger check ignores event order, nested settings, and comments", () => {
  const workflow = `name: CI
on: # Workflow triggers
  schedule:
    - cron: "0 18 * * *"

  # merge_group:
  workflow_dispatch:
    inputs:
      base:
        type: string
  push:
    branches: [main]
  pull_request:
jobs:
  merge_group:
`;
  assertWorkflowEvents(workflow);
});

test("the trigger check reads indentless block sequences under an event", () => {
  const workflow = (schedule) => `on:
  pull_request:
  push:
  workflow_dispatch:
  schedule:
${schedule}
`;
  const indented = workflow(
    '    - cron: "0 18 * * *"\n    - cron: "0 6 * * *"',
  );
  const indentless = workflow('  - cron: "0 18 * * *"\n  - cron: "0 6 * * *"');
  assertWorkflowEvents(indented);
  assertWorkflowEvents(indentless);
  // A bare item and a comment between items belong to the same sequence.
  assertWorkflowEvents(workflow("  -\n  # note\n  - cron: x"));
  // The control still fails for extra, missing and repeated events.
  const pullRequest = "  pull_request:\n";
  assert.throws(
    () =>
      assertWorkflowEvents(
        indentless.replace(pullRequest, `${pullRequest}  merge_group:\n`),
      ),
    { operator: "deepStrictEqual", message: /merge_group/u },
  );
  assert.throws(
    () => assertWorkflowEvents(indentless.replace(pullRequest, "")),
    { operator: "deepStrictEqual" },
  );
  assert.throws(
    () =>
      assertWorkflowEvents(
        indentless.replace(pullRequest, pullRequest.repeat(2)),
      ),
    { operator: "deepStrictEqual" },
  );
});

test("the trigger check rejects extra, missing, and repeated events", () => {
  const workflow = `on:
  pull_request:
  push:
  workflow_dispatch:
  schedule:
`;
  const pullRequest = "  pull_request:\n";
  assert.throws(
    () =>
      assertWorkflowEvents(
        workflow.replace(pullRequest, `${pullRequest}  merge_group:\n`),
      ),
    { operator: "deepStrictEqual", message: /merge_group/u },
  );
  assert.throws(() => assertWorkflowEvents(workflow.replace(pullRequest, "")), {
    operator: "deepStrictEqual",
  });
  assert.throws(
    () =>
      assertWorkflowEvents(
        workflow.replace(pullRequest, pullRequest.repeat(2)),
      ),
    { operator: "deepStrictEqual" },
  );
});

test("the trigger check fails when it cannot read the on block", () => {
  assert.throws(
    () => assertWorkflowEvents("name: CI\n"),
    /Expected one top-level CI on block/u,
  );
  assert.throws(
    () => assertWorkflowEvents("on: [pull_request, push]\n"),
    /Expected CI on to use a block mapping/u,
  );
  assert.throws(
    () => assertWorkflowEvents("on:\n  - pull_request\n"),
    /Cannot read CI event key/u,
  );
  // An indentless sequence is only valid under an event key, not as the value
  // of `on` itself or before the first event.
  assert.throws(
    () => assertWorkflowEvents("on:\n- pull_request\n"),
    /Expected an indented CI event key/u,
  );
  assert.throws(
    () => assertWorkflowEvents("on:\n  - pull_request\n  push:\n"),
    /Cannot read CI event key/u,
  );
});

function assertWorkflowComparisonStep(workflow) {
  const text = workflow.replaceAll("\r\n", "\n");
  const start = text.indexOf("      - name: Resolve affected comparison\n");
  assert.ok(start >= 0, "Expected CI to resolve the affected comparison");
  const end = text.indexOf("      - name: Select affected validation\n", start);
  assert.ok(
    end > start,
    "Expected CI to select validation after the comparison",
  );

  const step = text.slice(start, end);
  assert.match(
    step,
    /^        id: comparison$/mu,
    "Expected the comparison ID",
  );
  assert.match(
    step,
    /^        run: node scripts\/ci\/comparison\.mjs$/mu,
    "Expected the comparison command",
  );
  assert.doesNotMatch(text, /github\.event\.pull_request\.base\b/u);
}

const ciWorkflow = readFileSync(
  join(root, ".github/workflows/CI.yml"),
  "utf8",
).replaceAll("\r\n", "\n");
// Fixtures that edit CI.yml run with both endings, so their results do not
// depend on the line endings of the checkout.
const lineEndings = [
  ["LF", "\n"],
  ["CRLF", "\r\n"],
];
for (const [name, lineEnding] of lineEndings) {
  const workflow = ciWorkflow.replaceAll("\n", lineEnding);

  test(`comparison events are the CI.yml triggers (${name})`, () => {
    assertWorkflowEvents(workflow);
    const missingEvent = workflow.replace(`  pull_request:${lineEnding}`, "");
    assert.throws(() => assertWorkflowEvents(missingEvent), {
      operator: "deepStrictEqual",
      message: /pull_request/u,
    });
  });

  test(`CI resolves the comparison with this script and never reads the payload base (${name})`, () => {
    assertWorkflowComparisonStep(workflow);
    for (const [line, error] of [
      ["        id: comparison", /Expected the comparison ID/u],
      [
        "        run: node scripts/ci/comparison.mjs",
        /Expected the comparison command/u,
      ],
    ]) {
      const missingLine = workflow.replace(`${line}${lineEnding}`, "");
      assert.throws(() => assertWorkflowComparisonStep(missingLine), error);
    }
  });
}

// Splits CI.yml into its jobs, keyed by job ID, in file order. A job body is
// every following line that is empty, indented by at least four spaces, or a
// standalone comment at job-key indentation (two or more spaces, then `#`). A
// header may carry trailing whitespace or an inline comment after the colon.
// A job ID may be a plain, double-quoted or single-quoted YAML key; the map
// key is always the unquoted ID.
// GitHub job IDs start with a letter or `_` and then also allow digits and `-`.
const jobId = "[A-Za-z_][A-Za-z0-9_-]*";

function workflowJobs(
  workflowText = readFileSync(join(root, ".github/workflows/CI.yml"), "utf8"),
) {
  const workflow = workflowText.replaceAll("\r\n", "\n");
  const jobsStart = workflow.indexOf("\njobs:\n");
  assert.notEqual(jobsStart, -1, "CI.yml has no jobs section");
  const jobs = new Map();
  for (const match of workflow
    .slice(jobsStart)
    .matchAll(
      new RegExp(
        `^ {2}(["']?)(${jobId})\\1:[ \\t]*(?:#.*)?\\n((?:(?: {4}.*| {2,}#.*)?\\n)*)`,
        "gm",
      ),
    )) {
    jobs.set(match[2], match[3]);
  }
  return jobs;
}

test("CI workflow preserves job order and bodies with LF and CRLF", () => {
  const workflow = [
    "name: CI",
    "jobs:",
    "  z-job:",
    "    runs-on: ubuntu-latest",
    "  a-job:",
    "    needs: z-job",
    "",
  ];
  const expected = [
    ["z-job", "    runs-on: ubuntu-latest\n"],
    ["a-job", "    needs: z-job\n"],
  ];
  for (const lineEnding of ["\n", "\r\n"]) {
    assert.deepEqual([...workflowJobs(workflow.join(lineEnding))], expected);
    // Headers with trailing whitespace or an inline comment keep their body,
    // and standalone comments inside a body stay part of it.
    const decorated = [
      "name: CI",
      "jobs:",
      "  z-job: # first job",
      "    # standalone comment",
      "    runs-on: ubuntu-latest",
      "  a-job:  ",
      "    needs: z-job",
      "  b-job:\t#tight",
      "    needs: a-job",
      "",
    ];
    assert.deepEqual(
      [...workflowJobs(decorated.join(lineEnding))],
      [
        ["z-job", "    # standalone comment\n    runs-on: ubuntu-latest\n"],
        ["a-job", "    needs: z-job\n"],
        ["b-job", "    needs: a-job\n"],
      ],
    );
    assert.throws(() => workflowJobs(`name: CI${lineEnding}`), {
      code: "ERR_ASSERTION",
      message: "CI.yml has no jobs section",
    });
  }
});

test("CI workflow parses plain, double-quoted and single-quoted job keys with LF and CRLF", () => {
  const workflow = [
    "name: CI",
    "jobs:",
    "  plain-job:",
    "    runs-on: ubuntu-latest",
    '  "double-job": # quoted',
    "    needs: plain-job",
    "  'single-job':  ",
    "    needs: double-job",
    "",
  ];
  const expected = [
    ["plain-job", "    runs-on: ubuntu-latest\n"],
    ["double-job", "    needs: plain-job\n"],
    ["single-job", "    needs: double-job\n"],
  ];
  for (const lineEnding of ["\n", "\r\n"]) {
    assert.deepEqual([...workflowJobs(workflow.join(lineEnding))], expected);
  }
  // A key whose opening and closing quotes differ is not a job header, so it
  // registers no job ID.
  assert.deepEqual(
    [
      ...workflowJobs(
        [
          "name: CI",
          "jobs:",
          "  a-job:",
          "    needs: x",
          "  \"bad':",
          "    needs: y",
          "",
        ].join("\n"),
      ),
    ],
    [["a-job", "    needs: x\n"]],
  );
});

test("CI workflow keeps a job body across two-space standalone comments with LF and CRLF", () => {
  const withoutComment = [
    "name: CI",
    "jobs:",
    "  first-job:",
    "    runs-on: ubuntu-latest",
    "    needs: setup",
    "  second-job:",
    "    runs-on: macos-latest",
    "top-level: value",
    "",
  ];
  // Two-space comments sit at job-key indentation. They must not end the job
  // body, neither before the first field, between fields nor after the last
  // one. A real job header and a top-level line still end the body.
  const withComment = [
    "name: CI",
    "jobs:",
    "  first-job:",
    "  # leading comment",
    "    runs-on: ubuntu-latest",
    "  # middle comment",
    "",
    "    needs: setup",
    "  # trailing comment",
    "  second-job:",
    "    runs-on: macos-latest",
    "  # last comment",
    "top-level: value",
    "",
  ];
  const isStandaloneComment = (line) => /^ {2,}#/.test(line);
  for (const lineEnding of ["\n", "\r\n"]) {
    const expected = [...workflowJobs(withoutComment.join(lineEnding))];
    assert.deepEqual(expected, [
      ["first-job", "    runs-on: ubuntu-latest\n    needs: setup\n"],
      ["second-job", "    runs-on: macos-latest\n"],
    ]);
    const actual = [...workflowJobs(withComment.join(lineEnding))];
    assert.deepEqual(
      actual.map(([id]) => id),
      expected.map(([id]) => id),
    );
    // Dropping the comment and blank lines leaves the parsed fields identical.
    const fields = actual.map(([id, body]) => [
      id,
      body
        .split("\n")
        .filter((line) => line !== "" && !isStandaloneComment(line))
        .join("\n") + "\n",
    ]);
    assert.deepEqual(fields, expected);
    assert.ok(actual[0][1].includes("  # leading comment\n"));
    assert.ok(actual[0][1].includes("  # trailing comment\n"));
    assert.ok(actual[1][1].includes("  # last comment\n"));
  }
});

// The table value of a job that runs for every event without the planner.
const ALWAYS_RUN = "always";

// The planner output that selects each validation job, as the `job_outputs`
// table of `ci-result` records it.
const expectedJobOutputs = {
  static: {
    "repository-rules": ALWAYS_RUN,
    "go-fmt": ALWAYS_RUN,
    "rust-fmt": ALWAYS_RUN,
  },
  format: { format: "format" },
  tooling: { tooling: "fixtures" },
  changesets: { changesets: "changesets" },
  go: {
    "go-vet": "go",
    "go-test": "go",
    protos: "go",
    "go-platforms": "goPlatforms",
  },
  rust: {
    "rust-clippy": "rust",
    "rust-test": "rust",
    "rust-platforms": "rustPlatforms",
  },
  e2e: { e2e: "e2e", "e2e-api": "e2eApi" },
  workspace: {
    "workspace-packages": "workspace",
    "workspace-servers": "workspace",
  },
  "flaky-test": { "flaky-test": "flakyTest" },
  workflows: { workflows: "workflows" },
  delidev: {
    "delidev-macos": "delidev",
    "delidev-windows": "delidev",
    "delidev-linux": "delidev",
    "delidev-android": "delidev",
    "delidev-ios": "delidev",
  },
  lino: { "lino-build": "lino" },
  licenses: { "dependency-licenses": "licenses" },
};

function reusableWorkflow(id) {
  return readFileSync(
    join(root, `.github/workflows/ci-${id}.yml`),
    "utf8",
  ).replaceAll("\r\n", "\n");
}

function validationJobs() {
  const jobs = new Map([["changes", workflowJobs().get("changes")]]);
  for (const id of Object.keys(expectedJobOutputs)) {
    for (const [name, body] of workflowJobs(reusableWorkflow(id))) {
      assert.ok(!jobs.has(name), name);
      jobs.set(name, body);
    }
  }
  return jobs;
}

function ciResultTable(jobs) {
  const match = /job_outputs='(\{[^']*\})'/.exec(jobs.get("ci-result"));
  assert.ok(match, "ci-result has no job_outputs table");
  return JSON.parse(match[1]);
}

test("CI workflow aggregates every validation job by the planner output that selects it", () => {
  assertWorkflowAggregates();
});

function assertWorkflowAggregates(
  workflowText,
  readWorkflow = reusableWorkflow,
  outputs = expectedJobOutputs,
) {
  const jobs = workflowJobs(workflowText);
  const changes = jobs.get("changes");
  const ciResult = jobs.get("ci-result");
  const calls = [...jobs.keys()].filter(
    (id) => id !== "changes" && id !== "ci-result",
  );
  const table = ciResultTable(jobs);
  assert.deepEqual(table, outputs);
  assert.deepEqual(Object.keys(table).sort(), [...calls].sort());
  const needs = /^ {4}needs:\s*\[([A-Za-z0-9_,\s-]+)\]/m.exec(ciResult);
  assert.ok(needs, "ci-result has no needs list");
  assert.deepEqual(needs[1].split(/[\s,]+/).filter(Boolean), [
    "changes",
    ...calls,
  ]);
  assert.match(ciResult, /^ {4}if: always\(\)$/m);
  for (const job of [changes, ciResult])
    assert.match(job, /^ {4}timeout-minutes: \d+$/m);
  assert.doesNotMatch(changes, new RegExp(`^ {6}${ALWAYS_RUN}:`, "m"));
  for (const id of calls) {
    const call = jobs.get(id);
    const workflow = readWorkflow(id);
    const children = workflowJobs(workflow);
    assert.equal(
      /^ {4}uses: (\S+)/m.exec(call)?.[1],
      `./.github/workflows/ci-${id}.yml`,
      id,
    );
    assert.deepEqual(
      [...children.keys()].sort(),
      Object.keys(table[id]).sort(),
      id,
    );
    assert.equal(
      call.includes("id-token: write"),
      ["workspace", "e2e"].includes(id),
      id,
    );
    const usesModelKey = ["e2e", "flaky-test"].includes(id);
    assert.equal(call.includes("secrets:"), usesModelKey, id);
    if (usesModelKey)
      assert.match(
        call,
        /AI_GATEWAY_API_KEY: \$\{\{ secrets\.AI_GATEWAY_API_KEY \}\}/,
      );
    const flags = [...new Set(Object.values(table[id]))];
    if (id === "static") {
      assert.doesNotMatch(call, /^ {4}(needs|if):/m);
    } else {
      assert.match(call, /^ {4}needs: changes$/m, id);
      const conditions = flags.map(
        (flag) => `needs.changes.outputs.${flag} == 'true'`,
      );
      assert.ok(call.includes(`    if: ${conditions.join(" || ")}\n`), id);
      for (const flag of flags) {
        assert.ok(
          changes.includes(
            `      ${flag}: \${{ steps.plan.outputs.${flag} }}\n`,
          ),
          flag,
        );
        if (flags.length > 1)
          assert.ok(
            call.includes(
              `      ${flag}: \${{ needs.changes.outputs.${flag} == 'true' }}\n`,
            ),
            flag,
          );
      }
      const inputs = ["base", "head"];
      if (id === "tooling") inputs.push("fixtureTests");
      if (id === "flaky-test") inputs.push("flakyRunners");
      for (const input of inputs) {
        assert.ok(
          call.includes(
            `      ${input}: \${{ needs.changes.outputs.${input} }}\n`,
          ),
          input,
        );
      }
    }
    for (const [name, child] of children) {
      const timeout =
        name === "flaky-test"
          ? /^ {4}timeout-minutes: \$\{\{ contains\(inputs\.flakyRunners, 'e2e'\) && 360 \|\| 60 \}\}$/m
          : /^ {4}timeout-minutes: \d+$/m;
      assert.match(child, timeout, name);
      assert.match(
        child,
        /^ {4}outputs:\n {6}result: \$\{\{ job\.status \}\}$/m,
        name,
      );
      assert.ok(
        workflow.includes(
          `      ${name}:\n        value: \${{ jobs.${name}.outputs.result || 'skipped' }}\n`,
        ),
        name,
      );
      if (flags.length > 1)
        assert.ok(child.includes(`    if: inputs.${table[id][name]}\n`), name);
      else assert.doesNotMatch(child, /^ {4}if:/m, name);
    }
  }
}

for (const [name, lineEnding] of lineEndings) {
  const main = ciWorkflow.replaceAll("\n", lineEnding);

  test(`CI aggregate assertions reject missing calls and missing child results (${name})`, () => {
    assert.throws(
      () =>
        assertWorkflowAggregates(main.replace(`        go,${lineEnding}`, "")),
      { code: "ERR_ASSERTION" },
    );
    assert.throws(
      () =>
        assertWorkflowAggregates(main, (id) =>
          reusableWorkflow(id).replace(
            "jobs.go-test.outputs.result",
            "jobs.go-vet.outputs.result",
          ),
        ),
      { code: "ERR_ASSERTION" },
    );
  });

  test(`CI aggregate assertions require every child to report its result and set a timeout (${name})`, () => {
    for (const quote of ["", '"', "'"]) {
      for (const header of ["", " # extra", "  "]) {
        const child = `  ${quote}extra-job${quote}:${header}\n    if: inputs.go\n    outputs:\n      result: \${{ job.status }}\n`;
        const read = (timeout) => (id) =>
          id !== "go"
            ? reusableWorkflow(id)
            : reusableWorkflow(id).replace(
                "permissions:\n",
                "      extra-job:\n        value: ${{ jobs.extra-job.outputs.result || 'skipped' }}\npermissions:\n",
              ) +
              child +
              (timeout ? "    timeout-minutes: 5\n" : "");
        assert.throws(() => assertWorkflowAggregates(main, read(true)), {
          code: "ERR_ASSERTION",
        });
        const wired = main.replace('"go": {', '"go": {"extra-job": "go", ');
        const outputs = {
          ...expectedJobOutputs,
          go: { ...expectedJobOutputs.go, "extra-job": "go" },
        };
        assertWorkflowAggregates(wired, read(true), outputs);
        assert.throws(
          () => assertWorkflowAggregates(wired, read(false), outputs),
          { code: "ERR_ASSERTION" },
        );
      }
    }
  });
}

for (const [name, lineEnding] of lineEndings) {
  const main = ciWorkflow.replaceAll("\n", lineEnding);

  test(`CI aggregate assertions cover every supported job ID (${name})`, () => {
    for (const id of ["Verify_Linux", "_verify2"]) {
      const call = [
        `  ${id}:`,
        "    needs: changes",
        "    if: needs.changes.outputs.go == 'true'",
        `    uses: ./.github/workflows/ci-${id}.yml`,
        "    with:",
        "      base: ${{ needs.changes.outputs.base }}",
        "      head: ${{ needs.changes.outputs.head }}",
        "",
      ].join(lineEnding);
      const child = [
        "on:",
        "  workflow_call:",
        "    outputs:",
        "      Child_Job:",
        "        value: ${{ jobs.Child_Job.outputs.result || 'skipped' }}",
        "jobs:",
        "  Child_Job:",
        "    runs-on: ubuntu-latest",
        "    timeout-minutes: 5",
        "    outputs:",
        "      result: ${{ job.status }}",
        "",
      ].join("\n");
      const read = (workflow) =>
        workflow === id ? child : reusableWorkflow(workflow);
      const added = main.replace("  ci-result:", `${call}  ci-result:`);
      // The job is in neither `ci-result.needs` nor `job_outputs`.
      assert.throws(() => assertWorkflowAggregates(added, read), {
        code: "ERR_ASSERTION",
      });
      const wired = added
        .replace(
          `        licenses,${lineEnding}`,
          `        licenses,${lineEnding}        ${id},${lineEnding}`,
        )
        .replace('"static": {', `"${id}": {"Child_Job": "go"}, "static": {`);
      assertWorkflowAggregates(wired, read, {
        ...expectedJobOutputs,
        [id]: { Child_Job: "go" },
      });
    }
  });
}

function ciResultScript(jobs) {
  const step =
    /^ {6}- name: Check validation results\n((?: {8}.*\n|\n)*)/m.exec(
      jobs.get("ci-result"),
    );
  assert.ok(step, "ci-result has no Check validation results step");
  const run = /^ {8}run: \|\n((?: {10}.*\n|\n)+)/m.exec(step[1]);
  assert.ok(run, "Check validation results has no run block");
  return run[1].replace(/^ {10}/gm, "");
}

function assertCiResult(script, needs, status, label) {
  const dir = mkdtempSync(join(tmpdir(), "ci-result-"));
  try {
    const summary = join(dir, "summary.md");
    const result = spawnSync(
      "bash",
      ["--noprofile", "--norc", "-eo", "pipefail", "-c", script],
      {
        cwd: dir,
        encoding: "utf8",
        env: {
          ...process.env,
          BASH_ENV: "",
          NEEDS_RESULTS: JSON.stringify(needs),
          VALIDATION_REVISION: "fixture-revision",
          GITHUB_STEP_SUMMARY: summary,
        },
      },
    );
    if (result.error) {
      throw result.error;
    }
    assert.equal(
      result.status,
      status,
      `${label}\n${result.stdout}${result.stderr}`,
    );
    assert.equal(
      readFileSync(summary, "utf8").trimEnd().split("\n").at(-1),
      status === 0 ? "CI result: success" : "CI result: failure",
      label,
    );
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

// The GitHub-hosted Ubuntu runner provides Bash and jq.
test("CI aggregate passes only successful or unselected skipped jobs", (t) => {
  for (const command of ["bash", "jq"]) {
    const { error } = spawnSync(command, ["--version"]);
    if (error?.code === "ENOENT") {
      t.skip(`${command} is not installed`);
      return;
    }
    if (error) {
      throw error;
    }
  }
  const jobs = workflowJobs();
  const script = ciResultScript(jobs);
  const table = ciResultTable(jobs);
  const needs = { changes: { result: "success", outputs: {} } };
  for (const [id, children] of Object.entries(table)) {
    needs[id] = { result: "success", outputs: {} };
    for (const [name, flag] of Object.entries(children)) {
      needs[id].outputs[name] = "success";
      needs.changes.outputs[flag] = "true";
    }
  }
  assertCiResult(script, needs, 0, "all jobs succeeded");
  for (const [id, children] of Object.entries(table)) {
    const skipped = structuredClone(needs);
    skipped[id] = { result: "skipped", outputs: {} };
    for (const flag of Object.values(children))
      skipped.changes.outputs[flag] = "false";
    assertCiResult(
      script,
      skipped,
      id === "static" ? 1 : 0,
      `${id} unselected`,
    );
    for (const result of ["skipped", "failure", "cancelled"]) {
      assertCiResult(
        script,
        { ...needs, [id]: { ...needs[id], result } },
        1,
        `${id} ${result}`,
      );
    }
    for (const name of Object.keys(children)) {
      const incomplete = structuredClone(needs);
      delete incomplete[id].outputs[name];
      assertCiResult(script, incomplete, 1, `${name} missing`);
      incomplete[id].outputs[name] = "skipped";
      assertCiResult(script, incomplete, 1, `${name} skipped`);
    }
  }
  for (const platformOnly of [true, false]) {
    const partial = structuredClone(needs);
    for (const id of ["go", "rust"]) {
      for (const [name, flag] of Object.entries(table[id])) {
        if (flag.endsWith("Platforms") === platformOnly) continue;
        partial.changes.outputs[flag] = "false";
        partial[id].outputs[name] = "skipped";
      }
    }
    assertCiResult(
      script,
      partial,
      0,
      platformOnly ? "scheduled platforms" : "main push",
    );
  }
  assertCiResult(
    script,
    { ...needs, extra: { result: "success" } },
    1,
    "extra call",
  );
  const { go: _omitted, ...missing } = needs;
  assertCiResult(script, missing, 1, "missing call");
  needs.changes.result = "failure";
  assertCiResult(script, needs, 1, "failed planner");
});

// The protos job runs the protobuf drift and breaking-change checks with the
// planner's comparison base. Pull requests compare the merge commit with its
// merge parent; other events may use an older base and keep full history.
test("CI workflow checks protobuf schemas in the protos job", () => {
  const jobs = validationJobs();
  assert.doesNotMatch(jobs.get("go-test"), /scripts\/protos\.sh/);
  const protosJob = jobs.get("protos");
  assert.match(
    protosJob,
    /^ {10}fetch-depth: \$\{\{ github\.event_name == 'pull_request' && 2 \|\| 0 \}\}$/m,
  );
  assert.match(protosJob, /scripts\/protos\.sh check/);
  assert.match(protosJob, /scripts\/protos\.sh breaking "\$COMPARISON_BASE"/);
  assert.match(protosJob, /COMPARISON_BASE: \$\{\{ inputs\.base \}\}/);
});

test("the protobuf step skips compatibility only for the built-in empty tree", (t) => {
  const step =
    /^ {6}- name: Check protobuf schemas and generated Go and TypeScript bindings\n((?: {8}.*\n|\n)*)/m.exec(
      validationJobs().get("protos"),
    );
  assert.ok(step, "protos has no schema and bindings check");
  const run = /^ {8}run: \|\n((?: {10}.*\n|\n)+)/m.exec(step[1]);
  assert.ok(run, "protobuf schema and bindings check has no run block");
  const script = run[1].replace(/^ {10}/gm, "");
  const cwd = mkdtempSync(join(tmpdir(), "ci-protos-base-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const env = isolateGitEnvironment({ ...process.env });
  const git = (...args) =>
    execFileSync("git", args, { cwd, env, encoding: "utf8" }).trim();
  git("init", "--quiet");
  git(
    "-c",
    "user.name=CI fixture",
    "-c",
    "user.email=fixture@example.invalid",
    "-c",
    "core.hooksPath=.no-hooks",
    "commit",
    "--quiet",
    "--allow-empty",
    "-m",
    "base",
  );
  const base = git("rev-parse", "HEAD");
  mkdirSync(join(cwd, "scripts/ci"), { recursive: true });
  copyFileSync(
    join(root, "scripts/ci/empty-comparison.mjs"),
    join(cwd, "scripts/ci/empty-comparison.mjs"),
  );
  writeFileSync(
    join(cwd, "scripts/protos.sh"),
    '#!/bin/bash\nprintf "%s\\n" "$*"\n',
    {
      mode: 0o755,
    },
  );
  const summary = join(cwd, "summary");
  const cases = [
    { base, args: `check\nbreaking ${base}\n` },
    { base: emptyTreeSha(cwd), args: "check\n", skip: true },
    { base: "a".repeat(40), error: "is not a commit in this checkout" },
    { base: "HEAD", error: "must be a full commit SHA" },
    { base: "", error: "must be a full commit SHA" },
  ];
  for (const fixture of cases) {
    writeFileSync(summary, "");
    const result = spawnSync("bash", ["-c", script], {
      cwd,
      encoding: "utf8",
      env: {
        ...env,
        BASH_ENV: "",
        COMPARISON_BASE: fixture.base,
        GITHUB_STEP_SUMMARY: summary,
      },
    });
    if (result.error) throw result.error;
    assert.equal(result.status, fixture.error ? 1 : 0, result.stderr);
    assert.equal(result.stdout, fixture.args ?? "check\n");
    if (fixture.error)
      assert.ok(result.stderr.includes(fixture.error), result.stderr);
    assert.equal(
      readFileSync(summary, "utf8"),
      fixture.skip
        ? "Protobuf breaking-change check: skipped, empty-tree comparison has no prior schemas\n"
        : "",
    );
  }
});

// Read-only text check: each Rust check runs in its own job. The formatting
// job installs only rustfmt and no build packages; the clippy and test jobs
// build the workspace with the Rust cache.
test("CI workflow runs each Rust check in its own job", () => {
  const jobs = validationJobs();
  const fmtJob = jobs.get("rust-fmt");
  assert.match(fmtJob, /^\s+run: cargo fmt --all --check$/m);
  assert.match(fmtJob, /--profile minimal --component rustfmt$/m);
  assert.doesNotMatch(fmtJob, /libgtk-4-dev|rust-cache|cargo (clippy|test)/);
  const clippyJob = jobs.get("rust-clippy");
  assert.match(
    clippyJob,
    /^\s+run: cargo clippy --workspace --all-targets --locked -- -D warnings$/m,
  );
  const testJob = jobs.get("rust-test");
  assert.match(testJob, /^\s+run: cargo test --workspace --locked$/m);
  for (const job of [clippyJob, testJob]) {
    assert.match(job, /libgtk-4-dev/);
    assert.match(job, /Swatinem\/rust-cache@[0-9a-f]{40}/);
    assert.match(job, /CEF_PATH=\$HOME\/\.cache\/cef/);
    assert.match(job, /^ {10}cache-directories: ~\/\.cache\/cef$/m);
    assert.match(
      job,
      /^ {10}save-if: \$\{\{ github\.event_name == 'push' && github\.ref == 'refs\/heads\/main' \}\}$/mu,
    );
  }
  // The repeated Rust tests restore the cache of the test job and never save.
  const flakyJob = jobs.get("flaky-test");
  assert.match(flakyJob, /^ {10}shared-key: rust-test$/m);
  assert.match(flakyJob, /^ {10}cache-directories: ~\/\.cache\/cef$/m);
  assert.match(flakyJob, /^ {10}save-if: false$/m);
});

test("nightly Rust restores the platform CI caches before testing and never saves", () => {
  const nightly = readFileSync(
    join(root, ".github/workflows/nightly-tests.yml"),
    "utf8",
  );
  const rustJob = workflowJobs(nightly).get("rust");
  const steps = rustJob.split(/^ {6}- /m);
  const cacheStep = steps.findIndex((step) =>
    step.includes("uses: Swatinem/rust-cache@"),
  );
  const testStep = steps.findIndex((step) =>
    step.includes(
      "run: bash scripts/ci/repeat-tests.sh cargo test --workspace --locked --no-fail-fast",
    ),
  );
  assert.ok(cacheStep > 0, "Nightly Rust must restore the CI cache");
  assert.ok(
    testStep > cacheStep,
    "Restore the cache before the repeated tests",
  );

  const cache = steps[cacheStep];
  const pin = cache.match(/Swatinem\/rust-cache@[0-9a-f]{40} # v\S+/u);
  assert.ok(pin, "Pin the Rust cache action");
  const jobs = validationJobs();
  for (const name of ["rust-test", "rust-platforms"]) {
    assert.ok(
      jobs.get(name).includes(pin[0]),
      `Use the ${name} cache action pin`,
    );
  }
  assert.match(
    cache,
    /^ {10}shared-key: \$\{\{ runner\.os == 'Linux' && 'rust-test' \|\| format\('\{0\}-rust-platforms', matrix\.runner\) \}\}$/mu,
  );
  assert.match(cache, /^ {10}cache-directories: ~\/\.cache\/cef$/mu);
  assert.match(cache, /^ {10}save-if: false$/mu);
});

// Read-only text check: each Go check runs in its own job. Only the test job
// starts Postgres and installs the workspace dependencies that the OwnSand
// end-to-end suite needs, and only it uses the Linux `go.sum` Go cache.
test("CI workflow runs each Go check in its own job", () => {
  const jobs = validationJobs();
  const fmtJob = jobs.get("go-fmt");
  assert.match(fmtJob, /gofmt -l/);
  assert.match(fmtJob, /^\s+cache: false$/m);
  const vetJob = jobs.get("go-vet");
  assert.match(vetJob, /^\s+run: go vet \.\/\.\.\.$/m);
  assert.match(vetJob, /^\s+cache: false$/m);
  assert.match(vetJob, /golangci\/golangci-lint-action@[0-9a-f]{40} # v/);
  assert.match(vetJob, /^\s+skip-cache: true$/m);
  const testJob = jobs.get("go-test");
  assert.match(testJob, /^ {6}fail-fast: false$/m);
  assert.match(testJob, /race detector\n +if: matrix.shard == 'gateway'/);
  assert.match(
    testJob,
    /- name: Test Go module\n +if: matrix.shard != 'gateway'/,
  );
  assert.match(testJob, /^\s+cache: false$/m);
  assert.match(testJob, /prefix="go-test-\$\{race\}\$RUNNER_OS-/);
  assert.match(
    testJob,
    /if \[\[ "\$SHARD" == gateway \]\]; then\n +race="race-"/,
  );
  assert.match(testJob, /^ {4}services:\n {6}postgres:$/m);
  assert.match(testJob, /^\s+OWNSAND_E2E: "1"$/m);
  for (const step of [
    "uses: pnpm/action-setup@",
    "uses: actions/setup-node@",
    "run: pnpm install --frozen-lockfile --ignore-scripts",
  ]) {
    assert.ok(
      testJob.includes(`- if: matrix.shard == 'ownsand'\n        ${step}`),
      step,
    );
  }
  for (const job of [fmtJob, vetJob]) {
    assert.doesNotMatch(job, /services:|go test|pnpm install/);
  }
});

function goTestRunner(job, packages) {
  const step = job
    .split("      - name: Test Go module\n")[1]
    .split("      - name:")[0];
  const script = step.split("        run: |\n")[1];
  assert.match(step, /SHARD: \$\{\{ matrix\.shard \}\}/);
  return (shard, listStatus = 0, testStatus = 0) =>
    spawnSync(
      "bash",
      [
        "-c",
        `
      go() {
        case "$1" in
          list) printf '%s\\n' "$PACKAGES"; return "$LIST_STATUS" ;;
          test) printf '%s\\n' "$@"; return "$TEST_STATUS" ;;
          *) exit 99 ;;
        esac
      }
      ${script}`,
      ],
      {
        encoding: "utf8",
        env: {
          ...process.env,
          BASH_ENV: "",
          SHARD: shard,
          PACKAGES: packages.join("\n"),
          LIST_STATUS: String(listStatus),
          TEST_STATUS: String(testStatus),
        },
      },
    );
}

test("Linux Go jobs test each package once and propagate errors", (t) => {
  if (spawnSync("bash", ["--version"]).error?.code === "ENOENT")
    return t.skip("bash is not installed");
  const job = validationJobs().get("go-test");
  const prefix = "github.com/delinoio/mono/";
  const groups = {
    core: ["cmds/ownsand-agent", "new/pkg"],
    ownsand: [
      "servers/ownsand-api",
      "servers/ownsand-api/cmd/ownsand-api",
      "servers/ownsand-api/e2e",
      "servers/ownsand-api/internal/api-next",
    ],
    "ownsand-api": [
      "servers/ownsand-api/internal/api",
      "servers/ownsand-api/internal/api/subpackage",
    ],
    sandrun: [
      "servers/sandrun-api",
      "servers/sandrun-api/internal/api",
      "servers/sandrun-api/internal/github",
      "servers/sandrun-api/internal/layers-next",
    ],
    "sandrun-layers": [
      "servers/sandrun-api/internal/layers",
      "servers/sandrun-api/internal/layers/subpackage",
    ],
    servers: [
      "servers/accounts-api/internal/billing",
      "servers/ownsand-api-next",
      "servers/sandrun-api-next",
    ],
  };
  const packages = Object.values(groups)
    .flat()
    .map((path) => prefix + path);
  const run = goTestRunner(job, packages);
  const shards = /shard:\s*\[([^\]]+)\]/
    .exec(job)[1]
    .split(",")
    .map((shard) => shard.trim())
    .filter(Boolean);
  // The gateway shard runs the Gateway race tests, not a group of packages:
  // its package step is skipped, so no package belongs to it.
  assert.deepEqual(shards, [...Object.keys(groups), "gateway"]);
  for (const shard of Object.keys(groups)) {
    const result = run(shard);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.stdout.trim().split("\n").slice(1), [
      "test",
      "-count=1",
      "-timeout=15m",
      ...groups[shard].map((path) => prefix + path),
    ]);
  }
  assert.equal(run("unknown").status, 1);
  assert.equal(run("core", 3).status, 3);
  assert.equal(run("servers", 0, 4).status, 4);
});

test("platform Go jobs split the full suite and propagate errors", (t) => {
  if (spawnSync("bash", ["--version"]).error?.code === "ENOENT")
    return t.skip("bash is not installed");
  const job = validationJobs().get("go-platforms");
  const prefix = "github.com/delinoio/mono/";
  const agent = [
    prefix + "cmds/ownsand-agent",
    prefix + "cmds/ownsand-agent/internal/agent",
  ];
  const other = [
    prefix + "cmds/ownsand-agent-next",
    prefix + "go/sandrun",
    prefix + "new/pkg",
  ];
  const all = [...agent, ...other];
  const run = goTestRunner(job, all);
  for (const [shard, packages] of Object.entries({ agent, other, all })) {
    const result = run(shard);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.stdout.trim().split("\n").slice(1), [
      "test",
      "-count=1",
      ...packages,
    ]);
    assert.equal(run(shard, 3).status, 3);
    assert.equal(run(shard, 0, 4).status, 4);
  }
  assert.equal(goTestRunner(job, other)("agent").status, 1);
  assert.equal(goTestRunner(job, agent)("other").status, 1);
});

test("platform Go vet checks the alternate architecture and propagates errors", (t) => {
  if (spawnSync("bash", ["--version"]).error?.code === "ENOENT")
    return t.skip("bash is not installed");
  const job = validationJobs().get("go-platforms");
  const step = job
    .split(
      "      - name: Vet the other build configurations of the host OS\n",
    )[1]
    .split("      - name:")[0];
  const script = step.split("        run: |\n")[1];
  const dir = mkdtempSync(join(tmpdir(), "platform-go-vet-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const summary = join(dir, "summary.md");

  function run(os, nativeArch, failCgo = "") {
    writeFileSync(summary, "");
    const result = spawnSync(
      "bash",
      [
        "-eo",
        "pipefail",
        "-c",
        `
        unset GOARCH CGO_ENABLED
        go() {
          case "$*" in
            'env GOARCH') printf '%s\\n' "\${GOARCH:-$NATIVE_ARCH}" ;;
            'vet ./...')
              printf '%s/%s\\n' "\${GOARCH:-$NATIVE_ARCH}" "\${CGO_ENABLED-unset}"
              if [[ "\${CGO_ENABLED-unset}" == "$FAIL_CGO" ]]; then return 42; fi
              ;;
            *) return 99 ;;
          esac
        }
        ${script}`,
      ],
      {
        cwd: root,
        encoding: "utf8",
        env: {
          ...process.env,
          BASH_ENV: "",
          RUNNER_OS: os,
          GITHUB_STEP_SUMMARY: summary,
          NATIVE_ARCH: nativeArch,
          FAIL_CGO: failCgo,
        },
      },
    );
    if (result.error) throw result.error;
    return { ...result, summary: readFileSync(summary, "utf8") };
  }

  for (const [nativeArch, alternateArch] of [
    ["arm64", "amd64"],
    ["amd64", "arm64"],
  ]) {
    const result = run("macOS", nativeArch);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout, `${alternateArch}/1\n${alternateArch}/0\n`);
    assert.equal(
      result.summary,
      `Other architecture vetted: ${alternateArch}\n`,
    );
  }

  const firstFailure = run("macOS", "arm64", "1");
  assert.equal(firstFailure.status, 42, firstFailure.stderr);
  assert.equal(firstFailure.stdout, "amd64/1\n");
  assert.equal(firstFailure.summary, "");

  const secondFailure = run("macOS", "arm64", "0");
  assert.equal(secondFailure.status, 42, secondFailure.stderr);
  assert.equal(secondFailure.stdout, "amd64/1\namd64/0\n");
  assert.equal(secondFailure.summary, "");

  const windows = run("Windows", "amd64");
  assert.equal(windows.status, 0, windows.stderr);
  assert.equal(windows.stdout, "arm64/unset\n");
  assert.equal(windows.summary, "Other architecture vetted: arm64\n");
});

// A Postgres-backed test skips, and the job stays green, when a job that runs
// it does not set its database URL. The names come from the Go fixtures, so a
// new service cannot be left out.
test("every job that runs the Go tests sets each test database URL", () => {
  const found = spawnSync(
    "git",
    ["grep", "-hoE", "[A-Z_]+_TEST_DATABASE_URL", "--", "*.go"],
    { cwd: root, encoding: "utf8" },
  );
  assert.equal(found.status, 0, found.stderr);
  const names = [...new Set(found.stdout.split("\n").filter(Boolean))].sort();
  assert.ok(names.includes("SANDCREW_TEST_DATABASE_URL"));
  const nightly = readFileSync(
    join(root, ".github/workflows/nightly-tests.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  // Check each job, not each file: a variable that another job of the same
  // workflow sets does not reach these tests.
  const jobs = new Map([
    ["go-test", validationJobs().get("go-test")],
    ["flaky-test", validationJobs().get("flaky-test")],
    ["nightly go-linux", workflowJobs(nightly).get("go-linux")],
  ]);
  const url = "postgres://postgres:ci@127.0.0.1:5432/postgres?sslmode=disable";
  for (const [job, text] of jobs) {
    // The repeat job can leave a URL empty when it runs no Go test.
    const values = [
      url,
      `\${{ contains(inputs.flakyRunners, 'go') && '${url}' || '' }}`,
    ];
    assert.deepEqual(
      names.filter(
        (name) =>
          !values.some((value) =>
            text.includes(`\n          ${name}: ${value}\n`),
          ),
      ),
      [],
      job,
    );
  }
});

test("the repeat job runs both test groups against the planned comparison", () => {
  const jobs = validationJobs();
  const job = jobs.get("flaky-test");
  assert.match(job, /^ +fail-fast: true$/m);
  assert.ok(
    job.includes(
      "batch: ${{ fromJSON((contains(inputs.flakyRunners, 'e2e') || contains(inputs.flakyRunners, 'rstest') || contains(inputs.flakyRunners, 'node') || contains(inputs.flakyRunners, 'rust')) && '[1,2,3,4,5,6,7,8,9,10]' || contains(inputs.flakyRunners, 'go') && '[1,2,3,4]' || '[1]') }}",
    ),
  );
  assert.ok(
    job.includes("FLAKY_BATCH: ${{ matrix.batch }}/${{ strategy.job-total }}"),
  );
  assert.match(job, /^ {4}services:\n {6}postgres:$/m);
  assert.match(
    workflowJobs().get("changes"),
    /^ {6}flakyRunners: \$\{\{ steps\.plan\.outputs\.flakyRunners \}\}$/m,
  );
  assert.match(job, /^ {10}fetch-depth: 2$/m);
  for (const name of ["base", "head"]) {
    assert.ok(job.includes(`CI_${name.toUpperCase()}: \${{ inputs.${name} }}`));
  }
  assert.match(job, /^ +run: node scripts\/ci\/flaky-test\.mjs$/m);
  assert.match(job, /^ +run: node scripts\/ci\/flaky-test\.mjs --browser$/m);
  // The launcher tests time the real server build, so it runs before them.
  assert.match(
    job,
    /^ {8}if: contains\(inputs\.flakyRunners, 'node'\)\n {8}run: go build \.\/servers\/\.\.\.\n[\s\S]*run: node scripts\/ci\/flaky-test\.mjs$/m,
  );
  assert.doesNotMatch(job, /continue-on-error:/);
});

// Read-only text check: setup-go saves its cache from every ref, so no job
// enables it. Each job that uses the Go cache restores it in every run and
// saves it only on main, like the Rust jobs, so pull requests do not save
// entries that evict the main caches.
test("CI workflow saves the Go cache only on main", () => {
  const jobs = validationJobs();
  for (const [name, job] of jobs) {
    if (job.includes("actions/setup-go@")) {
      assert.doesNotMatch(job, /^\s+cache: true$/m, name);
    }
  }
  for (const name of ["go-test", "protos", "go-platforms"]) {
    const job = jobs.get(name);
    assert.match(job, /actions\/cache\/restore@[0-9a-f]{40} # v/, name);
    assert.match(job, /^\s+go env GOCACHE GOMODCACHE$/m, name);
    const save = job.indexOf("actions/cache/save@");
    assert.notEqual(save, -1, name);
    assert.match(job, /actions\/cache\/save@[0-9a-f]{40} # v/, name);
    const condition = job
      .slice(0, save)
      .match(/^\s+if: (.*)$/gm)
      .at(-1);
    if (name === "go-test")
      assert.match(
        condition,
        /if: \(matrix\.shard == 'core' \|\| matrix\.shard == 'gateway'\) && github\.ref/,
      );
    else assert.match(condition, /if: github\.ref/);
    assert.match(
      condition,
      /github\.ref == 'refs\/heads\/main' && steps\.go-cache\.outputs\.cache-hit != 'true'$/,
      name,
    );
  }
});

// Read-only text check: setup-node saves its cache from every ref that misses
// the key, so no job enables it. Each job that installs the workspace restores
// the pnpm store first, and only the changesets job saves it, on main.
test("CI workflow saves the pnpm store only in the changesets job on main", () => {
  const nightly = readFileSync(
    join(root, ".github/workflows/nightly-tests.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  const key =
    "pnpm-store-${{ runner.os }}-${{ runner.arch }}-${{ hashFiles('pnpm-lock.yaml') }}";
  const restoreKeys =
    "          restore-keys: pnpm-store-${{ runner.os }}-${{ runner.arch }}-\n";
  const cacheStep = (action) =>
    new RegExp(
      `uses: actions/cache/${action}@[0-9a-f]{40} # v[\\d.]+\n +with:\n +path: \\$\\{\\{ steps\\.pnpm-store\\.outputs\\.path \\}\\}\n +key: (.*)\n`,
    );
  const jobs = validationJobs();
  jobs.set("nightly go-linux", workflowJobs(nightly).get("go-linux"));
  for (const [name, job] of jobs) {
    assert.doesNotMatch(job, /^\s+cache: ["']?pnpm\b/m, name);
    // The Go cache steps use other step IDs, so they do not match.
    const saver = name === "changesets";
    assert.equal(cacheStep("save").test(job), saver, name);
    const install = job.indexOf("run: pnpm install --frozen-lockfile");
    // The native builds install the workspace without a cache.
    if (install === -1 || name.startsWith("delidev-") || name === "lino-build")
      continue;
    const restore = cacheStep("restore").exec(job);
    assert.ok(restore, name);
    assert.ok(restore.index < install, name);
    assert.equal(restore[1], key, name);
    // A store that starts from an older entry keeps its unused packages, so
    // the job that saves the store restores only the exact key.
    assert.equal(job.includes(restoreKeys), !saver, name);
  }
  const changesets = jobs.get("changesets");
  const save = cacheStep("save").exec(changesets);
  assert.equal(save[1], key);
  assert.ok(
    changesets.indexOf("run: pnpm install --frozen-lockfile") < save.index,
  );
  assert.equal(
    changesets
      .slice(0, save.index)
      .match(/^\s+if: (.*)$/gm)
      .at(-1)
      .trim(),
    "if: github.ref == 'refs/heads/main' && steps.pnpm-cache.outputs.cache-hit != 'true'",
  );
  const nightlyWorkspace = workflowJobs(nightly).get("workspace");
  assert.match(
    nightlyWorkspace,
    /- \*pnpm-store\n +- \*pnpm-cache\n +- \*install\n/,
  );
});

// Read-only text check: the platform jobs run the Go and Rust checks on macOS
// and Windows runners, check out the repository line endings on Windows and
// keep the Go suite without the Linux-only Postgres service.
test("CI workflow runs the Go and Rust checks on macOS and Windows", () => {
  const jobs = validationJobs();
  const goJob = jobs.get("go-platforms");
  const rustJob = jobs.get("rust-platforms");
  for (const job of [goJob, rustJob]) {
    assert.match(job, /^ {6}fail-fast: false$/m);
    assert.match(job, /^\s+runner: macos-latest$/m);
    assert.match(job, /^\s+runner: windows-latest$/m);
    assert.match(job, /^ {4}runs-on: \$\{\{ matrix\.runner \}\}$/m);
    assert.match(job, /^\s+run: git config --global core\.autocrlf false$/m);
    const lineEndings = job.indexOf("core.autocrlf false");
    assert.ok(lineEndings < job.indexOf("actions/checkout@"));
  }
  assert.match(goJob, /platform: \[macOS, Windows\]/);
  assert.ok(
    goJob.includes(
      `fromJSON(github.ref == 'refs/heads/main' && '["all"]' || '["agent","other"]')`,
    ),
  );
  assert.match(goJob, /Vet Go module\n +if: matrix\.shard != 'other'/);
  assert.match(
    goJob,
    /Vet the other build configurations of the host OS\n +if: matrix\.shard != 'other'/,
  );
  assert.match(goJob, /shard: \$\{\{ fromJSON/);
  assert.match(
    goJob,
    /if: \$\{\{ !cancelled\(\) && steps\.go-cache\.outcome == 'success' \}\}/,
  );
  assert.match(goJob, /^\s+run: go vet \.\/\.\.\.$/m);
  assert.match(
    goJob,
    /GOARCH="\$other_arch" CGO_ENABLED=1 go vet \.\/\.\.\.$/m,
  );
  assert.doesNotMatch(goJob, /services:|OWNSAND_E2E: "1"/);
  assert.match(
    rustJob,
    /^\s+run: cargo clippy --workspace --all-targets --locked -- -D warnings$/m,
  );
  assert.match(rustJob, /^\s+run: cargo test --workspace --locked$/m);
  assert.match(rustJob, /Swatinem\/rust-cache@[0-9a-f]{40}/);
  assert.match(rustJob, /^\s+key: \$\{\{ matrix\.runner \}\}$/m);
  assert.match(rustJob, /cygpath -w "\$cef_path"/);
});

test("formatting, tooling and pending changesets run in separate jobs", () => {
  const jobs = validationJobs();
  assert.match(
    jobs.get("changes"),
    /^ {6}fixtureTests: \$\{\{ steps\.plan\.outputs\.fixtureTests \}\}$/m,
  );
  assert.match(jobs.get("changesets"), /^ {10}fetch-depth: 0$/m);
  const tooling = jobs.get("tooling");
  assert.match(tooling, /FIXTURE_TESTS: \$\{\{ inputs\.fixtureTests \}\}/);
  assert.match(tooling, /node --test "\${tests\[@\]}"/);
  assert.doesNotMatch(tooling, /run: pnpm test$/m);
  for (const [id, command] of [
    ["format", "run: pnpm format:check"],
    ["tooling", "pnpm test:tooling"],
    ["changesets", "run: scripts/ci/validate-changesets.sh"],
  ]) {
    const owners = [...jobs].filter(([, body]) => body.includes(command));
    assert.deepEqual(
      owners.map(([name]) => name),
      [id],
      command,
    );
  }
});

// Pull requests compare the merge commit with its merge parent, so a depth-2
// fetch has every commit that the planner, formatter, protos and repeat jobs
// read. The scheduled planner only compares HEAD with itself.
test("CI checkouts fetch the commits needed for each comparison", () => {
  const jobs = validationJobs();
  const pullRequestDepth = "github.event_name == 'pull_request' && 2 || 0";
  assert.ok(
    jobs
      .get("changes")
      .includes(
        `fetch-depth: \${{ github.event_name == 'schedule' && 1 || ${pullRequestDepth} }}`,
      ),
  );
  for (const name of ["format", "protos"]) {
    assert.ok(
      jobs.get(name).includes(`fetch-depth: \${{ ${pullRequestDepth} }}`),
      name,
    );
  }
  assert.match(jobs.get("flaky-test"), /^ {10}fetch-depth: 2$/m);
  assert.match(jobs.get("changesets"), /^ {10}fetch-depth: 0$/m);
});

// Read-only text check: the workspace-packages and workspace-servers filters
// are complements, so together they select every workspace package.
test("CI workflow runs every workspace package in the workspace jobs", () => {
  const jobs = validationJobs();
  // Two tasks at a time: the test suites run several times slower when they
  // all share the runner.
  const packages = jobs.get("workspace-packages");
  assert.match(
    packages,
    /^\s+run: pnpm exec turbo run build lint typecheck test --continue --concurrency=2 '--filter=!\.\/servers\/\*'$/m,
  );
  // The oss-servers/gateway packaging and dev tests run Go, so this job
  // restores the go-test module cache and never saves it.
  assert.match(packages, /^\s+go env GOCACHE GOMODCACHE$/m);
  assert.match(packages, /actions\/cache\/restore@[0-9a-f]{40} # v/);
  assert.doesNotMatch(packages, /actions\/cache\/save@/);
  // The accounts-api launcher tests build the real server within a time limit,
  // so the build step must fill the Go build cache before the launcher tests.
  assert.match(
    jobs.get("workspace-servers"),
    /^\s+id: build\n(?:\s+#.*\n)*\s+run: pnpm exec turbo run build --continue '--filter=\.\/servers\/\*'\n\s+- name: .*\n(?:\s+#.*\n)*\s+if: \$\{\{ !cancelled\(\) && steps\.build\.outcome != 'skipped' \}\}\n\s+run: pnpm exec turbo run test:launcher --continue --concurrency=2 '--filter=\.\/servers\/\*'$/m,
  );
});

// The workspace-servers job skips the `lint`, `typecheck` and `test` tasks of
// the server packages, because the go-vet and go-test jobs run the same Go
// checks. A server package therefore must not add another check to them.
test("server packages have no check that CI skips", () => {
  const servers = readdirSync(join(root, "servers"), { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => join(root, "servers", entry.name, "package.json"))
    .filter((manifest) => existsSync(manifest));
  assert.notEqual(servers.length, 0);
  for (const manifest of servers) {
    const { scripts } = JSON.parse(readFileSync(manifest, "utf8"));
    assert.equal(scripts.lint, "go vet ./...", manifest);
    assert.equal(scripts.typecheck, undefined, manifest);
    assert.deepEqual(
      scripts.test.split(" && ").sort(),
      ["go test -count=1 ./...", "pnpm run test:launcher"],
      manifest,
    );
    assert.match(scripts["test:launcher"], /^node --test /, manifest);
  }
});

function assertServerArtifactWiring(repoRoot, workflow) {
  const jobs = workflowJobs(workflow);
  const build = jobs.get("build-servers");
  assert.ok(build, "Deploy workflow has no build-servers job");
  const deploy = jobs.get("deploy-servers");
  assert.ok(deploy, "Deploy workflow has no deploy-servers job");
  const selection = deploy.indexOf(
    "run: scripts/ci/select-deploy-artifacts.sh servers",
  );
  const validation = deploy.indexOf(
    "- name: Check that every server archive was downloaded",
  );
  assert.ok(selection >= 0 && validation > selection);
  const steps = deploy.split(/^ {6}- /mu);
  const outputs = build.match(/^ {4}outputs:\n((?: {6}.*\n)*)/mu)?.[1] ?? "";
  const outputLines = outputs.split("\n");
  for (const { dir, manifest } of readWorkspacePackages(repoRoot)) {
    if (![DeployTarget.VPS, DeployTarget.Fly].includes(manifest.deploy?.target))
      continue;
    const image = manifest.name.replace(/^@servers\//u, "");
    assert.ok(
      outputLines.includes(
        `      ${image}: \${{ matrix.server.imageName == '${image}' && steps.server-artifact.outputs.artifact-id || '' }}`,
      ),
      `${dir}/package.json requires a build-servers artifact output for ${image}`,
    );
    const id = `needs.build-servers.outputs['${image}']`;
    const idLine = `          artifact-ids: \${{ ${id} }}`;
    const downloads = steps.filter((step) => step.split("\n").includes(idLine));
    const description = `${dir}/package.json requires an isolated artifact download for ${image}`;
    assert.equal(downloads.length, 1, description);
    const [download] = downloads;
    assert.match(
      download,
      /^ {8}uses: actions\/download-artifact@/mu,
      description,
    );
    const lines = download.split("\n");
    for (const line of [
      `        if: \${{ contains(fromJSON(needs.plan.outputs.servers).*.imageName, '${image}') && ${id} != '' }}`,
      `          path: \${{ runner.temp }}/server-artifacts/${image}`,
      "          github-token: ${{ github.token }}",
      "          run-id: ${{ github.run_id }}",
    ]) {
      assert.ok(lines.includes(line), `${description} with ${line.trim()}`);
    }
    const position = deploy.indexOf(download);
    assert.ok(
      selection < position && position < validation,
      `${description} between selection and validation`,
    );
  }
}

test("the deploy workflow wires each server artifact to an isolated download", () => {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  );
  assertServerArtifactWiring(root, workflow);
});

test("a server package requires both an artifact output and a download step", (t) => {
  const repoRoot = mkdtempSync(join(tmpdir(), "server-artifact-outputs-"));
  t.after(() => rmSync(repoRoot, { recursive: true, force: true }));
  const dir = join(repoRoot, "servers", "fixture-api");
  mkdirSync(dir, { recursive: true });
  writeFileSync(
    join(dir, "package.json"),
    JSON.stringify({
      name: "@servers/fixture-api",
      deploy: { target: DeployTarget.VPS },
    }),
  );
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  );
  assert.throws(
    () => assertServerArtifactWiring(repoRoot, workflow),
    /servers\/fixture-api\/package\.json requires a build-servers artifact output for fixture-api/u,
  );
  const withOutput = workflow.replace(
    /^ {6}accounts-api: .*$/mu,
    "$&\n      fixture-api: ${{ matrix.server.imageName == 'fixture-api' && steps.server-artifact.outputs.artifact-id || '' }}",
  );
  assert.throws(
    () => assertServerArtifactWiring(repoRoot, withOutput),
    /servers\/fixture-api\/package\.json requires an isolated artifact download for fixture-api/u,
  );
});

// Read-only text check: the license job installs what the check reads.
test("CI workflow checks the dependency licenses", () => {
  const job = validationJobs().get("dependency-licenses");
  assert.match(job, /rustup toolchain install/);
  assert.match(job, /^\s+go-version-file: go\.mod$/m);
  assert.match(
    job,
    /run: pnpm install --frozen-lockfile --ignore-scripts\n[^]*\n +run: node scripts\/ci\/dependency-licenses\.mjs\n/,
  );
});

test("dependency audit checks macOS Go code with cgo", () => {
  const jobs = workflowJobs(
    readFileSync(join(root, ".github/workflows/dependency-audit.yml"), "utf8"),
  );
  const linuxJob = jobs.get("go");
  assert.ok(linuxJob, "Expected the Linux Go vulnerability job");
  assert.match(linuxJob, /^    runs-on: ubuntu-latest$/mu);
  assert.match(linuxJob, /for goos in linux windows darwin;/u);

  const darwinJob = jobs.get("go-darwin");
  assert.ok(darwinJob, "Expected the macOS Go vulnerability job");
  assert.match(darwinJob, /^    runs-on: macos-latest$/mu);
  assert.match(darwinJob, /^      CGO_ENABLED: "1"$/mu);
  assert.match(darwinJob, /^      GOARCH: arm64$/mu);
  assert.match(
    darwinJob,
    /go install golang\.org\/x\/vuln\/cmd\/govulncheck@v1\.11\.0/u,
  );
  assert.match(darwinJob, /govulncheck" \.\/\.\.\./u);
});

// Read-only text check: the workflows job lints and audits the workflows with
// pinned tools.
test("CI workflow lints and audits the workflows", () => {
  const workflowsJob = validationJobs().get("workflows");
  assert.match(workflowsJob, /actionlint@v\d+\.\d+\.\d+/);
  assert.match(workflowsJob, /zizmorcore\/zizmor-action@[0-9a-f]{40}/);
});

// Reads the body of the `Record validation result` step of a job: its `if`
// condition, its `env` entries and its `run` script. The workflows are plain
// block YAML, so a line-based reader is enough and adds no dependency.
function summaryStep(job) {
  const header = "      - name: Record validation result\n";
  const start = job.indexOf(header);
  assert.notEqual(start, -1, "Expected a Record validation result step");
  const rest = job.slice(start + header.length);
  const end = rest.search(/^ {6}- /mu);
  const body = (end === -1 ? rest : rest.slice(0, end)).split("\n");
  const condition = body.find((line) => /^ {8}if: /u.test(line));
  const envAt = body.indexOf("        env:");
  assert.notEqual(envAt, -1, "Expected the summary step to set env");
  const env = new Map();
  for (const line of body.slice(envAt + 1)) {
    if (!/^ {10}\S/u.test(line)) break;
    const entry = /^ {10}([A-Z_]+): (.*)$/u.exec(line);
    if (entry) env.set(entry[1], entry[2]);
  }
  const runAt = body.indexOf("        run: |");
  assert.notEqual(runAt, -1, "Expected the summary step to run a script");
  const script = [];
  for (const line of body.slice(runAt + 1)) {
    if (line !== "" && !line.startsWith(" ".repeat(10))) break;
    script.push(line.slice(10));
  }
  return { condition, env, script: script.join("\n") };
}

// Runs the summary script with the given variables and returns the lines that
// it appended to the step summary file.
function renderSummary(script, variables) {
  const dir = mkdtempSync(join(tmpdir(), "workflow-summary-"));
  try {
    const file = join(dir, "summary.md");
    const result = spawnSync("bash", ["-c", script], {
      env: { PATH: process.env.PATH, GITHUB_STEP_SUMMARY: file, ...variables },
      encoding: "utf8",
    });
    assert.equal(result.status, 0, result.stderr);
    return readFileSync(file, "utf8").trimEnd().split("\n");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

const outcomeCases = [
  {
    name: "a failed first check skips the second",
    first: "failure",
    second: "skipped",
    result: "failure",
  },
  {
    name: "a failed second check follows a passed first check",
    first: "success",
    second: "failure",
    result: "failure",
  },
  {
    name: "both checks pass",
    first: "success",
    second: "success",
    result: "success",
  },
  {
    name: "a setup failure skips both checks",
    first: "skipped",
    second: "skipped",
    result: "failure",
  },
];

test("the Rust platform summary reports the outcome of clippy and of the tests", async (t) => {
  const job = validationJobs().get("rust-platforms");
  const step = summaryStep(job);
  assert.equal(step.condition, "        if: always()");
  assert.match(job, /^ {8}id: clippy$/mu);
  assert.match(job, /^ {8}id: rust-test$/mu);
  assert.equal(step.env.get("RESULT"), "${{ job.status }}");
  assert.equal(step.env.get("CLIPPY_OUTCOME"), "${{ steps.clippy.outcome }}");
  assert.equal(step.env.get("TEST_OUTCOME"), "${{ steps.rust-test.outcome }}");
  // The ID of each check must name the step that runs its command.
  assert.match(
    job,
    /id: clippy\n +run: cargo clippy --workspace --all-targets --locked -- -D warnings\n/u,
  );
  assert.match(job, /id: rust-test\n +run: cargo test --workspace --locked\n/u);
  for (const platform of ["macOS", "Windows"]) {
    for (const { name, first, second, result } of outcomeCases) {
      await t.test(`${platform}: ${name}`, () => {
        const lines = renderSummary(step.script, {
          RESULT: result,
          PLATFORM: platform,
          COMPARISON_BASE: "base-rev",
          COMPARISON_HEAD: "head-rev",
          CLIPPY_OUTCOME: first,
          TEST_OUTCOME: second,
        });
        assert.deepEqual(lines, [
          "Comparison: base-rev..head-rev",
          `Platform: ${platform} desktop target`,
          `Commands in the root Cargo workspace: cargo clippy --workspace --all-targets --locked -- -D warnings (${first}); cargo test --workspace --locked (${second})`,
          `Result: ${result}`,
          "Scope: host desktop target only. Tauri bundles, code signing, notarization, Android, iOS, app launch and release acceptance: not performed.",
        ]);
      });
    }
  }
});

test("the workflow validation summary reports the outcome of actionlint and of zizmor", async (t) => {
  const job = validationJobs().get("workflows");
  const step = summaryStep(job);
  assert.equal(step.condition, "        if: always()");
  assert.equal(step.env.get("RESULT"), "${{ job.status }}");
  assert.equal(
    step.env.get("ACTIONLINT_OUTCOME"),
    "${{ steps.actionlint.outcome }}",
  );
  assert.equal(step.env.get("ZIZMOR_OUTCOME"), "${{ steps.zizmor.outcome }}");
  // The ID of each check must name the step that runs it, and neither step
  // gets a condition, so GitHub skips zizmor after an actionlint failure.
  assert.match(
    job,
    /- name: Lint workflows with actionlint\n +id: actionlint\n(?: +#.*\n)* +run: go run github\.com\/rhysd\/actionlint\//u,
  );
  assert.match(
    job,
    /- name: Audit workflows with zizmor\n +id: zizmor\n +uses: zizmorcore\/zizmor-action@/u,
  );
  assert.doesNotMatch(job, /^ {8}if: (?!always\(\)$)/mu);
  for (const { name, first, second, result } of outcomeCases) {
    await t.test(name, () => {
      const lines = renderSummary(step.script, {
        RESULT: result,
        COMPARISON_BASE: "base-rev",
        COMPARISON_HEAD: "head-rev",
        ACTIONLINT_OUTCOME: first,
        ZIZMOR_OUTCOME: second,
      });
      assert.deepEqual(lines, [
        "Comparison: base-rev..head-rev",
        `Commands: go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 with the runner shellcheck (${first}); zizmor 1.32.0 through zizmorcore/zizmor-action v0.8.1 with online audits (${second})`,
        `Result: ${result}`,
      ]);
    });
  }
});

test("nightly browser groups cover every suite without sharing a runner", () => {
  const source = readFileSync(
    join(root, ".github/workflows/nightly-tests.yml"),
    "utf8",
  );
  const runners = [
    ...source.matchAll(/- suite: browser\n +group: (\S+)\n +batch: (\S+)\n/g),
  ].map(([, group, batch]) => `${group} ${batch}`);
  assert.deepEqual(runners, ["console first", "console second", "other all"]);
  const selection = source.match(/case "\$BROWSER_GROUP" in[\s\S]*?esac/)[0];
  for (const [group, expected] of [
    ["console", ["--filter=./apps/console"]],
    ["other", ["--filter=!./apps/console", "--concurrency=1"]],
  ]) {
    const { status, stdout, stderr } = spawnSync(
      "bash",
      ["-eu", "-c", `${selection}\nprintf '%s\\n' "\${filters[@]}"`],
      { env: { ...process.env, BROWSER_GROUP: group }, encoding: "utf8" },
    );
    assert.equal(status, 0, stderr);
    assert.deepEqual(stdout.trim().split("\n"), expected);
  }
});

test("the browser matrix shards the Console once and includes other apps", () => {
  const source = readFileSync(
    join(root, ".github/workflows/ci-e2e.yml"),
    "utf8",
  );
  const matrix = source.split("        suite:\n")[1].split("    runs-on:")[0];
  const suites = [...matrix.matchAll(/^ +- (\S+)$/gm)].map((match) => match[1]);
  const consoleShards = Array.from({ length: 7 }, (_, i) => `console-${i + 1}`);
  assert.deepEqual(suites, [
    ...consoleShards,
    "accounts",
    "delino-docs",
    "other",
  ]);
  const selection = source.match(/case "\$SUITE" in[\s\S]*?esac/)[0];
  for (const suite of suites) {
    const { status, stdout, stderr } = spawnSync(
      "bash",
      [
        "-eu",
        "-c",
        `
      args=()
      ${selection}
      # Bash 3.2 on macOS treats the expansion of an empty array as unbound under
      # -u. Remove the guard when the test no longer has to run on Bash before 4.4.
      printf '%s\\n' "\${filters[@]}" \${args[@]+"\${args[@]}"}
    `,
      ],
      { env: { ...process.env, SUITE: suite }, encoding: "utf8" },
    );
    assert.equal(status, 0, stderr);
    const expected =
      suite === "other"
        ? [
            "--filter=!./apps/console",
            "--filter=!./apps/accounts",
            "--filter=!./apps/delino-docs",
          ]
        : consoleShards.includes(suite)
          ? [
              "--filter=./apps/console",
              "--shard",
              `${consoleShards.indexOf(suite) + 1}/7`,
            ]
          : [`--filter=./apps/${suite}`];
    assert.deepEqual(stdout.trim().split("\n"), expected);
  }
});

test("each browser test upload is named by workflow attempt", () => {
  const source = readFileSync(
    join(root, ".github/workflows/ci-e2e.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  // A failed-job rerun keeps the run ID, and upload-artifact rejects an
  // existing name, so a fixed name fails the upload of a passing retry.
  const uploads = source
    .split(/^ {6}- name: /mu)
    .filter((step) => step.startsWith("Upload e2e results\n"));
  assert.equal(uploads.length, 2);
  const names = [];
  for (const step of uploads) {
    assert.match(step, /^ {8}if: \$\{\{ !cancelled\(\) \}\}$/mu);
    assert.match(step, /^ {10}include-hidden-files: true$/mu);
    assert.match(step, /^ {10}if-no-files-found: warn$/mu);
    assert.match(step, /^ {10}retention-days: 7$/mu);
    names.push(step.match(/^ {10}name: (.+)$/mu)[1]);
  }
  assert.deepEqual(names, [
    "e2e-results-${{ matrix.suite }}-${{ github.run_attempt }}",
    "e2e-results-api-${{ github.run_attempt }}",
  ]);
});
