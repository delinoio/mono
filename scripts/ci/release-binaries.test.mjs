// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for `scripts/ci/release-binaries.sh`, the binary release steps of
// `.github/workflows/deploy.yml`, against stubbed `go`, `gh`, `curl`, macOS
// signing tools (`security`, `codesign`, `plutil`, `ditto`, `xcrun`) and a
// stubbed release manifest tool.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  renameSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { workflowJob } from "./workflow-job.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const script = join(root, "scripts/ci/release-binaries.sh");
function readBashVersion(bash) {
  return (
    spawnSync(bash, ["-c", 'echo "${BASH_VERSINFO[0]}.${BASH_VERSINFO[1]}"'], {
      encoding: "utf8",
    }).stdout?.trim() ?? ""
  );
}

const bashVersion = readBashVersion("bash");
const [bashMajor, bashMinor] = bashVersion.split(".").map(Number);
const bash32 =
  bashVersion === "3.2"
    ? "bash"
    : ["/bin/bash", "bash3.2"].find((bash) => readBashVersion(bash) === "3.2");
const macBash = bash32 ?? "bash";
const hasJq = spawnSync("sh", ["-c", "command -v jq"]).status === 0;
const dependencySkip =
  process.platform === "win32"
    ? "the release scripts run on Linux and macOS"
    : !hasJq && "jq is not installed";
const skip =
  dependencySkip ||
  (!(bashMajor > 4 || (bashMajor === 4 && bashMinor >= 4)) &&
    `the Linux release fixtures need Bash 4.4 or newer, found ${bashVersion || "none"}`);
const macSkip = dependencySkip || (!bash32 && skip);

const virtualizationEntitlement = "com.apple.security.virtualization";
const entitlementKey = `<key>${virtualizationEntitlement}</key>`;
const entitlementPlist = (body) =>
  `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>${body}</dict></plist>`;
const enabledEntitlementPlist = entitlementPlist(`${entitlementKey}<true/>`);

const sha = "c".repeat(40);
const accountId = "0123456789abcdef0123456789abcdef";

const agent = {
  name: "ownsand-agent",
  dir: "cmds/ownsand-agent",
  kind: "binary",
  target: "github-release",
  version: "0.1.0",
  binary: "ownsand-agent",
  platforms: ["linux-amd64", "darwin-arm64", "windows-arm64"],
  cgoPlatforms: ["darwin-arm64"],
  versionVariable:
    "github.com/delinoio/mono/cmds/ownsand-agent/internal/version.Version",
  entitlements: "cmds/ownsand-agent/entitlements.plist",
  licenseFiles: ["cmds/ownsand-agent/LICENSE"],
  manifestObjectKey: "ownsand-agent/manifest.json",
  manifestPublicUrl: "https://releases.example.com/ownsand-agent/manifest.json",
};
const cli = {
  name: "ownsand-cli",
  dir: "cmds/ownsand",
  kind: "binary",
  target: "github-release",
  version: "0.0.1",
  binary: "ownsand",
  platforms: ["linux-arm64", "darwin-amd64"],
  cgoPlatforms: [],
  versionVariable: "",
  entitlements: "",
  licenseFiles: ["LICENSE-APACHE", "NOTICE"],
  manifestObjectKey: "",
  manifestPublicUrl: "",
};

function write(path, content, mode) {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
  if (mode) chmodSync(path, mode);
}

// Every stub writes a text log for diagnostics. Some stubs also record
// a command name, argument count and arguments as NUL-delimited fields.
const logArgv = (command) =>
  `printf '%s\\0' "${command}" "$#" "$@" >> "$STUB_ARGV_LOG"`;

const stubs = {
  go: `#!/usr/bin/env bash
set -euo pipefail
${logArgv("go")}
echo "go $* CGO_ENABLED=\${CGO_ENABLED:-} GOOS=\${GOOS:-} GOARCH=\${GOARCH:-}" >> "$STUB_LOG"
case "$1" in
  env)
    case "$2" in
      GOROOT) echo "$STUB_DIR/goroot" ;;
      GOHOSTOS) echo "\${STUB_GOHOST%-*}" ;;
      GOHOSTARCH) echo "\${STUB_GOHOST#*-}" ;;
    esac ;;
  build)
    out="" ldflags=""
    while (( $# > 0 )); do
      case "$1" in
        -o) out="$2"; shift ;;
        -ldflags) ldflags="$2"; shift ;;
      esac
      shift
    done
    # The release manifest tool: a copy of its stub, so later steps can run it.
    if [[ "$out" == */release-manifest ]]; then
      cp "$STUB_DIR/bin/release-manifest" "$out"
      exit 0
    fi
    printf 'binary %s %s %s\\n' "$GOOS-$GOARCH" "$CGO_ENABLED" "$ldflags" > "$out" ;;
  list) cat "$STUB_DIR/go-list.tsv" ;;
  *) echo "unexpected go $*" >&2; exit 1 ;;
esac
`,
  gh: `#!/usr/bin/env bash
set -euo pipefail
${logArgv("gh")}
echo "gh $*" >> "$STUB_LOG"
if [[ "$1" == api ]]; then
  file="$STUB_DIR/gh-api/\${2//\\//_}.json"
  if [[ ! -f "$file" ]]; then echo "gh: Not Found (HTTP 404)" >&2; exit 1; fi
  jq -r "$4" "$file"
  exit 0
fi
# A GitHub Release is $STUB_DIR/release-<tag> (the \`--json isDraft,assets\`
# answer) and the asset bytes in $STUB_DIR/release-assets/<tag>/<name>.
if [[ "$1 $2" == "release view" ]]; then
  if [[ -f "$STUB_DIR/release-$3" ]]; then cat "$STUB_DIR/release-$3"; exit 0; fi
  echo "release not found" >&2
  exit 1
fi
if [[ "$1 $2" == "release download" ]]; then
  tag="$3" pattern="" out=""
  shift 3
  while (( $# > 0 )); do
    case "$1" in
      --pattern) pattern="$2"; shift ;;
      --output) out="$2"; shift ;;
    esac
    shift
  done
  cp "$STUB_DIR/release-assets/$tag/$pattern" "$out"
  exit 0
fi
if [[ "$1 $2" == "release upload" ]]; then
  tag="$3" clobber="" files=()
  shift 3
  while (( $# > 0 )); do
    case "$1" in
      --repo) shift ;;
      --clobber) clobber=1 ;;
      *) files+=("$1") ;;
    esac
    shift
  done
  # Like gh: an asset that exists is replaced only with --clobber.
  for file in "\${files[@]}"; do
    target="$STUB_DIR/release-assets/$tag/$(basename "$file")"
    if [[ -f "$target" && -z "$clobber" ]]; then
      echo "a release asset named $(basename "$file") already exists (HTTP 422)" >&2
      exit 1
    fi
    mkdir -p "$(dirname "$target")"
    cp "$file" "$target"
  done
fi
`,
  // Serves the R2 S3 API from $STUB_DIR/r2/<bucket>/<key> and the public
  // custom domain from $STUB_DIR/public/<key>.
  curl: `#!/usr/bin/env bash
set -euo pipefail
${logArgv("curl")}
echo "curl $*" >> "$STUB_LOG"
out="" write="" method=GET data="" url="" config=""
while (( $# > 0 )); do
  case "$1" in
    -o) out="$2"; shift ;;
    -w) write="$2"; shift ;;
    -X) method="$2"; shift ;;
    --data-binary) data="\${2#@}"; shift ;;
    --config) config="$(cat "$2")"; shift ;;
    -H) shift ;;
    --retry) shift ;;
    -*) ;;
    *) url="$1" ;;
  esac
  shift
done
if [[ "$url" == https://*.r2.cloudflarestorage.com/* ]]; then
  [[ "$config" == *'user = "key-id:secret-key"'* && "$config" == *'aws-sigv4 = "aws:amz:auto:s3"'* ]] || { echo "no R2 credentials" >&2; exit 1; }
  path="$STUB_DIR/r2/\${url#https://*.r2.cloudflarestorage.com/}"
  if [[ -f "$STUB_DIR/r2-status" ]]; then printf '%s' "$(cat "$STUB_DIR/r2-status")"; exit 0; fi
  if [[ "$method" == PUT ]]; then
    if [[ "\${path#"$STUB_DIR/r2/"*/}" == "\${STUB_R2_REDIRECT_KEY:-}" ]]; then
      [[ -z "$write" ]] || printf 307
      exit 0
    fi
    mkdir -p "$(dirname "$path")"; cp "$data" "$path"
    mkdir -p "$(dirname "$STUB_DIR/public/\${path#"$STUB_DIR/r2/"*/}")"
    [[ -f "$STUB_DIR/public-stale" ]] || cp "$data" "$STUB_DIR/public/\${path#"$STUB_DIR/r2/"*/}"
    [[ -z "$write" ]] || printf 200
    exit 0
  fi
  if [[ -f "$path" ]]; then cp "$path" "$out"; printf 200; else echo NoSuchKey > "$out"; printf 404; fi
  exit 0
fi
[[ "$method" == GET && -z "$config" ]] || { echo "expected an unsigned public GET" >&2; exit 1; }
path="$STUB_DIR/public/\${url#https://releases.example.com/}"
status=404
if [[ -f "$path" ]]; then cp "$path" "$out"; status=200; fi
if [[ -f "$path.status" ]]; then status="$(cat "$path.status")"; fi
[[ -z "$write" ]] || printf '%s' "$status"
`,
  security: `#!/usr/bin/env bash
echo "security $*" >> "$STUB_LOG"
if [[ "$1" == list-keychains ]]; then
  if [[ " $* " == *" -s "* ]]; then
    { printf 'security-args'; printf ' [%s]' "$@"; echo; } >> "$STUB_LOG"
    # Fail only the restore call, which does not name the job keychain.
    if [[ -n "\${STUB_KEYCHAIN_RESTORE_FAILURE:-}" && " $* " != *"release.keychain-db "* ]]; then
      echo "security: restore-secret-diagnostic" >&2
      exit 12
    fi
  elif [[ -n "\${STUB_KEYCHAIN_LIST_FAILURE:-}" ]]; then
    if [[ "$STUB_KEYCHAIN_LIST_FAILURE" == partial ]]; then
      printf '    "%s"\\n' "/Users/runner/Library/Keychains/login.keychain-db"
    fi
    exit 1
  elif [[ -z "\${STUB_EMPTY_KEYCHAIN_LIST:-}" ]]; then
    printf '    "%s"\\n' "/Users/runner/Library/Keychains/login.keychain-db" "/Users/runner/Library/Keychains/other keychain.keychain-db"
  fi
fi
if [[ "$1" == find-identity ]]; then
  printf '  1) ABCDEF "%s"\\n     1 valid identities found\\n' "\${STUB_IDENTITY:-Developer ID Application: Delino (TEAM123)}"
fi
`,
  codesign: `#!/usr/bin/env bash
echo "codesign $*" >> "$STUB_LOG"
if [[ "$1" == --force && -n "\${STUB_CODESIGN_SIGN_STATUS:-}" ]]; then
  echo "codesign: signing failed" >&2
  exit "$STUB_CODESIGN_SIGN_STATUS"
fi
if [[ "$1" == --display ]]; then
  if [[ -n "\${STUB_ENTITLEMENT_BINARY:-}" ]]; then
    exec /usr/bin/codesign --display --entitlements - --xml "$STUB_ENTITLEMENT_BINARY"
  fi
  printf '%s\\n' "$STUB_ENTITLEMENT_PLIST"
  [[ -z "\${STUB_CODESIGN_INSPECTION_FAIL:-}" ]] || exit 1
fi
if [[ " $* " == *" --check-notarization "* && -n "\${STUB_NOT_NOTARIZED:-}" ]]; then
  echo "test-requirement: code failed to satisfy specified code requirement(s)" >&2
  exit 3
fi
`,
  plutil: `#!/usr/bin/env bash
echo "plutil $*" >> "$STUB_LOG"
[[ "$*" == "-convert json -o - -- -" ]] || exit 2
if [[ "$(uname -s)" == Darwin ]]; then
  exec /usr/bin/plutil "$@"
fi
# Match the fixture input and return the corresponding conversion result.
[[ "$(cat)" == "$STUB_ENTITLEMENT_PLIST" && -n "$STUB_ENTITLEMENT_JSON" ]] || exit 1
printf '%s\\n' "$STUB_ENTITLEMENT_JSON"
`,
  ditto: `#!/usr/bin/env bash
echo "ditto $*" >> "$STUB_LOG"
cp "$4" "$5"
`,
  xcrun: `#!/usr/bin/env bash
echo "xcrun $*" >> "$STUB_LOG"
if [[ "$2" == submit ]]; then
  printf '{"id":"submission-1","status":"%s"}\\n' "\${STUB_NOTARY_STATUS:-Accepted}"
fi
`,
  openssl: `#!/usr/bin/env bash
echo "openssl $*" >> "$STUB_LOG"
echo 0123456789abcdef
`,
  "release-manifest": `#!/usr/bin/env bash
set -euo pipefail
${logArgv("release-manifest")}
echo "release-manifest $*" >> "$STUB_LOG"
case "$1" in
  check-keys) [[ -z "\${STUB_NO_KEYS:-}" ]] || { echo "no built-in key" >&2; exit 1; } ;;
  add-release)
    # 3 is the status of the tool for a release older than a listed one.
    [[ -z "\${STUB_ADD_RELEASE_STATUS:-}" ]] || exit "$STUB_ADD_RELEASE_STATUS"
    out=""
    for (( i = 1; i <= $#; i++ )); do [[ "\${!i}" == --out ]] && { j=$((i + 1)); out="\${!j}"; }; done
    printf '{"args":"%s"}\\n' "$*" > "$out" ;;
  sign)
    [[ -n "\${OWNSAND_AGENT_RELEASE_SIGNING_KEY:-}" ]] || exit 1
    printf 'signature\\n' > "$5" ;;
  verify) ;;
esac
`,
};

function readInvocations(log) {
  const fields = log.split("\0");
  assert.equal(fields.pop(), "", "argument log must end at a field boundary");
  const invocations = [];
  for (let i = 0; i < fields.length;) {
    const command = fields[i];
    const count = Number(fields[i + 1]);
    const end = i + 2 + count;
    assert.ok(
      Number.isInteger(count) && count >= 0 && end <= fields.length,
      "invalid argument count in stub log",
    );
    invocations.push({ command, args: fields.slice(i + 2, end) });
    i = end;
  }
  return invocations;
}

function loggedArgs(result, command, ...prefix) {
  return result.invocations
    .filter(
      (call) =>
        call.command === command &&
        prefix.every((arg, i) => call.args[i] === arg),
    )
    .map((call) => call.args);
}

