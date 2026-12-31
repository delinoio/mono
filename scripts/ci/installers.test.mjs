// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { buildInstallers } from "./installers/build.mjs";

const agent = JSON.parse(readFileSync("cmds/ownsand-agent/package.json"));
const digest = createHash("sha256").update("binary").digest("hex");
const artifacts = agent.deploy.platforms.map((platform) => ({
  platform,
  sha256: digest,
}));
const manifest = JSON.stringify({
  releases: [
    { version: agent.version, default: true, artifacts },
    { version: "0.0.1", default: false, artifacts },
    { version: "0.0.2", default: false, artifacts },
  ],
  revoked_versions: ["0.0.2"],
});

function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), "command installers "));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const out = join(dir, "scripts");
  buildInstallers(manifest, out);
  const bin = join(dir, "bin");
  const env = {
    ...process.env,
    PATH: dir + ":" + process.env.PATH,
    DELINO_INSTALL_DIR: bin,
    FIXTURE: dir,
    DIGEST: digest,
  };
  writeFileSync(join(dir, "manifest"), manifest);
  writeFileSync(
    join(dir, "uname"),
    `#!/bin/sh
case "$1" in -s) echo "\${SYSTEM:-Linux}";; -m) echo "\${CPU:-x86_64}";; esac
`,
    { mode: 0o755 },
  );
  writeFileSync(
    join(dir, "curl"),
    `#!/bin/sh
set -eu
while [ "$1" != -o ]; do shift; done
echo "$3" >> "$FIXTURE/urls"
case "$3" in
  https://releases.delino.io/ownsand-agent/manifest.json) cp "$FIXTURE/manifest" "$2";;
  */SHA256SUMS) printf '%s  %s\\n' "$DIGEST" "$ASSET" > "$2";;
  */delino-gateway-*.tar.gz) cp "$FIXTURE/archive" "$2";;
  *) printf %s "\${PAYLOAD:-binary}" > "$2";;
esac
`,
    { mode: 0o755 },
  );
  function install(name, options = {}, args = []) {
    return spawnSync("sh", ["-s", "--", ...args], {
      input: readFileSync(join(out, name)),
      encoding: "utf8",
      env: { ...env, ...options },
    });
  }
  return { dir, out, bin, env, install };
}

test("installers cover released platforms and use the CLI tag and requested version", (t) => {
  const { dir, bin, out, install } = fixture(t);
  assert.deepEqual(readdirSync(out).sort(), [
    "byoa",
    "byoa.ps1",
    "delino",
    "delino-gateway",
    "delino.ps1",
    "ownsand-agent",
    "ownsand-agent.ps1",
  ]);
  const result = install(
    "delino",
    { SYSTEM: "Darwin", CPU: "arm64", ASSET: "delino-darwin-arm64" },
    ["--version", "0.1.2"],
  );
  assert.equal(result.status, 0, result.stderr);
  assert.equal(readFileSync(join(bin, "delino"), "utf8"), "binary");
  assert.match(
    readFileSync(join(dir, "urls"), "utf8"),
    /delino-cli%400\.1\.2\/delino-darwin-arm64/,
  );
  assert.notEqual(install("ownsand-agent", { SYSTEM: "Darwin" }).status, 0);
  assert.notEqual(install("delino-gateway", { SYSTEM: "Darwin" }).status, 0);
  assert.notEqual(install("byoa", {}, ["--version", "../evil"]).status, 0);
});

test("the agent accepts a signed pin and refuses revoked, unknown, corrupt or stale downloads", (t) => {
  const { dir, bin, install } = fixture(t);
  const run = (version) => install("ownsand-agent", {}, ["--version", version]);
  assert.equal(run("0.0.1").status, 0);
  assert.notEqual(run("0.0.2").status, 0);
  assert.notEqual(run("1.2.34567").status, 0);
  assert.notEqual(install("ownsand-agent", { PAYLOAD: "other" }).status, 0);
  writeFileSync(join(dir, "manifest"), manifest + "\n");
  assert.notEqual(install("ownsand-agent").status, 0);
  assert.deepEqual(readdirSync(bin), ["ownsand-agent"]);
  assert.equal(readFileSync(join(bin, "ownsand-agent"), "utf8"), "binary");
  assert.throws(
    () => buildInstallers(manifest.replace(digest, "invalid"), dir),
    /digest/,
  );
  assert.throws(
    () =>
      buildInstallers(
        manifest.replace('"default":true', '"default":false'),
        dir,
      ),
    /default/,
  );
});

