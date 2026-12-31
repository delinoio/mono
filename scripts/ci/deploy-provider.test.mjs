// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for `deploy-provider.sh`, the provider helper of the deploy steps
// in `.github/workflows/deploy.yml`, against a stubbed `curl`.
// `deploy-targets.test.mjs` covers the scripts that call it.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  readFileSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { delimiter, join } from "node:path";
import test from "node:test";
import { baseEnv, root, scratch, skip } from "./deploy-fixtures.mjs";
import { deadlineSkipReason } from "./fixture-deadline.mjs";

const provider = join(root, "scripts/ci/deploy-provider.sh");

// Stubs `curl`. Responses are keyed by `curl`. Each response is used once and
// the last one repeats; {exit} makes the call fail.
function stubProvider(dir, responses) {
  const bin = join(dir, "bin");
  mkdirSync(bin, { recursive: true });
  writeFileSync(join(bin, "package.json"), '{"type":"commonjs"}\n');
  writeFileSync(join(dir, "responses.json"), JSON.stringify(responses));
  writeFileSync(join(dir, "calls.log"), "");
  for (const command of ["curl"]) {
    const file = join(bin, command);
    writeFileSync(
      file,
      `#!/usr/bin/env node
const fs = require("node:fs");
const dir = ${JSON.stringify(dir)};
const command = ${JSON.stringify(command)};
const args = process.argv.slice(2);
const key = command === "curl" ? "curl" : args.slice(0, 2).join(" ");
fs.appendFileSync(dir + "/calls.log", command + " " + args.join(" ") + "\\n");
const responses = JSON.parse(fs.readFileSync(dir + "/responses.json", "utf8"));
const state = dir + "/count-" + key.replace(/\\W/g, "_");
const count = fs.existsSync(state) ? Number(fs.readFileSync(state, "utf8")) : 0;
fs.writeFileSync(state, String(count + 1));
const list = responses[key] ?? [{ stdout: "" }];
const response = list[Math.min(count, list.length - 1)];
if (response.ignoreTerm) {
  // Ignore SIGTERM (the handler also keeps the process alive) and record the
  // PID so a test can check that the process was killed.
  process.on("SIGTERM", () => {});
  fs.writeFileSync(dir + "/ignore-term.pid", String(process.pid));
}
if (response.sleep) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, response.sleep * 1000);
}
if (response.exit) {
  process.stderr.write("stub failure\\n");
  process.exit(response.exit);
}
process.stdout.write(
  typeof response.stdout === "string" ? response.stdout : JSON.stringify(response.stdout),
);
`,
    );
    chmodSync(file, 0o755);
  }
  return bin;
}

// The wait commands need GNU coreutils `timeout` (or `gtimeout`).
const hasTimeout = ["timeout", "gtimeout"].some(
  (command) => spawnSync("sh", ["-c", `command -v ${command}`]).status === 0,
);
const skipWait =
  skip || (!hasTimeout && "GNU coreutils timeout is not installed");

function runProvider(
  t,
  args,
  { responses = {}, input, env = {}, stubTiming = false } = {},
) {
  const dir = scratch(t);
  const bin = stubProvider(dir, responses);
  const timingFile = join(dir, "timing.bash");
  if (stubTiming) {
    // Turn SECONDS into an ordinary variable and advance it on each sleep.
    writeFileSync(
      timingFile,
      String.raw`
unset SECONDS
SECONDS=0
timeout() {
  # GNU timeout gets --signal=KILL from the provider; log the seconds only.
  if [[ "$1" == --signal=KILL ]]; then shift; fi
  printf 'timeout %s\n' "$1" >> "$STUB_DIR/calls.log"
  shift
  "$@"
}
sleep() {
  printf 'sleep %s\n' "$1" >> "$STUB_DIR/calls.log"
  SECONDS=$((SECONDS + $1))
}
`,
    );
  }
  const result = spawnSync("bash", [provider, ...args], {
    encoding: "utf8",
    input,
    env: {
      ...baseEnv,
      PATH: `${bin}${delimiter}${baseEnv.PATH}`,
      CLOUDFLARE_API_TOKEN: "token",
      CLOUDFLARE_ACCOUNT_ID: "account",
      DEPLOY_POLL_INTERVAL: "0",
      DEPLOY_POLL_TIMEOUT: "30",
      ...(stubTiming ? { BASH_ENV: timingFile, STUB_DIR: dir } : {}),
      ...env,
    },
  });
  return {
    ...result,
    dir,
    calls: readFileSync(join(dir, "calls.log"), "utf8"),
  };
}

