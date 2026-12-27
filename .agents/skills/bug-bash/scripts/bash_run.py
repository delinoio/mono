#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Local run ledger for the Delino bug bash. No network access."""
import argparse
import csv
import json
from pathlib import Path
import re
import subprocess
import tempfile
import time
from datetime import datetime, timezone

DOMAINS = {"gateway cloud": "delino-gateway-cloud", "gateway": "delino-gateway-cloud"}
FIELDS = ("area", "title", "severity", "proof", "steps", "expected", "actual", "source", "evidence")


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def git(*args):
    return subprocess.check_output(["git", *args], text=True).strip()


def stamp(seconds):
    return datetime.fromtimestamp(seconds, timezone.utc).isoformat(timespec="seconds")


def write(path, text):
    tmp = path.with_suffix(path.suffix + ".new")
    tmp.write_text(text, encoding="utf-8")
    tmp.replace(path)


def table(path, names, rows):
    tmp = path.with_suffix(".csv.new")
    with tmp.open("w", encoding="utf-8-sig", newline="") as out:
        writer = csv.writer(out)
        writer.writerow(names)
        for row in rows:
            writer.writerow([("'" + str(v) if str(v).lstrip().startswith(("=", "-", "+", "@")) else v)
                             for v in (row[k] for k in names)])
    tmp.replace(path)


def lines(path):
    return [json.loads(s) for s in path.read_text(encoding="utf-8").splitlines() if s.strip()]


def dump(rows):
    return "".join(json.dumps(row, ensure_ascii=False) + "\n" for row in rows)


def duration(value):
    match = re.fullmatch(r"([1-9]\d*)(s|m|h)", value)
    if not match:
        raise argparse.ArgumentTypeError("Use a positive duration such as 45s, 30m or 1h")
    return int(match[1]) * {"s": 1, "m": 60, "h": 3600}[match[2]]


def start(args, root):
    count, seconds = args.count, args.duration
    require(args.until is None or args.until.strip(), "Describe the stop condition")
    if count is None and seconds is None and not args.until:
        count, seconds = 500, 3600
    require((count is None or count > 0) and args.workers > 0, "Use positive limits")
    require((root / "docs/repository-qa-contract.md").is_file(), "Run in Delino mono")
    base = root / ".t3-tmp" if "/.t3/worktrees/" in str(root) else Path(tempfile.gettempdir())
    base.mkdir(exist_ok=True)
    now = time.time()
    run = Path(tempfile.mkdtemp(prefix="bug-bash-" + time.strftime("%Y%m%d-", time.gmtime(now)), dir=base))
    state = dict(run=run.name, revision=git("rev-parse", "HEAD"), scope=args.scope,
                 workers=args.workers, count=count, started=now, until=args.until,
                 deadline=now + seconds if seconds else None, findings=[], stopped=None)
    write(run / "run.json", json.dumps(state, ensure_ascii=False))
    print(run)


def reason(state, now):
    if state["stopped"]:
        return state["stopped"]
    if state["deadline"] and now >= state["deadline"]:
        return "time"
    if state["count"] and len(state["findings"]) >= state["count"]:
        return "count"
    return None


def normalize(s):
    return " ".join(s.casefold().split())


def reviewed(row, root, tracked):
    require(all(isinstance(row.get(k), str) and row[k].strip()
                for k in FIELDS if k != "severity"), "Missing or empty finding text")
    require(type(row.get("severity")) is int and 1 <= row["severity"] <= 5, "Invalid severity")
    item = {k: v.strip() if isinstance(v, str) else v for k, v in row.items() if k in FIELDS}
    item["proof"] = item["proof"].title()
    require(item["proof"] in ("Browser", "Test"), "Require observed browser or test evidence")
    require(len(item["title"].splitlines()) == 1 and len(item["title"]) <= 200, "Use a concise single-line title")
    area = item["area"].lower()
    domain = row.get("domain", DOMAINS.get(area, area))
    require(re.fullmatch("[a-z][a-z0-9-]*", domain), "Supply a contract domain")
    item["domain"] = domain
    src, sep, line = item["source"].rpartition(":")
    require(sep and line.isdecimal() and src in tracked and (root / src).resolve().is_relative_to(root),
            "Use a tracked repository file and line number")
    require(0 < int(line) <= len((root / src).read_text(encoding="utf-8").splitlines()), "Bad source line")
    for value in item.values():
        require(not re.search(r"(?im)^\s*## |/Users/|/\.t3-tmp/|bearer\s+[a-z0-9._-]{12,}|-----BEGIN .*PRIVATE KEY|\beyJ[\w-]{15,}\.", str(value)),
                "Review private content or injected headings before accepting")
    return item


def issue(state, item):
    marker = state["run"] + "/" + item["id"]
    method = "Local browser with QA data" if item["proof"] == "Browser" else "Controlled local test"
    title = item["domain"] + ": " + item["title"]
    body = f"""## Summary

{item['title'].rstrip('.')}.

## Evidence

- {marker}
- {item['area']} · {method} · severity {item['severity']}/5
- `{item['source']}` at `{state['revision']}`

{item['evidence']}

## Current Gap

{item['actual']}

## Proposed Scope

Correct the affected behavior in `{item['source'].rsplit(':', 1)[0]}` and cover the reported case with a regression test.

## Acceptance Criteria

- {item['expected']}

## Test Scenarios

{item['steps']}

## Out of Scope

Unrelated {item['area']} workflows and production data changes."""
    return dict(marker=marker, title=title, description=body)


