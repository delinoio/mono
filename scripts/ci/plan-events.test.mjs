// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  isDelidevBuildInput,
  MAIN_PUSH_EVENT,
  MAIN_REF,
  OutputReason,
  SCHEDULE_EVENT,
  isGoDocumentInput,
  isGoInput,
  isLicenseInput,
  isMainPush,
  isScheduledMain,
  main,
  plan,
} from "./plan.mjs";
import {
  root,
  plannerEnvironment,
  fixture,
  lastStderrRecord,
} from "./plan-fixtures.mjs";

test("planner rejects invalid comparisons instead of emitting a skip plan", (t) => {
  const f = fixture(t);
  for (const base of [undefined, "main", "0".repeat(40), "a".repeat(40)]) {
    assert.throws(() => plan(f.cwd, base, f.base));
  }
});

test("planner publishes booleans and records exact comparison and checkout", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const output = join(f.cwd, "output");
  const summary = join(f.cwd, "summary");
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: summary,
    },
    f.cwd,
  );
  assert.equal(
    readFileSync(output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
  const record = JSON.parse(
    readFileSync(summary, "utf8").slice("CI plan: ".length),
  );
  assert.equal(record.base, f.base);
  assert.equal(record.head, head);
  assert.equal(record.validationRevision, head);
});

test("planner accepts more than 1 MiB of changed paths", (t) => {
  const f = fixture(t);
  // Build the head tree directly in the object database so that no files are
  // written to disk. The .txt names keep the formatter selection empty.
  const blob = execFileSync("git", ["hash-object", "-w", "--stdin"], {
    cwd: f.cwd,
    encoding: "utf8",
    input: "",
  }).trim();
  const entries = Array.from(
    { length: 5300 },
    (_, index) =>
      `100644 ${blob}\tbulk/${String(index).padStart(5, "0")}-${"x".repeat(190)}.txt\n`,
  ).join("");
  f.git("read-tree", f.base);
  execFileSync("git", ["update-index", "--index-info"], {
    cwd: f.cwd,
    input: entries,
  });
  const tree = f.git("write-tree");
  const head = f.git("commit-tree", tree, "-p", f.base, "-m", "bulk");
  // Guard the fixture so it cannot silently shrink below Node's 1 MiB default.
  const listed = execFileSync(
    "git",
    ["diff", "--name-only", "--no-renames", "-z", f.base, head, "--"],
    { cwd: f.cwd, maxBuffer: 32 * 1024 * 1024 },
  );
  assert.ok(listed.length > 1024 * 1024);
  assert.deepEqual(plan(f.cwd, f.base, head), {
    format: false,
    fixtures: false,
    fixtureTests: [],
    changesets: false,
    go: false,
    rust: false,
    sandflowWorker: false,
    e2e: false,
    e2eApi: false,
    workspace: false,
    workflows: false,
    delidev: false,
    lino: false,
    licenses: false,
  });
});

test("planner CLI runs through physical and symlinked script paths", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const links = mkdtempSync(join(tmpdir(), "ci-plan-link-"));
  t.after(() => rmSync(links, { recursive: true, force: true }));
  symlinkSync(
    join(root, "scripts/ci"),
    join(links, "ci"),
    process.platform === "win32" ? "junction" : "dir",
  );
  for (const script of [
    join(root, "scripts/ci/plan.mjs"),
    join(links, "ci/plan.mjs"),
  ]) {
    const output = join(f.cwd, "cli-output");
    const summary = join(f.cwd, "cli-summary");
    rmSync(output, { force: true });
    const result = spawnSync(process.execPath, [script], {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
      }),
    });
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /"event":"ci_plan"/, script);
    assert.equal(
      readFileSync(output, "utf8"),
      "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
      script,
    );
  }
});

const eventMatrix = [
  { name: "push to main", event: "push", ref: "refs/heads/main", main: true },
  { name: "push to another branch", event: "push", ref: "refs/heads/dev" },
  {
    name: "push to a main-like branch",
    event: "push",
    ref: "refs/heads/main2",
  },
  { name: "pull request", event: "pull_request", ref: "refs/pull/1/merge" },
  { name: "manual dispatch", event: "workflow_dispatch", ref: MAIN_REF },
  { name: "main tag-like ref on push", event: "push", ref: "refs/tags/main" },
  {
    name: "scheduled main run",
    event: "schedule",
    ref: MAIN_REF,
    schedule: true,
  },
  {
    name: "schedule on another ref",
    event: "schedule",
    ref: "refs/heads/dev",
  },
  { name: "missing event context" },
];