const pagesStage = (name, status, environment = "production") => ({
  stdout: { result: { environment, latest_stage: { name, status } } },
});

test(
  "provider reads the Pages deployment id from Wrangler output",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(
      file,
      '{"type":"wrangler-session","version":1}\n{"type":"pages-deploy","version":1,"deployment_id":"pages-1"}\n',
    );
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout.trim(), "pages-1");
    writeFileSync(file, '{"type":"wrangler-session","version":1}\n');
    assert.equal(runProvider(t, ["pages-id", file]).status, 1);
  },
);

test(
  "provider reads the same Pages deployment id from every spelling of the path",
  { skip },
  (t) => {
    const dir = scratch(t);
    const name = "-pages.ndjson";
    writeFileSync(
      join(dir, name),
      '{"type":"pages-deploy","version":1,"deployment_id":"pages-dash"}\n',
    );
    // A relative name that starts with `-` must not be read as a jq option.
    for (const path of ["./-pages.ndjson", "-pages.ndjson", join(dir, name)]) {
      const result = spawnSync("bash", [provider, "pages-id", path], {
        cwd: dir,
        encoding: "utf8",
        env: baseEnv,
      });
      assert.equal(result.status, 0, `${path}: ${result.stderr}`);
      assert.equal(result.stdout.trim(), "pages-dash", path);
    }
    // A name without a dash behaves the same, and a missing file keeps its error.
    writeFileSync(
      join(dir, "pages.ndjson"),
      '{"type":"pages-deploy","version":1,"deployment_id":"pages-plain"}\n',
    );
    const plain = spawnSync("bash", [provider, "pages-id", "pages.ndjson"], {
      cwd: dir,
      encoding: "utf8",
      env: baseEnv,
    });
    assert.equal(plain.stdout.trim(), "pages-plain", plain.stderr);
    const missing = spawnSync("bash", [provider, "pages-id", "-missing"], {
      cwd: dir,
      encoding: "utf8",
      env: baseEnv,
    });
    assert.equal(missing.status, 1);
    assert.equal(
      missing.stderr.trim(),
      "::error::wrangler pages deploy returned no deployment id.",
    );
  },
);

const providerUsage = /usage: .*pages-id <file> \| wait-pages <project> <id>/;

for (const args of [
  ["pages-id"],
  ["read-pages"],
  ["read-pages", "proj"],
  ["wait-pages"],
  ["wait-pages", "proj"],
]) {
  test(
    `provider prints the usage line for \`${args.join(" ")}\``,
    { skip },
    (t) => {
      const result = runProvider(t, args);
      assert.equal(result.status, 2, result.stderr);
      assert.match(result.stderr, providerUsage);
      assert.doesNotMatch(result.stderr, /unbound variable/);
      // The usage check stops the script before any provider CLI call.
      assert.equal(result.calls, "");
    },
  );
}

test(
  "provider reports a missing argument before a missing timeout command",
  { skip },
  (t) => {
    // A PATH that holds only `bash` hides both `timeout` and `gtimeout`.
    const bin = join(scratch(t), "bash-only");
    mkdirSync(bin);
    const bash = spawnSync("sh", ["-c", "command -v bash"], {
      encoding: "utf8",
    }).stdout.trim();
    symlinkSync(bash, join(bin, "bash"));
    const result = runProvider(t, ["wait-pages"], { env: { PATH: bin } });
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, providerUsage);
    assert.doesNotMatch(result.stderr, /timeout/);
  },
);

