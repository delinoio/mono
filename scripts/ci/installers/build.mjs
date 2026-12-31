// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const versionPattern = /^[0-9]+\.[0-9]+\.[0-9]+$/;
const manifestURL = "https://releases.delino.io/ownsand-agent/manifest.json";

function agentDigests(manifest, platforms, version) {
  const rows = new Map();
  const defaults = new Set();
  for (const release of manifest.releases) {
    if (manifest.revoked_versions?.includes(release.version)) continue;
    if (!versionPattern.test(release.version))
      throw new Error("Invalid agent version");
    for (const { platform, sha256 } of release.artifacts) {
      if (!platforms.includes(platform)) continue;
      const key = release.version + "/" + platform;
      if (!/^[0-9a-f]{64}$/.test(sha256) || rows.has(key)) {
        throw new Error("Invalid or duplicate digest for " + key);
      }
      rows.set(key, sha256);
      if (release.default) {
        if (release.version !== version || defaults.has(platform)) {
          throw new Error("Unexpected agent default for " + platform);
        }
        defaults.add(platform);
      }
    }
  }
  if (defaults.size !== platforms.length)
    throw new Error("Missing agent default");
  return rows;
}

export function buildInstallers(manifestBytes, out) {
  const manifest = JSON.parse(manifestBytes);
  const hash = createHash("sha256").update(manifestBytes).digest("hex");
  mkdirSync(out, { recursive: true });
  for (const dir of ["delino", "byoa", "delino-gateway", "ownsand-agent"]) {
    const { name, version, deploy } = JSON.parse(
      readFileSync(`cmds/${dir}/package.json`),
    );
    if (
      !versionPattern.test(version) ||
      deploy.binary !== dir ||
      !/^[a-z-]+$/.test(name)
    ) {
      throw new Error("Invalid package " + dir);
    }
    for (const windows of [false, true]) {
      const platforms = deploy.platforms.filter(
        (p) => p.startsWith("windows-") === windows,
      );
      if (!platforms.length) continue;
      if (
        platforms.some((p) => !/^(windows|linux|darwin)-(amd64|arm64)$/.test(p))
      ) {
        throw new Error("Invalid platform for " + dir);
      }
      const agent = dir === "ownsand-agent";
      const rows = agent ? agentDigests(manifest, platforms, version) : [];
      const values = {
        BINARY: dir,
        PACKAGE: name,
        VERSION: version,
        PLATFORMS: platforms.join("|"),
        MANIFEST: agent ? manifestURL : "",
        MANIFEST_HASH: agent ? hash : "",
        DIGESTS: Array.from(rows, ([key, digest]) =>
          windows
            ? `                '${key}' = '${digest}'`
            : `${key} ${digest}`,
        ).join("\n"),
      };
      const ext = windows ? ".ps1" : ".sh";
      const template = readFileSync(
        new URL("./install" + ext, import.meta.url),
        "utf8",
      );
      const script = template.replace(/@([A-Z_]+)@/g, (_, key) => values[key]);
      writeFileSync(join(out, dir + (windows ? ext : "")), script);
    }
  }
}

if (import.meta.main) {
  const [tool, work] = process.argv.slice(2);
  const manifest = join(work, "manifest.json");
  const signature = manifest + ".sig";
  for (const suffix of ["", ".sig"]) {
    execFileSync("curl", [
      "-fsS",
      "--retry",
      "3",
      "-o",
      manifest + suffix,
      manifestURL + suffix,
    ]);
  }
  execFileSync(
    tool,
    ["verify", "--manifest", manifest, "--signature", signature],
    { stdio: "inherit" },
  );
  buildInstallers(readFileSync(manifest), join(work, "installers"));
}