function fixture(t, { parent = tmpdir(), bash = "bash" } = {}) {
  const dir = mkdtempSync(join(parent, "release-binaries-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const bin = join(dir, "bin");
  for (const [name, content] of Object.entries(stubs)) {
    write(join(bin, name), content, 0o755);
  }
  write(join(dir, "goroot/LICENSE"), "Go license\n");
  const modules = join(dir, "[cache]");
  write(join(modules, "a/LICENSE"), "A license\n");
  write(join(modules, "a/LiCeNsEs/extra.txt"), "A extra license\n");
  write(join(modules, "a/a/b/LICENSE"), "Too deep license text\n");
  write(join(modules, "b/COPYING.md"), "B copying\n");
  write(join(modules, "b/LICENSES/MIT.txt"), "B MIT\n");
  write(join(modules, "b/src/LICENSE"), "not a module license\n");
  write(
    join(dir, "go-list.tsv"),
    `example.com/a\tv1.0.0\t${modules}/a\n\nexample.com/b\tv2.0.0\t${modules}/b\n`,
  );
  const log = join(dir, "log");
  writeFileSync(log, "");
  const argvLog = join(dir, "argv-log");
  writeFileSync(argvLog, "");
  const summary = join(dir, "summary");
  writeFileSync(summary, "");
  const githubEnv = join(dir, "github-env");
  writeFileSync(githubEnv, "");
  const runnerTemp = join(dir, "runner");
  mkdirSync(runnerTemp);
  const childTmp = join(dir, "child tmp");
  mkdirSync(childTmp);
  const run = (
    args,
    env = {},
    binaries = [agent, cli],
    scriptPath = script,
  ) => {
    const result = spawnSync(bash, [scriptPath, ...args], {
      encoding: "utf8",
      cwd: root,
      env: {
        PATH: `${bin}${delimiter}${process.env.PATH}`,
        HOME: dir,
        STUB_DIR: dir,
        STUB_LOG: log,
        STUB_ARGV_LOG: argvLog,
        STUB_ENTITLEMENT_PLIST: enabledEntitlementPlist,
        STUB_ENTITLEMENT_JSON: JSON.stringify({
          [virtualizationEntitlement]: true,
        }),
        // No release platform, so the build does not run the stub
        // executables; the version check fixture sets a release platform.
        STUB_GOHOST: "freebsd-amd64",
        BINARIES: JSON.stringify(binaries),
        RUNNER_TEMP: runnerTemp,
        TMPDIR: childTmp,
        GITHUB_STEP_SUMMARY: summary,
        GITHUB_ENV: githubEnv,
        RELEASE_MANIFEST_TOOL: join(bin, "release-manifest"),
        REPOSITORY: "owner/repo",
        SHA: sha,
        GH_TOKEN: "token",
        ...env,
      },
    });
    if (
      args[0] === "github-releases" ||
      args[0] === "upload-manifests" ||
      args[0] === "publish"
    ) {
      assert.deepEqual(readdirSync(childTmp), [], "release scratch remains");
    }
    return {
      ...result,
      log: readFileSync(log, "utf8"),
      invocations: readInvocations(readFileSync(argvLog, "utf8")),
      summary: readFileSync(summary, "utf8"),
    };
  };
  return { dir, run, log, runnerTemp };
}

const r2Env = {
  RELEASES_R2_ACCOUNT_ID: accountId,
  RELEASES_R2_ACCESS_KEY_ID: "key-id",
  RELEASES_R2_SECRET_ACCESS_KEY: "secret-key",
  RELEASES_R2_BUCKET: "delino-releases",
};

const appleEnv = {
  APPLE_DEVELOPER_ID_CERTIFICATE_P12: Buffer.from("p12").toString("base64"),
  APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD: "p12-password",
  APPLE_NOTARY_API_KEY:
    "-----BEGIN PRIVATE KEY-----\nkey\n-----END PRIVATE KEY-----",
  APPLE_NOTARY_API_KEY_ID: "KEYID",
  APPLE_NOTARY_API_ISSUER_ID: "issuer",
};

function assertManifestToolBuild(result, tool) {
  const pkg = "./cmds/ownsand-agent/release-manifest";
  const expected = ["build", "-trimpath", "-buildvcs=false", "-o", tool, pkg];
  const builds = loggedArgs(result, "go", "build").filter(
    (args) => args.at(-1) === pkg,
  );
  assert.deepEqual(builds, [expected]);
  assert.ok(
    result.log
      .split("\n")
      .some((line) =>
        line.startsWith(`go ${expected.join(" ")} CGO_ENABLED=0 `),
      ),
    result.log,
  );
}

test(
  "build cross builds every platform without cgo and writes the notices",
  { skip },
  (t) => {
    const f = fixture(t);
    const out = join(f.dir, "out");
    // The build job builds the manifest tool itself and checks the keys with
    // that copy, not with a tool from the environment.
    const result = f.run(["build", "cross", out], {
      RELEASE_MANIFEST_TOOL: "",
    });
    assert.equal(result.status, 0, result.stderr);
    assertManifestToolBuild(result, join(out, "tools/release-manifest"));
    // The agent has an update manifest, so the build checks the built-in keys.
    assert.match(result.log, /^release-manifest check-keys$/m);
    assert.ok(
      result.log.indexOf("release-manifest check-keys") >
        result.log.indexOf("/tools/release-manifest"),
    );
    assert.equal(
      readFileSync(
        join(out, "release/ownsand-agent/ownsand-agent-linux-amd64"),
        "utf8",
      ),
      `binary linux-amd64 0 -s -w -X ${agent.versionVariable}=0.1.0\n`,
    );
    assert.equal(
      readFileSync(
        join(out, "release/ownsand-agent/ownsand-agent-windows-arm64.exe"),
        "utf8",
      ),
      `binary windows-arm64 0 -s -w -X ${agent.versionVariable}=0.1.0\n`,
    );
    // darwin-arm64 of the agent needs cgo and is left to the macOS job.
    assert.equal(existsSync(join(out, "darwin/ownsand-agent")), false);
    // The CLI has no version variable and builds darwin without cgo, into the
    // directory that the signing job reads.
    assert.equal(
      readFileSync(
        join(out, "darwin/ownsand-cli/ownsand-darwin-amd64"),
        "utf8",
      ),
      "binary darwin-amd64 0 -s -w\n",
    );
    assert.match(
      result.log,
      /go build -trimpath -buildvcs=false .* \.\/cmds\/ownsand-agent CGO_ENABLED=0 GOOS=linux GOARCH=amd64/,
    );
    // Notices: the module list of every platform, including the cgo one.
    assert.match(
      result.log,
      /go list -deps .* \.\/cmds\/ownsand-agent CGO_ENABLED=1 GOOS=darwin GOARCH=arm64/,
    );
    assert.equal(
      readFileSync(join(out, "release/ownsand-cli/GO-LICENSE"), "utf8"),
      "Go license\n",
    );
    const notices = readFileSync(
      join(out, "release/ownsand-agent/THIRD-PARTY-LICENSES.txt"),
      "utf8",
    );
    assert.deepEqual(
      Array.from(
        notices.matchAll(/^(example\.com\/[^\n]+)\n=+\n\n([^\n]+)$/gm),
        ([, header, text]) => [header, text],
      ),
      [
        ["example.com/a v1.0.0: LICENSE", "A license"],
        ["example.com/a v1.0.0: LiCeNsEs/extra.txt", "A extra license"],
        ["example.com/b v2.0.0: COPYING.md", "B copying"],
        ["example.com/b v2.0.0: LICENSES/MIT.txt", "B MIT"],
      ],
    );
    assert.doesNotMatch(notices, /not a module license/);
    assert.doesNotMatch(notices, /Too deep license text/);
    assert.match(result.summary, /ownsand-cli@0\.0\.1: `ownsand-linux-arm64`/);
  },
);

test(
  "build cross stops before any build when the agent has no built-in key",
  { skip },
  (t) => {
    const f = fixture(t);
    const result = f.run(["build", "cross", join(f.dir, "out")], {
      STUB_NO_KEYS: "1",
    });
    assert.notEqual(result.status, 0);
    // Only the manifest tool was built, no release binary.
    assert.equal(result.log.match(/^go build/gm).length, 1);
    assert.doesNotMatch(result.log, /go build .*-ldflags/);
  },
);

test(
  "build cross skips the key check without an update manifest",
  { skip },
  (t) => {
    const f = fixture(t);
    const out = join(f.dir, "out");
    const result = f.run(["build", "cross", out], { STUB_NO_KEYS: "1" }, [cli]);
    assert.equal(result.status, 0, result.stderr);
    // The publish job builds its own copy of the tool, so this job needs it
    // only for the key check.
    assert.doesNotMatch(result.log, /check-keys|release-manifest/);
  },
);

test("build fails for a module without a license file", { skip }, (t) => {
  const f = fixture(t);
  mkdirSync(join(f.dir, "[cache]/c"));
  writeFileSync(
    join(f.dir, "go-list.tsv"),
    `example.com/c\tv0.1.0\t${f.dir}/[cache]/c\n`,
  );
  const out = join(f.dir, "out");
  const notice = join(out, "release/ownsand-cli/THIRD-PARTY-LICENSES.txt");
  write(notice, "Notice from an earlier build\n");
  const result = f.run(["build", "cross", out], {}, [cli]);
  assert.notEqual(result.status, 0);
  assert.match(
    result.stderr,
    /Module example\.com\/c v0\.1\.0 that ownsand-cli links has no license file/,
  );
  assert.equal(existsSync(notice), false);
});

test(
  "build rejects a module whose only license-like file is in a nested directory",
  { skip },
  (t) => {
    const f = fixture(t);
    // A name that starts like a license file is not one below the module root.
    write(join(f.dir, "[cache]/c/notice-tools/helper.go"), "package tools\n");
    write(join(f.dir, "[cache]/c/license-docs/guide.md"), "A guide\n");
    writeFileSync(
      join(f.dir, "go-list.tsv"),
      `example.com/c\tv0.1.0\t${f.dir}/[cache]/c\n`,
    );
    const out = join(f.dir, "out");
    const result = f.run(["build", "cross", out], {}, [cli]);
    assert.notEqual(result.status, 0);
    assert.match(
      result.stderr,
      /Module example\.com\/c v0\.1\.0 that ownsand-cli links has no license file/,
    );
  },
);

test(
  "build collects root and LICENSES files but not nested license-like files",
  { skip },
  (t) => {
    const f = fixture(t);
    write(join(f.dir, "[cache]/c/NOTICE"), "C notice\n");
    write(join(f.dir, "[cache]/c/LICENSES/MIT.txt"), "C MIT\n");
    write(join(f.dir, "[cache]/c/notice-tools/helper.go"), "package tools\n");
    writeFileSync(
      join(f.dir, "go-list.tsv"),
      `example.com/c\tv0.1.0\t${f.dir}/[cache]/c\n`,
    );
    const out = join(f.dir, "out");
    const result = f.run(["build", "cross", out], {}, [cli]);
    assert.equal(result.status, 0, result.stderr);
    const notices = readFileSync(
      join(out, "release/ownsand-cli/THIRD-PARTY-LICENSES.txt"),
      "utf8",
    );
    assert.match(notices, /example\.com\/c v0\.1\.0: NOTICE/);
    assert.match(notices, /example\.com\/c v0\.1\.0: LICENSES\/MIT\.txt/);
    assert.doesNotMatch(notices, /notice-tools/);
  },
);

for (const { command, operation, script, error } of [
  {
    command: "sort",
    operation: "module sorting",
    script: `[[ "$1" == -u ]] || exec sort "$@"
if [[ "$STUB_PARTIAL_NOTICE_OUTPUT" == 1 ]]; then head -n 1 -- "$2"; fi`,
    error: /Could not sort the linked modules for ownsand-cli/,
  },
  {
    command: "sort",
    operation: "license path sorting",
    script: `[[ "$1" == -z && $# == 1 ]] || exec sort "$@"
if [[ "$STUB_PARTIAL_NOTICE_OUTPUT" == 1 ]]; then
  IFS= read -r -d '' file
  printf '%s\\0' "$file"
fi`,
    error: /Could not enumerate license files for module example\.com\/a/,
  },
  {
    command: "sort",
    operation: "final license path sorting",
    script: `[[ "$1" == -z && $# == 2 ]] || exec sort "$@"
if [[ "$STUB_PARTIAL_NOTICE_OUTPUT" == 1 ]]; then
  IFS= read -r -d '' file < "$2"
  printf '%s\\0' "$file"
fi`,
    error: /Could not sort the license files for module example\.com\/a/,
  },
  {
    command: "find",
    operation: "license path discovery",
    script: `[[ "$PWD" == "$STUB_DIR/[cache]/b" ]] || exec find "$@"
if [[ "$STUB_PARTIAL_NOTICE_OUTPUT" == 1 ]]; then
  printf '%s\\0' "$1/COPYING.md"
fi`,
    error: /Could not enumerate license files for module example\.com\/b/,
  },
]) {
  for (const partial of [false, true]) {
    const output = partial ? "partial" : "empty";
    test(
      `build and assembly fail when ${operation} fails after ${output} output`,
      { skip },
      (t) => {
        const f = fixture(t);
        const out = join(f.dir, "out");
        const release = join(out, "release/ownsand-cli");
        const notice = join(release, "THIRD-PARTY-LICENSES.txt");
        const binaries = [{ ...cli, platforms: ["linux-arm64"] }];
        write(join(f.dir, "[cache]/a/LICENSE.extra"), "Extra license\n");
        if (partial) write(notice, "Notice from an earlier build\n");

        const shim = join(f.dir, "bin", command);
        write(
          shim,
          `#!/usr/bin/env bash
set -euo pipefail
export PATH="\${PATH#*:}"
${script}
exit 19
`,
          0o755,
        );
        const build = f.run(
          ["build", "cross", out],
          { STUB_PARTIAL_NOTICE_OUTPUT: partial ? "1" : "0" },
          binaries,
        );
        assert.notEqual(build.status, 0);
        assert.match(build.stderr, error);
        assert.deepEqual(readdirSync(release).sort(), [
          "GO-LICENSE",
          "ownsand-linux-arm64",
        ]);

        rmSync(shim);
        const assemble = f.run(
          ["assemble", out, join(f.dir, "assets")],
          {},
          binaries,
        );
        assert.notEqual(assemble.status, 0);
        assert.match(assemble.stderr, /THIRD-PARTY-LICENSES\.txt/);
      },
    );
  }
}

test(
  "build cgo builds only the cgo platforms on a matching runner",
  { skip: macSkip },
  (t) => {
    const f = fixture(t, { bash: macBash });
    const out = join(f.dir, "out");
    // Without a version variable, so the build does not run the stub output.
    const binaries = [{ ...agent, versionVariable: "" }, cli];
    let result = f.run(
      ["build", "cgo", out],
      { STUB_GOHOST: "darwin-arm64" },
      binaries,
    );
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      readFileSync(
        join(out, "darwin/ownsand-agent/ownsand-agent-darwin-arm64"),
        "utf8",
      ),
      "binary darwin-arm64 1 -s -w\n",
    );
    assert.equal(result.log.match(/^go build/gm).length, 1);
    assert.doesNotMatch(result.log, /check-keys|go list/);
    result = f.run(["build", "cgo", join(f.dir, "out2")]);
    assert.notEqual(result.status, 0);
    assert.match(
      result.stderr,
      /needs a darwin-arm64 runner, not freebsd-amd64/,
    );
  },
);

test(
  "Bash 3.2 rejects the Linux release subcommands",
  { skip: !bash32 && "Bash 3.2 is not installed" },
  () => {
    for (const args of [
      ["build", "cross", "out"],
      ["assemble", "artifacts", "assets"],
      ["github-releases", "assets", "manifests"],
      ["publish", "assets", "manifests"],
      ["fetch-manifests", "manifests"],
      ["prepare-manifests", "manifests", "assets"],
      ["sign-manifests", "manifests"],
      ["upload-manifests", "manifests"],
      ["has-manifests"],
    ]) {
      const result = spawnSync(bash32, [script, ...args], { encoding: "utf8" });
      assert.equal(result.status, 2, args.join(" "));
      assert.match(result.stderr, /needs Bash 4\.4 or newer/, args.join(" "));
    }
  },
);

test(
  "build runs the host executable to check the version",
  { skip },
  async (t) => {
    // The go stub writes an executable script that prints the version of the
    // -X value of its -ldflags (exactly, because the build compares the whole
    // output), or, for a missing value, text without the version.
    const executable =
      'printf \'#!/usr/bin/env bash\\necho "%s"\\n\' "${ldflags##*=}" > "$out"; chmod 755 "$out" ;;';
    const unversioned =
      'printf \'#!/usr/bin/env bash\\necho "%s"\\n\' "binary $GOOS-$GOARCH $CGO_ENABLED" > "$out"; chmod 755 "$out" ;;';
    await t.test("recorded", (t) => {
      const f = fixture(t);
      writeFileSync(
        join(f.dir, "bin/go"),
        stubs.go.replace(/printf 'binary.*"\$out" ;;/, executable),
      );
      const result = f.run(
        ["build", "cross", join(f.dir, "out")],
        { STUB_GOHOST: "linux-amd64" },
        [agent],
      );
      assert.equal(result.status, 0, result.stderr);
    });
    await t.test("missing", (t) => {
      const f = fixture(t);
      writeFileSync(
        join(f.dir, "bin/go"),
        stubs.go.replace(/printf 'binary.*"\$out" ;;/, unversioned),
      );
      const result = f.run(
        ["build", "cross", join(f.dir, "out")],
        { STUB_GOHOST: "linux-amd64" },
        [agent],
      );
      assert.notEqual(result.status, 0);
      assert.match(
        result.stderr,
        /ownsand-agent-linux-amd64 version must print exactly 0\.1\.0/,
      );
    });
  },
);

function darwinBuilds(f) {
  const input = join(f.dir, "darwin");
  write(join(input, "ownsand-agent/ownsand-agent-darwin-arm64"), "agent\n");
  write(join(input, "ownsand-cli/ownsand-darwin-amd64"), "cli\n");
  return input;
}

// Escapes `value` for a literal match inside a RegExp.
function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\/]/g, "\\$&");
}

function signedEntitlementFixture(dir, plist) {
  if (process.platform !== "darwin") return {};
  const binary = join(dir, "entitlement-fixture");
  const entitlements = join(dir, "entitlements.plist");
  copyFileSync("/usr/bin/true", binary);
  chmodSync(binary, 0o755);
  writeFileSync(entitlements, plist);
  const result = spawnSync(
    "/usr/bin/codesign",
    ["--force", "--sign", "-", "--entitlements", entitlements, binary],
    { encoding: "utf8" },
  );
  assert.equal(result.status, 0, result.stderr);
  return { STUB_ENTITLEMENT_BINARY: binary };
}