test("provider keeps its other bad-usage and error exits", { skip }, (t) => {
  // The Railway commands no longer exist.
  for (const args of [
    [],
    ["bogus"],
    ["railway-id"],
    ["wait-railway", "a", "b"],
  ]) {
    const result = runProvider(t, args);
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, providerUsage);
  }
  // An empty value is an argument, not a missing one.
  const emptyFile = runProvider(t, ["pages-id", ""]);
  assert.equal(emptyFile.status, 1);
  assert.match(
    emptyFile.stderr,
    /::error::wrangler pages deploy returned no deployment id\./,
  );
});

test("provider waits for the Pages deploy stage", { skip: skipWait }, (t) => {
  const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
    responses: {
      curl: [
        pagesStage("build", "active"),
        pagesStage("deploy", "active"),
        pagesStage("deploy", "success"),
      ],
    },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const calls = result.calls.trimEnd().split("\n");
  assert.equal(calls.length, 3, result.calls);
  for (const call of calls) {
    assert.match(
      call,
      /^curl .* https:\/\/api\.cloudflare\.com\/client\/v4\/accounts\/account\/pages\/projects\/site\/deployments\/pages-1$/,
    );
  }
  assert.equal(
    result.stdout.replace(/\n$/, "").split("\n").at(-1),
    "Pages deployment pages-1 of site: production deploy success",
  );
});

test("provider uses decimal seconds for Pages polling", { skip }, (t) => {
  for (const [interval, timeout, timing, status] of [
    ["08", "010", ["timeout 10", "sleep 8", "timeout 2"], 0],
    ["8", "10", ["timeout 10", "sleep 8", "timeout 2"], 0],
    ["010", "08", ["timeout 8", "sleep 8"], 1],
    ["10", "8", ["timeout 8", "sleep 8"], 1],
    ["000", "08", ["timeout 8", "sleep 0", "timeout 8"], 0],
    ["08", "000", [], 1],
    ["", "", ["timeout 600", "sleep 10", "timeout 590"], 0],
  ]) {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [pagesStage("deploy", "active"), pagesStage("deploy", "success")],
      },
      env: { DEPLOY_POLL_INTERVAL: interval, DEPLOY_POLL_TIMEOUT: timeout },
      stubTiming: true,
    });
    const context = `interval=${JSON.stringify(interval)}, timeout=${JSON.stringify(timeout)}`;
    assert.equal(
      result.status,
      status,
      `${context}\n${result.stdout}${result.stderr}`,
    );
    assert.deepEqual(
      result.calls.split("\n").filter((call) => /^(timeout|sleep) /.test(call)),
      timing,
      context,
    );
  }
});

test(
  "provider fails on a failed or canceled Pages deployment",
  { skip: skipWait },
  (t) => {
    for (const [name, status] of [
      ["build", "failure"],
      ["deploy", "failure"],
      ["deploy", "canceled"],
    ]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: {
          curl: [pagesStage(name, status), pagesStage("deploy", "success")],
        },
      });
      assert.equal(result.status, 1, `${name} ${status}`);
      assert.match(
        result.stdout,
        new RegExp(`ended with production ${name} ${status}`),
      );
      assert.equal(result.calls.trimEnd().split("\n").length, 1);
    }
  },
);

test(
  "provider rejects a Pages record without a deployment id",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(file, '{"type":"pages-deploy","version":1}\n');
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 1);
    assert.equal(result.stdout, "");
    assert.match(result.stderr, /returned no deployment id/);
  },
);

test(
  "provider reports a missing or directory Wrangler output path without a jq error",
  { skip },
  (t) => {
    const dir = scratch(t);
    for (const path of [join(dir, "missing.ndjson"), dir]) {
      const result = runProvider(t, ["pages-id", path]);
      assert.equal(result.status, 1);
      assert.equal(result.stdout, "");
      assert.match(result.stderr, /returned no deployment id/);
      assert.doesNotMatch(result.stderr, /jq:/);
    }
  },
);

test(
  "provider reports a Wrangler output file with only non-JSON lines",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(file, "junk\n");
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 1);
    assert.equal(result.stdout, "");
    assert.match(result.stderr, /returned no deployment id/);
    assert.doesNotMatch(result.stderr, /jq:/);
  },
);

test(
  "provider skips non-JSON lines around a Pages deploy record",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(
      file,
      'junk\n{"type":"pages-deploy","version":1,"deployment_id":"pages-1"}\n',
    );
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout.trim(), "pages-1");
  },
);