test("main-push event constants and detection are exact", () => {
  assert.equal(MAIN_PUSH_EVENT, "push");
  assert.equal(MAIN_REF, "refs/heads/main");
  for (const row of eventMatrix) {
    assert.equal(
      isMainPush({ GITHUB_EVENT_NAME: row.event, GITHUB_REF: row.ref }),
      row.main === true,
      row.name,
    );
  }
});

// The reason that the planner records for a platform output of an eventMatrix
// row whose comparison selects (or does not select) the matching Linux output.
function platformReasonFor(row, selectedByDiff) {
  if (row.schedule === true) return OutputReason.Schedule;
  if (row.main === true && selectedByDiff) return OutputReason.MainPush;
  return OutputReason.Diff;
}

test("scheduled-run event constant and detection are exact", () => {
  assert.equal(SCHEDULE_EVENT, "schedule");
  for (const row of eventMatrix) {
    assert.equal(
      isScheduledMain({ GITHUB_EVENT_NAME: row.event, GITHUB_REF: row.ref }),
      row.schedule === true,
      row.name,
    );
  }
});

for (const row of eventMatrix) {
  test(`planner outputs for ${row.name} with a documentation-only range`, (t) => {
    const f = fixture(t);
    f.write("docs/guide.md");
    const head = f.commit();
    const output = join(f.cwd, "output");
    const summary = join(f.cwd, "summary");
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    // Only a push to main forces the whole suites. Only the scheduled
    // main run forces the platform jobs.
    const mainPush = row.main === true;
    const scheduled = row.schedule === true;
    assert.equal(
      readFileSync(output, "utf8"),
      `format=true\nfixtures=${mainPush}\nfixtureTests=\nchangesets=${mainPush}\ngo=${mainPush}\nrust=${mainPush}\ne2e=${mainPush}\ne2eApi=${mainPush}\nworkspace=${mainPush}\nworkflows=${mainPush}\ndelidev=${scheduled}\nlino=${scheduled}\nlicenses=${mainPush}\ngoPlatforms=${scheduled}\nrustPlatforms=${scheduled}\nflakyTest=false\nflakyRunners=\n`,
    );
    const record = JSON.parse(logged.join(""));
    assert.equal(record.go, mainPush);
    assert.equal(record.rust, mainPush);
    assert.equal(record.fixtures, mainPush);
    assert.equal(record.e2e, mainPush);
    assert.equal(record.e2eApi, mainPush);
    assert.equal(record.workspace, mainPush);
    assert.equal(record.workflows, mainPush);
    const reason = mainPush ? OutputReason.MainPush : OutputReason.Diff;
    assert.equal(record.goReason, reason);
    assert.equal(record.rustReason, reason);
    assert.equal(record.fixturesReason, reason);
    assert.equal(record.changesetsReason, reason);
    assert.equal(record.e2eReason, reason);
    assert.equal(record.e2eApiReason, reason);
    assert.equal(record.workspaceReason, reason);
    assert.equal(record.workflowsReason, reason);
    const platformReason = scheduled
      ? OutputReason.Schedule
      : OutputReason.Diff;
    assert.equal(record.goPlatformsReason, platformReason);
    assert.equal(record.rustPlatformsReason, platformReason);
    assert.deepEqual(
      JSON.parse(readFileSync(summary, "utf8").slice("CI plan: ".length)),
      record,
    );
  });
}

