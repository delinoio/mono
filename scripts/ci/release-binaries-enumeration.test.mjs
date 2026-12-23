// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for the plan enumeration of the publication steps of
// `scripts/ci/release-binaries.sh`: a failed or incomplete list of the planned
// binaries or update manifests must fail the step before any release write or
// R2 request. A stubbed `jq` fails one query and passes every other call to the
// real `jq`; `gh`, `curl` and the release manifest tool only record their calls.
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
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const root = fileURLToPath(new URL("../..", import.meta.url));
const script = join(root, "scripts/ci/release-binaries.sh");
const [bashMajor, bashMinor] = (
  spawnSync("bash", ["-c", 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"'], {
    encoding: "utf8",
  }).stdout ?? ""
)
  .trim()
  .split(" ")
  .map(Number);
const realJq = spawnSync("sh", ["-c", "command -v jq"], {
  encoding: "utf8",
}).stdout?.trim();
function skipReason() {
  if (process.platform === "win32") return "the release scripts run on Linux";
  if (!realJq) return "jq is not installed";
  if (!(bashMajor > 4 || (bashMajor === 4 && bashMinor >= 4))) {
    return `the release scripts need Bash 4.4 or newer, found ${bashMajor}.${bashMinor}`;
  }
  return false;
}
const skip = skipReason();

const sha = "c".repeat(40);

function release(name, manifest) {
  return {
    name,
    dir: `cmds/${name}`,
    version: "0.1.0",
    binary: name,
    platforms: ["linux-amd64"],
    cgoPlatforms: [],
    versionVariable: "",
    entitlements: "",
    licenseFiles: ["LICENSE"],
    manifestObjectKey: manifest ? `${name}/manifest.json` : "",
    manifestPublicUrl: manifest
      ? `https://releases.example.com/${name}/manifest.json`
      : "",
  };
}
const agent = release("ownsand-agent", true);
const helper = release("ownsand-helper", true);
const cli = release("ownsand-cli", false);
const plan = [agent, helper, cli];

// The text that identifies each query in the arguments of `jq`.
const manifestQuery =
  "[.name, .version, .binary, .manifestObjectKey, .manifestPublicUrl]";
const binaryQuery = "[.name, .version, .dir, .binary]";
const manifestCheckQuery = 'any(.[]; .manifestObjectKey != "")';

// The query that `STUB_FAIL_QUERY` names prints `STUB_PARTIAL_OUTPUT` and exits
// with `STUB_STATUS`, after it has passed `STUB_PASS_COUNT` times.
const jqStub = `#!/usr/bin/env bash
if [[ -n "\${STUB_FAIL_QUERY:-}" && "$*" == *"$STUB_FAIL_QUERY"* ]]; then
  echo x >> "$STUB_DIR/matches"
  if (( $(wc -l < "$STUB_DIR/matches") > \${STUB_PASS_COUNT:-0} )); then
    printf '%s' "\${STUB_PARTIAL_OUTPUT:-}"
    echo "jq: error: stub failure" >&2
    exit "\${STUB_STATUS:-5}"
  fi
fi
exec "$REAL_JQ" "$@"
`;

const logCall = (name) => `echo "${name} $*" >> "$STUB_DIR/log"`;

const stubs = {
  jq: jqStub,
  gh: `#!/usr/bin/env bash
${logCall("gh")}
case "$1 $2" in
  "api repos/owner/repo/git/ref/tags/"*) printf 'tag\\ttagobj\\n' ;;
  "api repos/owner/repo/git/tags/"*) echo commit ;;
  "api repos/owner/repo/commits/"*) echo ${sha} ;;
  "release view") echo "release not found" >&2; exit 1 ;;
esac
`,
  // Succeeds as the R2 PUT and as the public GET, which then differs from the
  // uploaded bytes and only warns.
  curl: `#!/usr/bin/env bash
${logCall("curl")}
printf 200
`,
  "release-manifest": `#!/usr/bin/env bash
${logCall("release-manifest")}
`,
};

function write(path, content, mode) {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
  if (mode) chmodSync(path, mode);
}