// The scenario runs in the system temporary directory and in a directory whose
// name contains spaces, because the signing paths come from RUNNER_TEMP and the
// output directory, and each must stay one argument of the signing tools.
for (const [label, spaced] of [
  ["", false],
  [" in a temporary directory with spaces", true],
]) {
  test(
    `sign-macos signs with the hardened runtime and notarizes every darwin executable${label}`,
    { skip: macSkip },
    (t) => {
      let parent = tmpdir();
      if (spaced) {
        const base = mkdtempSync(join(tmpdir(), "release-binaries-parent-"));
        t.after(() => rmSync(base, { recursive: true, force: true }));
        parent = join(base, "temp with spaces");
        mkdirSync(parent);
      }
      const f = fixture(t, { parent, bash: macBash });
      // The plain scenario inherits TMPDIR, which may itself contain spaces.
      if (spaced) assert.ok(f.dir.includes(" "));
      const input = darwinBuilds(f);
      const out = join(f.dir, "signed");
      const work = join(f.runnerTemp, "macos-signing");
      const keychain = escapeRegExp(join(work, "release.keychain-db"));
      const agentTarget = escapeRegExp(
        join(out, "ownsand-agent/ownsand-agent-darwin-arm64"),
      );
      const cliTarget = escapeRegExp(
        join(out, "ownsand-cli/ownsand-darwin-amd64"),
      );
      const result = f.run(["sign-macos", input, out], {
        ...appleEnv,
        ...signedEntitlementFixture(f.dir, enabledEntitlementPlist),
      });
      assert.equal(result.status, 0, result.stderr);
      assert.equal(
        readFileSync(
          join(out, "ownsand-agent/ownsand-agent-darwin-arm64"),
          "utf8",
        ),
        "agent\n",
      );
      assert.match(
        result.log,
        new RegExp(
          `^codesign --force --sign Developer ID Application: Delino \\(TEAM123\\) --keychain ${keychain} --options runtime --timestamp --identifier io\\.delino\\.ownsand-agent --entitlements ${escapeRegExp(root)}/?cmds/ownsand-agent/entitlements\\.plist ${agentTarget}$`,
          "m",
        ),
      );
      // The CLI has no entitlements.
      assert.match(
        result.log,
        new RegExp(
          `^codesign --force --sign Developer ID Application: Delino \\(TEAM123\\) --keychain ${keychain} --options runtime --timestamp --identifier io\\.delino\\.ownsand ${cliTarget}$`,
          "m",
        ),
      );
      // Each planned executable has its own archive, submitted exactly once.
      // The stubbed notarization check passes even without a submission.
      assert.deepEqual(
        result.log
          .split("\n")
          .filter((line) => line.startsWith("xcrun notarytool submit ")),
        ["ownsand-agent-darwin-arm64.zip", "ownsand-darwin-amd64.zip"].map(
          (archive) =>
            `xcrun notarytool submit ${join(work, archive)} --key ${join(work, "notary-key.p8")} --key-id KEYID --issuer issuer --wait --timeout 45m --output-format json`,
        ),
      );
      assert.match(
        result.log,
        new RegExp(
          `^codesign -vvvv -R=notarized --check-notarization ${agentTarget}$`,
          "m",
        ),
      );
      assert.match(
        result.log,
        new RegExp(
          `^codesign -vvvv -R=notarized --check-notarization ${cliTarget}$`,
          "m",
        ),
      );
      assert.doesNotMatch(result.log, /spctl/);
      // The password and the key are never command-line arguments of a tool
      // other than `security import`, and the keychain is deleted.
      assert.doesNotMatch(
        result.log.replace(/security import .*\n/, ""),
        /p12-password/,
      );
      assert.match(result.log, /security delete-keychain/);
      // The job keychain goes first in the search list, before signing, with
      // each existing entry as its own argument, and the saved list comes back
      // before the keychain is deleted.
      const lines = result.log.split("\n");
      const added = lines.findIndex((l) =>
        new RegExp(
          `^security list-keychains -d user -s ${keychain} /Users/runner/Library/Keychains/login\\.keychain-db /Users/runner/Library/Keychains/other keychain\\.keychain-db$`,
        ).test(l),
      );
      const firstSign = lines.findIndex((l) =>
        l.startsWith("codesign --force"),
      );
      const restored = lines.findIndex(
        (l) =>
          l ===
          "security-args [list-keychains] [-d] [user] [-s] [/Users/runner/Library/Keychains/login.keychain-db] [/Users/runner/Library/Keychains/other keychain.keychain-db]",
      );
      assert.ok(
        lines.some((l) =>
          new RegExp(
            `^security-args \\[list-keychains\\] \\[-d\\] \\[user\\] \\[-s\\] \\[${keychain}\\] \\[/Users/runner/Library/Keychains/login\\.keychain-db\\] \\[/Users/runner/Library/Keychains/other keychain\\.keychain-db\\]$`,
          ).test(l),
        ),
        "each search list entry is its own argument",
      );
      const deleted = lines.findIndex((l) =>
        l.startsWith("security delete-keychain"),
      );
      assert.ok(
        added >= 0 && added < firstSign,
        "keychain added before signing",
      );
      assert.ok(
        restored > firstSign && restored < deleted,
        "list restored before deletion",
      );
      assert.equal(existsSync(work), false);
      assert.match(result.summary, /notarization `submission-1` Accepted/);
    },
  );
}

test(
  "sign-macos restores an empty keychain search list",
  { skip: macSkip },
  (t) => {
    const f = fixture(t, { bash: macBash });
    const work = join(f.runnerTemp, "macos-signing");
    const result = f.run(
      ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
      {
        ...appleEnv,
        STUB_EMPTY_KEYCHAIN_LIST: "1",
      },
    );
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(
      result.log
        .split("\n")
        .filter((line) =>
          /^security-args |^security delete-keychain /.test(line),
        ),
      [
        `security-args [list-keychains] [-d] [user] [-s] [${join(work, "release.keychain-db")}]`,
        "security-args [list-keychains] [-d] [user] [-s]",
        `security delete-keychain ${join(work, "release.keychain-db")}`,
      ],
    );
    assert.match(result.log, /xcrun notarytool submit/);
    assert.equal(existsSync(work), false);
  },
);

test(
  "sign-macos fails an otherwise successful run when the search list restore fails",
  { skip: macSkip },
  (t) => {
    const f = fixture(t, { bash: macBash });
    const work = join(f.runnerTemp, "macos-signing");
    const result = f.run(
      ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
      {
        ...appleEnv,
        STUB_KEYCHAIN_RESTORE_FAILURE: "1",
      },
    );
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /^::error::Cannot restore the user keychain search list \(security exit status 12\)\.$/m,
    );
    // Neither the tool output nor the keychain password reaches the log.
    assert.doesNotMatch(result.stderr, /restore-secret-diagnostic/);
    assert.doesNotMatch(result.stderr, /0123456789abcdef/);
    assert.match(result.log, /^security delete-keychain /m);
    assert.equal(existsSync(work), false);
  },
);

test(
  "sign-macos keeps the original failure when the search list restore also fails",
  { skip: macSkip },
  (t) => {
    const f = fixture(t, { bash: macBash });
    const work = join(f.runnerTemp, "macos-signing");
    const result = f.run(
      ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
      {
        ...appleEnv,
        STUB_CODESIGN_SIGN_STATUS: "7",
        STUB_KEYCHAIN_RESTORE_FAILURE: "1",
      },
    );
    // The signing failure keeps its own exit status and diagnostic.
    assert.equal(result.status, 7, result.stderr);
    assert.match(result.stderr, /codesign: signing failed/);
    assert.match(
      result.stderr,
      /^::error::Cannot restore the user keychain search list \(security exit status 12\)\.$/m,
    );
    assert.match(result.log, /^security delete-keychain /m);
    assert.equal(existsSync(work), false);
  },
);

for (const output of ["empty", "partial"]) {
  test(
    `sign-macos aborts when reading the keychain search list fails with ${output} output`,
    { skip: macSkip },
    (t) => {
      const f = fixture(t, { bash: macBash });
      const work = join(f.runnerTemp, "macos-signing");
      const out = join(f.dir, "signed");
      const result = f.run(["sign-macos", darwinBuilds(f), out], {
        ...appleEnv,
        STUB_KEYCHAIN_LIST_FAILURE: output,
      });
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, /Cannot read the user keychain search list/);
      assert.deepEqual(
        result.log
          .split("\n")
          .filter((line) =>
            /^security (list-keychains|delete-keychain) /.test(line),
          ),
        [
          "security list-keychains -d user",
          `security delete-keychain ${join(work, "release.keychain-db")}`,
        ],
      );
      assert.doesNotMatch(result.log, /^(codesign|xcrun) /m);
      assert.equal(existsSync(out), false);
      assert.equal(existsSync(work), false);
    },
  );
}

test(
  "sign-macos fails on a rejected notarization and prints the log",
  { skip },
  (t) => {
    const f = fixture(t);
    const result = f.run(
      ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
      {
        ...appleEnv,
        STUB_NOTARY_STATUS: "Invalid",
      },
    );
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /status Invalid \(submission submission-1\)/);
    assert.match(result.log, /xcrun notarytool log submission-1/);
    assert.match(result.log, /security delete-keychain/);
  },
);

test(
  "sign-macos fails when codesign does not accept the notarization",
  { skip },
  (t) => {
    const f = fixture(t);
    const result = f.run(
      ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
      {
        ...appleEnv,
        STUB_NOT_NOTARIZED: "1",
      },
    );
    assert.notEqual(result.status, 0);
    assert.match(
      result.stderr,
      /codesign does not accept \S+ as notarized: .*failed to satisfy specified code requirement/,
    );
    assert.match(result.log, /security delete-keychain/);
  },
);

test(
  "sign-macos rejects invalid signed entitlements before notarization",
  { skip },
  async (t) => {
    const disabled = entitlementPlist(`${entitlementKey}<false/>`);
    for (const [name, plist, converted] of [
      ["false", disabled, { [virtualizationEntitlement]: false }],
      ["missing", entitlementPlist(""), {}],
      [
        "string",
        entitlementPlist(`${entitlementKey}<string>true</string>`),
        { [virtualizationEntitlement]: "true" },
      ],
      [
        "nested",
        entitlementPlist(
          `<key>other</key><dict>${entitlementKey}<true/></dict>`,
        ),
        { other: { [virtualizationEntitlement]: true } },
      ],
      ["malformed", entitlementPlist(`${entitlementKey}<true`), null],
      [
        "inspection failed",
        enabledEntitlementPlist,
        { [virtualizationEntitlement]: true },
      ],
    ]) {
      await t.test(name, (t) => {
        const f = fixture(t);
        const result = f.run(
          ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
          {
            ...appleEnv,
            STUB_ENTITLEMENT_PLIST: plist,
            STUB_ENTITLEMENT_JSON:
              converted === null ? "" : JSON.stringify(converted),
            STUB_CODESIGN_INSPECTION_FAIL:
              name === "inspection failed" ? "1" : "",
            ...(name === "false" ? signedEntitlementFixture(f.dir, plist) : {}),
          },
        );
        assert.notEqual(result.status, 0);
        assert.match(
          result.stderr,
          /Cannot confirm an enabled com\.apple\.security\.virtualization entitlement/,
        );
        assert.doesNotMatch(result.log, /ditto|xcrun notarytool/);
      });
    }
  },
);

test(
  "sign-macos fails without a secret or exactly one identity",
  { skip },
  async (t) => {
    await t.test("secret", (t) => {
      const f = fixture(t);
      const result = f.run(
        ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
        {
          ...appleEnv,
          APPLE_NOTARY_API_KEY_ID: "",
        },
      );
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, /APPLE_NOTARY_API_KEY_ID is not set/);
      assert.doesNotMatch(result.log, /codesign/);
    });
    await t.test("identity", (t) => {
      const f = fixture(t);
      const result = f.run(
        ["sign-macos", darwinBuilds(f), join(f.dir, "signed")],
        {
          ...appleEnv,
          STUB_IDENTITY: "Apple Development: Someone (TEAM123)",
        },
      );
      assert.notEqual(result.status, 0);
      assert.match(
        result.stderr,
        /exactly one Developer ID Application identity, found 0/,
      );
    });
  },
);

function artifacts(f) {
  const dir = join(f.dir, "artifacts");
  for (const [name, files] of Object.entries({
    "release/ownsand-agent": [
      "ownsand-agent-linux-amd64",
      "ownsand-agent-windows-arm64.exe",
      "GO-LICENSE",
      "THIRD-PARTY-LICENSES.txt",
    ],
    "signed/ownsand-agent": ["ownsand-agent-darwin-arm64"],
    "release/ownsand-cli": [
      "ownsand-linux-arm64",
      "GO-LICENSE",
      "THIRD-PARTY-LICENSES.txt",
    ],
    "signed/ownsand-cli": ["ownsand-darwin-amd64"],
  })) {
    for (const file of files) write(join(dir, name, file), `${file}\n`);
  }
  return dir;
}

test("the publication job downloads only the signed installer artifacts selected by the plan", () => {
  const both = "needs.plan.outputs.ownsand_installers == 'true'";
  const mac = both + " || needs.plan.outputs.ownsand_installers == 'macos'";
  assert.ok(
    deployJob("plan").includes("vars.OWNSAND_INSTALLERS == 'macos' && 'macos'"),
  );
  for (const step of deploySteps("build-binaries").filter((step) =>
    step.includes("windows-setup"),
  )) {
    assert.ok(step.includes("if: " + both + "\n"));
  }
  const downloads = publishSteps().filter(
    (step) =>
      step.startsWith("uses: actions/download-artifact@") &&
      step.includes("if: needs.plan.outputs.ownsand_installers == 'true'"),
  );
  assert.equal(downloads.length, 2);
  for (const platform of ["macos", "windows"]) {
    const job = `sign-ownsand-${platform}`;
    const output = `needs.${job}.outputs.artifact_id`;
    const condition = platform === "macos" ? mac : both;
    assert.ok(deployJob(job).includes("if: " + condition + "\n"));
    assert.ok(deployJob(job).includes("environment: releases"));
    assert.ok(deployJob(job).includes("retention-days: 30"));
    const guard = platform === "macos" ? `(${mac})` : both;
    assert.ok(
      deployJob("publish-binaries").includes(`${guard} && ${output} == ''`),
    );
    assert.ok(
      downloads.some(
        (step) =>
          step.includes("if: " + condition + "\n") &&
          step.includes("artifact-ids: ${{ " + output + " }}") &&
          step.includes(
            "path: ${{ runner.temp }}/artifacts/" + platform + "-installers",
          ),
      ),
    );
  }
});

test(
  "macOS-only releases require the signed package and retain Windows update binaries",
  { skip },
  (t) => {
    const f = fixture(t);
    const dir = artifacts(f);
    const assets = join(f.dir, "assets");
    const env = { OWNSAND_INSTALLERS: "macos" };
    const pkg = "ownsand-agent-darwin-arm64.pkg";
    assert.notEqual(f.run(["assemble", dir, assets], env).status, 0);
    assert.ok(!existsSync(assets));
    write(join(dir, "macos-installers", agent.name, pkg), pkg);
    const assembled = f.run(["assemble", dir, assets], env);
    assert.equal(assembled.status, 0, assembled.stderr);
    const sums = readFileSync(join(assets, agent.name, "SHA256SUMS"), "utf8");
    assert.ok(sums.includes("  " + pkg + "\n"));
    assert.ok(sums.includes("  ownsand-agent-windows-arm64.exe\n"));
    assert.ok(!sums.includes("-setup.exe"));
    const prepared = f.run(
      ["prepare-manifests", join(f.dir, "manifests"), assets],
      env,
    );
    assert.equal(prepared.status, 0, prepared.stderr);
    const [args] = loggedArgs(prepared, "release-manifest", "add-release");
    assert.ok(args.includes("--macos-installer"));
    assert.ok(!args.includes("--installers"));
  },
);

test(
  "assembly checks all installer files before hashing the signed packages",
  { skip },
  (t) => {
    const f = fixture(t);
    const dir = artifacts(f);
    const assets = join(f.dir, "assets");
    const env = { OWNSAND_INSTALLERS: "true" };
    const packages = [
      ["macos", "ownsand-agent-darwin-arm64.pkg"],
      ["windows", "ownsand-agent-windows-arm64-setup.exe"],
      ["windows", "ownsand-agent-windows-amd64-setup.exe"],
    ];
    for (const [platform, file] of packages) {
      assert.notEqual(f.run(["assemble", dir, assets], env).status, 0);
      assert.ok(!existsSync(assets));
      write(join(dir, platform + "-installers", agent.name, file), file);
    }
    const result = f.run(["assemble", dir, assets], env);
    assert.equal(result.status, 0, result.stderr);
    const sums = readFileSync(join(assets, agent.name, "SHA256SUMS"), "utf8");
    for (const [, file] of packages) {
      assert.ok(sums.includes("  " + file + "\n"));
    }
  },
);

test(
  "assemble collects the planned assets, the license files and SHA256SUMS",
  { skip },
  (t) => {
    const f = fixture(t);
    const assets = join(f.dir, "assets");
    const result = f.run(["assemble", artifacts(f), assets]);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(readdirSync(join(assets, "ownsand-agent")).sort(), [
      "GO-LICENSE",
      "LICENSE",
      "SHA256SUMS",
      "THIRD-PARTY-LICENSES.txt",
      "ownsand-agent-darwin-arm64",
      "ownsand-agent-linux-amd64",
      "ownsand-agent-windows-arm64.exe",
    ]);
    assert.deepEqual(readdirSync(join(assets, "ownsand-cli")).sort(), [
      "GO-LICENSE",
      "LICENSE-APACHE",
      "NOTICE",
      "SHA256SUMS",
      "THIRD-PARTY-LICENSES.txt",
      "ownsand-darwin-amd64",
      "ownsand-linux-arm64",
    ]);
    assert.equal(
      readFileSync(join(assets, "ownsand-agent/LICENSE"), "utf8"),
      readFileSync(join(root, "cmds/ownsand-agent/LICENSE"), "utf8"),
    );
    const sums = readFileSync(join(assets, "ownsand-cli/SHA256SUMS"), "utf8");
    assert.match(sums, /^[0-9a-f]{64} {2}ownsand-linux-arm64$/m);
    assert.equal(sums.trim().split("\n").length, 6);
  },
);

test(
  "assemble resolves the repository root when CDPATH is set and the script path is relative",
  { skip },
  (t) => {
    const f = fixture(t);
    const assets = join(f.dir, "assets");
    // A CDPATH of `.` makes `cd` print the directory that it resolves, which
    // used to corrupt the root that the script derives from its own path.
    const result = f.run(
      ["assemble", artifacts(f), assets],
      { CDPATH: "." },
      [agent, cli],
      "scripts/ci/release-binaries.sh",
    );
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      readFileSync(join(assets, "ownsand-agent/LICENSE"), "utf8"),
      readFileSync(join(root, "cmds/ownsand-agent/LICENSE"), "utf8"),
    );
  },
);

// A checkout whose root holds a dot-prefixed license file, with its own copy
// of the script: the script reads the license files from the repository root
// that it sits in.
function hiddenLicenseCheckout(f) {
  const checkout = join(f.dir, "checkout");
  const copy = join(checkout, "scripts/ci/release-binaries.sh");
  write(copy, readFileSync(script), 0o755);
  write(join(checkout, "LICENSE"), "visible license\n");
  write(join(checkout, ".license"), "hidden license\n");
  const binary = { ...cli, licenseFiles: ["LICENSE", ".license"] };
  return (assets) =>
    f.run(["assemble", artifacts(f), assets], {}, [binary], copy);
}

// Prints the file names that SHA256SUMS lists, in order.
function listedNames(sums) {
  return sums
    .trim()
    .split("\n")
    .map((line) => line.replace(/^[0-9a-f]{64} {2}/, ""));
}

function sha256Check(dir) {
  return spawnSync(
    "sh",
    ["-c", "sha256sum -c SHA256SUMS || shasum -a 256 -c SHA256SUMS"],
    { cwd: dir, encoding: "utf8" },
  );
}

