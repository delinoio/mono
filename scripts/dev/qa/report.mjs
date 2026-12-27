// SPDX-License-Identifier: Apache-2.0
import { appendFileSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

function jobLabel({ area, scenario }) {
  return scenario ? `${area}/${scenario}` : area;
}

export function summarize(job, run, live = []) {
  const result = run?.explore;
  if (!result) return { ...job, status: "error", steps: 0, findings: live };
  const { steps, ended, summary } = result;
  const findings = [
    ...result.findings,
    ...live.filter(
      (item) => !result.findings.some((recorded) => recorded.id === item.id),
    ),
  ];
  const issue = findings.some((f) => f.kind === "issue");
  const incomplete =
    !steps.length ||
    ended !== "finished" ||
    steps.some((step) => step.status !== "passed");
  const status =
    run.exitCode !== 0 && !issue
      ? "error"
      : incomplete
        ? "incomplete"
        : issue
          ? "issue"
          : "passed";
  const artifacts =
    run.results?.flatMap((result) =>
      result.attempts.flatMap((attempt) => attempt.artifacts),
    ) ?? [];
  return {
    ...job,
    status,
    ended,
    steps: steps.length,
    summary,
    findings: findings.map((finding) => {
      const screenshot = artifacts.find(
        (item) => item.id === finding.artifactId && item.kind === "screenshot",
      );
      return screenshot
        ? {
            ...finding,
            evidence: `./${jobLabel(job)}/results/${screenshot.path}`,
          }
        : finding;
    }),
  };
}

function findingKey(area, finding) {
  const normalize = (text) => text.trim().replace(/\s+/g, " ").toLowerCase();
  return JSON.stringify([
    area,
    finding.kind,
    finding.path,
    normalize(finding.title),
    normalize(finding.actual),
  ]);
}

export function createReport(dir, jobs, suite = "Console") {
  const live = new Map(jobs.map((job) => [job, []]));
  const seen = new Set();
  const stream = resolve(dir, "findings.jsonl");
  writeFileSync(stream, "");

  function record(job, finding) {
    live.get(job).push(finding);
    const key = findingKey(job.area, finding);
    if (seen.has(key)) return;
    seen.add(key);
    appendFileSync(stream, JSON.stringify({ ...job, finding }) + "\n");
    console.log(jobLabel(job), finding.kind, finding.severity, finding.title);
  }

  function finish() {
    const unique = new Map();
    const runs = jobs.map((job) => {
      let run;
      try {
        run = JSON.parse(
          readFileSync(resolve(dir, jobLabel(job), "report.json"), "utf8"),
        ).run;
      } catch (error) {
        if (error.code !== "ENOENT" && !(error instanceof SyntaxError))
          throw error;
      }
      const summary = summarize(job, run, live.get(job));
      summary.findings = summary.findings.filter((finding) => {
        const key = findingKey(job.area, finding);
        if (!seen.has(key)) record(job, finding);
        const first = unique.get(key);
        if (!first) {
          unique.set(key, finding);
          return true;
        }
        first.severity = Math.max(first.severity, finding.severity);
        (first.duplicates ??= []).push({
          scenario: job.scenario,
          id: finding.id,
          evidence: finding.evidence,
        });
        return false;
      });
      return summary;
    });
    return writeSummary(dir, runs, suite);
  }
  return { record, finish };
}

function writeSummary(dir, runs, suite) {
  const lines = [
    `# Local ${suite} Bug Bash`,
    "",
    "These are agent observations. Confirm findings before filing.",
    "",
  ];
  for (const run of runs) {
    const label = jobLabel(run);
    lines.push(`## ${label} — ${run.status}`, "");
    if (!run.ended) {
      lines.push("No complete report. Check the runner output.", "");
    } else
      lines.push(
        `[${run.steps} steps](./${label}/report.json) · ${run.ended}`,
        "",
        run.summary ?? "No closing summary.",
        "",
      );
    for (const f of run.findings) {
      lines.push(
        `### ${f.kind} (${f.severity}/5) — ${f.title}`,
        "",
        ...(f.evidence ? [`[Screenshot](${f.evidence})`, ""] : []),
        ...(f.duplicates ?? []).flatMap((duplicate) => [
          `Also reported by ${jobLabel({ area: run.area, scenario: duplicate.scenario })}` +
            (duplicate.evidence
              ? ` ([Screenshot](${duplicate.evidence}))`
              : ""),
          "",
        ]),
        ...f.reproduction.map((step, i) => `${i + 1}. ${step}`),
        "",
        `Expected ${f.expected}`,
        "",
        `Observed ${f.actual}`,
        "",
      );
    }
  }
  writeFileSync(resolve(dir, "summary.json"), JSON.stringify(runs, null, 2));
  writeFileSync(resolve(dir, "summary.md"), lines.join("\n"));
  console.log("Report", resolve(dir, "summary.md"));
  if (runs.some((r) => ["error", "incomplete"].includes(r.status))) return 2;
  return runs.some((r) => r.status === "issue") ? 1 : 0;
}
