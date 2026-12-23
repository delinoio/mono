// SPDX-License-Identifier: Apache-2.0
//
// `deploy.versionVariable` must stay inside its own package directory.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { DeployPlanError, DeployTarget, check, plan } from "./deploy-plan.mjs";

const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));

const manifest = (versionVariable) => ({
  name: "tool",
  deploy: {
    target: DeployTarget.GithubRelease,
    binary: "tool",
    platforms: ["linux-amd64"],
    licenseFiles: ["LICENSE"],
    versionVariable,
  },
});

const planTool = (versionVariable) =>
  plan(
    {
      changesets: [{ id: "change", releases: [], summary: "Change." }],
      releases: [
        { name: "tool", type: "patch", newVersion: "1.2.3", changesets: [] },
      ],
    },
    [{ dir: "cmds/tool", manifest: manifest(versionVariable) }],
  );

const rejection = (name, dir) => (error) =>
  error instanceof DeployPlanError &&
  error.message ===
    `${name}: deploy.versionVariable must be a Go variable <import path>.<name> inside github.com/delinoio/mono/${dir}/`;

test("a version variable with a path element that is not plain fails the plan", async (t) => {
  const prefix = "github.com/delinoio/mono/cmds/tool/";
  for (const rest of [
    "../../servers/x/internal.Version",
    "../x/version.Version",
    // Stays inside the directory, but is not a Go import path.
    "internal/../version.Version",
    "./version.Version",
    "/version.Version",
    "internal//version.Version",
    // The empty, `.` or `..` element is the last one of the import path.
    ".Version",
    "..Version",
    "...Version",
  ]) {
    await t.test(rest, () => {
      assert.throws(
        () => planTool(`${prefix}${rest}`),
        rejection("tool", "cmds/tool"),
      );
    });
  }
});

test("a version variable inside the package directory is returned unchanged", () => {
  for (const value of [
    "github.com/delinoio/mono/cmds/tool/version.Version",
    "github.com/delinoio/mono/cmds/tool/internal/build.v2/version.Version",
  ]) {
    assert.equal(planTool(value).binaries[0].versionVariable, value);
  }
});

test("check and the --check CLI reject a version variable that leaves the package", () => {
  const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-variable-"));
  try {
    mkdirSync(join(workDir, ".changeset"));
    writeFileSync(join(workDir, "LICENSE"), "license\n");
    // Workspace discovery reads `cmds/` packages only from fixed directories.
    mkdirSync(join(workDir, "cmds", "sandrun"), { recursive: true });
    writeFileSync(
      join(workDir, "cmds", "sandrun", "package.json"),
      JSON.stringify(
        manifest(
          "github.com/delinoio/mono/cmds/sandrun/../../servers/x/internal.Version",
        ),
      ),
    );
    assert.throws(() => check(workDir), rejection("tool", "cmds/sandrun"));
    const run = spawnSync(process.execPath, [cli, "--check", workDir], {
      encoding: "utf8",
    });
    assert.equal(run.status, 2, run.stderr);
    const event = JSON.parse(run.stderr.trim());
    assert.equal(event.event, "deploy_plan_error");
    assert.match(event.message, /^tool: deploy\.versionVariable must be/);
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
});
