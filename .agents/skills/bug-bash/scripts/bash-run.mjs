// SPDX-License-Identifier: Apache-2.0
// Local run ledger for the Delino bug bash. No network access.
import { execFileSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  renameSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { basename, join, resolve, sep } from "node:path";
import { isDeepStrictEqual, parseArgs } from "node:util";
import { isWorkspaceCli } from "../../../../scripts/ci/workspace-node.mjs";

const fields = [
  "area",
  "title",
  "severity",
  "proof",
  "steps",
  "expected",
  "actual",
  "source",
  "evidence",
];
const usage = `Usage: node .agents/skills/bug-bash/scripts/bash-run.mjs <command>
  start [--count N] [--duration 45s|30m|1h] [--until TEXT] [--workers N] [--scope NAME]
  status RUN
  accept RUN REVIEWED.jsonl
  finish RUN [--reason TEXT]
  reconcile RUN SNAPSHOT.jsonl`;

function check(condition, message) {
  if (!condition) throw new Error(message);
}

function git(...args) {
  return execFileSync("git", args, {
    encoding: "utf8",
    maxBuffer: 32 * 1024 * 1024,
  }).trimEnd();
}

function write(path, text) {
  writeFileSync(path + ".new", text);
  renameSync(path + ".new", path);
}

function lines(path) {
  return readFileSync(path, "utf8")
    .split("\n")
    .filter((line) => line.trim())
    .map((line) => JSON.parse(line));
}

function jsonLines(rows) {
  return rows.map((row) => JSON.stringify(row) + "\n").join("");
}

function csv(columns, rows) {
  function cell(value) {
    const text = /^\s*[=+@-]/u.test(value) ? "'" + value : String(value);
    return /[",\r\n]/u.test(text)
      ? '"' + text.replaceAll('"', '""') + '"'
      : text;
  }
  const records = rows.map((row) =>
    columns.map((key) => cell(row[key])).join(","),
  );
  return "\uFEFF" + [columns.join(","), ...records, ""].join("\r\n");
}

function positive(value) {
  check(
    /^[1-9]\d*$/u.test(value) && Number.isSafeInteger(Number(value)),
    "Use positive integer limits",
  );
  return Number(value);
}

function duration(value) {
  const match = /^([1-9]\d*)([smh])$/u.exec(value);
  check(match, "Use a positive duration such as 45s, 30m or 1h");
  return positive(match[1]) * { s: 1, m: 60, h: 3600 }[match[2]];
}

function start({
  count,
  duration: limit,
  until,
  workers = "12",
  scope = "Console",
}) {
  check(existsSync("docs/repository-qa-contract.md"), "Run in Delino mono");
  check(until === undefined || until.trim(), "Describe the stop condition");
  if (count === undefined && limit === undefined && until === undefined) {
    count = "500";
    limit = "1h";
  }
  const started = Date.now() / 1000;
  const deadline = limit === undefined ? null : started + duration(limit);
  check(
    deadline === null || Number.isFinite(new Date(deadline * 1000).getTime()),
    "Duration too long",
  );
  const state = {
    revision: git("rev-parse", "HEAD"),
    scope,
    workers: positive(workers),
    count: count === undefined ? null : positive(count),
    started,
    until: until ?? null,
    deadline,
    findings: [],
    stopped: null,
  };
  const base = process.cwd().includes("/.t3/worktrees/")
    ? resolve(".t3-tmp")
    : tmpdir();
  mkdirSync(base, { recursive: true });
  const date = new Date(started * 1000)
    .toISOString()
    .slice(0, 10)
    .replaceAll("-", "");
  const run = mkdtempSync(join(base, `bug-bash-${date}-`));
  state.run = basename(run);
  write(join(run, "run.json"), JSON.stringify(state));
  return run;
}

function reason(state, now) {
  if (state.stopped) return state.stopped;
  if (state.deadline !== null && now >= state.deadline) return "time";
  if (state.count !== null && state.findings.length >= state.count)
    return "count";
  return null;
}

function reviewed(row, tracked) {
  const item = {};
  for (const field of fields) {
    if (field === "severity") continue;
    check(
      typeof row[field] === "string" && row[field].trim(),
      `Missing or empty ${field}`,
    );
    item[field] = row[field].trim();
  }
  check(
    Number.isInteger(row.severity) && row.severity >= 1 && row.severity <= 5,
    "Invalid severity",
  );
  item.severity = row.severity;
  check(
    /^(browser|test)$/iu.test(item.proof),
    "Require observed browser or test evidence",
  );
  item.proof = item.proof.toLowerCase() === "browser" ? "Browser" : "Test";
  check(/^.{1,200}$/u.test(item.title), "Use a concise single-line title");
  const area = item.area.toLowerCase();
  item.domain =
    row.domain ??
    (["gateway", "gateway cloud"].includes(area)
      ? "delino-gateway-cloud"
      : area);
  check(
    typeof item.domain === "string" && /^[a-z][a-z0-9-]*$/u.test(item.domain),
    "Supply a contract domain",
  );
  const source = /^(.+):(\d+)$/u.exec(item.source);
  check(
    source &&
      tracked.has(source[1]) &&
      realpathSync(source[1]).startsWith(process.cwd() + sep),
    "Use a tracked repository file and line number",
  );
  const content = readFileSync(source[1], "utf8");
  const lineCount =
    content.split(/\r\n?|\n/u).length - Number(/[\r\n]$/u.test(content));
  check(
    Number(source[2]) > 0 && Number(source[2]) <= lineCount,
    "Bad source line",
  );
  const privateText =
    /^\s*## |\/Users\/|\/\.t3-tmp\/|bearer\s+[a-z0-9._-]{12,}|-----BEGIN .*PRIVATE KEY|\beyJ[\w-]{15,}\./imu;
  check(
    !Object.values(item).some((value) => privateText.test(value)),
    "Review private content or injected headings before accepting",
  );
  return item;
}

function titleKey(item) {
  return item.domain + ":" + item.title.toLowerCase().replace(/\s+/gu, " ");
}

function accept(state, input) {
  check(!state.stopped, "The register is frozen");
  check(
    git("rev-parse", "HEAD") === state.revision,
    "Checkout changed during discovery",
  );
  const tracked = new Set(git("ls-files", "-z").split("\0"));
  const titles = new Set(state.findings.map(titleKey));
  for (const row of lines(input)) {
    if (reason(state, Date.now() / 1000)) break;
    const item = reviewed(row, tracked);
    const key = titleKey(item);
    if (titles.has(key)) continue;
    const now = Date.now() / 1000;
    if (reason(state, now)) break;
    titles.add(key);
    item.id = "BB-" + String(state.findings.length + 1).padStart(3, "0");
    state.findings.push(item);
    state.stopped = reason(state, now);
  }
}

function issue(state, item) {
  const marker = state.run + "/" + item.id;
  const method =
    item.proof === "Browser"
      ? "Local browser with QA data"
      : "Controlled local test";
  const title = item.domain + ": " + item.title;
  const description = `## Summary

${item.title.replace(/\.+$/u, "")}.

## Evidence

- ${marker}
- ${item.area} · ${method} · severity ${item.severity}/5
- \`${item.source}\` at \`${state.revision}\`

${item.evidence}

## Current Gap

${item.actual}

## Proposed Scope

Correct the affected behavior in \`${item.source.slice(0, item.source.lastIndexOf(":"))}\` and cover the reported case with a regression test.

## Acceptance Criteria

- ${item.expected}

## Test Scenarios

${item.steps}

## Out of Scope

Unrelated ${item.area} workflows and production data changes.`;
  return { marker, title, description };
}

function exportResults(run, state) {
  const rows = state.findings;
  write(join(run, "findings.jsonl"), jsonLines(rows));
  write(join(run, "findings.csv"), csv(["id", ...fields], rows));
  const summary = [
    `# ${state.scope} bug bash`,
    "",
    `${rows.length} findings · stopped by ${state.stopped} · \`${state.revision}\``,
    "",
  ];
  for (const row of rows.toSorted((a, b) => b.severity - a.severity)) {
    summary.push(
      `## ${row.id} · ${row.area} · ${row.title}`,
      "",
      `${row.severity}/5 · ${row.proof} · \`${row.source}\``,
      "",
    );
    for (const label of ["Steps", "Expected", "Actual", "Evidence"]) {
      summary.push(`**${label}**  ${row[label.toLowerCase()]}`, "");
    }
  }
  write(join(run, "findings.md"), summary.join("\n"));
  write(
    join(run, "drafts.jsonl"),
    jsonLines(rows.map((row) => issue(state, row))),
  );
}

function reconcile(run, state, path) {
  const expected = state.findings.map((row) => issue(state, row));
  const frozenDrafts = join(run, "drafts.jsonl");
  if (state.frozen || existsSync(frozenDrafts)) {
    check(
      isDeepStrictEqual(lines(frozenDrafts), expected),
      "Drafts differ from the frozen register",
    );
  }
  const drafts = new Map(expected.map((draft) => [draft.marker, draft]));
  const seen = new Map();
  const keys = new Set();
  for (const row of lines(path)) {
    const { marker, key, title, status, url } = row;
    check(
      drafts.has(marker) && !seen.has(marker) && !keys.has(key),
      "Unknown or duplicate match",
    );
    check(
      typeof key === "string" &&
        /^AI-[1-9]\d*$/u.test(key) &&
        title === drafts.get(marker).title,
      "Unexpected team or title, inspect the match",
    );
    check(status === "Triage", `Check workflow status for ${key}`);
    const base = "https://linear.app/delinoio/issue/" + key;
    check(
      typeof url === "string" &&
        !/[\r\n]/u.test(url) &&
        (url === base || url.startsWith(base + "/")),
      "Unexpected Linear URL",
    );
    keys.add(key);
    seen.set(marker, row);
  }
  const output = join(run, "linear.csv");
  if (existsSync(output)) {
    // The first two columns contain only generated markers and Linear keys.
    // Both are unquoted. Titles and URLs cannot contain line breaks.
    const [, ...records] = readFileSync(output, "utf8")
      .trimEnd()
      .split(/\r?\n/u);
    for (const record of records) {
      const [marker, key] = record.split(",", 2);
      check(
        seen.has(marker) && seen.get(marker).key === key,
        "Snapshot lost a verified mapping. Recheck pagination and in-flight requests.",
      );
    }
  }
  const matches = expected
    .filter((draft) => seen.has(draft.marker))
    .map((draft) => seen.get(draft.marker));
  const missing = expected.filter((draft) => !seen.has(draft.marker));
  write(output, csv(["marker", "key", "url", "status", "title"], matches));
  write(join(run, "unmatched.jsonl"), jsonLines(missing));
  return { verified: seen.size, unmatched: missing.length };
}

export function main([command, ...args]) {
  if (command === "--help" || args.includes("--help")) return usage;
  const commands = {
    start: ["count", "duration", "workers", "until", "scope"],
    status: [],
    accept: [],
    finish: ["reason"],
    reconcile: [],
  };
  check(Object.hasOwn(commands, command), usage);
  const options = Object.fromEntries(
    commands[command].map((key) => [key, { type: "string" }]),
  );
  const { values, positionals } = parseArgs({
    args,
    options,
    allowPositionals: true,
  });
  const needsInput = command === "accept" || command === "reconcile";
  check(
    positionals.length === (command === "start" ? 0 : needsInput ? 2 : 1),
    usage,
  );
  check(
    realpathSync(git("rev-parse", "--show-toplevel")) === process.cwd(),
    "Run from the repository root",
  );
  if (command === "start") return start(values);
  const [run, input] = positionals;
  const path = join(run, "run.json");
  const state = JSON.parse(readFileSync(path, "utf8"));
  if (command === "reconcile") return reconcile(run, state, input);
  const previousCount = state.findings.length;
  if (command === "accept") accept(state, input);
  if (command === "finish") {
    state.stopped = reason(state, Date.now() / 1000) || values.reason?.trim();
    check(
      state.stopped,
      "Supply --reason if stopping before the count or deadline",
    );
    state.frozen = true;
  }
  if (command !== "status") write(path, JSON.stringify(state));
  if (command === "finish") exportResults(run, state);
  const now = Date.now() / 1000;
  const { findings, ...info } = state;
  info.accepted = findings.length;
  if (command === "accept") {
    info.newDrafts = findings
      .slice(previousCount)
      .map((row) => issue(state, row));
  }
  info.stop = reason(state, now);
  info.frozen = existsSync(join(run, "drafts.jsonl"));
  if (state.deadline !== null) {
    info.deadlineUTC = new Date(state.deadline * 1000)
      .toISOString()
      .replace(/\.\d{3}Z$/u, "+00:00");
    info.secondsLeft = Math.max(0, Math.floor(state.deadline - now));
  }
  return info;
}

if (isWorkspaceCli(import.meta)) {
  try {
    const result = main(process.argv.slice(2));
    console.log(typeof result === "string" ? result : JSON.stringify(result));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
