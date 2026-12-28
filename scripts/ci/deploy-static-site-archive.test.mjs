// SPDX-License-Identifier: Apache-2.0
//
// The static-site artifact of `.github/workflows/deploy.yml` must hold every
// planned site: `deploy-targets.sh pack-static-sites` and
// `unpack-static-sites` stop when the site list is incomplete.

import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { workflowJob } from "./workflow-job.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const targets = join(root, "scripts/ci/deploy-targets.sh");

// `deploy-targets.sh` needs Bash 4.4 or newer and jq.
function skipReason() {
  if (process.platform === "win32") return "the deploy scripts run on Linux";
  if (spawnSync("sh", ["-c", "command -v jq"]).status !== 0) {
    return "jq is not installed";
  }
  const [major = 0, minor = 0] =
    spawnSync(
      "bash",
      ["-c", 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"'],
      { encoding: "utf8" },
    )
      .stdout?.trim()
      .split(" ")
      .map(Number) ?? [];
  if (major < 4 || (major === 4 && minor < 4)) {
    return `the deploy scripts need Bash 4.4 or newer, found ${major}.${minor}`;
  }
  return false;
}
const skip = skipReason();

const sites = ["docs", "site"];
const plan = JSON.stringify(
  sites.map((name) => ({
    name,
    version: "1.0.0",
    project: name,
    output: `apps/${name}/dist`,
  })),
);

// A directory with both site outputs and an empty runner temp directory.
function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), "static-site-archive-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  for (const site of sites) {
    mkdirSync(join(dir, "apps", site, "dist"), { recursive: true });
    writeFileSync(join(dir, "apps", site, "dist", "index.html"), site);
  }
  mkdirSync(join(dir, "temp"));
  return dir;
}

// A `jq` that prints the first `rows` rows of the site list (the only `@tsv`
// program) and exits with `status`; every other program runs unchanged.
function jqWrapper(dir, rows, status) {
  const realJq = spawnSync("sh", ["-c", "command -v jq"], {
    encoding: "utf8",
  }).stdout.trim();
  const bin = join(dir, "bin");
  mkdirSync(bin, { recursive: true });
  const file = join(bin, "jq");
  writeFileSync(
    file,
    `#!/usr/bin/env bash
for arg in "$@"; do
  if [[ "$arg" == *@tsv* ]]; then
    "${realJq}" "$@" | head -n ${rows}
    exit ${status}
  fi
done
exec "${realJq}" "$@"
`,
  );
  chmodSync(file, 0o755);
  return bin;
}

function run(dir, command, { jqRows, jqExit, env = {} } = {}) {
  const bin = jqRows === undefined ? undefined : jqWrapper(dir, jqRows, jqExit);
  return spawnSync("bash", [targets, command], {
    cwd: dir,
    encoding: "utf8",
    env: {
      ...process.env,
      PATH: [bin, process.env.PATH].filter(Boolean).join(delimiter),
      SITES: plan,
      RUNNER_TEMP: join(dir, "temp"),
      SITES_ROOT: join(dir, "temp", "site-output"),
      ...env,
    },
  });
}

const archiveOf = (dir) => join(dir, "temp", "static-sites.tar.gz");

const listArchive = (archive) =>
  execFileSync("tar", ["-tzf", archive], { encoding: "utf8" })
    .split("\n")
    .filter((entry) => entry.endsWith("index.html"))
    .sort();

// A list that fails after no row or one row, and a list that is short although
// jq exits successfully.
const incompleteLists = [
  {
    jqRows: 0,
    jqExit: 17,
    error: /jq failed to list the deployables of SITES/,
  },
  {
    jqRows: 1,
    jqExit: 17,
    error: /jq failed to list the deployables of SITES/,
  },
  { jqRows: 1, jqExit: 0, error: /jq listed 1 of 2 deployables of SITES/ },
];

test("the site archive holds every planned output", { skip }, (t) => {
  const dir = fixture(t);
  const result = run(dir, "pack-static-sites");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(listArchive(archiveOf(dir)), [
    "apps/docs/dist/index.html",
    "apps/site/dist/index.html",
  ]);
});

test("an incomplete site list writes no archive", { skip }, (t) => {
  for (const { jqRows, jqExit, error } of incompleteLists) {
    const dir = fixture(t);
    const result = run(dir, "pack-static-sites", { jqRows, jqExit });
    const label = `${jqRows} rows, exit ${jqExit}`;
    assert.equal(result.status, 1, label + result.stdout + result.stderr);
    assert.match(result.stderr, error, label);
    assert.equal(existsSync(archiveOf(dir)), false, label);
  }
});