test(
  "assemble lists a dot-prefixed license file in SHA256SUMS exactly once",
  { skip },
  (t) => {
    const f = fixture(t);
    const assets = join(f.dir, "assets");
    const result = hiddenLicenseCheckout(f)(assets);
    assert.equal(result.status, 0, result.stderr);
    const dir = join(assets, "ownsand-cli");
    const published = readdirSync(dir)
      .filter((name) => name !== "SHA256SUMS")
      .sort();
    assert.ok(published.includes(".license"));
    assert.ok(published.includes("LICENSE"));
    const names = listedNames(readFileSync(join(dir, "SHA256SUMS"), "utf8"));
    assert.deepEqual([...names].sort(), published);
    assert.equal(names.filter((name) => name === ".license").length, 1);
    const check = sha256Check(dir);
    assert.equal(check.status, 0, check.stdout + check.stderr);
    writeFileSync(join(dir, ".license"), "changed license\n");
    assert.notEqual(sha256Check(dir).status, 0);
  },
);

test(
  "a repeated assemble into the same directory keeps SHA256SUMS verifiable and free of itself",
  { skip },
  (t) => {
    const f = fixture(t);
    const assets = join(f.dir, "assets");
    const assemble = hiddenLicenseCheckout(f);
    const dir = join(assets, "ownsand-cli");
    let previous;
    for (const run of ["first", "second", "third"]) {
      const result = assemble(assets);
      assert.equal(result.status, 0, `${run}: ${result.stderr}`);
      const sums = readFileSync(join(dir, "SHA256SUMS"), "utf8");
      const names = listedNames(sums);
      assert.ok(!names.includes("SHA256SUMS"), `${run}: lists itself`);
      assert.equal(new Set(names).size, names.length, `${run}: duplicates`);
      const check = sha256Check(dir);
      assert.equal(check.status, 0, `${run}: ${check.stdout}${check.stderr}`);
      if (previous !== undefined) assert.equal(sums, previous);
      previous = sums;
    }
  },
);

test(
  "assemble rejects output left by a different release plan",
  { skip },
  (t) => {
    const f = fixture(t);
    const assets = join(f.dir, "assets");
    const output = join(assets, cli.name);
    const first = f.run(["assemble", artifacts(f), assets], {}, [cli]);
    assert.equal(first.status, 0, first.stderr);
    const previous = readdirSync(output)
      .sort()
      .map((file) => [file, readFileSync(join(output, file))]);

    const next = { ...cli, version: "0.0.2", platforms: ["linux-arm64"] };
    const nextArtifacts = join(f.dir, "next-artifacts");
    const linuxAsset = "ownsand-linux-arm64";
    for (const file of ["GO-LICENSE", "THIRD-PARTY-LICENSES.txt", linuxAsset]) {
      write(join(nextArtifacts, "release", cli.name, file), `new ${file}\n`);
    }
    const result = f.run(["assemble", nextArtifacts, assets], {}, [next]);
    assert.notEqual(result.status, 0);
    assert.ok(result.stderr.includes(cli.name), result.stderr);
    assert.ok(
      result.stderr.includes(join(output, "ownsand-darwin-amd64")),
      result.stderr,
    );
    assert.match(result.stderr, /Use a clean output directory/);
    const after = readdirSync(output)
      .sort()
      .map((file) => [file, readFileSync(join(output, file))]);
    assert.deepEqual(after, previous);

    const fresh = join(f.dir, "fresh");
    const freshOutput = join(fresh, cli.name);
    const expected = [
      "GO-LICENSE",
      "LICENSE-APACHE",
      "NOTICE",
      "THIRD-PARTY-LICENSES.txt",
      linuxAsset,
    ];
    for (const run of ["first", "retry"]) {
      const result = f.run(["assemble", nextArtifacts, fresh], {}, [next]);
      assert.equal(result.status, 0, `${run}: ${result.stderr}`);
      assert.deepEqual(
        readdirSync(freshOutput).sort(),
        [...expected, "SHA256SUMS"].sort(),
      );
      const sums = readFileSync(join(freshOutput, "SHA256SUMS"), "utf8");
      assert.deepEqual(listedNames(sums), expected);
      const check = sha256Check(freshOutput);
      assert.equal(check.status, 0, check.stdout + check.stderr);
    }
  },
);

test(
  "assemble rejects invalid pre-existing output entries",
  { skip },
  async (t) => {
    for (const [label, entry, create] of [
      ["unplanned dotfile", ".stale", (path) => write(path, "stale\n")],
      ["directory", "LICENSE-APACHE", (path) => mkdirSync(path)],
      [
        "symlink",
        "SHA256SUMS",
        (path) => symlinkSync("ownsand-linux-arm64", path),
      ],
    ]) {
      await t.test(label, (t) => {
        const f = fixture(t);
        const assets = join(f.dir, "assets");
        const output = join(assets, cli.name);
        const oldExecutable = join(output, "ownsand-linux-arm64");
        write(oldExecutable, "previous executable\n");
        const offending = join(output, entry);
        create(offending);

        const result = f.run(["assemble", artifacts(f), assets], {}, [cli]);
        assert.notEqual(result.status, 0);
        assert.ok(result.stderr.includes(offending), result.stderr);
        assert.match(result.stderr, /Use a clean output directory/);
        assert.deepEqual(readdirSync(output).sort(), [
          entry,
          "ownsand-linux-arm64",
        ]);
        assert.equal(
          readFileSync(oldExecutable, "utf8"),
          "previous executable\n",
        );
      });
    }
    await t.test("linked package directory", (t) => {
      const f = fixture(t);
      const assets = join(f.dir, "assets");
      const output = join(assets, cli.name);
      const target = join(f.dir, "elsewhere");
      mkdirSync(assets);
      mkdirSync(target);
      symlinkSync(target, output);

      const result = f.run(["assemble", artifacts(f), assets], {}, [cli]);
      assert.notEqual(result.status, 0);
      assert.ok(result.stderr.includes(output), result.stderr);
      assert.match(result.stderr, /Use a clean output directory/);
      assert.deepEqual(readdirSync(target), []);
    });
  },
);

test(
  "assemble rejects missing, extra and linked artifact entries",
  { skip },
  async (t) => {
    for (const [label, change, message] of [
      [
        "missing",
        (dir) => rmSync(join(dir, "signed/ownsand-cli/ownsand-darwin-amd64")),
        /Missing or not a regular file: .*ownsand-darwin-amd64/,
      ],
      [
        "extra",
        (dir) => write(join(dir, "release/ownsand-cli/extra"), "x\n"),
        /unexpected entry: release\/ownsand-cli\/extra/,
      ],
      [
        "symlink",
        (dir) => {
          rmSync(join(dir, "release/ownsand-cli/GO-LICENSE"));
          symlinkSync(
            "/etc/passwd",
            join(dir, "release/ownsand-cli/GO-LICENSE"),
          );
        },
        /Missing or not a regular file: .*GO-LICENSE/,
      ],
    ]) {
      await t.test(label, (t) => {
        const f = fixture(t);
        const dir = artifacts(f);
        change(dir);
        const result = f.run(["assemble", dir, join(f.dir, "assets")]);
        assert.notEqual(result.status, 0);
        assert.match(result.stderr, message);
      });
    }
  },
);

// Maps every entry of a directory to its bytes and permission bits.
function snapshotOf(dir) {
  return Object.fromEntries(
    readdirSync(dir)
      .sort()
      .map((name) => [
        name,
        {
          content: readFileSync(join(dir, name), "utf8"),
          mode: statSync(join(dir, name)).mode & 0o777,
        },
      ]),
  );
}

// A checkout copy of the script whose root holds the planned license files,
// except the ones in `omit`.
function licenseCheckout(f, omit) {
  const checkout = join(f.dir, "checkout");
  const copy = join(checkout, "scripts/ci/release-binaries.sh");
  write(copy, readFileSync(script), 0o755);
  for (const file of cli.licenseFiles) {
    if (!omit.includes(file)) write(join(checkout, file), `${file}\n`);
  }
  return copy;
}

test(
  "assemble checks every planned input before the output receives any file",
  { skip },
  async (t) => {
    const notice = "release/ownsand-cli/THIRD-PARTY-LICENSES.txt";
    const goLicense = "release/ownsand-cli/GO-LICENSE";
    const link = (path) => (dir) => {
      rmSync(join(dir, path));
      symlinkSync(
        join(dir, "release/ownsand-cli/ownsand-linux-arm64"),
        join(dir, path),
      );
    };
    const omit = (path) => (dir) => rmSync(join(dir, path));
    for (const [label, change, message, omitted = []] of [
      [
        "omitted GO-LICENSE",
        omit(goLicense),
        /Missing or not a regular file: .*GO-LICENSE/,
      ],
      [
        "symlinked GO-LICENSE",
        link(goLicense),
        /Missing or not a regular file: .*GO-LICENSE/,
      ],
      [
        "omitted THIRD-PARTY-LICENSES.txt",
        omit(notice),
        /Missing or not a regular file: .*THIRD-PARTY-LICENSES\.txt/,
      ],
      [
        "symlinked THIRD-PARTY-LICENSES.txt",
        link(notice),
        /Missing or not a regular file: .*THIRD-PARTY-LICENSES\.txt/,
      ],
      [
        "omitted signed darwin executable",
        omit("signed/ownsand-cli/ownsand-darwin-amd64"),
        /Missing or not a regular file: .*ownsand-darwin-amd64/,
      ],
      [
        "omitted unsigned linux executable",
        omit("release/ownsand-cli/ownsand-linux-arm64"),
        /Missing or not a regular file: .*ownsand-linux-arm64/,
      ],
      [
        "omitted checkout license file",
        () => {},
        /Missing or not a regular file: .*LICENSE-APACHE/,
        ["LICENSE-APACHE"],
      ],
    ]) {
      for (const seeded of [false, true]) {
        await t.test(
          `${label}, ${seeded ? "pre-seeded" : "fresh"} output`,
          (t) => {
            const f = fixture(t);
            const dir = artifacts(f);
            change(dir);
            const assets = join(f.dir, "assets");
            const output = join(assets, cli.name);
            let before;
            if (seeded) {
              // Every planned name holds old bytes and a mode that the
              // assembly would change when it copies.
              for (const name of [
                "GO-LICENSE",
                "LICENSE-APACHE",
                "NOTICE",
                "SHA256SUMS",
                "THIRD-PARTY-LICENSES.txt",
                "ownsand-darwin-amd64",
                "ownsand-linux-arm64",
              ]) {
                write(join(output, name), `old ${name}\n`, 0o640);
              }
              before = snapshotOf(output);
            }
            const result = f.run(
              ["assemble", dir, assets],
              {},
              [cli],
              omitted.length > 0 ? licenseCheckout(f, omitted) : undefined,
            );
            assert.notEqual(result.status, 0);
            assert.match(result.stderr, message);
            if (seeded) {
              assert.deepEqual(snapshotOf(output), before);
            } else {
              assert.equal(existsSync(output), false);
            }
          },
        );
      }
    }
    await t.test("valid inputs replace a pre-seeded output", (t) => {
      const f = fixture(t);
      const dir = artifacts(f);
      const assets = join(f.dir, "assets");
      const output = join(assets, cli.name);
      write(join(output, "ownsand-linux-arm64"), "old\n", 0o640);
      write(join(output, "THIRD-PARTY-LICENSES.txt"), "old\n", 0o640);
      const result = f.run(["assemble", dir, assets], {}, [cli]);
      assert.equal(result.status, 0, result.stderr);
      const after = snapshotOf(output);
      assert.equal(
        after["ownsand-linux-arm64"].content,
        "ownsand-linux-arm64\n",
      );
      assert.equal(after["ownsand-linux-arm64"].mode, 0o755);
      assert.equal(
        after["THIRD-PARTY-LICENSES.txt"].content,
        "THIRD-PARTY-LICENSES.txt\n",
      );
      assert.ok(after.SHA256SUMS);
    });
  },
);

test(
  "assemble leaves every package unchanged when a later package is invalid",
  { skip },
  async (t) => {
    const omit = (path) => (dir) => rmSync(join(dir, path));
    for (const [label, change, message, omitted = []] of [
      [
        "omitted executable",
        omit("release/ownsand-cli/ownsand-linux-arm64"),
        /Missing or not a regular file: .*ownsand-linux-arm64/,
      ],
      [
        "nonregular executable",
        (dir) => {
          const path = join(dir, "release/ownsand-cli/ownsand-linux-arm64");
          rmSync(path);
          mkdirSync(path);
        },
        /Missing or not a regular file: .*ownsand-linux-arm64/,
      ],
      [
        "omitted checkout license file",
        () => {},
        /Missing or not a regular file: .*LICENSE-APACHE/,
        ["LICENSE-APACHE"],
      ],
      [
        "unexpected artifact entry",
        (dir) => write(join(dir, "release/ownsand-cli/extra"), "extra\n"),
        /contain an unexpected entry: release\/ownsand-cli\/extra/,
      ],
      [
        "unexpected output entry",
        (dir, assets) => write(join(assets, cli.name, "extra"), "extra\n"),
        /contains an unexpected or nonregular entry: .*extra/,
      ],
    ]) {
      for (const seeded of [false, true]) {
        await t.test(
          `${label}, ${seeded ? "pre-seeded" : "fresh"} output`,
          (t) => {
            const f = fixture(t);
            const dir = artifacts(f);
            const assets = join(f.dir, "assets");
            const first = join(assets, agent.name);
            let before;
            if (seeded) {
              const seed = f.run(["assemble", dir, assets]);
              assert.equal(seed.status, 0, seed.stderr);
              before = snapshotOf(first);
              write(
                join(dir, "release/ownsand-agent/ownsand-agent-linux-amd64"),
                "changed\n",
              );
            }
            change(dir, assets);
            let checkout;
            if (omitted.length > 0) {
              checkout = licenseCheckout(f, omitted);
              // The first package stays valid in the copied checkout.
              for (const file of agent.licenseFiles) {
                write(join(f.dir, "checkout", file), `${file}\n`);
              }
            }
            const result = f.run(
              ["assemble", dir, assets],
              {},
              undefined,
              checkout,
            );
            assert.equal(result.status, 1, result.stderr);
            assert.match(result.stderr, message);
            if (seeded) {
              assert.deepEqual(snapshotOf(first), before);
            } else {
              assert.equal(existsSync(first), false);
            }
          },
        );
      }
    }
  },
);

test(
  "assemble rejects linked and unreadable artifact directories before copying",
  { skip },
  async (t) => {
    const privileged = process.platform === "win32" || process.getuid?.() === 0;
    for (const [label, change, message, skipCase] of [
      [
        "symlinked release directory",
        (dir) => {
          renameSync(join(dir, "release/ownsand-cli"), join(dir, "elsewhere"));
          symlinkSync(join(dir, "elsewhere"), join(dir, "release/ownsand-cli"));
        },
        /not a real, readable directory: .*release\/ownsand-cli/,
        false,
      ],
      [
        "symlinked signed directory",
        (dir) => {
          renameSync(join(dir, "signed/ownsand-cli"), join(dir, "elsewhere"));
          symlinkSync(join(dir, "elsewhere"), join(dir, "signed/ownsand-cli"));
        },
        /not a real, readable directory: .*signed\/ownsand-cli/,
        false,
      ],
      [
        "unreadable release directory",
        (dir) => chmodSync(join(dir, "release/ownsand-cli"), 0o000),
        /not a real, readable directory: .*release\/ownsand-cli/,
        privileged,
      ],
      [
        "unreadable signed directory",
        (dir) => chmodSync(join(dir, "signed/ownsand-cli"), 0o000),
        /not a real, readable directory: .*signed\/ownsand-cli/,
        privileged,
      ],
    ]) {
      await t.test(label, { skip: skipCase }, (t) => {
        const f = fixture(t);
        const dir = artifacts(f);
        change(dir);
        const assets = join(f.dir, "assets");
        try {
          const result = f.run(["assemble", dir, assets]);
          assert.notEqual(result.status, 0);
          assert.match(result.stderr, message);
          assert.equal(existsSync(join(assets, "ownsand-cli")), false);
        } finally {
          for (const sub of ["release", "signed"]) {
            chmodSync(join(dir, sub, "ownsand-cli"), 0o755);
          }
        }
      });
    }
  },
);

// Writes the GitHub API answers for a tag ref and its target.
function tagApi(
  f,
  tag,
  {
    type = "tag",
    targetType = "commit",
    targetSha = `${targetType}-${tag}`,
    parent = sha,
    mergedParents = [],
  } = {},
) {
  const api = join(f.dir, "gh-api");
  const file = (path) => join(api, `${path.replaceAll("/", "_")}.json`);
  write(
    file(`repos/owner/repo/git/ref/tags/${tag}`),
    JSON.stringify({ object: { type, sha: `tagobj-${tag}` } }),
  );
  write(
    file(`repos/owner/repo/git/tags/tagobj-${tag}`),
    JSON.stringify({ object: { type: targetType, sha: targetSha } }),
  );
  if (targetType === "commit" && targetSha) {
    write(
      file(`repos/owner/repo/commits/${targetSha}`),
      JSON.stringify({
        parents: [parent, ...mergedParents].map((sha) => ({ sha })),
      }),
    );
  }
}

function assembled(f) {
  const assets = join(f.dir, "assets");
  write(join(assets, "ownsand-agent/ownsand-agent-linux-amd64"), "a\n");
  write(join(assets, "ownsand-agent/SHA256SUMS"), "sums\n");
  write(join(assets, "ownsand-cli/ownsand-linux-arm64"), "c\n");
  return assets;
}

