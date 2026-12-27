// SPDX-License-Identifier: Apache-2.0
import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

export function summarize(area, run) {
  const result = run?.explore;
  if (!result) return { area, status: "error", steps: 0, findings: [] };
  const { steps, findings, ended, summary } = result;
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
    area,
    status,
    ended,
    steps: steps.length,
    summary,
    findings: findings.map((finding) => {
      const screenshot = artifacts.find(
        (item) => item.id === finding.artifactId && item.kind === "screenshot",
      );
      return screenshot
        ? { ...finding, evidence: `./${area}/results/${screenshot.path}` }
        : finding;
    }),
  };
}

export function report(dir, areas, suite = "Console") {
  const runs = areas.map((area) => {
    let run;
    try {
      run = JSON.parse(
        readFileSync(resolve(dir, area, "report.json"), "utf8"),
      ).run;
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    return summarize(area, run);
  });
  const lines = [
    `# Local ${suite} Bug Bash`,
    "",
    "These are agent observations. Confirm findings before filing.",
    "",
  ];
  for (const run of runs) {
    lines.push(`## ${run.area} — ${run.status}`, "");
    if (!run.ended) {
      lines.push("No report. Check the runner output.", "");
      continue;
    }
    lines.push(
      `[${run.steps} steps](./${run.area}/report.json) · ${run.ended}`,
      "",
      run.summary ?? "No closing summary.",
      "",
    );
    for (const f of run.findings) {
      lines.push(
        `### ${f.kind} (${f.severity}/5) — ${f.title}`,
        "",
        ...(f.evidence ? [`[Screenshot](${f.evidence})`, ""] : []),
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