test("a later documentation-only main push still selects the fixtures and e2e of a cancelled predecessor", (t) => {
  const f = fixture(t);
  // Push A selects fixtures (package.json) and e2e (an app path).
  f.write("package.json", "{}\n");
  f.write("apps/example/src/index.ts");
  const first = f.commit();
  // Push B, which cancelled A's run, only changes documentation and compares
  // from A's head only.
  f.write("docs/example.md");
  const second = f.commit();
  assert.deepEqual(plan(f.cwd, first, second), {
    format: true,
    fixtures: false,
    fixtureTests: [],
    changesets: false,
    go: false,
    rust: false,
    sandflowWorker: false,
    e2e: false,
    e2eApi: false,
    workspace: false,
    workflows: false,
    delidev: false,
    lino: false,
    licenses: false,
  });
  const run = (event, ref) => {
    const output = join(f.cwd, `output-${event}`.replaceAll("/", "_"));
    rmSync(output, { force: true });
    t.mock.method(console, "log", () => {});
    main(
      {
        CI_BASE: first,
        CI_HEAD: second,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: event,
        GITHUB_REF: ref,
      },
      f.cwd,
    );
    t.mock.restoreAll();
    return readFileSync(output, "utf8");
  };
  assert.equal(
    run(MAIN_PUSH_EVENT, MAIN_REF),
    "format=true\nfixtures=true\nfixtureTests=\nchangesets=true\ngo=true\nrust=true\ne2e=true\ne2eApi=true\nworkspace=true\nworkflows=true\ndelidev=false\nlino=false\nlicenses=true\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
  assert.equal(
    run("pull_request", "refs/pull/1/merge"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("Go changes select go for every event and keep the diff reason", (t) => {
  const f = fixture(t);
  f.write("servers/example/main.go");
  const head = f.commit();
  for (const row of eventMatrix) {
    const output = join(
      f.cwd,
      `output-${row.event}-${row.ref}`.replaceAll("/", "_"),
    );
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    assert.match(readFileSync(output, "utf8"), /\ngo=true\n/, row.name);
    const record = JSON.parse(logged.at(-1));
    assert.equal(record.goReason, OutputReason.Diff, row.name);
    // Every event except a main push runs the Go platform job for Go changes.
    assert.equal(record.goPlatforms, row.main !== true, row.name);
    assert.equal(
      record.goPlatformsReason,
      platformReasonFor(row, true),
      row.name,
    );
    // A Go-only range does not select fixtures or e2e, so only a main push
    // forces them.
    assert.equal(
      record.fixturesReason,
      row.main ? OutputReason.MainPush : OutputReason.Diff,
      row.name,
    );
    assert.equal(
      record.e2eReason,
      row.main ? OutputReason.MainPush : OutputReason.Diff,
      row.name,
    );
    t.mock.restoreAll();
  }
});

const macOSInstallerSources = [
  "cmds/ownsand-agent/internal/imagebuild/macos_install_darwin_arm64.m",
  "cmds/ownsand-agent/internal/imagebuild/macos_install.h",
];

for (const [path, operations, selected] of [
  ...macOSInstallerSources.map((path) => [path, ["edit", "delete"], true]),
  [
    "cmds/ownsand-agent/internal/imagebuild/macos_install_darwin.go",
    ["edit"],
    true,
  ],
  ["cmds/example/macos_install_darwin_arm64.m", ["edit"], false],
  ["cmds/example/macos_install.h", ["edit"], false],
]) {
  for (const operation of operations) {
    test(`macOS installer Go selection for ${operation} of ${path}`, (t) => {
      const f = fixture(t);
      for (const source of new Set([...macOSInstallerSources, path]))
        f.write(source);
      const base = f.commit();
      if (operation === "delete") {
        f.git("rm", "--quiet", path);
      } else {
        f.write(path, "changed fixture\n");
      }
      const head = f.commit();
      const logged = [];
      t.mock.method(console, "log", (line) => logged.push(line));
      for (const [event, ref] of [
        ["pull_request", "refs/pull/1/merge"],
        ["workflow_dispatch", MAIN_REF],
      ]) {
        const output = join(f.cwd, `output-${event}`);
        main(
          {
            CI_BASE: base,
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
            GITHUB_EVENT_NAME: event,
            GITHUB_REF: ref,
          },
          f.cwd,
        );
        const outputs = readFileSync(output, "utf8").split("\n");
        assert.ok(outputs.includes(`go=${selected}`), event);
        assert.ok(outputs.includes(`goPlatforms=${selected}`), event);
        const record = JSON.parse(logged.at(-1));
        assert.equal(record.goReason, OutputReason.Diff, event);
        assert.equal(record.goPlatformsReason, OutputReason.Diff, event);
      }
    });
  }
}

const billingContractDocument = (
  rows = "| `SandboxService` | `CreateSandbox` |  |  |",
  transport = "Transport: HTTP/2.",
) => `# OwnSand protos contract

## Transport

${transport}

### Billing

Status: the control plane meters calls with this classification.

| Service | Class A (1) | Class B (1) | Not billed |
| --- | --- | --- | --- |
${rows}

Billing errors:

- A rejected call returns \`resource_exhausted\`.

## Build and Test

Run the checks.
`;

// `TestClassifyPublishedTable` of ownsand-api reads the RPC classification
// table under the "### Billing" heading of the OwnSand protos contract, so a
// change to that table selects the Go checks and a change to another part of
// the document does not.
for (const [name, headDocument, selected] of [
  [
    "another section",
    billingContractDocument(undefined, "Transport: WebSocket."),
    false,
  ],
  [
    "prose under the Billing heading",
    billingContractDocument().replace(
      "Status: the control plane meters calls with this classification.",
      "Status: enforced.",
    ),
    false,
  ],
  [
    "table padding",
    billingContractDocument().replace(
      "| Service | Class A (1) |",
      "| Service  |  Class A (1) |",
    ),
    false,
  ],
  [
    "a table row",
    billingContractDocument("| `SandboxService` | `DeleteSandbox` |  |  |"),
    true,
  ],
  [
    "the Billing heading",
    billingContractDocument().replace("### Billing", "### Metering"),
    true,
  ],
]) {
  test(`Go selection for ${name} of the OwnSand protos contract`, (t) => {
    const f = fixture(t);
    f.write("docs/protos-ownsand-api-contract.md", billingContractDocument());
    const base = f.commit();
    f.write("docs/protos-ownsand-api-contract.md", headDocument);
    const result = plan(f.cwd, base, f.commit());
    assert.equal(result.go, selected);
    assert.equal(result.changesets, false);
    assert.equal(result.e2e, false);
    assert.equal(result.fixtures, false);
    assert.equal(result.rust, false);
    assert.equal(result.workflows, false);
    assert.equal(result.workspace, false);
  });
}

const cliDiagnostic =
  "interrupted; the command start was not confirmed: it may or may not be running in the sandbox";
const cliDiagnosticPath =
  "cmds/delino/internal/ownsandcmd/exec_interrupt_diagnostics_test.go";
const cliContractDocument = (
  quote = cliDiagnostic,
  prose = "Other behavior.",
) =>
  `# OwnSand CLI contract

- Exit status \`130\` on interrupt: prints \`${quote}\` when the start was not confirmed. ${prose}
`;

// `TestExecUnconfirmedDiagnosticMatchesContract` of `delino` checks that the
// OwnSand CLI contract quotes the CLI diagnostic, so only a change to that
// quotation selects the Go checks.
for (const [name, headDocument, selected] of [
  [
    "unrelated prose",
    cliContractDocument(undefined, "The CLI writes progress to stderr."),
    false,
  ],
  [
    "the quoted diagnostic",
    cliContractDocument(
      "interrupted; the command keeps running in the sandbox",
    ),
    true,
  ],
]) {
  test(`Go selection for ${name} of the OwnSand CLI contract`, (t) => {
    const f = fixture(t);
    f.write(
      cliDiagnosticPath,
      `package ownsandcmd

const execUnconfirmedDiagnostic = "error: ${cliDiagnostic}\\n"
`,
    );
    f.write("docs/cmds-ownsand-cli-foundation.md", cliContractDocument());
    const base = f.commit();
    f.write("docs/cmds-ownsand-cli-foundation.md", headDocument);
    const result = plan(f.cwd, base, f.commit());
    assert.equal(result.go, selected);
    assert.equal(result.changesets, false);
    assert.equal(result.e2e, false);
    assert.equal(result.fixtures, false);
    assert.equal(result.rust, false);
    assert.equal(result.workflows, false);
    assert.equal(result.workspace, false);
  });
}

test("an OwnSand CLI contract change selects the Go checks when the Go test cannot be read", (t) => {
  const f = fixture(t);
  f.write("docs/cmds-ownsand-cli-foundation.md", cliContractDocument());
  const base = f.commit();
  f.write(
    "docs/cmds-ownsand-cli-foundation.md",
    cliContractDocument(undefined, "The CLI writes progress to stderr."),
  );
  assert.equal(plan(f.cwd, base, f.commit()).go, true);
});

// A deleted or renamed document can fail the Go test that reads it. An edit
// to another document stays unselected.
for (const path of [
  "docs/cmds-ownsand-cli-foundation.md",
  "docs/protos-ownsand-api-contract.md",
]) {
  for (const operation of ["delete", "rename"]) {
    test(`Go selection for ${operation} of ${path}`, (t) => {
      const f = fixture(t);
      f.write(path);
      const base = f.commit();
      if (operation === "delete") {
        f.git("rm", "--quiet", path);
      } else {
        f.git("mv", path, `${path}.moved`);
      }
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.go, true);
      assert.equal(result.changesets, false);
      assert.equal(result.e2e, false);
      assert.equal(result.fixtures, false);
      assert.equal(result.rust, false);
      assert.equal(result.workflows, false);
      assert.equal(result.workspace, false);
    });
  }
}

for (const operation of ["edit", "delete", "rename"]) {
  test(`Go selection for ${operation} of another document`, (t) => {
    const f = fixture(t);
    const path = "docs/protos-accounts-api-contract.md";
    f.write(path);
    const base = f.commit();
    if (operation === "delete") {
      f.git("rm", "--quiet", path);
    } else if (operation === "rename") {
      f.git("mv", path, `${path}.moved`);
    } else {
      f.write(path, "changed fixture\n");
    }
    const result = plan(f.cwd, base, f.commit());
    assert.equal(result.go, false);
    assert.equal(result.changesets, false);
    assert.equal(result.e2e, false);
    assert.equal(result.fixtures, false);
    assert.equal(result.rust, false);
    assert.equal(result.workflows, false);
    assert.equal(result.workspace, false);
  });
}

// The list of documents above is hand-written, so this check derives it from
// the Go tests that name a document by a relative path.
test("every document that a Go test names is a Go input", () => {
  const listing = execFileSync("git", ["ls-files", "-z", "--", "*_test.go"], {
    cwd: root,
    encoding: "utf8",
  });
  const documents = new Set();
  for (const file of listing.split("\0").filter(Boolean)) {
    const source = readFileSync(join(root, file), "utf8");
    for (const [, document] of source.matchAll(
      /"(?:\.\.\/)+(docs\/[^"]+\.mdx?)"/g,
    ))
      documents.add(document);
  }
  assert.notEqual(documents.size, 0);
  for (const document of documents)
    assert.ok(isGoInput(document) || isGoDocumentInput(document), document);
});

const guestLicenseSources = [
  "cmds/ownsand-guest/LICENSE",
  "cmds/ownsand-agent/internal/imagebuild/ownsand-guest-license.txt",
];

// `TestGuestLicenseCopyMatchesTheSource` reads both guest license files, so a
// change to either file alone selects the Go checks; the planner diffs without
// rename detection, which lists both sides of a rename. The controls show that
// the license of another command and documentation stay unselected.
for (const [path, operations, selected] of [
  ...guestLicenseSources.map((path) => [
    path,
    ["edit", "delete", "rename"],
    true,
  ]),
  ["cmds/ownsand-agent/LICENSE", ["edit"], false],
  ["cmds/example/LICENSE", ["edit", "delete"], false],
  ["docs/example.md", ["edit"], false],
]) {
  for (const operation of operations) {
    test(`guest license Go selection for ${operation} of ${path}`, (t) => {
      const f = fixture(t);
      for (const source of new Set([...guestLicenseSources, path]))
        f.write(source);
      const base = f.commit();
      if (operation === "delete") {
        f.git("rm", "--quiet", path);
      } else if (operation === "rename") {
        f.git("mv", path, `${path}.moved`);
      } else {
        f.write(path, "changed fixture\n");
      }
      const head = f.commit();
      const logged = [];
      t.mock.method(console, "log", (line) => logged.push(line));
      for (const [event, ref] of [
        ["pull_request", "refs/pull/1/merge"],
        ["workflow_dispatch", MAIN_REF],
      ]) {
        const output = join(f.cwd, `output-${event}`);
        main(
          {
            CI_BASE: base,
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
            GITHUB_EVENT_NAME: event,
            GITHUB_REF: ref,
          },
          f.cwd,
        );
        const outputs = readFileSync(output, "utf8").split("\n");
        assert.ok(outputs.includes(`go=${selected}`), event);
        assert.ok(outputs.includes(`goPlatforms=${selected}`), event);
        const record = JSON.parse(logged.at(-1));
        assert.equal(record.goReason, OutputReason.Diff, event);
        assert.equal(record.goPlatformsReason, OutputReason.Diff, event);
      }
    });
  }
}

test("fixture and e2e changes keep the diff reason on a main push", (t) => {
  const f = fixture(t);
  // lefthook.yml selects fixtures without selecting the Go checks.
  f.write("lefthook.yml");
  f.write("apps/example/src/index.ts");
  const head = f.commit();
  const logged = [];
  t.mock.method(console, "log", (line) => logged.push(line));
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: join(f.cwd, "output"),
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: MAIN_PUSH_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  const record = JSON.parse(logged.at(-1));
  // The diff selects fixtures, e2e and the workspace tasks on its own; only go
  // and rust are forced.
  assert.equal(record.fixturesReason, OutputReason.Diff);
  assert.equal(record.e2eReason, OutputReason.Diff);
  assert.equal(record.workspace, true);
  assert.equal(record.workspaceReason, OutputReason.Diff);
  assert.equal(record.goReason, OutputReason.MainPush);
  assert.equal(record.rustReason, OutputReason.MainPush);
});

test("main push selects every whole-suite check for an empty comparison", (t) => {
  const f = fixture(t);
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: f.base,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: MAIN_PUSH_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  assert.equal(
    readFileSync(output, "utf8"),
    "format=false\nfixtures=true\nfixtureTests=\nchangesets=true\ngo=true\nrust=true\ne2e=true\ne2eApi=true\nworkspace=true\nworkflows=true\ndelidev=false\nlino=false\nlicenses=true\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("scheduled main run selects only the platform jobs for an empty comparison", (t) => {
  const f = fixture(t);
  const output = join(f.cwd, "output");
  const logged = [];
  t.mock.method(console, "log", (line) => logged.push(line));
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: f.base,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: SCHEDULE_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  assert.equal(
    readFileSync(output, "utf8"),
    "format=false\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=true\nlino=true\nlicenses=false\ngoPlatforms=true\nrustPlatforms=true\nflakyTest=false\nflakyRunners=\n",
  );
  const record = JSON.parse(logged.at(-1));
  assert.equal(record.goPlatformsReason, OutputReason.Schedule);
  assert.equal(record.rustPlatformsReason, OutputReason.Schedule);
});

test("main push deselects the platform jobs that its Go and Rust changes select", (t) => {
  const f = fixture(t);
  f.write("cmds/example/main_windows.go");
  f.write("crates/example/src/lib.rs");
  const head = f.commit();
  const logged = [];
  t.mock.method(console, "log", (line) => logged.push(line));
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: join(f.cwd, "output"),
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: MAIN_PUSH_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  const record = JSON.parse(logged.at(-1));
  assert.equal(record.go, true);
  assert.equal(record.rust, true);
  assert.equal(record.goPlatforms, false);
  assert.equal(record.rustPlatforms, false);
  assert.equal(record.goPlatformsReason, OutputReason.MainPush);
  assert.equal(record.rustPlatformsReason, OutputReason.MainPush);
});

test("planner CLI forces whole-suite checks for a main push and keeps pull request selection", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  for (const [event, ref, forced] of [
    [MAIN_PUSH_EVENT, MAIN_REF, "true"],
    ["pull_request", "refs/pull/1/merge", "false"],
    ["workflow_dispatch", MAIN_REF, "false"],
  ]) {
    const output = join(f.cwd, `cli-${event}`);
    const result = spawnSync(
      process.execPath,
      [join(root, "scripts/ci/plan.mjs")],
      {
        cwd: f.cwd,
        encoding: "utf8",
        env: plannerEnvironment({
          CI_BASE: f.base,
          CI_HEAD: head,
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
          GITHUB_EVENT_NAME: event,
          GITHUB_REF: ref,
        }),
      },
    );
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      readFileSync(output, "utf8"),
      `format=true\nfixtures=${forced}\nfixtureTests=\nchangesets=${forced}\ngo=${forced}\nrust=${forced}\ne2e=${forced}\ne2eApi=${forced}\nworkspace=${forced}\nworkflows=${forced}\ndelidev=false\nlino=false\nlicenses=${forced}\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n`,
      event,
    );
  }
});

test("planner CLI ignores GIT_* variables set after the suite loaded", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // Set after module load, so only the explicit environment copy handed to the
  // spawned planner can keep it out of the child. The production planner
  // honors GIT_DIR, so a leaked value would fail the comparison.
  const hostile = {
    GIT_DIR: join(f.cwd, "no-such-git-dir"),
    GIT_INDEX_FILE: join(f.cwd, "no-such-index"),
    GIT_CONFIG_GLOBAL: join(f.cwd, "no-such-config"),
  };
  const saved = Object.fromEntries(
    Object.keys(hostile).map((key) => [key, process.env[key]]),
  );
  t.after(() => {
    for (const [key, value] of Object.entries(saved)) {
      if (value === undefined) {
        delete process.env[key];
      } else {
        process.env[key] = value;
      }
    }
  });
  Object.assign(process.env, hostile);
  const output = join(f.cwd, "cli-output");
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/plan.mjs")],
    {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
      }),
    },
  );
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    readFileSync(output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("planner fixture environment matches runner variable names by platform", () => {
  const inherited = {
    Github_event_name: "push",
    github_ref: MAIN_REF,
    Ci_Base: "inherited",
  };
  const explicit = { GITHUB_EVENT_NAME: "pull_request", CI_BASE: "explicit" };
  for (const [platform, kept] of [
    ["win32", []],
    ["linux", Object.keys(inherited)],
  ]) {
    const env = plannerEnvironment(explicit, { inherited, platform });
    assert.deepEqual(
      Object.keys(inherited).filter((name) => name in env),
      kept,
      platform,
    );
    for (const [name, value] of Object.entries(explicit)) {
      assert.equal(env[name], value, `${platform}: ${name}`);
    }
  }
});

test("planner CLI fixtures ignore inherited mixed-case runner variables", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // A Windows child reads these as the uppercase names, so a leaked event would
  // force whole-suite checks and a leaked base would supply the comparison.
  // Other platforms treat them as unrelated variables.
  const inherited = {
    ...process.env,
    Github_event_name: "push",
    Github_ref: MAIN_REF,
    Ci_Base: f.base,
  };
  const run = (extra) => {
    const output = join(f.cwd, "cli-output");
    rmSync(output, { force: true });
    const result = spawnSync(
      process.execPath,
      [join(root, "scripts/ci/plan.mjs")],
      {
        cwd: f.cwd,
        encoding: "utf8",
        env: plannerEnvironment(
          {
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
            ...extra,
          },
          { inherited },
        ),
      },
    );
    return { result, output };
  };

  const documentation = run({ CI_BASE: f.base });
  assert.equal(documentation.result.status, 0, documentation.result.stderr);
  assert.equal(
    readFileSync(documentation.output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );

  const missingBase = run({});
  assert.equal(missingBase.result.status, 2, missingBase.result.stderr);
  assert.match(
    lastStderrRecord(missingBase.result).message,
    /nonzero 40-character comparison SHA/u,
  );
});

test("Rust changes select rust for every event and keep the diff reason", (t) => {
  const f = fixture(t);
  f.write("apps/example/src-tauri/src/lib.rs");
  const head = f.commit();
  for (const row of eventMatrix) {
    const output = join(
      f.cwd,
      `output-${row.event}-${row.ref}`.replaceAll("/", "_"),
    );
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    assert.match(readFileSync(output, "utf8"), /\nrust=true\n/, row.name);
    const record = JSON.parse(logged.at(-1));
    assert.equal(record.rustReason, OutputReason.Diff, row.name);
    // Every event except a main push runs the Rust platform job for Rust
    // changes.
    assert.equal(record.rustPlatforms, row.main !== true, row.name);
    assert.equal(
      record.rustPlatformsReason,
      platformReasonFor(row, true),
      row.name,
    );
    // A Rust-only range does not select Go, so only a main push forces it.
    assert.equal(
      record.goReason,
      row.main ? OutputReason.MainPush : OutputReason.Diff,
      row.name,
    );
    t.mock.restoreAll();
  }
});

test("DeliDev bundle inputs select the app builds except on a main push", (t) => {
  for (const path of [
    "apps/delidev/src-tauri/gen/android/app/build.gradle.kts",
    "apps/delidev/tauri.mjs",
    "apps/delidev/src/index.tsx",
    "cmds/byoa/main.go",
    "crates/native-session/src/lib.rs",
    "crates/rustls-provider/src/lib.rs",
    "crates/tauri-plugin-byoa/src/lib.rs",
    "crates/tauri-plugin-byoa/permissions/default.toml",
    "go/byoa/agent/find.go",
    "protos/delino/byoa/v1/byoa.pb.go",
    "internal/procgroup/procgroup.go",
    "go.mod",
    "go.sum",
    "Cargo.lock",
    "Cargo.toml",
    "rust-toolchain",
    ".github/workflows/ci-delidev.yml",
    ".nvmrc",
    "pnpm-lock.yaml",
    "packages/byoa-react/src/index.ts",
    "packages/byoa-tauri/src/index.ts",
    "scripts/ci/delidev-release.mjs",
    "scripts/ci/workspace-node.mjs",
  ]) {
    assert.equal(isDelidevBuildInput(path), true, path);
  }
  for (const path of [
    "apps/delidev/README.md",
    "apps/delidev/tauri.test.mjs",
    "apps/delidev-other/main.ts",
    "docs/apps-delidev-foundation.md",
    "cmds/byoa/README.md",
    "go/byoa/agent/find_test.go",
    "go/ownsand/client.go",
    "internal/procgroup/procgroup_test.go",
    "protos/delino/ownsand/v1/ownsand.pb.go",
    "cmds/byoa/main_test.go",
    "crates/tauri-plugin-byoa/tests/connection.rs",
    "apps/delidev/src-tauri/tests/launch.rs",
    "apps/delidev/src-tauri/src/sand/tests/session.rs",
    "crates/native-session/src/login/tests.rs",
    "apps/delidev/src-tauri/src/sand/tests.rs",
    "apps/delidev/src/app.test.tsx",
    "apps/delidev/src/logo.test.ts",
  ]) {
    assert.equal(isDelidevBuildInput(path), false, path);
  }
  const f = fixture(t);
  f.write("apps/delidev/src/index.tsx");
  const head = f.commit();
  for (const row of eventMatrix) {
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: join(f.cwd, "output"),
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    const record = JSON.parse(logged.at(-1));
    assert.equal(record.delidev, row.main !== true, row.name);
    assert.equal(record.delidevReason, platformReasonFor(row, true), row.name);
    t.mock.restoreAll();
  }
});

test("a test-only change does not select the DeliDev builds", (t) => {
  const f = fixture(t);
  f.write("crates/tauri-plugin-byoa/tests/connection.rs");
  const head = f.commit();
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_REF: "refs/pull/1/merge",
    },
    f.cwd,
  );
  t.mock.restoreAll();
  assert.match(readFileSync(output, "utf8"), /\ndelidev=false\n/);
});