// The manifest directory after `fetch-manifests` and `prepare-manifests`: the
// candidate manifest, and the signed current manifest when `current` lists
// versions as `{ version, artifacts: { <asset>: <bytes> } }`.
function prepared(f, current) {
  const dir = join(f.dir, "manifests");
  write(join(dir, "ownsand-agent/manifest.json"), "{}\n");
  if (current) {
    write(
      join(dir, "ownsand-agent/current.json"),
      JSON.stringify({
        schema: 1,
        releases: current.map(({ version, artifacts }) => ({
          version,
          artifacts: Object.entries(artifacts).map(([asset, bytes]) => ({
            platform: "linux-amd64",
            url: `https://github.com/owner/repo/releases/download/ownsand-agent%40${version}/${asset}`,
            sha256: sha256Of(bytes),
          })),
        })),
      }),
    );
    write(join(dir, "ownsand-agent/current.json.sig"), "sig\n");
  }
  return dir;
}

const sha256Of = (bytes) => createHash("sha256").update(bytes).digest("hex");

// An existing GitHub Release of the stub: `assets` maps names to bytes.
function remoteRelease(f, tag, { draft = false, assets = {} } = {}) {
  write(
    join(f.dir, `release-${tag}`),
    JSON.stringify({
      isDraft: draft,
      assets: Object.keys(assets).map((name) => ({ name })),
    }),
  );
  for (const [name, bytes] of Object.entries(assets)) {
    write(join(f.dir, "release-assets", tag, name), bytes);
  }
}

const releaseWrites = /^gh release (create|upload|edit|delete) /m;

test(
  "github-releases creates a release for each checked tag",
  { skip },
  (t) => {
    const f = fixture(t);
    tagApi(f, "ownsand-agent@0.1.0");
    tagApi(f, "ownsand-cli@0.0.1");
    const assets = assembled(f);
    const result = f.run(["github-releases", assets, prepared(f)]);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(
      loggedArgs(result, "gh", "release", "create", "ownsand-agent@0.1.0"),
      [
        [
          "release",
          "create",
          "ownsand-agent@0.1.0",
          "--repo",
          "owner/repo",
          "--verify-tag",
          "--title",
          "ownsand-agent@0.1.0",
          "--notes",
          `Release of \`ownsand-agent\` 0.1.0 from ${sha}. See [the changelog](https://github.com/owner/repo/blob/ownsand-agent%400.1.0/cmds/ownsand-agent/CHANGELOG.md). Verify the downloads with \`SHA256SUMS\`.`,
          "--latest=false",
          join(assets, "ownsand-agent/SHA256SUMS"),
          join(assets, "ownsand-agent/ownsand-agent-linux-amd64"),
        ],
      ],
    );
    assert.match(result.log, /gh release create ownsand-cli@0\.0\.1 /);
    assert.match(result.summary, /ownsand-agent%400\.1\.0\): 2 assets/);
  },
);

// A `find` or `sort` stub that prints the first line of the real output and
// then exits with a failure, like a tool that dies after partial output. The
// stub runs the real tool with the stub directory removed from `PATH`. `find`
// fails only for a directory whose path contains `$STUB_FIND_FAIL`.
function failingListTool(f, name) {
  const body =
    name === "find"
      ? `if [[ -n "\${STUB_FIND_FAIL:-}" && "$*" == *"$STUB_FIND_FAIL"* ]]; then
  PATH="\${PATH#*:}" find "$@" | head -n 1
  exit 1
fi
PATH="\${PATH#*:}" exec find "$@"`
      : `if [[ -n "\${STUB_SORT_FAIL:-}" ]]; then
  PATH="\${PATH#*:}" sort "$@" | head -n 1
  exit 1
fi
PATH="\${PATH#*:}" exec sort "$@"`;
  write(join(f.dir, "bin", name), `#!/usr/bin/env bash\n${body}\n`, 0o755);
}

test(
  "github-releases stops before any release write when an asset listing fails",
  { skip },
  async (t) => {
    await t.test("find fails after partial output for a later binary", (t) => {
      const f = fixture(t);
      failingListTool(f, "find");
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      const assets = assembled(f);
      // The later release has two assets, so its partial list is not empty.
      write(join(assets, "ownsand-cli/SHA256SUMS"), "sums\n");
      const result = f.run(["github-releases", assets, prepared(f)], {
        STUB_FIND_FAIL: "ownsand-cli",
      });
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, /Could not list the assets in .*ownsand-cli/);
      assert.doesNotMatch(result.log, releaseWrites);
      assert.doesNotMatch(result.summary, /assets/);
    });
    await t.test("sort fails after partial output", (t) => {
      const f = fixture(t);
      failingListTool(f, "sort");
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      const result = f.run(["github-releases", assembled(f), prepared(f)], {
        STUB_SORT_FAIL: "1",
      });
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, /Could not sort the assets in /);
      assert.doesNotMatch(result.log, releaseWrites);
    });
    await t.test(
      "the same stubs without a failure publish every asset",
      (t) => {
        const f = fixture(t);
        failingListTool(f, "find");
        failingListTool(f, "sort");
        tagApi(f, "ownsand-agent@0.1.0");
        tagApi(f, "ownsand-cli@0.0.1");
        const assets = assembled(f);
        write(join(assets, "ownsand-cli/SHA256SUMS"), "sums\n");
        const result = f.run(["github-releases", assets, prepared(f)]);
        assert.equal(result.status, 0, result.stderr);
        assert.deepEqual(
          loggedArgs(
            result,
            "gh",
            "release",
            "create",
            "ownsand-cli@0.0.1",
          ).map((args) => args.slice(-2)),
          [
            [
              join(assets, "ownsand-cli/SHA256SUMS"),
              join(assets, "ownsand-cli/ownsand-linux-arm64"),
            ],
          ],
        );
        assert.match(result.summary, /ownsand-agent%400\.1\.0\): 2 assets/);
        assert.match(result.summary, /ownsand-cli%400\.0\.1\): 2 assets/);
      },
    );
  },
);

test(
  "github-releases completes an unfinished draft of an unlisted version",
  { skip },
  (t) => {
    const f = fixture(t);
    tagApi(f, "ownsand-agent@0.1.0");
    // The draft holds stale bytes and no signed manifest lists the version, so
    // nothing references the asset yet: the assets of this run replace it.
    remoteRelease(f, "ownsand-agent@0.1.0", {
      draft: true,
      assets: { "ownsand-agent-linux-amd64": "stale\n" },
    });
    const manifests = prepared(f, [
      { version: "0.0.9", artifacts: { "ownsand-agent-linux-amd64": "old\n" } },
    ]);
    const assets = assembled(f);
    const result = f.run(["github-releases", assets, manifests], {}, [agent]);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(
      loggedArgs(result, "gh", "release").filter(
        ([, action]) => action !== "view",
      ),
      [
        [
          "release",
          "upload",
          "ownsand-agent@0.1.0",
          "--repo",
          "owner/repo",
          "--clobber",
          join(assets, "ownsand-agent/SHA256SUMS"),
          join(assets, "ownsand-agent/ownsand-agent-linux-amd64"),
        ],
        [
          "release",
          "edit",
          "ownsand-agent@0.1.0",
          "--repo",
          "owner/repo",
          "--draft=false",
          "--latest=false",
        ],
      ],
    );
  },
);

test(
  "github-releases keeps the assets of a version that the signed manifest lists",
  { skip },
  async (t) => {
    const listedAssets = { "ownsand-agent-linux-amd64": "a\n" };
    const manifestOf = (f) =>
      prepared(f, [{ version: "0.1.0", artifacts: listedAssets }]);
    await t.test("identical retry reuses every asset", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      remoteRelease(f, "ownsand-agent@0.1.0", {
        assets: { ...listedAssets, SHA256SUMS: "sums\n" },
      });
      const result = f.run(
        ["github-releases", assembled(f), manifestOf(f)],
        {},
        [agent],
      );
      assert.equal(result.status, 0, result.stderr);
      assert.equal(loggedArgs(result, "gh", "release", "download").length, 1);
      assert.doesNotMatch(result.log, releaseWrites);
      assert.doesNotMatch(result.log, /--clobber/);
      assert.match(result.stdout, /keeping its existing assets/);
    });
    await t.test(
      "an unfinished draft is published without a re-upload",
      (t) => {
        const f = fixture(t);
        tagApi(f, "ownsand-agent@0.1.0");
        remoteRelease(f, "ownsand-agent@0.1.0", {
          draft: true,
          assets: { ...listedAssets, SHA256SUMS: "sums\n" },
        });
        const result = f.run(
          ["github-releases", assembled(f), manifestOf(f)],
          {},
          [agent],
        );
        assert.equal(result.status, 0, result.stderr);
        assert.doesNotMatch(result.log, /gh release (create|upload|delete)/);
        assert.deepEqual(loggedArgs(result, "gh", "release", "edit"), [
          [
            "release",
            "edit",
            "ownsand-agent@0.1.0",
            "--repo",
            "owner/repo",
            "--draft=false",
            "--latest=false",
          ],
        ]);
      },
    );
    await t.test("a missing asset is restored without overwriting", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      remoteRelease(f, "ownsand-agent@0.1.0", {
        assets: { SHA256SUMS: "sums\n" },
      });
      const result = f.run(
        ["github-releases", assembled(f), manifestOf(f)],
        {},
        [agent],
      );
      assert.equal(result.status, 0, result.stderr);
      const uploads = result.log.match(/^gh release upload .*$/gm) ?? [];
      assert.equal(uploads.length, 1);
      assert.match(uploads[0], /ownsand-agent-linux-amd64$/);
      assert.doesNotMatch(uploads[0], /--clobber|SHA256SUMS/);
      assert.doesNotMatch(result.log, /gh release (create|edit|delete)/);
      assert.equal(
        readFileSync(
          join(f.dir, "release-assets/ownsand-agent@0.1.0/SHA256SUMS"),
          "utf8",
        ),
        "sums\n",
      );
    });
    await t.test("a deleted release is recreated from matching bytes", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      const result = f.run(
        ["github-releases", assembled(f), manifestOf(f)],
        {},
        [agent],
      );
      assert.equal(result.status, 0, result.stderr);
      assert.match(result.log, /gh release create ownsand-agent@0\.1\.0 /);
      assert.doesNotMatch(result.log, /--clobber/);
    });
  },
);

test(
  "github-releases fails before any change when bytes differ from the signed manifest",
  { skip },
  async (t) => {
    // The CLI comes first in the plan: its release must not be created before
    // the checks of the agent that follows it have passed.
    const plan = [cli, agent];
    await t.test("staged bytes differ", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      const manifests = prepared(f, [
        {
          version: "0.1.0",
          artifacts: { "ownsand-agent-linux-amd64": "signed\n" },
        },
      ]);
      const result = f.run(
        ["github-releases", assembled(f), manifests],
        {},
        plan,
      );
      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /The staged ownsand-agent-linux-amd64 of ownsand-agent@0\.1\.0 differs from the SHA-256 that the signed manifest records/,
      );
      assert.doesNotMatch(result.log, releaseWrites);
    });
    await t.test("an existing asset has other bytes", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      remoteRelease(f, "ownsand-agent@0.1.0", {
        assets: { "ownsand-agent-linux-amd64": "tampered\n" },
      });
      const manifests = prepared(f, [
        { version: "0.1.0", artifacts: { "ownsand-agent-linux-amd64": "a\n" } },
      ]);
      const result = f.run(
        ["github-releases", assembled(f), manifests],
        {},
        plan,
      );
      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /The existing ownsand-agent-linux-amd64 of ownsand-agent@0\.1\.0 does not match the SHA-256 that the signed manifest records/,
      );
      assert.equal(loggedArgs(result, "gh", "release", "download").length, 1);
      assert.doesNotMatch(result.log, releaseWrites);
      assert.equal(
        readFileSync(
          join(
            f.dir,
            "release-assets/ownsand-agent@0.1.0/ownsand-agent-linux-amd64",
          ),
          "utf8",
        ),
        "tampered\n",
      );
    });
    await t.test("an existing asset cannot be downloaded", (t) => {
      const f = fixture(t);
      const tag = "ownsand-agent@0.1.0";
      const asset = "ownsand-agent-linux-amd64";
      tagApi(f, tag);
      tagApi(f, "ownsand-cli@0.0.1");
      remoteRelease(f, tag, { assets: { [asset]: "a\n" } });
      rmSync(join(f.dir, "release-assets", tag, asset));
      const manifests = prepared(f, [
        { version: "0.1.0", artifacts: { [asset]: "a\n" } },
      ]);
      const result = f.run(
        ["github-releases", assembled(f), manifests],
        { LC_ALL: "C" },
        plan,
      );
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, /^cp: .*No such file or directory/m);
      assert.equal(
        loggedArgs(result, "gh", "release", "download", tag).length,
        1,
      );
      assert.doesNotMatch(result.log, releaseWrites);
    });
    await t.test("the manifest lists an asset that was not staged", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      const manifests = prepared(f, [
        {
          version: "0.1.0",
          artifacts: { "ownsand-agent-darwin-arm64": "d\n" },
        },
      ]);
      const result = f.run(
        ["github-releases", assembled(f), manifests],
        {},
        plan,
      );
      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /lists ownsand-agent-darwin-arm64 for ownsand-agent@0\.1\.0, but this run staged no such asset/,
      );
      assert.doesNotMatch(result.log, releaseWrites);
    });
    await t.test("prepare-manifests did not run", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      const result = f.run(
        ["github-releases", assembled(f), join(f.dir, "manifests")],
        {},
        plan,
      );
      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /manifest\.json is missing; run fetch-manifests and prepare-manifests first/,
      );
      assert.doesNotMatch(result.log, releaseWrites);
    });
  },
);

test(
  "github-releases fails before any change when the signed asset inventory cannot be read",
  { skip },
  async (t) => {
    // The CLI comes first in the plan: its release must not be created before
    // the inventory read of the agent that follows it has failed.
    const plan = [cli, agent];
    const asset = "ownsand-agent-linux-amd64";
    // A `jq` that fails only for the inventory query of the signed manifest
    // (the only call that passes `--arg version`), after the given output.
    // Other calls reach the real `jq`.
    const failingJq = (f, partialOutput = "") => {
      const realJq = spawnSync("sh", ["-c", "command -v jq"], {
        encoding: "utf8",
      }).stdout.trim();
      write(
        join(f.dir, "bin/jq"),
        `#!/usr/bin/env bash
if [[ " $* " == *" --arg version "* ]]; then
  printf '%s' ${JSON.stringify(partialOutput).replaceAll("$", "\\$")}
  echo "jq: error: cannot read the manifest" >&2
  exit 5
fi
exec ${JSON.stringify(realJq)} "$@"
`,
        0o755,
      );
    };
    const expectAborted = (f, result) => {
      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /Could not read the signed asset inventory of ownsand-agent \(ownsand-agent@0\.1\.0\) from .*ownsand-agent\/current\.json/,
      );
      assert.doesNotMatch(result.log, releaseWrites);
      assert.equal(loggedArgs(result, "gh", "release", "download").length, 0);
    };
    const setup = (f) => {
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      // The existing release holds the listed asset, so a version that looked
      // unlisted would be re-uploaded with --clobber.
      remoteRelease(f, "ownsand-agent@0.1.0", {
        assets: { [asset]: "a\n" },
      });
      return prepared(f, [{ version: "0.1.0", artifacts: { [asset]: "a\n" } }]);
    };
    await t.test("the read fails without output", (t) => {
      const f = fixture(t);
      const manifests = setup(f);
      failingJq(f);
      expectAborted(
        f,
        f.run(["github-releases", assembled(f), manifests], {}, plan),
      );
    });
    await t.test("the read fails after partial output", (t) => {
      const f = fixture(t);
      const manifests = setup(f);
      // A partial inventory must not be taken as the complete one.
      failingJq(f, `${asset}\t${sha256Of("a\n")}\n`);
      expectAborted(
        f,
        f.run(["github-releases", assembled(f), manifests], {}, plan),
      );
    });
    await t.test("the signed manifest is not valid JSON", (t) => {
      const f = fixture(t);
      const manifests = setup(f);
      write(join(manifests, "ownsand-agent/current.json"), "{ not json\n");
      expectAborted(
        f,
        f.run(["github-releases", assembled(f), manifests], {}, plan),
      );
    });
  },
);

test(
  "github-releases rejects a missing, lightweight, foreign or merge tag",
  { skip },
  async (t) => {
    for (const [label, setup, message] of [
      ["missing", () => {}, /Tag ownsand-agent@0\.1\.0 does not exist/],
      [
        "lightweight",
        (f) => tagApi(f, "ownsand-agent@0.1.0", { type: "commit" }),
        /is not an annotated tag/,
      ],
      [
        "foreign",
        (f) => tagApi(f, "ownsand-agent@0.1.0", { parent: "d".repeat(40) }),
        /is not on the version commit of the deployed revision/,
      ],
      [
        "merge commit",
        (f) =>
          tagApi(f, "ownsand-agent@0.1.0", { mergedParents: ["d".repeat(40)] }),
        /is not on the version commit of the deployed revision/,
      ],
    ]) {
      await t.test(label, (t) => {
        const f = fixture(t);
        setup(f);
        const result = f.run(
          ["github-releases", assembled(f), prepared(f)],
          {},
          [agent],
        );
        assert.equal(result.status, 1, result.stderr);
        assert.match(result.stderr, message);
        assert.doesNotMatch(result.log, releaseWrites);
      });
    }
  },
);

test(
  "github-releases rejects an annotated tag without a commit SHA",
  { skip },
  async (t) => {
    const tag = "ownsand-agent@0.1.0";
    for (const [label, target] of [
      ["tree", { targetType: "tree" }],
      ["blob", { targetType: "blob" }],
      ["nested tag", { targetType: "tag" }],
      ["empty commit SHA", { targetSha: "" }],
    ]) {
      await t.test(label, (t) => {
        const f = fixture(t);
        tagApi(f, tag, target);
        if (target.targetType === "tree") {
          // Model a commits endpoint that treats the empty SHA as a list request.
          write(
            join(f.dir, "gh-api/repos_owner_repo_commits_.json"),
            JSON.stringify([{ sha: "abc", parents: [{ sha }] }]),
          );
        }
        const result = f.run(
          ["github-releases", assembled(f), prepared(f)],
          {},
          [agent],
        );
        assert.equal(result.status, 1, result.stderr);
        assert.equal(
          result.stderr.trimEnd(),
          `::error::Tag ${tag} is not on the version commit of the deployed revision ${sha} (commit none, parent none).`,
        );
        assert.doesNotMatch(
          result.log,
          /^gh api repos\/owner\/repo\/commits\//m,
        );
        assert.doesNotMatch(result.log, releaseWrites);
      });
    }
  },
);

