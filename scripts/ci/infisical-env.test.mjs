// SPDX-License-Identifier: Apache-2.0
//
// The curl stub records arguments, configuration and scratch permissions,
// then returns a fixture response. It reads the configuration with the quote
// and backslash rules of curl, so a scratch path with such characters reaches
// it the way it reaches curl. The jq wrapper records arguments before
// forwarding the call to the real JSON encoder. A separate fixture runs the
// real curl against a local HTTPS server.
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { infisicalHostPrerequisites } from "./fixture-infisical-host.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const helper = join(root, "scripts/ci/infisical-env.sh");
const configParser = join(root, "scripts/ci/fixture-curl-config.mjs");
const loopbackServer = join(root, "scripts/ci/fixture-infisical-loopback.mjs");
const { jq: realJq, skip } = infisicalHostPrerequisites();

const requestToken = "request-token-marker";
const jwt = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJyZXBvIn0.signature-marker";
const accessToken = "access-token-marker";
const tokenMarkers = [requestToken, jwt, accessToken];

const secret = (secretKey, secretValue, extra = {}) => ({
  secretKey,
  secretValue,
  ...extra,
});

function run(
  t,
  {
    secrets = [
      secret("LOG_LEVEL", "info"),
      secret(
        "DATABASE_URL",
        "postgres://u:value-marker@db/app?sslmode=require",
      ),
    ],
    secretsBody,
    oidcStatus = 200,
    oidcBody = { value: jwt },
    loginStatus = 200,
    loginBody,
    secretsStatus = 200,
    incompleteTransfer,
    runnerTempName = "runner-temp",
    dir = mkdtempSync(join(tmpdir(), "infisical-env-")),
    realCurl,
    curlConfigs = {},
    env = {},
    args = ["/servers/accounts-api"],
    trace = false,
  } = {},
) {
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const bin = join(dir, "bin");
  const responses = join(dir, "responses");
  const runnerTemp = join(dir, runnerTempName);
  mkdirSync(bin);
  mkdirSync(responses);
  mkdirSync(runnerTemp);
  const respond = (name, status, body) => {
    writeFileSync(join(responses, `${name}.status`), String(status));
    writeFileSync(
      join(responses, `${name}.body`),
      typeof body === "string" ? body : JSON.stringify(body),
    );
  };
  respond("oidc", oidcStatus, oidcBody);
  respond(
    "login",
    loginStatus,
    loginBody ??
      (loginStatus === 200
        ? { accessToken, expiresIn: 7200, tokenType: "Bearer" }
        : { statusCode: loginStatus, message: "No matching subject" }),
  );
  respond(
    "secrets",
    secretsStatus,
    secretsBody ??
      (secretsStatus === 200
        ? { secrets }
        : { statusCode: secretsStatus, message: "Folder not found" }),
  );
  const curl = join(bin, "curl");
  const jq = join(bin, "jq");
  writeFileSync(join(dir, "jq.args"), "");
  writeFileSync(
    jq,
    `#!/usr/bin/env bash
set -euo pipefail
printf '%s\\n' "$@" >> "$STUB_DIR/jq.args"
exec "$REAL_JQ" "$@"
`,
  );
  chmodSync(jq, 0o755);
  writeFileSync(
    curl,
    `#!/usr/bin/env bash
set -euo pipefail
n=$(ls "$STUB_DIR" | grep -c '^request-.*\\.args$' || true)
printf '%s\\n' "$*" > "$STUB_DIR/request-$n.args"
config="" output=""
while (( $# > 0 )); do
  case "$1" in
    --config) config="$2"; shift ;;
    --output) output="$2"; shift ;;
  esac
  shift
done
cp "$config" "$STUB_DIR/request-$n.conf"
file_mode() {
  stat -c '%a' "$@" 2>/dev/null || stat -f '%Lp' "$@"
}
file_mode "\${config%/*}" "$config" > "$STUB_DIR/request-$n.modes"
parse_config() {
  "$NODE_BIN" "$CONFIG_PARSER" "$config" "$1"
}
url="$(parse_config url)"
case "$url" in
  https://token.actions.example/*) name=oidc ;;
  */api/v1/auth/oidc-auth/login) name=login
    body="$(parse_config data-binary)"
    body="\${body#@}"
    file_mode "$body" >> "$STUB_DIR/request-$n.modes"
    cp "$body" "$STUB_DIR/login-request.json" ;;
  */api/v4/secrets\\?*) name=secrets ;;
  *) echo "unexpected URL $url" >&2; exit 2 ;;
esac
cp "$STUB_DIR/responses/$name.body" "$output"
file_mode "$output" >> "$STUB_DIR/request-$n.modes"
printf '%s' "$(cat "$STUB_DIR/responses/$name.status")"
if [[ "$name" == "$INCOMPLETE_TRANSFER" ]]; then
  cat "$STUB_DIR/responses/$name.body" >&2
  exit 18
fi
`,
  );
  if (realCurl) {
    // Records the request like the stub, then runs the real curl against the
    // loopback server. Only the transport is redirected: curl still reads the
    // configuration file the helper wrote, with the same arguments. The
    // original first argument (`--disable` from the helper) stays first,
    // because curl skips its default configuration files only when `-q` or
    // `--disable` is the first argument. The added options follow it.
    writeFileSync(
      curl,
      `#!/usr/bin/env bash
set -euo pipefail
n=$(ls "$STUB_DIR" | grep -c '^request-.*\\.args$' || true)
printf '%s\\n' "$*" > "$STUB_DIR/request-$n.args"
original=("$@")
config=""
while (( $# > 0 )); do
  case "$1" in
    --config) config="$2"; shift ;;
  esac
  shift
done
cp "$config" "$STUB_DIR/request-$n.conf"
printf '600\\n' > "$STUB_DIR/request-$n.modes"
exec "$REAL_CURL" "\${original[0]}" --cacert "$LOOPBACK_CA" \\
  --connect-to "infisical.example:443:127.0.0.1:$LOOPBACK_PORT" \\
  --connect-to "token.actions.example:443:127.0.0.1:$LOOPBACK_PORT" \\
  "\${original[@]:1}"
`,
    );
  }
  chmodSync(curl, 0o755);
  // The fixture never reads the default curl configuration of the account:
  // every place where curl looks for it is a private directory, which holds
  // only the files that a test plants.
  const curlHome = join(dir, "curl-home");
  mkdirSync(curlHome);
  for (const [name, content] of Object.entries(curlConfigs)) {
    writeFileSync(join(curlHome, name), content);
  }
  const result = spawnSync(
    "bash",
    [...(trace ? ["-x"] : []), helper, ...args],
    {
      encoding: "utf8",
      env: {
        PATH: `${bin}${delimiter}${process.env.PATH}`,
        HOME: curlHome,
        CURL_HOME: curlHome,
        XDG_CONFIG_HOME: curlHome,
        STUB_DIR: dir,
        REAL_JQ: realJq,
        NODE_BIN: process.execPath,
        CONFIG_PARSER: configParser,
        ...(realCurl && {
          REAL_CURL: realCurl.curl,
          LOOPBACK_CA: realCurl.ca,
          LOOPBACK_PORT: String(realCurl.port),
        }),
        RUNNER_TEMP: runnerTemp,
        INCOMPLETE_TRANSFER: incompleteTransfer ?? "",
        INFISICAL_API_URL: "https://infisical.example/",
        INFISICAL_IDENTITY_ID: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
        INFISICAL_PROJECT_ID: "0190a1b2-c3d4-7e5f-8a9b-000000000001",
        ACTIONS_ID_TOKEN_REQUEST_URL:
          "https://token.actions.example/token?api-version=2.0",
        ACTIONS_ID_TOKEN_REQUEST_TOKEN: requestToken,
        ...env,
      },
    },
  );
  const requests = readdirSync(dir)
    .filter((file) => /^request-\d+\.args$/.test(file))
    .sort()
    .map((file) => ({
      args: readFileSync(join(dir, file), "utf8"),
      config: readFileSync(join(dir, file.replace(".args", ".conf")), "utf8"),
      modes: readFileSync(join(dir, file.replace(".args", ".modes")), "utf8")
        .trim()
        .split("\n"),
    }));
  const jqArgs = readFileSync(join(dir, "jq.args"), "utf8");
  let loginRequest;
  try {
    loginRequest = JSON.parse(
      readFileSync(join(dir, "login-request.json"), "utf8"),
    );
  } catch {
    loginRequest = undefined;
  }
  return {
    ...result,
    requests,
    jqArgs,
    loginRequest,
    runnerTempEntries: readdirSync(runnerTemp),
  };
}