function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), "release-enumeration-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  for (const [name, content] of Object.entries(stubs)) {
    write(join(dir, "bin", name), content, 0o755);
  }
  writeFileSync(join(dir, "log"), "");
  const assets = join(dir, "assets");
  const manifests = join(dir, "manifests");
  for (const { name, manifestObjectKey } of plan) {
    write(join(assets, name, `${name}-linux-amd64`), "a\n");
    if (manifestObjectKey) {
      write(join(manifests, name, "manifest.json"), "{}\n");
      write(join(manifests, name, "manifest.json.sig"), "sig\n");
    }
  }
  const run = (args, env = {}, binaries = plan) => {
    const result = spawnSync("bash", [script, ...args], {
      encoding: "utf8",
      cwd: root,
      env: {
        PATH: `${join(dir, "bin")}${delimiter}${process.env.PATH}`,
        HOME: dir,
        TMPDIR: dir,
        STUB_DIR: dir,
        REAL_JQ: realJq,
        BINARIES: JSON.stringify(binaries),
        GITHUB_STEP_SUMMARY: join(dir, "summary"),
        RELEASE_MANIFEST_TOOL: join(dir, "bin/release-manifest"),
        REPOSITORY: "owner/repo",
        SHA: sha,
        GH_TOKEN: "token",
        RELEASES_R2_ACCOUNT_ID: "0123456789abcdef0123456789abcdef",
        RELEASES_R2_ACCESS_KEY_ID: "key-id",
        RELEASES_R2_SECRET_ACCESS_KEY: "secret-key",
        RELEASES_R2_BUCKET: "delino-releases",
        OWNSAND_AGENT_RELEASE_SIGNING_KEY: "pem",
        ...env,
      },
    });
    const calls = readFileSync(join(dir, "log"), "utf8")
      .split("\n")
      .filter(Boolean);
    return {
      ...result,
      calls,
      writes: calls.filter((call) =>
        /^(curl |release-manifest |gh release (create|upload|edit) )/.test(
          call,
        ),
      ),
    };
  };
  return { run, assets, manifests };
}

const puts = (result) =>
  result.calls
    .filter((call) => call.startsWith("curl ") && call.includes("-X PUT"))
    .map((call) => call.split("/delino-releases/")[1]);

const failures = [
  ["fails without output", {}],
  [
    "fails after partial output",
    { STUB_PARTIAL_OUTPUT: "ownsand-agent\t0.1.0\ta\tb\tc\n" },
  ],
  [
    "succeeds after partial output",
    {
      STUB_PARTIAL_OUTPUT: "ownsand-agent\t0.1.0\ta\tb\tc\n",
      STUB_STATUS: "0",
    },
  ],
];

const manifestSteps = [
  ["fetch-manifests", (f) => ["fetch-manifests", f.manifests]],
  ["prepare-manifests", (f) => ["prepare-manifests", f.manifests, f.assets]],
  ["sign-manifests", (f) => ["sign-manifests", f.manifests]],
  ["upload-manifests", (f) => ["upload-manifests", f.manifests]],
];

for (const [step, args] of manifestSteps) {
  test(
    `${step} fails before any request when the manifest list is incomplete`,
    { skip },
    async (t) => {
      for (const [label, env] of failures) {
        await t.test(`the query ${label}`, (t) => {
          const f = fixture(t);
          const result = f.run(args(f), {
            STUB_FAIL_QUERY: manifestQuery,
            ...env,
          });
          assert.equal(result.status, 1, result.stderr);
          assert.match(result.stderr, /::error::.*manifest_rows/);
          assert.deepEqual(result.writes, []);
        });
      }
    },
  );

  test(`${step} fails when the update manifest check fails`, { skip }, (t) => {
    const f = fixture(t);
    const result = f.run(args(f), { STUB_FAIL_QUERY: manifestCheckQuery });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /Could not check the plan for update manifests/,
    );
    assert.deepEqual(result.writes, []);
  });
}

test(
  "upload-manifests uploads every planned manifest and signature",
  { skip },
  (t) => {
    const f = fixture(t);
    const result = f.run(["upload-manifests", f.manifests]);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(puts(result), [
      "ownsand-agent/manifest.json",
      "ownsand-agent/manifest.json.sig",
      "ownsand-helper/manifest.json",
      "ownsand-helper/manifest.json.sig",
    ]);
  },
);

test(
  "upload-manifests succeeds without an upload for a CLI-only plan",
  { skip },
  (t) => {
    const f = fixture(t);
    const result = f.run(["upload-manifests", f.manifests], {}, [cli]);
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /No planned binary release has an update/);
    assert.deepEqual(result.writes, []);
  },
);

for (const step of ["publish", "github-releases"]) {
  test(
    `${step} fails before any write when the binary list is incomplete`,
    { skip },
    async (t) => {
      // The step lists the binaries for its checks and then again for the
      // publication loop; neither list may be incomplete.
      for (const passCount of ["0", "1"]) {
        for (const [label, env] of failures) {
          await t.test(`query ${Number(passCount) + 1} ${label}`, (t) => {
            const f = fixture(t);
            const result = f.run([step, f.assets, f.manifests], {
              STUB_FAIL_QUERY: binaryQuery,
              STUB_PASS_COUNT: passCount,
              ...env,
            });
            assert.equal(result.status, 1, result.stderr);
            assert.match(result.stderr, /::error::.*binary_rows/);
            assert.deepEqual(result.writes, []);
          });
        }
      }
    },
  );
}

test(
  "publish creates every release and uploads every manifest",
  { skip },
  (t) => {
    const f = fixture(t);
    const result = f.run(["publish", f.assets, f.manifests]);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(
      result.calls
        .filter((call) => call.startsWith("gh release create "))
        .map((call) => call.split(" ")[3]),
      plan.map(({ name }) => `${name}@0.1.0`),
    );
    assert.equal(puts(result).length, 4);
  },
);