const objectPath = (f, key) => join(f.dir, "r2/delino-releases", key);

test(
  "fetch-manifests starts the first release and reads an existing pair",
  { skip },
  (t) => {
    const f = fixture(t);
    const dir = join(f.dir, "manifests");
    let result = f.run(["fetch-manifests", dir], r2Env);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(existsSync(join(dir, "ownsand-agent/current.json")), false);
    // Only the agent has an update manifest.
    assert.equal(existsSync(join(dir, "ownsand-cli")), false);
    // The credentials go through a curl configuration, not the arguments.
    assert.doesNotMatch(result.log, /secret-key/);
    write(objectPath(f, "ownsand-agent/manifest.json"), "{}\n");
    write(objectPath(f, "ownsand-agent/manifest.json.sig"), "sig\n");
    result = f.run(["fetch-manifests", dir], r2Env);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      readFileSync(join(dir, "ownsand-agent/current.json"), "utf8"),
      "{}\n",
    );
    assert.equal(
      readFileSync(join(dir, "ownsand-agent/current.json.sig"), "utf8"),
      "sig\n",
    );
    assert.match(
      result.log,
      new RegExp(
        `https://${accountId}\\.r2\\.cloudflarestorage\\.com/delino-releases/ownsand-agent/manifest\\.json`,
      ),
    );
  },
);

test(
  "fetch-manifests rejects a half pair, an HTTP error and bad settings",
  { skip },
  async (t) => {
    await t.test("half pair", (t) => {
      const f = fixture(t);
      write(objectPath(f, "ownsand-agent/manifest.json"), "{}\n");
      const result = f.run(["fetch-manifests", join(f.dir, "m")], r2Env);
      assert.notEqual(result.status, 0);
      assert.match(
        result.stderr,
        /has only one of ownsand-agent\/manifest\.json and ownsand-agent\/manifest\.json\.sig \(HTTP 200 and 404\)/,
      );
    });
    await t.test("HTTP error", (t) => {
      const f = fixture(t);
      writeFileSync(join(f.dir, "r2-status"), "403");
      const result = f.run(["fetch-manifests", join(f.dir, "m")], r2Env);
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, /returned HTTP 403/);
    });
    await t.test("settings", (t) => {
      const f = fixture(t);
      let result = f.run(["fetch-manifests", join(f.dir, "m")], {
        ...r2Env,
        RELEASES_R2_BUCKET: "",
      });
      assert.match(result.stderr, /RELEASES_R2_BUCKET is not set/);
      result = f.run(["fetch-manifests", join(f.dir, "m")], {
        ...r2Env,
        RELEASES_R2_ACCOUNT_ID: "x/y",
      });
      assert.match(
        result.stderr,
        /is not a Cloudflare account ID or R2 bucket name/,
      );
      assert.doesNotMatch(result.log, /curl/);
    });
  },
);

test(
  "prepare-manifests adds each release with its download URL",
  { skip },
  (t) => {
    const f = fixture(t);
    const dir = join(f.dir, "manifests");
    const assets = join(f.dir, "assets");
    const expected = [
      "add-release",
      "--version",
      "0.1.0",
      "--binary",
      "ownsand-agent",
      "--platforms",
      "linux-amd64,darwin-arm64,windows-arm64",
      "--artifacts",
      join(assets, "ownsand-agent"),
      "--url-prefix",
      "https://github.com/owner/repo/releases/download/ownsand-agent%400.1.0",
      "--out",
      join(dir, "ownsand-agent/manifest.json"),
    ];
    let result = f.run(["prepare-manifests", dir, assets]);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(loggedArgs(result, "release-manifest", "add-release"), [
      expected,
    ]);
    write(join(dir, "ownsand-agent/current.json"), "{}\n");
    result = f.run(["prepare-manifests", dir, assets]);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(loggedArgs(result, "release-manifest", "add-release"), [
      expected,
      [
        ...expected,
        "--current",
        join(dir, "ownsand-agent/current.json"),
        "--current-signature",
        join(dir, "ownsand-agent/current.json.sig"),
      ],
    ]);
  },
);

test(
  "the manifest steps use only the built tool and never compile",
  { skip },
  async (t) => {
    const steps = (dir) => [
      [["prepare-manifests", dir, join(dir, "assets")], {}],
      [["sign-manifests", dir], { OWNSAND_AGENT_RELEASE_SIGNING_KEY: "key" }],
    ];
    for (const tool of ["", "missing", "directory", "symlink"]) {
      await t.test(tool || "unset", (t) => {
        const f = fixture(t);
        const dir = join(f.dir, "manifests");
        write(join(dir, "ownsand-agent/manifest.json"), "{}\n");
        let path = tool === "" ? "" : join(f.dir, `tool-${tool}`);
        if (tool === "directory") mkdirSync(path);
        if (tool === "symlink") {
          symlinkSync(join(f.dir, "bin/release-manifest"), path);
        }
        for (const [args, env] of steps(dir)) {
          const result = f.run(args, { ...env, RELEASE_MANIFEST_TOOL: path });
          assert.notEqual(result.status, 0, args[0]);
          assert.match(
            result.stderr,
            /RELEASE_MANIFEST_TOOL is not the release manifest tool that build-manifest-tool built/,
          );
          assert.doesNotMatch(result.log, /^go /m);
        }
      });
    }
  },
);

test(
  "sign-manifests signs and verifies with the key of its step only",
  { skip },
  (t) => {
    const f = fixture(t);
    const dir = join(f.dir, "manifests");
    write(join(dir, "ownsand-agent/manifest.json"), "{}\n");
    let result = f.run(["sign-manifests", dir]);
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /OWNSAND_AGENT_RELEASE_SIGNING_KEY is not set/);
    result = f.run(["sign-manifests", dir], {
      OWNSAND_AGENT_RELEASE_SIGNING_KEY: "pem",
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      readFileSync(join(dir, "ownsand-agent/manifest.json.sig"), "utf8"),
      "signature\n",
    );
    assert.deepEqual(loggedArgs(result, "release-manifest", "verify"), [
      [
        "verify",
        "--manifest",
        join(dir, "ownsand-agent/manifest.json"),
        "--signature",
        join(dir, "ownsand-agent/manifest.json.sig"),
      ],
    ]);
  },
);

test(
  "upload-manifests uploads the pair and checks both public URLs",
  { skip },
  async (t) => {
    const key = agent.manifestObjectKey;
    const url = agent.manifestPublicUrl;
    const files = [
      { key, url, body: '{"new":true}\n', type: "application/json" },
      {
        key: `${key}.sig`,
        url: `${url}.sig`,
        body: "sig\n",
        type: "text/plain",
      },
    ];
    const unavailable = (status) =>
      `Public response unavailable (HTTP ${status}).`;
    const mismatch = "Public response bytes do not match the uploaded file.";
    const available = `\`${url}\` and \`${url}.sig\` serve the new manifest and signature`;

    for (const [label, responses] of [
      ["matching pair", [{}, {}]],
      ["missing signature", [{}, { status: 404, reason: unavailable(404) }]],
      ["stale signature", [{}, { body: "old sig\n", reason: mismatch }]],
      ["stale manifest", [{ body: '{"new":false}\n', reason: mismatch }, {}]],
      [
        "redirect with matching signature bytes",
        [{}, { status: 302, reason: unavailable(302) }],
      ],
      [
        "both checks fail",
        [
          { status: 404, reason: unavailable(404) },
          { body: "old sig\n", reason: mismatch },
        ],
      ],
    ]) {
      await t.test(label, (t) => {
        const f = fixture(t);
        const dir = join(f.dir, "manifests");
        writeFileSync(join(f.dir, "public-stale"), "");
        for (const [index, file] of files.entries()) {
          const { body = file.body, status = 200 } = responses[index];
          write(join(dir, file.key), file.body);
          const publicPath = join(f.dir, "public", file.key);
          if (status !== 404) write(publicPath, body);
          if (status !== 200) write(`${publicPath}.status`, String(status));
        }

        const result = f.run(["upload-manifests", dir], r2Env);
        assert.equal(result.status, 0, result.stderr);
        const requests = loggedArgs(result, "curl");
        assert.deepEqual(
          requests.map((args) => args.at(-1)),
          [
            ...files.map(
              ({ key }) =>
                `https://${accountId}.r2.cloudflarestorage.com/delino-releases/${key}`,
            ),
            ...files.map(({ url }) => url),
          ],
        );
        for (const [index, file] of files.entries()) {
          assert.equal(
            readFileSync(objectPath(f, file.key), "utf8"),
            file.body,
          );
          assert.ok(requests[index].includes("PUT"));
          assert.ok(requests[index].includes(`Content-Type: ${file.type}`));
          assert.ok(requests[index].includes("Cache-Control: no-cache"));
          const get = requests[index + files.length];
          assert.ok(get.includes("Cache-Control: no-cache"));
          assert.ok(!get.includes("--config"));
        }

        const failures = files.flatMap(({ url }, index) => {
          const { reason } = responses[index];
          return reason ? [{ url, reason }] : [];
        });
        const warnings = result.stdout
          .split("\n")
          .filter((line) => line.startsWith("::warning::"));
        assert.equal(warnings.length, failures.length, result.stdout);
        for (const { url, reason } of failures) {
          assert.ok(
            warnings.some((line) =>
              line.startsWith(`::warning::${url}: ${reason}`),
            ),
            result.stdout,
          );
          assert.ok(
            result.summary.includes(`\`${url}\` ${reason}`),
            result.summary,
          );
        }
        assert.equal(
          result.summary.includes(available),
          failures.length === 0,
          result.summary,
        );
      });
    }
    for (const file of ["manifest.json", "manifest.json.sig"]) {
      await t.test(`redirected ${file} PUT`, (t) => {
        const f = fixture(t);
        const dir = join(f.dir, "manifests");
        const key = `ownsand-agent/${file}`;
        const manifest = '{"new":true}\n';
        write(join(dir, "ownsand-agent/manifest.json"), manifest);
        write(join(dir, "ownsand-agent/manifest.json.sig"), "sig\n");

        const result = f.run(["upload-manifests", dir], {
          ...r2Env,
          STUB_R2_REDIRECT_KEY: key,
        });
        assert.equal(result.status, 1, result.stderr);
        assert.ok(
          result.stderr.includes(
            `Uploading ${key} to the releases bucket returned HTTP 307`,
          ),
        );
        const requests = result.log.trim().split("\n");
        assert.equal(requests.length, file === "manifest.json" ? 1 : 2);
        assert.ok(requests.every((request) => request.includes("-X PUT")));
        assert.ok(requests.at(-1).endsWith(`/${key}`));
        if (file === "manifest.json.sig") {
          assert.equal(
            readFileSync(
              join(f.dir, "public/ownsand-agent/manifest.json"),
              "utf8",
            ),
            manifest,
          );
        }
        assert.doesNotMatch(result.stdout, /::warning::/);
        assert.doesNotMatch(
          result.summary,
          /serve the new manifest and signature/,
        );
      });
    }
    await t.test("unsigned", (t) => {
      const f = fixture(t);
      const dir = join(f.dir, "manifests");
      write(join(dir, "ownsand-agent/manifest.json"), "{}\n");
      const result = f.run(["upload-manifests", dir], r2Env);
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, /manifest\.json\.sig is missing/);
      assert.doesNotMatch(result.log, /-X PUT/);
    });
  },
);

test(
  "the manifest steps need no secret without an update manifest",
  { skip },
  (t) => {
    const f = fixture(t);
    const dir = join(f.dir, "manifests");
    for (const step of [
      ["fetch-manifests", dir],
      ["prepare-manifests", dir, join(f.dir, "assets")],
      ["sign-manifests", dir],
      ["upload-manifests", dir],
    ]) {
      const result = f.run(step, {}, [cli]);
      assert.equal(result.status, 0, `${step[0]}: ${result.stderr}`);
      assert.match(
        result.stdout,
        /No planned binary release has an update manifest/,
      );
    }
    assert.doesNotMatch(readFileSync(f.log, "utf8"), /curl|release-manifest/);
  },
);

// Runs the steps of `publish-binaries` in their order until one fails. The
// last one is the `publish` step: each release, then its manifest.
function publish(f, artifactsDir, { binaries, env = {} } = {}) {
  const assets = join(f.dir, "assets");
  const manifests = join(f.dir, "manifests");
  const key = { OWNSAND_AGENT_RELEASE_SIGNING_KEY: "pem" };
  let result;
  for (const [args, stepEnv] of [
    [["assemble", artifactsDir, assets], {}],
    [["fetch-manifests", manifests], r2Env],
    [["prepare-manifests", manifests, assets], {}],
    [["sign-manifests", manifests], key],
    [["publish", assets, manifests], r2Env],
  ]) {
    result = f.run(args, { ...stepEnv, ...env }, binaries);
    result.step = args[0];
    if (result.status !== 0) break;
  }
  return { ...result, manifests };
}

// The tags of a mixed release and a signed manifest that already lists a newer
// agent version, so `add-release` of the agent reports it as superseded.
function supersededFixture(t) {
  const f = fixture(t);
  tagApi(f, "ownsand-agent@0.1.0");
  tagApi(f, "ownsand-cli@0.0.1");
  const newer = JSON.stringify({
    schema: 1,
    releases: [{ version: "0.2.0", default: true, artifacts: [] }],
  });
  write(objectPath(f, "ownsand-agent/manifest.json"), newer);
  write(objectPath(f, "ownsand-agent/manifest.json.sig"), "newer sig\n");
  return { f, newer, env: { STUB_ADD_RELEASE_STATUS: "3" } };
}

const createdReleases = (result) =>
  loggedArgs(result, "gh", "release", "create").map((args) => args[2]);

const manifestWrites = (result) =>
  loggedArgs(result, "curl").filter((args) => args.includes("PUT"));

test(
  "a superseded agent manifest leaves the CLI release publishable",
  { skip },
  (t) => {
    const { f, newer, env } = supersededFixture(t);
    const result = publish(f, artifacts(f), { env });
    assert.equal(result.status, 0, `${result.step}: ${result.stderr}`);
    assert.equal(result.step, "publish");
    assert.deepEqual(createdReleases(result), ["ownsand-cli@0.0.1"]);
    assert.doesNotMatch(result.log, /gh release \S+ ownsand-agent@/);
    // The newer signed manifest and its default stay as they are.
    assert.deepEqual(manifestWrites(result), []);
    assert.equal(
      readFileSync(objectPath(f, "ownsand-agent/manifest.json"), "utf8"),
      newer,
    );
    assert.equal(
      readFileSync(objectPath(f, "ownsand-agent/manifest.json.sig"), "utf8"),
      "newer sig\n",
    );
    assert.doesNotMatch(result.log, /^release-manifest (sign|verify) /m);
    assert.equal(
      existsSync(join(result.manifests, "ownsand-agent/manifest.json")),
      false,
    );
    assert.match(result.summary, /`ownsand-agent@0\.1\.0`: not published/);
    assert.match(result.summary, /ownsand-agent@0\.1\.0: not uploaded/);
  },
);

test(
  "a superseded agent manifest does not relax the CLI checks",
  { skip },
  async (t) => {
    await t.test("missing artifact", (t) => {
      const { f, env } = supersededFixture(t);
      const dir = artifacts(f);
      rmSync(join(dir, "release/ownsand-cli/ownsand-linux-arm64"));
      const result = publish(f, dir, { env });
      assert.notEqual(result.status, 0);
      assert.equal(result.step, "assemble");
      assert.doesNotMatch(result.log, releaseWrites);
    });
    await t.test("linked artifact", (t) => {
      const { f, env } = supersededFixture(t);
      const dir = artifacts(f);
      const asset = join(dir, "release/ownsand-cli/ownsand-linux-arm64");
      rmSync(asset);
      symlinkSync(join(dir, "release/ownsand-cli/GO-LICENSE"), asset);
      const result = publish(f, dir, { env });
      assert.notEqual(result.status, 0);
      assert.equal(result.step, "assemble");
      assert.doesNotMatch(result.log, releaseWrites);
    });
    await t.test("foreign tag", (t) => {
      const { f, env } = supersededFixture(t);
      tagApi(f, "ownsand-cli@0.0.1", { parent: "d".repeat(40) });
      const result = publish(f, artifacts(f), { env });
      assert.notEqual(result.status, 0);
      assert.equal(result.step, "publish");
      assert.match(result.stderr, /Tag ownsand-cli@0\.0\.1 is not on/);
      assert.doesNotMatch(result.log, releaseWrites);
    });
  },
);

test(
  "a mixed release without a newer manifest signs and uploads the agent",
  { skip },
  (t) => {
    const f = fixture(t);
    tagApi(f, "ownsand-agent@0.1.0");
    tagApi(f, "ownsand-cli@0.0.1");
    const result = publish(f, artifacts(f));
    assert.equal(result.status, 0, `${result.step}: ${result.stderr}`);
    assert.deepEqual(createdReleases(result), [
      "ownsand-agent@0.1.0",
      "ownsand-cli@0.0.1",
    ]);
    assert.match(result.log, /^release-manifest sign /m);
    assert.match(result.log, /^release-manifest verify /m);
    assert.equal(manifestWrites(result).length, 2);
  },
);

test(
  "a CLI-only release publishes without a manifest or its secrets",
  { skip },
  (t) => {
    const f = fixture(t);
    tagApi(f, "ownsand-cli@0.0.1");
    const result = publish(f, artifacts(f), { binaries: [cli] });
    assert.equal(result.status, 0, `${result.step}: ${result.stderr}`);
    assert.deepEqual(createdReleases(result), ["ownsand-cli@0.0.1"]);
    assert.doesNotMatch(result.log, /^(curl|release-manifest) /m);
  },
);