test("a test-only change does not select the Lino builds", (t) => {
  const f = fixture(t);
  f.write("apps/lino/src-tauri/src/desktop/tests/service.rs");
  const head = f.commit();
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_REF: "refs/pull/1/merge",
    },
    f.cwd,
  );
  t.mock.restoreAll();
  const published = readFileSync(output, "utf8");
  assert.match(published, /\nlino=false\n/);
  assert.match(published, /\nrust=true\n/);
});

test("a Rust test module selects only the Rust checks", (t) => {
  const f = fixture(t);
  f.write("crates/native-session/src/login/tests.rs");
  const head = f.commit();
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_REF: "refs/pull/1/merge",
    },
    f.cwd,
  );
  t.mock.restoreAll();
  const published = readFileSync(output, "utf8");
  assert.match(published, /\ndelidev=false\n/);
  assert.match(published, /\nlino=false\n/);
  assert.match(published, /\nrust=true\n/);
});

test("manifests, lockfiles and the policy select the license check", (t) => {
  for (const path of [
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "package.json",
    "apps/console/package.json",
    "go.mod",
    "go.sum",
    "Cargo.lock",
    "Cargo.toml",
    "apps/delidev/src-tauri/Cargo.toml",
    "scripts/ci/dependency-licenses.mjs",
    "scripts/ci/dependency-licenses.json",
    ".github/workflows/ci-licenses.yml",
    ".nvmrc",
    "rust-toolchain",
    "scripts/ci/workspace-node.mjs",
    "scripts/dev/check-changed.mjs",
  ]) {
    const f = fixture(t);
    f.write(path, path.endsWith("package.json") ? "{}\n" : undefined);
    assert.equal(plan(f.cwd, f.base, f.commit()).licenses, true, path);
  }
  for (const path of [
    "apps/console/src/index.tsx",
    "servers/accounts-api/main.go",
    "apps/delidev/src-tauri/src/lib.rs",
    "scripts/ci/dependency-licenses.test.mjs",
    "docs/repository-workflow-contract.md",
  ]) {
    assert.equal(isLicenseInput(path), false, path);
  }
});