// Packs both sites and places the archive where the deploy job downloads it.
function downloadedArchive(t) {
  const dir = fixture(t);
  const packed = run(dir, "pack-static-sites");
  assert.equal(packed.status, 0, packed.stdout + packed.stderr);
  mkdirSync(join(dir, "temp", "static-sites"));
  execFileSync("mv", [
    archiveOf(dir),
    join(dir, "temp", "static-sites", "static-sites.tar.gz"),
  ]);
  return dir;
}

test("the deploy job unpacks every planned output", { skip }, (t) => {
  const dir = downloadedArchive(t);
  const result = run(dir, "unpack-static-sites");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  for (const site of sites) {
    assert.equal(
      readFileSync(
        join(dir, "temp", "site-output", "apps", site, "dist", "index.html"),
        "utf8",
      ),
      site,
    );
  }
});

test("an incomplete site list unpacks nothing", { skip }, (t) => {
  for (const { jqRows, jqExit, error } of incompleteLists) {
    const dir = downloadedArchive(t);
    const result = run(dir, "unpack-static-sites", { jqRows, jqExit });
    const label = `${jqRows} rows, exit ${jqExit}`;
    assert.equal(result.status, 1, label + result.stdout + result.stderr);
    assert.match(result.stderr, error, label);
    assert.equal(existsSync(join(dir, "temp", "site-output")), false, label);
  }
});

test("unpacking rejects a symlink in the build output", { skip }, (t) => {
  const dir = fixture(t);
  symlinkSync("index.html", join(dir, "apps", "site", "dist", "link"));
  mkdirSync(join(dir, "temp", "static-sites"));
  execFileSync(
    "tar",
    [
      "-czf",
      join(dir, "temp", "static-sites", "static-sites.tar.gz"),
      "apps/docs/dist",
      "apps/site/dist",
    ],
    { cwd: dir },
  );
  const result = run(dir, "unpack-static-sites");
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /not regular files or directories: .*dist\/link/);
});

test(
  "unpacking needs a directory outside the default checkout",
  { skip },
  (t) => {
    const dir = downloadedArchive(t);
    const result = run(dir, "unpack-static-sites", { env: { SITES_ROOT: "" } });
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /SITES_ROOT is not set/);
  },
);

test("deploy.yml packs and unpacks the site archive with deploy-targets.sh", () => {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  const build = workflowJob(workflow, "build-static-sites");
  const pack = build.indexOf(
    "run: scripts/ci/deploy-targets.sh pack-static-sites",
  );
  const upload = build.indexOf("uses: actions/upload-artifact@");
  assert.ok(pack >= 0 && upload > pack);
  const deploy = workflowJob(workflow, "deploy-static-sites");
  const unpack = deploy.indexOf(
    "run: scripts/ci/deploy-targets.sh unpack-static-sites",
  );
  const mutate = deploy.indexOf("scripts/ci/deploy-targets.sh static-sites");
  assert.ok(unpack >= 0 && mutate > unpack);
  // The server job waits for the site build, so a packaging failure stops
  // every deployment of the run.
  assert.match(
    workflowJob(workflow, "deploy-servers"),
    /needs:\n +\[\n(?: +[\w-]+,\n)* +build-static-sites,/,
  );
});

test("deploy.yml passes the site build only the mapped repository variables", () => {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  const build = workflowJob(workflow, "build-static-sites");
  // The whole `vars` context can exceed the 128 KiB limit of one Linux
  // environment string, so the step must not receive it.
  assert.doesNotMatch(build, /toJSON\(vars\)\s*\}\}/u);
  const expression = build.match(
    /^ {10}BUILD_VARIABLES: >-\n((?: {12}.*\n)+)/mu,
  )?.[1];
  assert.ok(expression, "Expected the BUILD_VARIABLES expression");
  const passed = [...expression.matchAll(/vars\.([A-Z0-9_]+) \|\| ''/gu)]
    .map((match) => match[1])
    .sort();
  const listed = [...expression.matchAll(/"([A-Z0-9_]+)":\{\d+\}/gu)]
    .map((match) => match[1])
    .sort();
  assert.deepEqual(passed, listed);

  const mapped = new Set();
  const files = execFileSync("git", ["ls-files", "--", "*package.json"], {
    cwd: root,
    encoding: "utf8",
  })
    .split("\n")
    .filter(Boolean);
  for (const file of files) {
    const pkg = JSON.parse(readFileSync(join(root, file), "utf8"));
    for (const variable of Object.values(pkg.deploy?.buildEnv ?? {})) {
      mapped.add(variable.toUpperCase());
    }
  }
  assert.ok(mapped.size > 0, "Expected mapped build variables");
  assert.deepEqual(passed, [...mapped].sort());
});