// The writes of a `publish` run in log order: a GitHub Release (`release:<tag>`)
// and the manifest PUTs (`manifest:<object key>`, the signature as
// `<key>.sig`). Failed PUTs are logged too.
function publicationOrder(result) {
  return result.invocations.flatMap(({ command, args }) => {
    if (command === "gh" && args[0] === "release" && args[1] === "create") {
      return [`release:${args[2]}`];
    }
    if (command === "curl" && args.includes("PUT")) {
      return [`manifest:${args.at(-1).split("/delino-releases/")[1]}`];
    }
    return [];
  });
}

test(
  "publish releases each binary and its manifest before the next binary",
  { skip },
  async (t) => {
    const key = agent.manifestObjectKey;
    const cases = [
      // A prerequisite with a manifest, then a dependent without one.
      [
        "manifest prerequisite",
        [agent, cli],
        [
          "release:ownsand-agent@0.1.0",
          `manifest:${key}`,
          `manifest:${key}.sig`,
          "release:ownsand-cli@0.0.1",
        ],
      ],
      // A prerequisite without a manifest, then a dependent with one.
      [
        "manifest dependent",
        [cli, agent],
        [
          "release:ownsand-cli@0.0.1",
          "release:ownsand-agent@0.1.0",
          `manifest:${key}`,
          `manifest:${key}.sig`,
        ],
      ],
    ];
    for (const [name, binaries, expected] of cases) {
      await t.test(name, (t) => {
        const f = fixture(t);
        tagApi(f, "ownsand-agent@0.1.0");
        tagApi(f, "ownsand-cli@0.0.1");
        const result = publish(f, artifacts(f), { binaries });
        assert.equal(result.status, 0, `${result.step}: ${result.stderr}`);
        assert.equal(result.step, "publish");
        assert.deepEqual(publicationOrder(result), expected);
        assert.match(result.summary, /## Binary releases/);
        assert.equal(readFileSync(objectPath(f, key), "utf8").length > 0, true);
      });
    }
  },
);

test(
  "publish leaves a dependent without a release when the prerequisite manifest upload fails",
  { skip },
  async (t) => {
    const key = agent.manifestObjectKey;
    for (const [name, redirected] of [
      ["manifest", key],
      ["signature", `${key}.sig`],
    ]) {
      await t.test(name, (t) => {
        const f = fixture(t);
        tagApi(f, "ownsand-agent@0.1.0");
        tagApi(f, "ownsand-cli@0.0.1");
        const result = publish(f, artifacts(f), {
          env: { STUB_R2_REDIRECT_KEY: redirected },
        });
        assert.notEqual(result.status, 0);
        assert.equal(result.step, "publish");
        assert.match(
          result.stderr,
          new RegExp(
            `Uploading ${escapeRegExp(redirected)} to the releases bucket returned HTTP 307`,
          ),
        );
        // The prerequisite is public, its dependent is not.
        assert.deepEqual(createdReleases(result), ["ownsand-agent@0.1.0"]);
        assert.doesNotMatch(
          result.log,
          /^gh release (create|upload|edit|delete) ownsand-cli@/m,
        );
        assert.equal(
          existsSync(join(f.dir, "release-assets/ownsand-cli@0.0.1")),
          false,
        );
      });
    }
  },
);

test(
  "publish checks every release before its first write and needs the R2 secrets up front",
  { skip },
  async (t) => {
    await t.test("foreign tag of the last binary", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1", { parent: "d".repeat(40) });
      const result = publish(f, artifacts(f));
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, /Tag ownsand-cli@0\.0\.1 is not on/);
      assert.doesNotMatch(result.log, releaseWrites);
      assert.deepEqual(manifestWrites(result), []);
    });
    await t.test("missing R2 secret", (t) => {
      const f = fixture(t);
      tagApi(f, "ownsand-agent@0.1.0");
      tagApi(f, "ownsand-cli@0.0.1");
      const result = f.run(
        ["publish", assembled(f), prepared(f)],
        { RELEASES_R2_BUCKET: "" },
        [cli, agent],
      );
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, /RELEASES_R2_ACCOUNT_ID is not set/);
      assert.doesNotMatch(result.log, releaseWrites);
    });
  },
);

test(
  "publish needs no R2 secret and uploads nothing for a CLI-only release",
  { skip },
  (t) => {
    const f = fixture(t);
    tagApi(f, "ownsand-cli@0.0.1");
    const result = f.run(
      ["publish", assembled(f), join(f.dir, "manifests")],
      {},
      [cli],
    );
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(createdReleases(result), ["ownsand-cli@0.0.1"]);
    assert.doesNotMatch(result.log, /^(curl|release-manifest) /m);
  },
);

test(
  "prepare-manifests fails when a superseded release leaves nothing to publish or the tool fails",
  { skip },
  async (t) => {
    for (const [name, status, binaries] of [
      ["superseded agent alone", 3, [agent]],
      ["other tool failure", 1, [agent, cli]],
      ["usage error", 2, [agent, cli]],
    ]) {
      await t.test(name, (t) => {
        const f = fixture(t);
        const dir = join(f.dir, "manifests");
        const result = f.run(
          ["prepare-manifests", dir, join(f.dir, "assets")],
          { STUB_ADD_RELEASE_STATUS: String(status) },
          binaries,
        );
        assert.equal(result.status, status, result.stderr);
        assert.equal(existsSync(join(dir, "ownsand-agent/superseded")), false);
      });
    }
  },
);

// A job in `deploy.yml`, as text.
function deployJob(name) {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  const job = workflowJob(workflow, name);
  assert.ok(job, `expected workflow job ${name}`);
  return job;
}

function deploySteps(name) {
  return deployJob(name)
    .split(/^ {6}- /m)
    .slice(1);
}

function publishSteps() {
  return deploySteps("publish-binaries");
}

function artifactStore() {
  const artifacts = new Map();
  const names = new Set();
  const revision = "${{ needs.plan.outputs.sha }}";
  const attempt = "${{ github.run_attempt }}";

  return {
    upload(job, output, expectedName, runAttempt, files) {
      const steps = deploySteps(job);
      const match = deployJob(job).match(
        new RegExp(
          `^ {6}${output}: \\$.+ steps\\.([\\w-]+)\\.outputs\\.artifact-id `,
          "m",
        ),
      );
      assert.ok(match, `${job} must expose ${output} from an upload step`);
      const step = steps.find((value) => value.startsWith(`id: ${match[1]}\n`));
      assert.match(step ?? "", /uses: actions\/upload-artifact@/);
      const name = step.match(/^ {10}name: (.+)$/m)?.[1];
      assert.equal(name, expectedName);
      // Each producer must upload the directory that its build step fills.
      const expectedPaths = {
        release_artifact_id: "binaries/release",
        unsigned_darwin_artifact_id: "binaries/darwin",
        signed_darwin_artifact_id: "signed",
      };
      assert.equal(
        step.match(/^ {10}path: (.+)$/m)?.[1],
        `\${{ runner.temp }}/${expectedPaths[output]}`,
        `${expectedName} upload path`,
      );
      const isUnsigned = output === "unsigned_darwin_artifact_id";
      const retentionDays = Number(
        step.match(/^ {10}retention-days: (\d+)$/m)?.[1],
      );
      assert.equal(retentionDays, 30, `${expectedName} retention days`);
      assert.equal(
        step.match(/^ {10}if-no-files-found: (.+)$/m)?.[1],
        isUnsigned && job === "build-binaries" ? "ignore" : "error",
      );
      if (files === null) {
        assert.ok(isUnsigned && job === "build-binaries");
        return "";
      }
      const fullName = name
        .replace(revision, sha)
        .replace(attempt, String(runAttempt));
      assert.ok(!names.has(fullName), `duplicate artifact name ${fullName}`);
      if (files instanceof Error) throw files;
      names.add(fullName);
      const id = String(artifacts.size + 1);
      artifacts.set(id, { files, retentionDays });
      return id;
    },
    download(step, needs, path, ageInDays = 0) {
      assert.match(step, /^uses: actions\/download-artifact@/);
      assert.ok(!/^ {10}(?:name|pattern):/m.test(step));
      assert.ok(step.includes(`\n          path: ${path}\n`));
      const field = step.match(
        /^ {10}artifact-ids: \$\{\{ (needs\.([\w-]+)\.outputs\.(\w+)) \}\}$/m,
      );
      assert.ok(field, "the download must use a producer output");
      const [, expression, job, output] = field;
      const id = needs[job]?.[output] ?? "";
      if (path.endsWith("/unsigned")) {
        assert.ok(step.includes(`\n        if: ${expression} != ''\n`));
        if (!id) return {};
      } else if (path.endsWith("/signed")) {
        assert.ok(
          step.includes(
            "\n        if: needs.plan.outputs.has_darwin_binaries == 'true'\n",
          ),
        );
        if (!needs.plan.outputs.has_darwin_binaries) return {};
      }
      assert.ok(id, "an empty artifact ID would download all artifacts");
      const artifact = artifacts.get(id);
      assert.ok(
        artifact && ageInDays < artifact.retentionDays,
        `artifact ${id} is unavailable`,
      );
      return artifact.files;
    },
  };
}

test("binary artifact retries select only successful producer outputs", async (t) => {
  const store = artifactStore();
  const crossJob = "build-binaries";
  const cgoJob = "build-macos-binaries";
  const signJob = "sign-macos-binaries";
  const unsigned = "unsigned_darwin_artifact_id";
  const release = "release_artifact_id";
  const signed = "signed_darwin_artifact_id";
  const attempt = "${{ github.run_attempt }}";
  const prefix = "binaries-unsigned-darwin-${{ needs.plan.outputs.sha }}";
  const macArm = "ownsand-agent/ownsand-agent-darwin-arm64";
  const macAmd = "ownsand-cli/ownsand-darwin-amd64";
  assert.throws(
    () =>
      store.upload(
        crossJob,
        release,
        `binaries-release-${attempt}`,
        1,
        new Error("upload interrupted"),
      ),
    /upload interrupted/,
  );
  // The cgo build succeeded in the same attempt and does not rerun.
  const cgoId = store.upload(cgoJob, unsigned, `${prefix}-cgo-${attempt}`, 1, {
    [macArm]: "cgo",
  });
  const releaseFiles = { "sandrun-cli/sandrun-linux-amd64": "retry archive" };
  const crossFiles = { [macAmd]: "retry cross" };
  const cross = {
    [release]: store.upload(
      crossJob,
      release,
      `binaries-release-${attempt}`,
      2,
      releaseFiles,
    ),
    [unsigned]: store.upload(
      crossJob,
      unsigned,
      `${prefix}-cross-${attempt}`,
      2,
      crossFiles,
    ),
  };
  assert.equal(
    store.upload(crossJob, unsigned, `${prefix}-cross-${attempt}`, 3, null),
    "",
  );
  // A later upload with the same SHA and variant is also outside the selected
  // cross build's outputs.
  store.upload(crossJob, unsigned, `${prefix}-cross-${attempt}`, 4, {
    [macAmd]: "unselected cross",
  });

  const signSteps = deploySteps(signJob).filter((step) =>
    step.startsWith("uses: actions/download-artifact@"),
  );
  assert.equal(signSteps.length, 2);
  const signInputs = (needs, ageInDays) =>
    Object.assign(
      {},
      ...signSteps.map((step) =>
        store.download(step, needs, "${{ runner.temp }}/unsigned", ageInDays),
      ),
    );
  assert.deepEqual(signInputs({ [crossJob]: cross }), crossFiles);
  assert.deepEqual(signInputs({ [cgoJob]: { [unsigned]: cgoId } }), {
    [macArm]: "cgo",
  });
  const signNeeds = { [crossJob]: cross, [cgoJob]: { [unsigned]: cgoId } };
  const unsignedFiles = { ...crossFiles, [macArm]: "cgo" };
  assert.deepEqual(signInputs(signNeeds), unsignedFiles);
  // A signing-only retry can use both unsigned artifacts on day 29.
  assert.deepEqual(signInputs(signNeeds, 29), unsignedFiles);

  const signedArtifacts = [2, 3].map((runAttempt) => {
    const files = {
      [macArm]: `signed cgo ${runAttempt}`,
      [macAmd]: `signed cross ${runAttempt}`,
    };
    // A signing retry can upload its own artifact while the earlier one exists.
    const id = store.upload(
      signJob,
      signed,
      `binaries-signed-darwin-${attempt}`,
      runAttempt,
      files,
    );
    return { id, files };
  });
  const publishDownloads = publishSteps().filter(
    (step) =>
      step.startsWith("uses: actions/download-artifact@") &&
      !step.includes("if: needs.plan.outputs.ownsand_installers == 'true'"),
  );
  const artifactDir = "${{ runner.temp }}/artifacts";
  const destinations = ["release", "signed"];
  // The publish job downloads each artifact in an independent step, so pair
  // every step with its destination directory and never with its position.
  const downloadsByDestination = (steps) => {
    assert.equal(steps.length, destinations.length);
    return Object.fromEntries(
      destinations.map((destination) => {
        const matches = steps.filter((step) =>
          step.includes(`\n          path: ${artifactDir}/${destination}\n`),
        );
        assert.equal(
          matches.length,
          1,
          `exactly one download step must write ${destination}`,
        );
        return [destination, matches[0]];
      }),
    );
  };
  const byDestination = downloadsByDestination(publishDownloads);

  // Controls: the pairing follows destinations, not step order or the number of
  // steps, and it fails when a step is missing, repeated or fed by the wrong
  // producer output.
  const [releaseStep, signedStep] = destinations.map(
    (destination) => byDestination[destination],
  );
  assert.deepEqual(
    downloadsByDestination([signedStep, releaseStep]),
    byDestination,
  );
  assert.throws(() => downloadsByDestination([releaseStep]), /1 !== 2/);
  assert.throws(
    () => downloadsByDestination([releaseStep, releaseStep]),
    /exactly one download step must write release/,
  );
  assert.throws(
    () => downloadsByDestination([signedStep, signedStep]),
    /exactly one download step must write release/,
  );
  assert.throws(
    () => downloadsByDestination([releaseStep, signedStep, signedStep]),
    /3 !== 2/,
  );

  for (const { id, files } of signedArtifacts) {
    const publishNeeds = {
      plan: { outputs: { has_darwin_binaries: true } },
      [crossJob]: cross,
      [signJob]: { [signed]: id },
    };
    const download = (steps, destination, ageInDays) =>
      store.download(
        steps[destination],
        publishNeeds,
        `${artifactDir}/${destination}`,
        ageInDays,
      );
    const publishInputs = (steps, ageInDays) =>
      destinations.map((destination) =>
        download(steps, destination, ageInDays),
      );
    // Publication-only retries reuse the IDs from the successful producers.
    for (const ageInDays of [0, 8, 29]) {
      assert.deepEqual(publishInputs(byDestination, ageInDays), [
        releaseFiles,
        files,
      ]);
      // Reordered descriptors select the same producer for each destination.
      const swapped = downloadsByDestination([signedStep, releaseStep]);
      assert.deepEqual(publishInputs(swapped, ageInDays), [
        releaseFiles,
        files,
      ]);
      // A destination fed by another destination's producer output fails.
      const crossed = {
        ...byDestination,
        release: releaseStep.replace(release, unsigned),
      };
      assert.notDeepEqual(publishInputs(crossed, ageInDays), [
        releaseFiles,
        files,
      ]);
    }
    for (const [destination, expiredId] of [
      ["release", cross[release]],
      ["signed", id],
    ]) {
      assert.throws(() => download(byDestination, destination, 30), {
        message: `artifact ${expiredId} is unavailable`,
      });
    }

    publishNeeds.plan.outputs.has_darwin_binaries = false;
    delete publishNeeds[signJob];
    for (const ageInDays of [8, 29]) {
      assert.deepEqual(publishInputs(byDestination, ageInDays), [
        releaseFiles,
        {},
      ]);
    }
  }

  await t.test(
    "signing uses both selected producer files",
    { skip: macSkip },
    (t) => {
      const f = fixture(t, { bash: macBash });
      const input = join(f.dir, "unsigned");
      const out = join(f.dir, "signed");
      for (const [path, bytes] of Object.entries(signInputs(signNeeds, 29))) {
        write(join(input, path), bytes);
      }
      const result = f.run(["sign-macos", input, out], appleEnv, [agent, cli]);
      assert.equal(result.status, 0, result.stderr);
      for (const [path, bytes] of Object.entries(unsignedFiles)) {
        assert.equal(readFileSync(join(out, path), "utf8"), bytes);
      }
    },
  );

  await t.test(
    "signing fails when a planned executable is missing",
    { skip: macSkip },
    (t) => {
      const f = fixture(t, { bash: macBash });
      const input = join(f.dir, "unsigned");
      const out = join(f.dir, "signed");
      const native = { ...agent, platforms: ["darwin-arm64"] };
      for (const [path, bytes] of Object.entries(
        signInputs({ [crossJob]: cross }),
      )) {
        write(join(input, path), bytes);
      }
      const result = f.run(["sign-macos", input, out], appleEnv, [native]);
      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /The build artifact has no regular file ownsand-agent\/ownsand-agent-darwin-arm64\./,
      );
      assert.equal(
        existsSync(join(out, "ownsand-agent/ownsand-agent-darwin-arm64")),
        false,
      );
    },
  );
});