test("Gateway verifies the archive and installs only its executable", (t) => {
  const { dir, bin, install } = fixture(t);
  const version = JSON.parse(
    readFileSync("cmds/delino-gateway/package.json"),
  ).version;
  const archive = join(dir, "archive");
  writeFileSync(join(dir, "delino-gateway"), "gateway");
  execFileSync("tar", [
    "-czf",
    archive,
    "-C",
    dir,
    "delino-gateway",
    "manifest",
  ]);
  const ASSET = `delino-gateway-v${version}-linux-arm64.tar.gz`;
  const options = { ASSET, CPU: "aarch64" };
  assert.notEqual(install("delino-gateway", options).status, 0);
  const result = install("delino-gateway", {
    ...options,
    DIGEST: createHash("sha256").update(readFileSync(archive)).digest("hex"),
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(readdirSync(bin), ["delino-gateway"]);
  assert.equal(readFileSync(join(bin, "delino-gateway"), "utf8"), "gateway");
});

test("PowerShell installs and replaces Windows binaries only after verification", (t) => {
  const { dir, out, bin, env } = fixture(t);
  const script = `
    $ErrorActionPreference = 'Stop'
    function Invoke-WebRequest($Uri,$OutFile,[switch]$UseBasicParsing) {
      if ($Uri.EndsWith('/manifest.json')) { Copy-Item -LiteralPath "$env:FIXTURE/manifest" -Destination $OutFile }
      elseif ($Uri.EndsWith('/SHA256SUMS')) { "$env:DIGEST  byoa-windows-arm64.exe" | Set-Content -LiteralPath $OutFile }
      elseif ($Uri.EndsWith('-windows-arm64.exe')) { [IO.File]::WriteAllText($OutFile, 'binary') }
      else { throw $Uri }
    }
    & "$env:OUT/byoa.ps1"
    & "$env:OUT/byoa.ps1"
    & "$env:OUT/ownsand-agent.ps1"
    $env:DELINO_INSTALL_VERSION = '0.0.2'
    try { & "$env:OUT/ownsand-agent.ps1" } catch { if ($_.Exception.Message -like 'No checksum*') { exit 0 }; throw }
    exit 1`;
  const result = spawnSync("pwsh", ["-NoProfile", "-Command", script], {
    cwd: dir,
    encoding: "utf8",
    env: { ...env, OUT: out, PROCESSOR_ARCHITEW6432: "ARM64" },
  });
  if (result.error?.code === "ENOENT" && !process.env.CI)
    return t.skip("PowerShell is required on the Ubuntu CI runner");
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(readdirSync(bin).sort(), ["byoa.exe", "ownsand-agent.exe"]);
});

test("publication uses only the installer bucket and checks every public response", (t) => {
  const { dir, out, env } = fixture(t);
  writeFileSync(
    join(dir, "curl"),
    `#!/bin/sh
set -eu
if [ "$1" = --config ]; then
  cat "$2" >/dev/null
  for arg do url=$arg; done
  echo "$url" >> "$FIXTURE/uploads"
  printf 200
else
  for arg do url=$arg; done
  case "$url" in https://get.delino.io/*) cat "$FIXTURE/scripts/\${url##*/}";; *) exit 1;; esac
fi
`,
    { mode: 0o755 },
  );
  const upload = () =>
    spawnSync("bash", ["scripts/ci/installers/upload.sh", out], {
      encoding: "utf8",
      env: {
        ...env,
        GET_R2_ACCOUNT_ID: "a".repeat(32),
        GET_R2_ACCESS_KEY_ID: "id",
        GET_R2_SECRET_ACCESS_KEY: "test",
      },
    });
  const result = upload();
  assert.equal(result.status, 0, result.stderr);
  const log = join(dir, "uploads");
  assert.deepEqual(
    readFileSync(log, "utf8").trim().split("\n").sort(),
    readdirSync(out)
      .sort()
      .map(
        (key) =>
          `https://${"a".repeat(32)}.r2.cloudflarestorage.com/delino-get/${key}`,
      ),
  );
  rmSync(join(out, "delino-gateway"));
  assert.notEqual(upload().status, 0);
  assert.equal(readFileSync(log, "utf8").trim().split("\n").length, 7);
});