test(
  "provider tolerates a few failed Pages status reads",
  { skip: skipWait },
  (t) => {
    const ok = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          { exit: 22 },
          { exit: 22 },
          pagesStage("deploy", "active"),
          { exit: 22 },
          { exit: 22 },
          { exit: 22 },
          pagesStage("deploy", "success"),
        ],
      },
    });
    assert.equal(ok.status, 0, ok.stdout + ok.stderr);
    assert.match(ok.stdout, /failure 3 of 5/);
    const failed = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: { curl: [{ exit: 22 }] },
    });
    assert.equal(failed.status, 1);
    assert.match(failed.stdout, /5 times in a row/);
  },
);

test(
  "provider retries unusable Pages status bodies",
  { skip: skipWait },
  (t) => {
    const success = pagesStage("deploy", "success");
    const successBody = JSON.stringify(success.stdout);
    for (const stdout of [
      "",
      " \n",
      "{",
      {},
      { result: null },
      { result: { latest_stage: { name: "deploy", status: "success" } } },
      { result: { environment: "production" } },
      {
        result: { environment: "production", latest_stage: { name: "deploy" } },
      },
      pagesStage("", "success").stdout,
      pagesStage("deploy", " ").stdout,
      pagesStage("deploy", "success\n").stdout,
      pagesStage("deploy", "success", true).stdout,
      `${successBody}\n${successBody}`,
    ]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: { curl: [{ stdout }, success] },
        env: { DEPLOY_POLL_ERRORS: "2" },
      });
      const context = JSON.stringify(stdout);
      assert.equal(
        result.status,
        0,
        `${context}\n${result.stdout}${result.stderr}`,
      );
      assert.match(result.stdout, /Could not read .* \(failure 1 of 2\)/);
      assert.match(result.stdout, /production deploy success/);
      assert.equal(result.calls.trimEnd().split("\n").length, 2, context);
    }
  },
);

test(
  "provider exhausts the Pages failed-read limit on unusable status bodies",
  { skip: skipWait },
  (t) => {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          { stdout: "" },
          { stdout: {} },
          { stdout: "{" },
          pagesStage("deploy", "success"),
        ],
      },
      env: { DEPLOY_POLL_ERRORS: "3" },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /failure 1 of 3/);
    assert.match(result.stdout, /failure 2 of 3/);
    assert.match(result.stdout, /Could not read .* 3 times in a row/);
    assert.equal(result.calls.trimEnd().split("\n").length, 3);
  },
);

test(
  "provider treats the Pages failed-read limit as decimal",
  { skip: skipWait },
  (t) => {
    const responses = {
      curl: [
        ...Array.from({ length: 8 }, () => ({ exit: 22 })),
        pagesStage("deploy", "success"),
      ],
    };
    for (const [limit, status, reads, message] of [
      ["08", 1, 8, /8 times in a row/],
      ["010", 0, 9, /production deploy success/],
      ["000", 1, 1, /0 times in a row/],
    ]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses,
        env: { DEPLOY_POLL_ERRORS: limit },
      });
      assert.equal(result.status, status, result.stdout + result.stderr);
      assert.equal(result.calls.trimEnd().split("\n").length, reads, limit);
      assert.match(result.stdout, message);
      assert.equal(result.stderr, "stub failure\n".repeat(Math.min(reads, 8)));
    }
  },
);

test(
  "provider rejects invalid Pages failed-read limits before polling",
  { skip: skipWait },
  (t) => {
    for (const limit of ["1+1", "18446744073709551624"]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: { curl: [pagesStage("deploy", "success")] },
        env: { DEPLOY_POLL_ERRORS: limit },
      });
      assert.equal(result.status, 2, result.stdout + result.stderr);
      assert.equal(result.calls, "");
      assert.equal(
        result.stderr.trim(),
        "::error::DEPLOY_POLL_ERRORS must be a non-negative decimal integer in range.",
      );
    }
  },
);

