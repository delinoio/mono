// SPDX-License-Identifier: Apache-2.0
//
// Fixtures shared by the deploy planner tests (`deploy-plan-release.test.mjs`,
// `deploy-plan-deployables.test.mjs`, `deploy-plan-names.test.mjs`,
// `deploy-plan-binary.test.mjs`, `deploy-plan-entitlements.test.mjs`,
// `deploy-plan-cli.test.mjs` and `deploy-plan-packages.test.mjs`). This module
// is not a test file, so `node --test scripts/ci/*.test.mjs` does not collect it.
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { DeployTarget } from "./deploy-plan.mjs";

export const root = fileURLToPath(new URL("../..", import.meta.url));

export const pkg = (dir, manifest) => ({ dir, manifest });

// A complete VPS `deploy` field for the service.
export const vps = (service, fields = {}) => ({
  target: DeployTarget.VPS,
  service,
  hostname: `${service}.example.com`,
  port: 8080,
  ...fields,
});

export const workspace = [
  pkg("packages/ui", { name: "ui" }),
  pkg("servers/api", {
    name: "api",
    deploy: vps("api-svc"),
  }),
  pkg("servers/billing", {
    name: "billing",
    dependencies: { api: "workspace:*" },
    deploy: vps("billing"),
  }),
  pkg("apps/web", {
    name: "web",
    dependencies: { ui: "workspace:*" },
    deploy: { target: DeployTarget.CloudflarePages, project: "web" },
  }),
  pkg("apps/a-site", {
    name: "a-site",
    devDependencies: { web: "workspace:*" },
    deploy: {
      target: DeployTarget.CloudflarePages,
      project: "a-site",
      output: "doc_build",
    },
  }),
];

export const status = (...releases) => ({
  changesets: [{ id: "change", releases: [], summary: "Change." }],
  releases: releases.map(([name, newVersion, type = "patch"]) => ({
    name,
    type,
    newVersion,
    changesets: [],
  })),
});

// A complete `github-release` deploy field.
export const githubRelease = (binary, fields = {}) => ({
  target: DeployTarget.GithubRelease,
  binary,
  platforms: ["linux-amd64", "darwin-arm64", "windows-arm64"],
  licenseFiles: ["LICENSE"],
  ...fields,
});

export const binaryWorkspace = (fields = {}, name = "tool") => [
  pkg(`cmds/${name}`, { name, deploy: githubRelease(name, fields) }),
];

export const validEntitlements = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
\t<!-- comment -->
\t<key>com.apple.security.virtualization</key>
\t<true/>
</dict>
</plist>
`;

// Writes a `tool` package with a license file and optional entitlements under
// a temporary repository root, and returns the root.
export function releaseFixture(
  t,
  { entitlements = "entitlements.plist", licenseFiles = ["LICENSE"] } = {},
) {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "cmds/delino"), { recursive: true });
  writeFileSync(
    join(dir, "cmds/delino/package.json"),
    JSON.stringify({
      name: "tool",
      deploy: githubRelease("tool", {
        licenseFiles,
        ...(entitlements ? { entitlements } : {}),
      }),
    }),
  );
  return dir;
}
