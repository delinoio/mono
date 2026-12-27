// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for the recovery restart of `scripts/vps/configure-docker-logs.sh`:
// the daemon configuration already selects `local`, but the running daemon does
// not report that driver. The real script runs against stubbed `docker`,
// `dockerd`, `systemctl`, `timeout` and route guard commands. The `timeout`
// stub only runs the query, so these fixtures also run without GNU coreutils;
// `vps-host-scripts.test.mjs` covers the query deadline.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { pythonSkipReason } from "./fixture-python.mjs";

const source = fileURLToPath(
  new URL("../vps/configure-docker-logs.sh", import.meta.url),
);

function skipReason() {
  if (process.platform === "win32") return "the deploy scripts run on Linux";
  const [major, minor] = spawnSync(
    "bash",
    ["-c", 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"'],
    {
      encoding: "utf8",
    },
  )
    .stdout?.trim()
    .split(" ")
    .map(Number) ?? [0, 0];
  if (major < 4 || (major === 4 && minor < 4)) {
    return "the deploy scripts need Bash 4.4 or newer";
  }
  return pythonSkipReason();
}
const skip = skipReason();

// `driver` is what the daemon reports before a restart: a driver name, `failed`
// for a query that exits non-zero or `killed` for a query that reaches its
// deadline (the exit status of GNU `timeout` after SIGKILL).
function run(t, { content, driver, engineVersion = "", guardStatus = 0 } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "docker-logs-recovery-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const bin = join(dir, "bin");
  mkdirSync(bin);
  const stub = (path, body) => {
    writeFileSync(path, `#!/usr/bin/env bash\n${body}\n`);
    chmodSync(path, 0o755);
  };
  const record = (name) => `echo "${name}" >> "$STUB_DIR/calls"`;
  const dockerd = join(dir, "dockerd");
  stub(
    dockerd,
    `${record("probe")}
[[ -n "$STUB_ENGINE_VERSION" ]] || exit 1
printf 'Docker version %s, build abc123\\n' "$STUB_ENGINE_VERSION"`,
  );
  stub(join(bin, "timeout"), 'shift 2\nexec "$@"');
  stub(
    join(bin, "docker"),
    `${record("query")}
driver="$(< "$STUB_DIR/driver")"
case "$driver" in
  failed) exit 1 ;;
  killed) exit 137 ;;
esac
printf '%s\\n' "$driver"`,
  );
  stub(
    join(bin, "systemctl"),
    `${record("restart")}
printf local > "$STUB_DIR/driver"`,
  );
  // The script finds the route guard next to itself, and the fixture copy
  // redirects the absolute daemon path to the stub.
  stub(
    join(dir, "start-caddy.sh"),
    `${record("guard")}
exit "$STUB_GUARD_STATUS"`,
  );
  const script = join(dir, "configure-docker-logs.sh");
  writeFileSync(
    script,
    readFileSync(source, "utf8").replace('"/usr/bin/dockerd"', () =>
      JSON.stringify(dockerd),
    ),
  );
  const config = join(dir, "daemon.json");
  writeFileSync(config, content);
  writeFileSync(join(dir, "driver"), driver);
  writeFileSync(join(dir, "calls"), "");

  const result = spawnSync("bash", [script, config, dir], {
    encoding: "utf8",
    env: {
      ...process.env,
      PATH: `${bin}${delimiter}${process.env.PATH}`,
      STUB_DIR: dir,
      STUB_ENGINE_VERSION: engineVersion,
      STUB_GUARD_STATUS: String(guardStatus),
    },
  });
  return {
    ...result,
    content: readFileSync(config, "utf8"),
    calls: readFileSync(join(dir, "calls"), "utf8").split("\n").filter(Boolean),
  };
}

// An unusual layout shows that the file keeps its exact bytes.
const localConfig = (options) =>
  `{"log-driver":"local",   "log-opts":${JSON.stringify(options)}}\n\n`;

test(
  "a recovery restart is refused for log options that the local driver rejects",
  { skip },
  (t) => {
    for (const { options, engineVersion, diagnostic, probes = [] } of [
      {
        options: { "syslog-address": "udp://127.0.0.1:514" },
        diagnostic: /unsupported by the local log driver \('syslog-address'\)/,
      },
      {
        options: { "cache-syslog-address": "udp://127.0.0.1:514" },
        diagnostic:
          /unsupported by the local log driver \('cache-syslog-address'\)/,
      },
      {
        options: ["max-size"],
        diagnostic: /must hold a JSON object or null for log-opts/,
      },
      {
        options: { labels: "service" },
        engineVersion: "29.4.3",
        diagnostic:
          /\('labels'\) that require Docker Engine 29\.5\.0 or newer \(found Docker Engine 29\.4\.3\)/,
        probes: ["probe"],
      },
      {
        options: { "cache-tag": "service" },
        diagnostic:
          /\('cache-tag'\) that require .*could not verify a stable release/,
        probes: ["probe"],
      },
      {
        options: { "max-file": "1", compress: "true" },
        diagnostic: /'max-file' to 1 and 'compress' to a true value/,
      },
      {
        options: { "max-file": "1" },
        diagnostic: /'max-file' to 1 without 'compress'/,
      },
    ]) {
      for (const driver of ["json-file", "failed", "killed"]) {
        const content = localConfig(options);
        const result = run(t, { content, driver, engineVersion });
        const label = `${JSON.stringify(options)} with a ${driver} query`;
        assert.equal(result.status, 1, `${label}: ${result.stderr}`);
        assert.match(result.stderr, diagnostic, label);
        assert.match(
          result.stderr,
          /was not changed and Docker was not restarted/,
          label,
        );
        assert.equal(result.content, content, label);
        // The route guard and the restart never run.
        assert.deepEqual(result.calls, ["query", ...probes], label);
      }
    }
  },
);

test(
  "a daemon that reports local returns without checking the log options",
  { skip },
  (t) => {
    for (const options of [
      { "syslog-address": "udp://127.0.0.1:514" },
      { labels: "service" },
      { "max-file": "1" },
    ]) {
      const content = localConfig(options);
      const result = run(t, { content, driver: "local" });
      const label = JSON.stringify(options);
      assert.equal(result.status, 0, `${label}: ${result.stderr}`);
      assert.equal(result.content, content, label);
      assert.deepEqual(result.calls, ["query"], label);
    }
  },
);

test(
  "a recovery restart with usable log options runs the route guard and confirms local",
  { skip },
  (t) => {
    for (const driver of ["json-file", "failed", "killed"]) {
      const content = localConfig({
        labels: "service",
        "max-file": "1",
        compress: "false",
      });
      const accepted = run(t, { content, driver, engineVersion: "29.5.0" });
      assert.equal(accepted.status, 0, `${driver}: ${accepted.stderr}`);
      assert.equal(accepted.content, content, driver);
      assert.deepEqual(
        accepted.calls,
        ["query", "probe", "guard", "restart", "query"],
        driver,
      );

      const rejected = run(t, {
        content,
        driver,
        engineVersion: "29.5.0",
        guardStatus: 1,
      });
      assert.equal(rejected.status, 1, `${driver}: ${rejected.stderr}`);
      assert.equal(rejected.content, content, driver);
      assert.deepEqual(rejected.calls, ["query", "probe", "guard"], driver);
    }
  },
);
