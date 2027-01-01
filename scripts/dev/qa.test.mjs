// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { X509Certificate } from "node:crypto";
import {
  mkdirSync,
  mkdtempDisposableSync,
  readFileSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { resolve } from "node:path";
import { test } from "node:test";
import { setImmediate } from "node:timers/promises";
import { createReport, summarize } from "./qa/report.mjs";
import {
  parseBashArgs,
  planScenarios,
  runScenarios,
  setApiBinaryModes,
} from "./qa/run.mjs";

import { configure, products, usageServiceClients } from "./qa/stack.mjs";

test("QA grants reporting only to the clients that own each meter", () => {
  const roles = ["ownsand", "sandrun", "sandflow", "gateway"];
  const machines = Object.fromEntries(
    roles.map((role) => [role, { id: "qa" + role }]),
  );
  assert.equal(
    usageServiceClients(machines),
    "qaownsand=ownsand,qasandrun=sandrun,qasandflow=sandflow,qagateway=gateway",
  );
  const seed = readFileSync(
    new URL("./qa/identity.sql", import.meta.url),
    "utf8",
  );
  assert.deepEqual(
    Array.from(seed.matchAll(/\('([a-z]+)','usage'\)/g), (match) => match[1]),
    roles,
  );
});

test("The QA certificate names its curve so that Caddy can load it", () => {
  using dir = mkdtempDisposableSync(resolve(tmpdir(), "qa-certificate-"));
  configure(dir.path, 1);
  const cert = new X509Certificate(
    readFileSync(resolve(dir.path, "tls/cert.pem")),
  );
  // Caddy rejects explicit curve parameters, which the macOS system OpenSSL
  // writes by default. Node reports the curve name for both encodings, so
  // look for the P-256 object identifier in the encoded public key.
  assert.ok(
    cert.publicKey
      .export({ type: "spki", format: "der" })
      .includes(Buffer.from("06082a8648ce3d030107", "hex")),
  );
});

test("The QA certificate and key keep container-readable and host-private modes under a restrictive umask", () => {
  using dir = mkdtempDisposableSync(resolve(tmpdir(), "qa-certificate-modes-"));
  const previous = process.umask(0o077);
  try {
    configure(dir.path, 1);
  } finally {
    process.umask(previous);
  }
  assert.equal(statSync(resolve(dir.path, "tls/cert.pem")).mode & 0o777, 0o644);
  assert.equal(statSync(resolve(dir.path, "tls/key.pem")).mode & 0o777, 0o600);
});

test("The QA API binaries are executable by the container user under a restrictive umask", () => {
  using dir = mkdtempDisposableSync(resolve(tmpdir(), "qa-binaries-"));
  const services = ["accounts", ...products];
  const previous = process.umask(0o077);
  try {
    mkdirSync(resolve(dir.path, "bin"));
    for (const name of services)
      writeFileSync(resolve(dir.path, "bin", `${name}-api`), "");
    setApiBinaryModes(dir.path, services);
  } finally {
    process.umask(previous);
  }
  for (const name of services)
    assert.equal(
      statSync(resolve(dir.path, "bin", `${name}-api`)).mode & 0o777,
      0o755,
    );
});

const journey = { area: "console", scenario: "journey" };

test("Bug Bash defaults to seven workers and Luna with high effort", () => {
  assert.deepEqual(parseBashArgs([]), {
    areas: [
      "console",
      "accounts",
      "ownsand",
      "sandrun",
      "sandcrew",
      "sandflow",
      "gateway",
    ],
    model: "gpt-6-luna",
    reasoningEffort: "high",
    concurrency: 7,
  });
});

test("Bug Bash overrides model and effort independently for the selected areas", () => {
  const defaults = parseBashArgs([]);
  assert.deepEqual(parseBashArgs(["--model", "another-model"]), {
    ...defaults,
    model: "another-model",
  });
  assert.deepEqual(parseBashArgs(["--reasoning-effort=xhigh"]), {
    ...defaults,
    reasoningEffort: "xhigh",
  });
  assert.deepEqual(
    parseBashArgs([
      "--product",
      "console",
      "--model=another-model",
      "--reasoning-effort",
      "low",
      "--concurrency=1",
    ]),
    {
      areas: ["console"],
      model: "another-model",
      reasoningEffort: "low",
      concurrency: 1,
    },
  );
});

test("Bug Bash rejects empty overrides before launching the stack", () => {
  for (const flag of ["--model", "--reasoning-effort"]) {
    assert.throws(() => parseBashArgs([`${flag}=`]), /cannot be empty/);
    assert.throws(() => parseBashArgs([flag, "   "]), /cannot be empty/);
  }
});

test("Bug Bash rejects invalid worker counts before startup", () => {
  for (const count of ["", "0", "-1", "1.5", "1e2", "7x", "9007199254740992"])
    assert.throws(
      () => parseBashArgs([`--concurrency=${count}`]),
      /positive integer/,
    );
});

test("Workers cover all areas first and run each scenario once within the limit", async () => {
  const { areas } = parseBashArgs([]);
  const jobs = planScenarios(areas);
  assert.deepEqual(
    jobs.slice(0, areas.length).map((job) => job.area),
    areas,
  );
  assert.equal(jobs.length, 14);
  assert.deepEqual(planScenarios(["console"]), [
    journey,
    { area: "console", scenario: "navigation" },
  ]);
  for (const concurrency of [1, 3, 7, 1000000]) {
    let active = 0;
    let peak = 0;
    const started = [];
    await runScenarios(
      jobs,
      concurrency,
      new AbortController().signal,
      async (job) => {
        started.push(job);
        peak = Math.max(peak, ++active);
        await setImmediate();
        active--;
      },
    );
    assert.equal(peak, Math.min(concurrency, jobs.length));
    assert.deepEqual(started, jobs);
  }
});

test("An interrupt stops queued scenarios and waits for active workers", async () => {
  const stop = new AbortController();
  const completed = [];
  await runScenarios(
    planScenarios(parseBashArgs([]).areas),
    2,
    stop.signal,
    async (job) => {
      await setImmediate();
      stop.abort();
      completed.push(job.area);
    },
  );
  assert.deepEqual(completed, ["console", "accounts"]);
});

function result(overrides = {}, exitCode = 0) {
  return summarize(journey, {
    exitCode,
    explore: {
      steps: [{ status: "passed" }],
      findings: [],
      ended: "finished",
      ...overrides,
    },
  });
}
test("A recorded warning keeps an otherwise successful run green", () => {
  assert.equal(result({ findings: [{ kind: "warning" }] }).status, "passed");
  assert.equal(result({ findings: [{ kind: "issue" }] }, 1).status, "issue");
});
test("An absent, interrupted or empty exploration never counts as a pass", () => {
  assert.equal(summarize(journey).status, "error");
  assert.equal(result({}, 1).status, "error");
  for (const ended of ["time", "stuck", "skipped", "step-limit", "aborted"])
    assert.equal(result({ ended }).status, "incomplete");
  for (const steps of [[], [{ status: "blocked" }], [{ status: "exhausted" }]])
    assert.equal(result({ steps }).status, "incomplete");
});

test("A finding links to its own screenshot even when a later step ran out of time", () => {
  const run = {
    exitCode: 1,
    explore: {
      steps: [{ status: "passed" }, { status: "exhausted" }],
      ended: "time",
      findings: [{ kind: "issue", artifactId: "proof" }],
    },
    results: [
      {
        attempts: [
          {
            artifacts: [
              { id: "other", kind: "screenshot", path: "other.png" },
              {
                id: "proof",
                kind: "screenshot",
                path: "case/attempt-1/finding.png",
              },
            ],
          },
        ],
      },
    ],
  };
  const summary = summarize(journey, run);
  assert.equal(summary.status, "incomplete");
  assert.equal(
    summary.findings[0].evidence,
    "./console/journey/results/case/attempt-1/finding.png",
  );
});

const finding = {
  id: "first",
  kind: "issue",
  severity: 2,
  path: "/acme/",
  title: "Wrong catalog",
  actual: "Personal catalog",
  expected: "Team catalog",
  reproduction: ["Switch to Acme"],
};

function saveRun(dir, job, findings) {
  const output = resolve(dir, job.area, job.scenario);
  mkdirSync(output, { recursive: true });
  const run = {
    exitCode: findings.some((item) => item.kind === "issue") ? 1 : 0,
    explore: { steps: [{ status: "passed" }], ended: "finished", findings },
    results: [
      {
        attempts: [
          {
            artifacts: [{ kind: "screenshot", id: "proof", path: "proof.png" }],
          },
        ],
      },
    ],
  };
  writeFileSync(resolve(output, "report.json"), JSON.stringify({ run }));
}

test("Live and final reports deduplicate across scenarios without losing status or evidence", () => {
  using temp = mkdtempDisposableSync(resolve(tmpdir(), "qa-"));
  const jobs = planScenarios(["console"]);
  const report = createReport(temp.path, jobs);
  const duplicate = {
    ...finding,
    id: "second",
    title: " wrong  CATALOG ",
    severity: 4,
    artifactId: "proof",
  };
  report.record(jobs[1], duplicate);
  report.record(jobs[0], finding);
  const stream = readFileSync(resolve(temp.path, "findings.jsonl"), "utf8");
  assert.deepEqual(JSON.parse(stream), { ...jobs[1], finding: duplicate });
  saveRun(temp.path, jobs[0], [finding]);
  saveRun(temp.path, jobs[1], [duplicate]);
  assert.equal(report.finish(), 1);
  const runs = JSON.parse(
    readFileSync(resolve(temp.path, "summary.json"), "utf8"),
  );
  assert.deepEqual(
    runs.map((run) => run.status),
    ["issue", "issue"],
  );
  assert.equal(runs[1].findings.length, 0);
  assert.equal(runs[0].findings[0].severity, 4);
  assert.equal(
    runs[0].findings[0].duplicates[0].evidence,
    "./console/navigation/results/proof.png",
  );
  const markdown = readFileSync(resolve(temp.path, "summary.md"), "utf8");
  assert.equal(markdown.match(/### issue/g).length, 1);
  assert.match(markdown, /console\/navigation\/results\/proof.png/);
});

test("Interrupted scenarios keep live findings and completed reports backfill distinct observations", () => {
  using temp = mkdtempDisposableSync(resolve(tmpdir(), "qa-"));
  const jobs = planScenarios(["console", "accounts"]);
  const report = createReport(temp.path, jobs);
  report.record(jobs[0], finding);
  saveRun(temp.path, jobs[1], [finding]);
  saveRun(temp.path, jobs[2], [
    { ...finding, kind: "warning" },
    { ...finding, path: "/other" },
    { ...finding, actual: "Empty" },
  ]);
  assert.equal(report.finish(), 2);
  const runs = JSON.parse(
    readFileSync(resolve(temp.path, "summary.json"), "utf8"),
  );
  assert.equal(runs[0].status, "error");
  assert.deepEqual(runs[0].findings, [finding]);
  assert.equal(runs.flatMap((run) => run.findings).length, 5);
  assert.equal(
    readFileSync(resolve(temp.path, "findings.jsonl"), "utf8")
      .trim()
      .split("\n").length,
    5,
  );
});