function assertTokensPrivate(result) {
  for (const marker of tokenMarkers) {
    assert.ok(!result.jqArgs.includes(marker), "token in jq arguments");
    for (const request of result.requests) {
      assert.ok(!request.args.includes(marker), "token in curl arguments");
    }
    assert.ok(!result.stderr.includes(marker), "token in diagnostics");
    assert.ok(!result.stdout.includes(marker), "token in output");
  }
}

test(
  "prints the secrets of the folder as a sorted Docker env file",
  { skip },
  (t) => {
    const result = run(t, { trace: true });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      result.stdout,
      "DATABASE_URL=postgres://u:value-marker@db/app?sslmode=require\nLOG_LEVEL=info\n",
    );
    assert.match(
      result.stderr,
      /Read 2 variables from Infisical prod:\/servers\/accounts-api/,
    );
    assert.deepEqual(result.loginRequest, {
      identityId: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
      jwt,
    });
    assert.equal(result.requests.length, 3);
    const [oidc, login, secrets] = result.requests;
    assert.match(
      oidc.config,
      /^url = "https:\/\/token\.actions\.example\/token\?api-version=2\.0"$/m,
    );
    assert.match(
      oidc.config,
      /^header = "Authorization: bearer request-token-marker"$/m,
    );
    assert.match(
      login.config,
      /^url = "https:\/\/infisical\.example\/api\/v1\/auth\/oidc-auth\/login"$/m,
    );
    assert.match(
      secrets.config,
      /^header = "Authorization: Bearer access-token-marker"$/m,
    );
    const url = new URL(secrets.config.match(/^url = "(.*)"$/m)[1]);
    assert.equal(
      url.origin + url.pathname,
      "https://infisical.example/api/v4/secrets",
    );
    assert.deepEqual(Object.fromEntries(url.searchParams), {
      projectId: "0190a1b2-c3d4-7e5f-8a9b-000000000001",
      environment: "prod",
      secretPath: "/servers/accounts-api",
      recursive: "false",
      includeImports: "false",
      expandSecretReferences: "true",
      viewSecretValue: "true",
    });
    assert.match(url.search, /secretPath=%2Fservers%2Faccounts-api/);
    assert.ok(result.jqArgs.length > 0);
    assertTokensPrivate(result);
    for (const request of result.requests) {
      assert.match(request.args, /^--disable /);
      assert.match(request.args, /--proto =https/);
    }
    assert.deepEqual(oidc.modes, ["700", "600", "600"]);
    assert.deepEqual(login.modes, ["700", "600", "600", "600"]);
    assert.deepEqual(secrets.modes, ["700", "600", "600"]);
    // The private scratch directory is removed.
    assert.deepEqual(result.runnerTempEntries, []);
  },
);