def export(run, state):
    rows = state["findings"]
    write(run / "findings.jsonl", dump(rows))
    table(run / "findings.csv", ("id", *FIELDS), rows)
    write(run / "drafts.jsonl", dump([issue(state, row) for row in rows]))
    summary = [f"# {state['scope']} bug bash", "",
               f"{len(rows)} findings · stopped by {state['stopped']} · `{state['revision']}`", ""]
    for row in sorted(rows, key=lambda r: -r["severity"]):
        summary.extend([f"## {row['id']} · {row['area']} · {row['title']}", "",
                        f"{row['severity']}/5 · {row['proof']} · `{row['source']}`", ""])
        for k in ("steps", "expected", "actual", "evidence"):
            summary.extend([f"**{k.title()}**  {row[k]}", ""])
    write(run / "findings.md", "\n".join(summary))


def reconcile(run, state, path):
    require(state["stopped"], "Finish discovery first")
    expected = [issue(state, row) for row in state["findings"]]
    require(lines(run / "drafts.jsonl") == expected, "Drafts differ from the frozen register")
    drafts = {r["marker"]: r for r in expected}
    seen, keys = {}, set()
    for r in lines(path):
        marker, key = r["marker"], r["key"]
        require(marker in drafts and marker not in seen and key not in keys, "Unknown or duplicate match")
        require(re.fullmatch(r"AI-[1-9]\d*", key) and r["title"] == drafts[marker]["title"],
                "Unexpected team or title, inspect the match")
        require(r["status"] == "Triage", f"Check workflow status for {key}")
        require(re.fullmatch(rf"https://linear\.app/delinoio/issue/{key}(/.*)?", r["url"]),
                "Unexpected Linear URL")
        keys.add(key)
        seen[marker] = r
    output = run / "linear.csv"
    if output.exists():
        with output.open(encoding="utf-8-sig") as f:
            for old in csv.DictReader(f):
                require(old["marker"] in seen and seen[old["marker"]]["key"] == old["key"],
                        "Snapshot lost a verified mapping. Recheck pagination and in-flight requests.")
    table(output, ("marker", "key", "url", "status", "title"), [seen[k] for k in drafts if k in seen])
    missing = [v for k, v in drafts.items() if k not in seen]
    write(run / "unmatched.jsonl", dump(missing))
    print(json.dumps(dict(verified=len(seen), unmatched=len(missing))))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    p = sub.add_parser("start")
    p.add_argument("--count", type=int)
    p.add_argument("--duration", type=duration)
    p.add_argument("--until", type=str)
    p.add_argument("--workers", type=int, default=12)
    p.add_argument("--scope", default="Console")
    for cmd in ("status", "accept", "finish", "reconcile"):
        p = sub.add_parser(cmd)
        p.add_argument("run", type=Path)
        if cmd in ("accept", "reconcile"):
            p.add_argument("input", type=Path)
        if cmd == "finish":
            p.add_argument("--reason")
    args = parser.parse_args()
    root = Path(git("rev-parse", "--show-toplevel"))
    require(root == Path.cwd(), "Run from the repository root")
    if args.command == "start":
        return start(args, root)
    run = args.run.resolve()
    state = json.loads((run / "run.json").read_text())
    if args.command == "reconcile":
        return reconcile(run, state, args.input)
    if args.command == "accept":
        require(not state["stopped"], "The register is frozen")
        require(git("rev-parse", "HEAD") == state["revision"], "Checkout changed during discovery")
        tracked = set(git("ls-files", "-z").split("\0"))
        titles = {(r["domain"], normalize(r["title"])) for r in state["findings"]}
        for row in lines(args.input):
            if reason(state, time.time()):
                break
            item = reviewed(row, root, tracked)
            key = (item["domain"], normalize(item["title"]))
            if key in titles:
                continue
            titles.add(key)
            now = time.time()
            if reason(state, now):
                break
            item["id"] = f"BB-{len(titles):03d}"
            state["findings"].append(item)
            state["stopped"] = reason(state, now)
    if args.command == "finish":
        state["stopped"] = reason(state, time.time()) or (args.reason or "").strip()
        require(state["stopped"], "Supply --reason if stopping before the count or deadline")
    if args.command in ("accept", "finish"):
        write(run / "run.json", json.dumps(state, ensure_ascii=False))
    if args.command == "finish":
        export(run, state)
    now = time.time()
    info = {k: v for k, v in state.items() if k != "findings"}
    info.update(accepted=len(state["findings"]), stop=reason(state, now), frozen=(run / "drafts.jsonl").exists())
    if state["deadline"]:
        info.update(deadlineUTC=stamp(state["deadline"]), secondsLeft=max(0, int(state["deadline"]-now)))
    print(json.dumps(info, ensure_ascii=False))


if __name__ == "__main__":
    main()