test(
  "provider rejects out-of-range Pages poll durations before polling",
  { skip: skipWait },
  (t) => {
    const oversized = ["86401", "18446744073709551616", "9".repeat(40)];
    const invalid = [...oversized, "1+1", "-1", "1.5", "ten"];
    for (const name of ["DEPLOY_POLL_TIMEOUT", "DEPLOY_POLL_INTERVAL"]) {
      for (const value of invalid) {
        const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
          responses: { curl: [pagesStage("deploy", "success")] },
          env: { [name]: value },
          stubTiming: true,
        });
        const context = `${name}=${value}`;
        assert.equal(
          result.status,
          2,
          `${context}\n${result.stdout}${result.stderr}`,
        );
        // No status read, timeout, or sleep process ran.
        assert.equal(result.calls, "", context);
        assert.equal(result.stdout, "", context);
        assert.equal(
          result.stderr.trim(),
          `::error::${name} must be a non-negative decimal integer of at most 86400 seconds.`,
          context,
        );
      }
    }
  },
);

test(
  "provider accepts the maximum Pages poll duration with leading zeros",
  { skip: skipWait },
  (t) => {
    for (const value of ["86400", "0086400"]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: { curl: [pagesStage("deploy", "success")] },
        env: { DEPLOY_POLL_TIMEOUT: value, DEPLOY_POLL_INTERVAL: value },
        stubTiming: true,
      });
      assert.equal(result.status, 0, result.stdout + result.stderr);
      assert.deepEqual(
        result.calls
          .split("\n")
          .filter((call) => /^(timeout|sleep) /.test(call)),
        ["timeout 86400"],
        value,
      );
    }
  },
);

test(
  "provider gives up on a Pages deployment after the timeout",
  { skip: skipWait },
  (t) => {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: { curl: [pagesStage("deploy", "active")] },
      env: { DEPLOY_POLL_TIMEOUT: "0" },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /did not finish within 0 seconds/);
  },
);

test(
  "provider does not wait for a status read past the deadline",
  { skip: skipWait },
  (t) => {
    const started = Date.now();
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: { curl: [{ sleep: 5, ...pagesStage("deploy", "success") }] },
      env: { DEPLOY_POLL_TIMEOUT: "1" },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /did not finish within 1 seconds/);
    assert.ok(Date.now() - started < 4000, "the slow read was not cut off");
  },
);

// Only GNU timeout signals the whole process group on SIGKILL. uutils timeout
// (the Ubuntu 26.04 default) kills the direct child only, so a SIGTERM-ignoring
// grandchild survives there; the provider cannot cover that case.
test(
  "provider kills a status read that ignores SIGTERM at the deadline",
  { skip: skipWait || deadlineSkipReason() },
  (t) => {
    const started = Date.now();
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          { sleep: 20, ignoreTerm: true, ...pagesStage("deploy", "success") },
        ],
      },
      env: { DEPLOY_POLL_TIMEOUT: "1" },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /did not finish within 1 seconds/);
    // The stub would otherwise sleep for 20s.
    assert.ok(Date.now() - started < 15000, "the status read held the poll");
    // The stub writes the PID of the TERM-ignoring process; none may remain.
    const pidFile = join(result.dir, "ignore-term.pid");
    assert.ok(existsSync(pidFile), "the TERM-ignoring stub did not run");
    const pid = Number(readFileSync(pidFile, "utf8"));
    // The kill is already sent, but the process disappears only after the
    // kernel and its new parent reap it, which a loaded host delays. A zombie
    // (state Z) is dead; wait up to 10s for it to go.
    const gone = () => {
      try {
        process.kill(pid, 0);
      } catch (error) {
        return error.code === "ESRCH";
      }
      try {
        return /^\d+ \(.*\) Z /s.test(
          readFileSync(`/proc/${pid}/stat`, "utf8"),
        );
      } catch {
        return true;
      }
    };
    for (let tries = 0; tries < 100 && !gone(); tries += 1) {
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 100);
    }
    assert.ok(gone(), "the TERM-ignoring status process is still running");
  },
);

test(
  "provider fails on a Pages preview deployment",
  { skip: skipWait },
  (t) => {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          pagesStage("deploy", "success", "preview"),
          pagesStage("deploy", "success"),
        ],
      },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /ended with preview deploy success/);
    assert.equal(result.calls.trimEnd().split("\n").length, 1);
  },
);
