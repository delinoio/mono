// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { DeployPlanError, check, main } from "./deploy-plan.mjs";
import { root, status } from "./deploy-plan-fixtures.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";

test("main writes GitHub outputs and a summary", () => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  try {
    const statusPath = join(dir, "status.json");
    const outputPath = join(dir, "output");
    const idsPath = join(dir, "changeset-ids.json");
    const summaryPath = join(dir, "summary");
    writeFileSync(
      statusPath,
      JSON.stringify(status(["@servers/accounts-api", "0.1.0"])),
    );
    writeFileSync(outputPath, "");
    writeFileSync(summaryPath, "");
    main({
      argv: [statusPath, idsPath],
      env: { GITHUB_OUTPUT: outputPath, GITHUB_STEP_SUMMARY: summaryPath },
      repoRoot: root,
    });
    const outputs = Object.fromEntries(
      readFileSync(outputPath, "utf8")
        .trim()
        .split("\n")
        .map((line) => [
          line.slice(0, line.indexOf("=")),
          line.slice(line.indexOf("=") + 1),
        ]),
    );
    assert.equal(outputs.has_changesets, "true");
    assert.ok(!Object.hasOwn(outputs, "changesets"));
    assert.ok(!Object.hasOwn(outputs, "consumed_changesets"));
    assert.deepEqual(JSON.parse(readFileSync(idsPath, "utf8")), {
      changesets: ["change"],
      consumedChangesets: ["change"],
    });
    assert.equal(outputs.has_servers, "true");
    assert.equal(outputs.has_static_sites, "false");
    assert.equal(outputs.has_binaries, "false");
    assert.equal(outputs.has_cgo_binaries, "false");
    assert.equal(outputs.has_darwin_binaries, "false");
    assert.deepEqual(JSON.parse(outputs.binaries), []);
    assert.deepEqual(JSON.parse(outputs.releases), [
      { name: "@servers/accounts-api", version: "0.1.0" },
    ]);
    assert.equal(JSON.parse(outputs.servers)[0].imageName, "accounts-api");
    assert.equal(JSON.parse(outputs.servers)[0].service, "accounts-api");
    const summary = readFileSync(summaryPath, "utf8");
    assert.match(
      summary,
      /^Planned version bumps and tags: @servers\/accounts-api@0\.1\.0$/m,
    );
    // The plan runs before any deployment, so it must not claim a completed one.
    assert.doesNotMatch(summary, /Versioned and tagged/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

// Returns the shell body of the `Record the planned revision` step of the
// deploy workflow, which the later jobs of the plan read through `steps.revision`.
function revisionStepScript() {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  );
  const match =
    /^      - name: Record the planned revision\n        id: revision\n        run: \|\n((?:          .*\n)+)/m.exec(
      workflow,
    );
  assert.ok(match, "deploy.yml has the revision step");
  return match[1].replaceAll(/^ {10}/gm, "");
}

test(
  "the plan summary records a planned revision, not a completed deployment",
  {
    skip: process.platform === "win32" && "the workflow step is a bash script",
  },
  (t) => {
    const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const env = isolateGitEnvironment({ ...process.env });
    const git = (...args) =>
      execFileSync("git", args, { cwd: dir, env, encoding: "utf8" }).trim();
    git("init", "--quiet");
    git(
      "-c",
      "user.name=Test",
      "-c",
      "user.email=test@example.com",
      "commit",
      "--quiet",
      "--allow-empty",
      "-m",
      "planned revision",
    );
    const sha = git("rev-parse", "HEAD");
    const outputPath = join(dir, "output");
    const summaryPath = join(dir, "summary");
    writeFileSync(outputPath, "");
    writeFileSync(summaryPath, "");
    execFileSync("bash", ["-c", revisionStepScript()], {
      cwd: dir,
      env: {
        ...env,
        GITHUB_OUTPUT: outputPath,
        GITHUB_STEP_SUMMARY: summaryPath,
      },
    });
    // An empty plan, as for a `main` without pending changesets.
    const statusPath = join(dir, "status.json");
    const planOutputPath = join(dir, "plan-output");
    writeFileSync(statusPath, JSON.stringify({ changesets: [], releases: [] }));
    writeFileSync(planOutputPath, "");
    main({
      argv: [statusPath],
      env: { GITHUB_OUTPUT: planOutputPath, GITHUB_STEP_SUMMARY: summaryPath },
      repoRoot: root,
    });

    assert.equal(readFileSync(outputPath, "utf8"), `sha=${sha}\n`);
    const planOutputs = readFileSync(planOutputPath, "utf8");
    for (const output of [
      "has_changesets",
      "has_servers",
      "has_static_sites",
      "has_binaries",
      "has_npm_packages",
      "has_cgo_binaries",
      "has_darwin_binaries",
    ]) {
      assert.match(planOutputs, new RegExp(`^${output}=false$`, "m"));
    }
    const summary = readFileSync(summaryPath, "utf8");
    assert.match(summary, new RegExp(`^Planned revision: ${sha}$`, "m"));
    assert.match(summary, /Nothing to deploy\./);
    assert.doesNotMatch(summary, /Deployed revision/);
  },
);

test("main writes the binary outputs", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const statusPath = join(dir, "status.json");
  const outputPath = join(dir, "output");
  writeFileSync(
    statusPath,
    JSON.stringify(status(["ownsand-agent", "0.1.0"], ["delino-cli", "0.0.1"])),
  );
  writeFileSync(outputPath, "");
  main({
    argv: [statusPath],
    env: { GITHUB_OUTPUT: outputPath },
    repoRoot: root,
  });
  const outputs = Object.fromEntries(
    readFileSync(outputPath, "utf8")
      .trim()
      .split("\n")
      .map((line) => [
        line.slice(0, line.indexOf("=")),
        line.slice(line.indexOf("=") + 1),
      ]),
  );
  assert.equal(outputs.has_binaries, "true");
  assert.equal(outputs.has_cgo_binaries, "true");
  assert.equal(outputs.has_darwin_binaries, "true");
  assert.deepEqual(
    JSON.parse(outputs.binaries).map((d) => [d.name, d.version]),
    [
      ["delino-cli", "0.0.1"],
      ["ownsand-agent", "0.1.0"],
    ],
  );
});

test("check accepts the repository and rejects bad changeset file names", () => {
  assert.doesNotThrow(() => check(root));
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-check-"));
  try {
    mkdirSync(join(dir, ".changeset"));
    writeFileSync(join(dir, ".changeset", "README.md"), "# x\n");
    writeFileSync(join(dir, ".changeset", "brave-cats.md"), "---\n---\n");
    assert.deepEqual(check(dir), ["brave-cats"]);
    writeFileSync(join(dir, ".changeset", "release notes.md"), "---\n---\n");
    assert.throws(() => check(dir), /"release notes" is not a plain file name/);
    rmSync(join(dir, ".changeset", "release notes.md"));
    // The Changesets reader also reads `.changeset/pre/*.md` as `pre/<id>`.
    mkdirSync(join(dir, ".changeset", "pre"));
    writeFileSync(join(dir, ".changeset", "pre", "fix-api.md"), "---\n---\n");
    assert.throws(() => check(dir), /"pre\/fix-api" is not a plain file name/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("check and plan mode accept only regular pending changeset files", (t) => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const setup = (dir, make) => {
    const repo = mkdtempSync(join(tmpdir(), "deploy-plan-regular-"));
    // Remove the directory when the fixture cannot be built (for example, a
    // symlink fails with EPERM); the caller never receives the path then.
    try {
      mkdirSync(join(repo, dir), { recursive: true });
      make(repo);
    } catch (error) {
      rmSync(repo, { recursive: true, force: true });
      throw error;
    }
    return repo;
  };
  const cases = [
    {
      name: "symlink to a regular file",
      dir: ".changeset",
      make: (repo) => {
        writeFileSync(join(repo, "real.txt"), "---\n---\n");
        symlinkSync("../real.txt", join(repo, ".changeset", "x.md"));
      },
    },
    {
      name: "dangling symlink",
      dir: ".changeset",
      make: (repo) =>
        symlinkSync("../missing.txt", join(repo, ".changeset", "x.md")),
    },
    {
      name: "directory named x.md",
      dir: ".changeset",
      make: (repo) => mkdirSync(join(repo, ".changeset", "x.md")),
    },
    {
      // The id `pre/x` already fails the plain file name rule; the file check
      // must not weaken that.
      name: "pre symlink",
      dir: ".changeset/pre",
      message: /pre\/x.* is not a plain file name/,
      make: (repo) => {
        writeFileSync(join(repo, "real.txt"), "---\n---\n");
        symlinkSync("../../real.txt", join(repo, ".changeset", "pre", "x.md"));
      },
    },
  ];
  for (const { name, dir, make, message = /is not a regular file/ } of cases) {
    let repo;
    try {
      repo = setup(dir, make);
    } catch (error) {
      if (error?.code !== "EPERM") throw error;
      t.diagnostic(`skipped ${name}: cannot create a symlink`);
      continue;
    }
    try {
      assert.throws(() => check(repo), message, name);
      const run = spawnSync(process.execPath, [cli, "--check", repo], {
        encoding: "utf8",
      });
      assert.equal(run.status, 2, name);
      assert.match(run.stderr, message, name);
    } finally {
      rmSync(repo, { recursive: true, force: true });
    }
  }

  // Plan mode rejects before it writes the ids file.
  let repo;
  try {
    repo = setup(".changeset", (r) =>
      symlinkSync("../real.txt", join(r, ".changeset", "x.md")),
    );
  } catch (error) {
    if (error?.code !== "EPERM") throw error;
    return;
  }
  try {
    const statusPath = join(repo, "status.json");
    const idsPath = join(repo, "ids.json");
    writeFileSync(
      statusPath,
      JSON.stringify({ changesets: [{ id: "x", releases: [] }], releases: [] }),
    );
    assert.throws(
      () => main({ argv: [statusPath, idsPath], env: {}, repoRoot: repo }),
      /is not a regular file/,
    );
    assert.equal(existsSync(idsPath), false);
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test("check and plan reject a symlinked changeset directory", (t) => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const body = "---\n---\n";
  const build = (kind) => {
    const repo = mkdtempSync(join(tmpdir(), "deploy-plan-dirlink-"));
    try {
      if (kind === "regular") {
        mkdirSync(join(repo, ".changeset"));
        writeFileSync(join(repo, ".changeset", "x.md"), body);
      } else if (kind === "symlinked") {
        mkdirSync(join(repo, "real-changeset"));
        writeFileSync(join(repo, "real-changeset", "x.md"), body);
        symlinkSync("real-changeset", join(repo, ".changeset"), "dir");
      } else if (kind === "symlinked-empty") {
        mkdirSync(join(repo, "real-changeset"));
        symlinkSync("real-changeset", join(repo, ".changeset"), "dir");
      } else {
        // A symlinked `pre` directory under a regular `.changeset`.
        mkdirSync(join(repo, ".changeset"));
        mkdirSync(join(repo, "real-pre"));
        symlinkSync("../real-pre", join(repo, ".changeset", "pre"), "dir");
      }
    } catch (error) {
      rmSync(repo, { recursive: true, force: true });
      throw error;
    }
    return repo;
  };
  const message = /is not a regular directory/;
  for (const kind of ["symlinked", "symlinked-empty", "symlinked-pre"]) {
    let repo;
    try {
      repo = build(kind);
    } catch (error) {
      if (error?.code !== "EPERM") throw error;
      t.diagnostic(`skipped ${kind}: cannot create a symlink`);
      continue;
    }
    try {
      assert.throws(
        () => check(repo),
        (error) => {
          assert.ok(error instanceof DeployPlanError);
          assert.match(error.message, message);
          return true;
        },
        kind,
      );
      const run = spawnSync(process.execPath, [cli, "--check", repo], {
        encoding: "utf8",
      });
      assert.equal(run.status, 2, kind);
      assert.match(run.stderr, message, kind);
      // Plan mode rejects before it reads the status file or writes ids.
      const idsPath = join(repo, "ids.json");
      assert.throws(
        () =>
          main({
            argv: [join(repo, "missing-status.json"), idsPath],
            env: {},
            repoRoot: repo,
          }),
        message,
        kind,
      );
      assert.equal(existsSync(idsPath), false, kind);
    } finally {
      rmSync(repo, { recursive: true, force: true });
    }
  }

  // Control: the equivalent regular directory passes the directory rule, and
  // plan mode records the pending changeset.
  const repo = build("regular");
  try {
    const statusPath = join(repo, "status.json");
    const idsPath = join(repo, "ids.json");
    writeFileSync(
      statusPath,
      JSON.stringify({ changesets: [{ id: "x", releases: [] }], releases: [] }),
    );
    main({ argv: [statusPath, idsPath], env: {}, repoRoot: repo });
    assert.deepEqual(JSON.parse(readFileSync(idsPath, "utf8")).changesets, [
      "x",
    ]);
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test("check and plan reject Changesets prerelease mode", () => {
  for (const mode of ["pre", "exit"]) {
    const repo = mkdtempSync(join(tmpdir(), "deploy-plan-prerelease-"));
    try {
      mkdirSync(join(repo, ".changeset"), { recursive: true });
      writeFileSync(
        join(repo, ".changeset", "pre.json"),
        JSON.stringify({ mode, tag: "next", initialVersions: {} }),
      );
      const message =
        /Changesets prerelease mode is not supported: \.changeset\/pre\.json exists/;
      assert.throws(
        () => check(repo),
        (error) => {
          assert.ok(error instanceof DeployPlanError);
          assert.match(error.message, message);
          return true;
        },
      );
      // Plan mode rejects before it reads the status file or writes ids.
      const idsPath = join(repo, "ids.json");
      assert.throws(
        () =>
          main({
            argv: [join(repo, "missing-status.json"), idsPath],
            env: {},
            repoRoot: repo,
          }),
        message,
      );
      assert.equal(existsSync(idsPath), false);
    } finally {
      rmSync(repo, { recursive: true, force: true });
    }
  }
});

test("check keeps the nested prerelease changeset id diagnostic", () => {
  const repo = mkdtempSync(join(tmpdir(), "deploy-plan-nested-pre-"));
  try {
    mkdirSync(join(repo, ".changeset", "pre"), { recursive: true });
    writeFileSync(join(repo, ".changeset", "pre", "a.md"), "---\n---\n");
    assert.throws(
      () => check(repo),
      /changeset id "pre\/a" is not a plain file name/,
    );
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test("check accepts a regular pending changeset file", () => {
  const repo = mkdtempSync(join(tmpdir(), "deploy-plan-regular-"));
  try {
    mkdirSync(join(repo, ".changeset"), { recursive: true });
    writeFileSync(join(repo, ".changeset", "x.md"), "---\n---\n");
    assert.deepEqual(check(repo), ["x"]);
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});