test("publish-binaries checks the signed manifest before it changes a release", () => {
  const steps = publishSteps();
  const index = (needle) => steps.findIndex((step) => step.includes(needle));
  const order = [
    "release-binaries.sh assemble",
    "release-binaries.sh fetch-manifests",
    "release-binaries.sh prepare-manifests",
    "release-binaries.sh sign-manifests",
    "actions/upload-artifact@",
    "release-binaries.sh publish ",
  ].map(index);
  assert.ok(
    order.every((position) => position >= 0),
    order.join(),
  );
  assert.deepEqual(
    order,
    [...order].sort((a, b) => a - b),
  );
  // The publication step reads the prepared manifest directory.
  assert.match(
    steps[order[5]],
    /publish "\$RUNNER_TEMP\/assets" "\$RUNNER_TEMP\/manifests"/,
  );
  // One step publishes each release and then its manifest, binary by binary:
  // separate steps would publish every release before the first upload.
  const joined = steps.join("\n");
  assert.doesNotMatch(joined, /release-binaries\.sh github-releases/);
  assert.doesNotMatch(joined, /release-binaries\.sh upload-manifests/);
  assert.equal(
    steps.filter((step) => step.includes("release-binaries.sh publish "))
      .length,
    1,
  );
});

test("publish-binaries runs no file that another job built", () => {
  const steps = publishSteps();
  const index = (needle) => steps.findIndex((step) => step.includes(needle));
  const tool = "$RUNNER_TEMP/manifest-tool/release-manifest";
  const build = index(`release-binaries.sh build-manifest-tool "${tool}"`);
  const firstDownload = index("actions/download-artifact@");
  assert.ok(build >= 0 && build < firstDownload, "build before any download");
  // The build step has no secret.
  assert.doesNotMatch(steps[build], /secrets\./);
  assert.match(deployJob("publish-binaries"), /uses: actions\/setup-go@/);
  // Both manifest steps run that build, not a downloaded file.
  const paths = steps.flatMap((step) =>
    Array.from(
      step.matchAll(/^ {10}RELEASE_MANIFEST_TOOL: (.+)$/gm),
      ([, path]) => path,
    ),
  );
  assert.deepEqual(
    paths,
    Array(2).fill("${{ runner.temp }}/manifest-tool/release-manifest"),
  );
  // Downloads stay in the artifact directory, apart from the built tool, and
  // the build job uploads no program for this job.
  for (const step of steps) {
    if (step.startsWith("uses: actions/download-artifact@")) {
      assert.match(
        step,
        /^ {10}path: \$\{\{ runner\.temp \}\}\/artifacts\/(release|signed|macos-installers|windows-installers)$/m,
      );
    }
  }
  assert.doesNotMatch(
    deployJob("build-binaries"),
    /manifest.tool|binaries\/tools/,
  );
});

test(
  "build-manifest-tool compiles the checkout without a module download",
  { skip },
  (t) => {
    const f = fixture(t);
    const tool = join(f.dir, "manifest-tool/release-manifest");
    const result = f.run(["build-manifest-tool", tool], {
      BINARIES: undefined,
      RELEASE_MANIFEST_TOOL: "",
    });
    assert.equal(result.status, 0, result.stderr);
    assertManifestToolBuild(result, tool);
    assert.equal(existsSync(tool), true);
    assert.equal(result.log.match(/^go /gm).length, 1);
  },
);

test("publish-binaries hydrates Git LFS license files in its checkout", () => {
  const [checkout] = publishSteps();
  assert.match(checkout, /^uses: actions\/checkout@/);
  // `assemble` copies the declared license files from this checkout, as the
  // build jobs do from theirs: a pointer file must not ship as a license.
  assert.match(checkout, /^ {10}lfs: true$/m);
  assert.match(checkout, /^ {10}persist-credentials: false$/m);
  // The same option as in the jobs that read license files.
  for (const job of ["build-binaries", "build-macos-binaries"]) {
    assert.match(deployJob(job), /^ {10}lfs: true$/m, job);
  }
});

// The value of a step's `if:` key, or undefined when the step has none. Block
// scalars and continuation lines are joined, so no part of it can hide.
function stepCondition(step) {
  const match = step.match(
    /(?:^|\n {8})(?:if|"if"|'if'):(.*(?:\n(?: {10}.*| *$))*)/,
  );
  if (!match) return undefined;
  const lines = match[1].split("\n").map((line) => line.trim());
  if (/^[>|][-+]?\d*(?: +#.*)?$/.test(lines[0])) lines.shift();
  else lines[0] = lines[0].replace(/(?:^| )#.*$/, "");
  const value = lines.join(" ").trim();
  return value.match(/^(["'])(.*)\1$/)?.[2].replaceAll("''", "'") ?? value;
}

// Whether a step with this condition is skipped after an earlier step failed.
// GitHub adds `success() &&` to a condition that calls no status check
// function. With such a call, only a conjunction that requires success (or
// both `!failure()` and `!cancelled()`) keeps that prerequisite.
function requiresSuccess(condition) {
  if (condition === undefined) return true;
  let expression = condition.match(/^\$\{\{((?:(?!\}\}).)*)\}\}$/)?.[1];
  // Text around `${{ }}` makes the condition a non-empty, truthy string.
  if (expression === undefined && condition.includes("${{")) return false;
  expression = (expression ?? condition).trim();
  if (!/\b(success|failure|always|cancelled)\s*\(/i.test(expression))
    return true;

  // Split at the top-level `&&` operators, outside strings and parentheses.
  const terms = [];
  let depth = 0;
  let quoted = false;
  let start = 0;
  for (let i = 0; i < expression.length; i += 1) {
    const char = expression[i];
    if (char === "'") quoted = !quoted;
    if (quoted) continue;
    if (char === "(") depth += 1;
    if (char === ")") depth -= 1;
    if (depth !== 0) continue;
    if (expression.startsWith("||", i)) return false;
    if (expression.startsWith("&&", i)) {
      terms.push(expression.slice(start, i));
      start = i + 2;
      i += 1;
    }
  }
  terms.push(expression.slice(start));
  const required = new Set(
    terms.map((term) => term.replace(/\s/g, "").toLowerCase()),
  );
  return (
    required.has("success()") ||
    (required.has("!failure()") && required.has("!cancelled()"))
  );
}

// Whether a step keeps the job going after its own failure: any
// `continue-on-error` other than a literal `false`.
function continuesOnError(step) {
  const match = step.match(
    /(?:^|\n {8})(?:continue-on-error|"continue-on-error"|'continue-on-error'):(.*)/,
  );
  if (!match) return false;
  const value = match[1]
    .replace(/(?:^| )#.*$/, "")
    .trim()
    .replace(/^(["'])(.*)\1$/, "$2");
  return value !== "false";
}

// Whether a step only runs after every earlier step of the job succeeded, and
// no failure of its own is ignored.
function requiresEarlierSuccess(step) {
  return requiresSuccess(stepCondition(step)) && !continuesOnError(step);
}

test("publish-binaries stores the signed manifests before the first R2 upload", () => {
  const steps = publishSteps();
  const index = (needle) => steps.findIndex((step) => step.includes(needle));
  const saveAt = index("actions/upload-artifact@");
  const save = steps[saveAt];
  const sign = index("release-binaries.sh sign-manifests");
  // The `publish` step makes the first GitHub Release and the first R2
  // upload.
  const upload = index("release-binaries.sh publish ");
  assert.ok(sign >= 0 && sign < saveAt);
  assert.ok(saveAt < upload);
  // A failed save must also keep the upload itself from running: it has the
  // default success condition and ignores no failure, and no step between
  // the save and the upload ignores one either.
  assert.ok(requiresEarlierSuccess(steps[upload]));
  assert.doesNotMatch(steps[upload], /always\(\)|continue-on-error/);
  for (const between of steps.slice(saveAt + 1, upload)) {
    assert.ok(!continuesOnError(between), between);
  }
  assert.match(save, /^ {10}path: \$\{\{ runner\.temp \}\}\/manifests$/m);
  // Only `publish` writes to the bucket.
  assert.equal(
    steps.filter((step) =>
      /upload-manifests|release-binaries\.sh publish /.test(step),
    ).length,
    1,
  );
  // A failed save stops the job: no `always()`, no ignored missing files.
  assert.doesNotMatch(save, /always\(\)|continue-on-error/);
  assert.match(save, /^ {10}if-no-files-found: error$/m);
  assert.doesNotMatch(save, /if-no-files-found: (ignore|warn)/);
  // Only a release with an update manifest requires the artifact: a CLI-only
  // release has no manifests and skips the step.
  assert.match(
    save,
    /^ {8}if: steps\.manifests\.outputs\.has_manifests == 'true'$/m,
  );
  const checkAt = index("release-binaries.sh has-manifests");
  assert.ok(checkAt >= 0 && checkAt < sign);
  assert.match(steps[checkAt], /^ {8}id: manifests$/m);
});

test(
  "has-manifests reports whether a release has an update manifest",
  { skip },
  (t) => {
    const f = fixture(t);
    const output = join(f.dir, "github-output");
    for (const [binaries, expected] of [
      [` \t\n${JSON.stringify([agent, cli])}\n\t `, "has_manifests=true\n"],
      [JSON.stringify([cli]), "has_manifests=false\n"],
    ]) {
      writeFileSync(output, "");
      const result = f.run(["has-manifests"], {
        GITHUB_OUTPUT: output,
        BINARIES: binaries,
      });
      assert.equal(result.status, 0, result.stderr);
      assert.equal(readFileSync(output, "utf8"), expected);
    }
  },
);

test(
  "has-manifests rejects invalid plans before writing step output",
  { skip },
  (t) => {
    const f = fixture(t);
    const output = join(f.dir, "github-output");
    const cliPlan = JSON.stringify([cli]);
    for (const [scenario, binaries] of [
      ["missing input", undefined],
      ["invalid JSON", "["],
      ["empty array", "[]"],
      ["invalid release fields", JSON.stringify([{ ...cli, platforms: [] }])],
      ["empty array followed by a valid plan", `[]\n${cliPlan}`],
      [
        "manifest plan followed by a CLI-only plan",
        `${JSON.stringify([agent])}\n${cliPlan}`,
      ],
    ]) {
      writeFileSync(output, "");
      const result = f.run(["has-manifests"], {
        GITHUB_OUTPUT: output,
        BINARIES: binaries,
      });
      assert.equal(result.status, 1, scenario);
      assert.match(
        result.stderr,
        /BINARIES is not a nonempty list of binary releases/,
        scenario,
      );
      assert.equal(readFileSync(output, "utf8"), "", scenario);
    }
  },
);

test("publish-binaries saves the manifests under an attempt-specific name", () => {
  const steps = publishSteps();
  const saves = steps.filter((step) =>
    step.includes("actions/upload-artifact@"),
  );
  assert.equal(saves.length, 1);
  // A rerun keeps the run ID, so a fixed name would collide with the artifact
  // of the earlier attempt.
  assert.match(
    saves[0],
    /^ {10}name: release-manifests-\$\{\{ github\.run_attempt \}\}$/m,
  );
  assert.match(saves[0], /^ {10}retention-days: 30$/m);
  assert.doesNotMatch(saves[0], /^ {10}name: release-manifests$/m);
});

test("malformed plans and arguments fail", { skip }, async (t) => {
  for (const binaries of [
    [],
    [{ ...agent, version: "1.0.0-rc.1" }],
    [{ ...agent, cgoPlatforms: ["linux-amd64"] }],
    [{ ...agent, dir: "../x" }],
  ]) {
    await t.test(JSON.stringify(binaries).slice(0, 60), (t) => {
      const f = fixture(t);
      const result = f.run(
        ["assemble", join(f.dir, "a"), join(f.dir, "b")],
        {},
        binaries,
      );
      assert.notEqual(result.status, 0);
      assert.match(
        result.stderr,
        /BINARIES is not a nonempty list of binary releases/,
      );
    });
  }
  await t.test("usage", (t) => {
    const f = fixture(t);
    for (const args of [
      [],
      ["build", "cross"],
      ["build", "other", "out"],
      // `github-releases` needs the manifest directory as well.
      ["github-releases", "assets"],
      ["publish", "assets"],
      ["publish", "assets", "manifests", "extra"],
      ["other", "assets", "manifests"],
    ]) {
      const result = f.run(args);
      assert.equal(result.status, 2, `${args}: ${result.stderr}`);
      assert.match(result.stderr, /^usage: /);
    }
  });
});

test("build rejects a command outside cmds/", { skip }, (t) => {
  const f = fixture(t);
  const result = f.run(["build", "cross", join(f.dir, "out")], {}, [
    { ...cli, dir: "oss-servers/tool/cmd/tool" },
  ]);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /BINARIES is not a nonempty list/);
});

const gateway = {
  ...cli,
  name: "delino-gateway",
  dir: "cmds/delino-gateway",
  binary: "delino-gateway",
  version: "1.2.3",
  platforms: ["linux-amd64", "linux-arm64"],
  licenseFiles: ["oss-servers/gateway/LICENSE", "oss-servers/gateway/NOTICE"],
};

test(
  "Gateway archives and the tested images stay separate in a mixed release",
  { skip },
  (t) => {
    const f = fixture(t);
    const out = join(f.dir, "build");
    const assets = join(f.dir, "assets");
    const plan = [gateway, { ...cli, platforms: ["linux-arm64"] }];
    write(
      join(f.dir, "bin/go"),
      stubs.go.replace(
        "  list)",
        `  run)
    [[ "$2" == ./oss-servers/gateway/packaging ]]
    if [[ "$3" == build ]]; then
      mkdir "$5"
      for arch in amd64 arm64; do
        echo "$arch" > "$5/delino-gateway-$4-linux-$arch.tar.gz"
      done
      touch "$5/SHA256SUMS"
    else
      [[ "$3" == images && -d "$4" ]]
      touch "$STUB_DIR/tested"
    fi ;;
  list)`,
      ),
      0o755,
    );
    write(
      join(f.dir, "bin/docker"),
      `#!/usr/bin/env bash
set -eu
[[ -f "$STUB_DIR/tested" && "$*" == "save delino-gateway:v1.2.3-amd64 delino-gateway:v1.2.3-arm64" ]]
echo images
`,
      0o755,
    );
    const build = f.run(["build", "cross", out], {}, plan);
    assert.equal(build.status, 0, build.stderr);
    assert.ok(statSync(join(out, "gateway-images.tar.gz")).size > 0);
    const result = f.run(["assemble", out, assets], {}, plan);
    assert.equal(result.status, 0, result.stderr);
    const files = join(assets, gateway.name);
    const archives = ["amd64", "arm64"].map(
      (arch) => `delino-gateway-v1.2.3-linux-${arch}.tar.gz`,
    );
    assert.deepEqual(readdirSync(files).sort(), [
      "LICENSE",
      "NOTICE",
      "SHA256SUMS",
      ...archives,
    ]);
    const sums = readFileSync(join(files, "SHA256SUMS"), "utf8");
    for (const file of ["LICENSE", "NOTICE", ...archives]) {
      assert.ok(
        sums.includes(
          `${sha256Of(readFileSync(join(files, file)))}  ${file}\n`,
        ),
      );
    }
    assert.ok(existsSync(join(assets, cli.name, "THIRD-PARTY-LICENSES.txt")));
    write(join(out, "release", gateway.name, "candidate.json"), "{}");
    assert.notEqual(f.run(["assemble", out, assets], {}, plan).status, 0);
  },
);

test(
  "Gateway publishes the version index only after checking and pushing both images",
  { skip },
  (t) => {
    const publisher = join(root, "scripts/ci/publish-gateway-image.sh");
    const f = fixture(t);
    const archive = join(f.dir, "gateway-images.tar.gz");
    write(archive, "images");
    write(
      join(f.dir, "bin/docker"),
      `#!/usr/bin/env bash
set -eu
echo "$*" >> "$STUB_LOG"
if [[ "$1" == image ]]; then
  arch="\${3##*-}"
  revision="$SHA"
  if [[ "$arch" == arm64 && -n "\${STALE:-}" ]]; then revision=old; fi
  echo '[{"Os":"linux","Architecture":"'"$arch"'","Config":{"Labels":{"org.opencontainers.image.version":"v1.2.3","org.opencontainers.image.revision":"'"$revision"'"}}}]'
elif [[ "$1" == login ]]; then
  read -r token
  [[ "$token" == test-token ]]
elif [[ "$1" == push && "$2" == *arm64 && -n "\${FAIL_PUSH:-}" ]]; then
  exit 1
fi
`,
      0o755,
    );
    const publish = (env = {}) => {
      writeFileSync(f.log, "");
      return f.run(
        [archive],
        {
          GITHUB_ACTOR: "runner",
          GITHUB_REPOSITORY: "Owner/Repo",
          REGISTRY_TOKEN: "test-token",
          VERSION: gateway.version,
          ...env,
        },
        [gateway],
        publisher,
      );
    };
    const stale = publish({ STALE: "1" });
    assert.notEqual(stale.status, 0);
    assert.doesNotMatch(stale.log, /login|push|imagetools/);
    const interrupted = publish({ FAIL_PUSH: "1" });
    assert.notEqual(interrupted.status, 0);
    assert.doesNotMatch(interrupted.log, /imagetools/);
    const result = publish();
    assert.equal(result.status, 0, result.stderr);
    const image = "ghcr.io/owner/repo/delino-gateway:v1.2.3";
    assert.deepEqual(
      result.log
        .trim()
        .split("\n")
        .filter((line) => /^(push|buildx)/.test(line)),
      [
        `push ${image}-amd64`,
        `push ${image}-arm64`,
        `buildx imagetools create --tag ${image} ${image}-amd64 ${image}-arm64`,
      ],
    );
    assert.doesNotMatch(result.log, /test-token|latest/);
  },
);

test("Gateway image publication follows the release and uses the producing attempt's artifact", () => {
  const job = deployJob("publish-gateway-image");
  assert.match(
    job,
    /needs\.publish-binaries\.result == 'success' && needs\.plan\.outputs\.gateway_version != ''/,
  );
  assert.match(
    job,
    /artifact-ids: \$\{\{ needs\.build-binaries\.outputs\.gateway_images_id \}\}/,
  );
  assert.match(job, /environment: releases/);
  assert.match(job, /packages: write/);
  assert.doesNotMatch(job, /contents: write|secrets\./);
});