test(
  "sends requests to the root paths with and without a final slash",
  { skip },
  (t) => {
    for (const origin of [
      "https://infisical.example",
      "https://infisical.example:8443",
    ]) {
      for (const apiUrl of [origin, `${origin}/`]) {
        const result = run(t, { env: { INFISICAL_API_URL: apiUrl } });
        assert.equal(result.status, 0, `${apiUrl}: ${result.stderr}`);
        const [, login, secrets] = result.requests.map(
          (request) => request.config.match(/^url = "(.*)"$/m)[1],
        );
        assert.equal(login, `${origin}/api/v1/auth/oidc-auth/login`, apiUrl);
        assert.ok(secrets.startsWith(`${origin}/api/v4/secrets?`), apiUrl);
      }
    }
  },
);

test(
  "reads another environment when INFISICAL_ENVIRONMENT is set",
  { skip },
  (t) => {
    const result = run(t, { env: { INFISICAL_ENVIRONMENT: "staging" } });
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.requests[2].config, /environment=staging/);
  },
);

// A scratch directory path comes from RUNNER_TEMP or TMPDIR. These names hold
// the characters that a double-quoted value of a curl configuration file
// treats specially. Windows cannot name a directory with a double quote.
const scratchNames = [
  "ordinary",
  "with space",
  'with"quote',
  "with\\backslash",
  "ends-with-backslash\\",
  'quote-and-backslash\\"',
  "literal\\n-and\\t-text",
  ' "mixed" \\ ',
].filter((name) => process.platform !== "win32" || !/["\\]/.test(name));

test(
  "sends the same login body for every scratch directory path",
  { skip },
  (t) => {
    for (const name of scratchNames) {
      const result = run(t, { runnerTempName: name });
      assert.equal(result.status, 0, `${name}: ${result.stderr}`);
      assert.deepEqual(
        result.loginRequest,
        { identityId: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", jwt },
        name,
      );
      assert.equal(result.requests.length, 3, name);
      // The body path stays in the configuration file and out of the
      // process arguments and the diagnostics.
      for (const request of result.requests) {
        assert.ok(!request.args.includes("login-body"), name);
      }
      assert.ok(!result.stderr.includes("login-body"), name);
      assertTokensPrivate(result);
      assert.deepEqual(result.runnerTempEntries, [], name);
    }
  },
);

// Prepares the real curl and a self-signed certificate for the loopback
// server, or returns undefined when the host has no curl or openssl.
function loopbackPrerequisites(t) {
  const lookup = spawnSync("sh", ["-c", "command -v curl"], {
    encoding: "utf8",
  });
  const curl = lookup.status === 0 ? lookup.stdout.trim() : "";
  if (!curl) return undefined;
  const dir = mkdtempSync(join(tmpdir(), "infisical-loopback-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const key = join(dir, "key.pem");
  const cert = join(dir, "cert.pem");
  const names = "DNS:infisical.example,DNS:token.actions.example";
  const openssl = spawnSync(
    "openssl",
    [
      ...["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1"],
      ...["-keyout", key, "-out", cert, "-subj", "/CN=infisical.example"],
      ...["-addext", `subjectAltName=${names}`],
    ],
    { encoding: "utf8" },
  );
  return openssl.status === 0 ? { curl, key, cert } : undefined;
}

// Starts the loopback server for the fixture directory `dir`.
async function startLoopback(t, { key, cert }, dir) {
  const server = spawn(process.execPath, [loopbackServer, key, cert, dir], {
    stdio: ["ignore", "pipe", "inherit"],
  });
  t.after(() => server.kill());
  const lines = createInterface({ input: server.stdout });
  for await (const line of lines) {
    const match = /^listening (\d+)$/.exec(line);
    if (match) {
      lines.close();
      return Number(match[1]);
    }
  }
  throw new Error("the loopback server did not start");
}

test(
  "reads the login body with the real curl for every scratch directory path",
  { skip },
  async (t) => {
    const prerequisites = loopbackPrerequisites(t);
    if (!prerequisites) {
      t.skip("curl or openssl is not available");
      return;
    }
    for (const name of scratchNames) {
      const dir = mkdtempSync(join(tmpdir(), "infisical-env-"));
      t.after(() => rmSync(dir, { recursive: true, force: true }));
      const port = await startLoopback(t, prerequisites, dir);
      const result = run(t, {
        dir,
        runnerTempName: name,
        realCurl: { curl: prerequisites.curl, ca: prerequisites.cert, port },
      });
      assert.equal(result.status, 0, `${name}: ${result.stderr}`);
      assert.equal(
        result.stdout,
        "DATABASE_URL=postgres://u:value-marker@db/app?sslmode=require\nLOG_LEVEL=info\n",
        name,
      );
      assert.deepEqual(
        result.loginRequest,
        { identityId: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", jwt },
        name,
      );
      assert.deepEqual(result.runnerTempEntries, [], name);
    }
  },
);

test(
  "ignores the default curl configuration with the real curl",
  { skip },
  async (t) => {
    const prerequisites = loopbackPrerequisites(t);
    if (!prerequisites) {
      t.skip("curl or openssl is not available");
      return;
    }
    // A default configuration that breaks every request when curl reads it:
    // the proxy does not exist. `.curlrc` is the file of `CURL_HOME` and
    // `HOME`, and `curlrc` is the file of `XDG_CONFIG_HOME`.
    const defaultConfig = 'proxy = "http://127.0.0.1:1"\n';
    const dir = mkdtempSync(join(tmpdir(), "infisical-env-"));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const port = await startLoopback(t, prerequisites, dir);
    const result = run(t, {
      dir,
      curlConfigs: { ".curlrc": defaultConfig, curlrc: defaultConfig },
      realCurl: { curl: prerequisites.curl, ca: prerequisites.cert, port },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      result.stdout,
      "DATABASE_URL=postgres://u:value-marker@db/app?sslmode=require\nLOG_LEVEL=info\n",
    );
    assert.equal(result.requests.length, 3);
    for (const request of result.requests) {
      // The helper arguments reach the real curl with `--disable` first, and
      // the request still uses the configuration file of the helper.
      assert.match(request.args, /^--disable /);
      assert.match(request.args, /--config \S+\.conf /);
      assert.match(request.config, /^url = "https:\/\//m);
    }
    assertTokensPrivate(result);
  },
);

test(
  "fails without printing a value when a secret cannot be an env file line",
  { skip },
  (t) => {
    for (const [name, secrets, message] of [
      [
        "no secrets",
        [],
        /prod:\/servers\/accounts-api: the folder has no secrets\./,
      ],
      [
        "invalid name",
        [secret("LOG-LEVEL", "value-marker")],
        /"LOG-LEVEL" is not a valid variable name/,
      ],
      [
        "trailing line feed in name",
        [secret("LOG_LEVEL\n", "value-marker")],
        /"LOG_LEVEL\\n" is not a valid variable name/,
      ],
      [
        "embedded line feed in repeated name",
        [
          secret("LOG_LEVEL\nTOKEN", "value-marker"),
          secret("LOG_LEVEL\nTOKEN", "value-marker"),
        ],
        /"LOG_LEVEL\\nTOKEN" is not a valid variable name/,
      ],
      [
        "ADDR",
        [secret("ADDR", ":9000")],
        /ADDR is set by the deployment and must not be a secret/,
      ],
      [
        "line feed",
        [secret("PRIVATE_KEY", "value-marker\nsecond line")],
        /the value of PRIVATE_KEY contains a line break or NUL/,
      ],
      [
        "carriage return",
        [secret("TOKEN", "value-marker\r")],
        /the value of TOKEN contains a line break or NUL/,
      ],
      [
        "NUL",
        [secret("TOKEN", "value\u0000marker")],
        /the value of TOKEN contains a line break or NUL/,
      ],
      [
        "hidden value",
        [secret("TOKEN", "<hidden-by-infisical>", { secretValueHidden: true })],
        /the value of TOKEN is hidden from the identity/,
      ],
      [
        "duplicate",
        [secret("TOKEN", "value-marker"), secret("TOKEN", "value-marker")],
        /TOKEN is listed more than once/,
      ],
      ["missing value", [{ secretKey: "TOKEN" }], /TOKEN has no value/],
    ]) {
      const result = run(t, { secrets });
      assert.equal(result.status, 1, name);
      assert.equal(result.stdout, "", name);
      assert.match(result.stderr, message, name);
      assert.ok(!result.stderr.includes("value-marker"), name);
      assert.doesNotMatch(result.stderr, /: LOG_LEVEL\.$/m, name);
      assert.deepEqual(result.runnerTempEntries, [], name);
    }
  },
);

test(
  "fails on an error or a malformed response of a service",
  { skip },
  (t) => {
    for (const [name, options, message] of [
      [
        "no OIDC token",
        { oidcStatus: 403 },
        /GitHub did not issue an OIDC token \(HTTP status 403\)/,
      ],
      [
        "login rejected",
        { loginStatus: 401, loginBody: { message: tokenMarkers.join(" ") } },
        /rejected the OIDC login .* \(HTTP status 401\)/,
      ],
      [
        "no access token",
        { loginBody: { expiresIn: 1 } },
        /returned no access token/,
      ],
      ...[
        ["a trailing line break", `${accessToken}\n`],
        ["a trailing carriage return", `${accessToken}\r\n`],
        ["a trailing space", `${accessToken} `],
        ["a trailing tab", `${accessToken}\t`],
        ["a trailing NUL", `${accessToken}\u0000`],
        ["an inner line break", `access-token\n-marker`],
        ["a double quote", `access"token-marker`],
        ["a backslash", `access\\token-marker`],
        ["only a line break", "\n"],
        ["an empty value", ""],
      ].map(([detail, value]) => [
        `access token with ${detail}`,
        { loginBody: { accessToken: value } },
        /returned no access token/,
      ]),
      [
        "login truncated after a token",
        { loginBody: `${JSON.stringify({ accessToken })}\n{` },
        /returned no access token/,
      ],
      [
        "two complete login documents",
        {
          loginBody: [accessToken, accessToken]
            .map((value) => JSON.stringify({ accessToken: value }))
            .join("\n"),
        },
        /returned no access token/,
      ],
      [
        "folder missing",
        { secretsStatus: 404, secretsBody: { error: tokenMarkers.join(" ") } },
        /did not list the secrets of prod:\/servers\/accounts-api \(HTTP status 404\)/,
      ],
      ["not JSON", { secretsBody: "<html>" }, /response .* that is not JSON/],
      [
        "empty response",
        { secretsBody: "" },
        /the response must contain exactly one JSON document/,
      ],
      [
        "whitespace-only response",
        { secretsBody: " \t\r\n" },
        /the response must contain exactly one JSON document/,
      ],
      [
        "two complete secrets objects",
        {
          secretsBody: [accessToken, "value-marker"]
            .map((value) =>
              JSON.stringify({ secrets: [secret("TOKEN", value)] }),
            )
            .join("\n"),
        },
        /the response must contain exactly one JSON document/,
      ],
      [
        "no list",
        { secretsBody: { secrets: {} } },
        /the response has no list of secrets/,
      ],
    ]) {
      const result = run(t, options);
      assert.equal(result.status, 1, name);
      assert.equal(result.stdout, "", name);
      assert.match(result.stderr, message, name);
      assert.ok(!result.stderr.includes("value-marker"), name);
      assertTokensPrivate(result);
      assert.deepEqual(result.runnerTempEntries, [], name);
      if (
        name.startsWith("login truncated") ||
        name.startsWith("two complete login") ||
        name.startsWith("access token with")
      ) {
        assert.equal(result.requests.length, 2, name);
      }
      if (name === "login rejected") {
        assert.equal(result.requests.length, 2);
        assert.deepEqual(result.requests[1].modes, [
          "700",
          "600",
          "600",
          "600",
        ]);
      }
    }
  },
);

test("rejects incomplete transfers that report HTTP 200", { skip }, (t) => {
  for (const [incompleteTransfer, requestCount, message] of [
    ["oidc", 1, /GitHub did not issue an OIDC token \(HTTP status none\)/],
    ["login", 2, /rejected the OIDC login .* \(HTTP status none\)/],
    ["secrets", 3, /did not list the secrets .* \(HTTP status none\)/],
  ]) {
    const result = run(t, { incompleteTransfer });
    assert.equal(result.status, 1, incompleteTransfer);
    assert.equal(result.stdout, "", incompleteTransfer);
    assert.match(result.stderr, message, incompleteTransfer);
    assert.equal(result.requests.length, requestCount, incompleteTransfer);
    assert.ok(!result.stderr.includes("value-marker"), incompleteTransfer);
    assertTokensPrivate(result);
    assert.deepEqual(result.runnerTempEntries, [], incompleteTransfer);
  }
});

test("rejects an invalid OIDC response before login", { skip }, (t) => {
  for (const [name, oidcBody] of [
    ["malformed JSON", "<html>"],
    ["missing token", {}],
    ["empty token", { value: "" }],
    ["wrong type", { value: [jwt] }],
    ["trailing line break", { value: `${jwt}\n` }],
    ["NUL", { value: `${jwt}\u0000` }],
    ["multiple JSON values", `${JSON.stringify({ value: jwt })}\n{}`],
  ]) {
    const result = run(t, { oidcBody });
    assert.equal(result.status, 1, name);
    assert.equal(result.stdout, "", name);
    assert.match(result.stderr, /GitHub returned no OIDC token/, name);
    assert.equal(result.requests.length, 1, name);
    assert.equal(result.loginRequest, undefined, name);
    assert.deepEqual(result.runnerTempEntries, [], name);
    assertTokensPrivate(result);
  }
});

test("checks its configuration before the first request", { skip }, (t) => {
  for (const [name, env, args, message] of [
    ["relative path", {}, ["servers/api"], /is not an absolute folder path/],
    [
      "path with a quote",
      {},
      ['/servers/a"b'],
      /is not an absolute folder path/,
    ],
    [
      "HTTP URL",
      { INFISICAL_API_URL: "http://infisical.example" },
      undefined,
      /INFISICAL_API_URL is not an HTTPS URL/,
    ],
    [
      "URL with a path",
      { INFISICAL_API_URL: "https://infisical.example/prefix" },
      undefined,
      /INFISICAL_API_URL is not an HTTPS URL of an origin without a path/,
    ],
    [
      "URL with a port, a path and a final slash",
      { INFISICAL_API_URL: "https://infisical.example:8443/api/" },
      undefined,
      /INFISICAL_API_URL is not an HTTPS URL of an origin without a path/,
    ],
    [
      "URL with two final slashes",
      { INFISICAL_API_URL: "https://infisical.example//" },
      undefined,
      /INFISICAL_API_URL is not an HTTPS URL of an origin without a path/,
    ],
    [
      "no identity",
      { INFISICAL_IDENTITY_ID: "" },
      undefined,
      /INFISICAL_IDENTITY_ID is not set/,
    ],
    [
      "no project",
      { INFISICAL_PROJECT_ID: "" },
      undefined,
      /INFISICAL_PROJECT_ID is not set/,
    ],
    [
      "environment",
      { INFISICAL_ENVIRONMENT: "Prod" },
      undefined,
      /is not an environment slug/,
    ],
    [
      "no id-token permission",
      { ACTIONS_ID_TOKEN_REQUEST_URL: "" },
      undefined,
      /Give the job the id-token: write permission/,
    ],
    [
      "unsafe request token",
      { ACTIONS_ID_TOKEN_REQUEST_TOKEN: 'a"b' },
      undefined,
      /Give the job the id-token: write permission/,
    ],
  ]) {
    const result = run(t, { env, args });
    assert.equal(result.status, 1, name);
    assert.match(result.stderr, message, name);
    assert.deepEqual(result.requests, [], name);
  }
  const usage = run(t, { args: [] });
  assert.equal(usage.status, 2);
  assert.match(usage.stderr, /usage:/);
});

test(
  "hosted deployments require Accounts settings before printing secrets",
  { skip },
  (t) => {
    for (const [server, expected] of Object.entries({
      ownsand: [
        "ACCOUNTS_API_ORIGIN",
        "ACCOUNTS_M2M_CLIENT_ID",
        "ACCOUNTS_M2M_CLIENT_SECRET",
        "SANDRUN_CLIENT_ID",
        "LOGTO_TOKEN_ENDPOINT",
      ],
      sandrun: [
        "ACCOUNTS_API_URL",
        "LOGTO_M2M_CLIENT_ID",
        "LOGTO_M2M_CLIENT_SECRET",
        "SANDCREW_CLIENT_ID",
        "LOGTO_TOKEN_ENDPOINT",
      ],
      sandcrew: [
        "ACCOUNTS_API_URL",
        "SANDRUN_M2M_CLIENT_ID",
        "SANDRUN_M2M_CLIENT_SECRET",
        "LOGTO_TOKEN_ENDPOINT",
      ],
      sandflow: [
        "ACCOUNTS_API_URL",
        "LOGTO_M2M_CLIENT_ID",
        "LOGTO_M2M_CLIENT_SECRET",
        "LOGTO_TOKEN_ENDPOINT",
      ],
      gateway: [
        "ACCOUNTS_API_URL",
        "LOGTO_M2M_CLIENT_ID",
        "LOGTO_M2M_CLIENT_SECRET",
      ],
    })) {
      const args = [`/servers/${server}-api`];
      const invalid = run(t, {
        args,
        secrets: [
          secret("DATABASE_URL", "value-marker"),
          secret(expected[0], "   "),
        ],
      });
      assert.notEqual(invalid.status, 0);
      assert.equal(invalid.stdout, "");
      assert.ok(!invalid.stderr.includes("value-marker"));
      for (const name of expected)
        assert.ok(invalid.stderr.includes(name), invalid.stderr);
      const valid = run(t, {
        args,
        secrets: expected.map((name) => secret(name, "fixture")),
      });
      assert.equal(valid.status, 0, valid.stderr);
    }
  },
);
