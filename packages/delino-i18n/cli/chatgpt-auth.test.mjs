// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import fs, { mkdir, readFile, rm, stat } from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { generateKeyPair, SignJWT, exportJWK, createLocalJWKSet } from "jose";
import {
  authorizationUrl,
  callbackListener,
  ChatGPT,
  validateCallback,
  verifyIdentity,
} from "./chatgpt.mjs";
import { temporary } from "./temporary-directory-test-fixtures.mjs";

test("authorization uses stable host, PKCE and issued registration on return", () => {
  const transaction = {
    state: "random-state",
    nonce: "random-nonce",
    verifier: "random-verifier",
  };
  let url = new URL(
    authorizationUrl(
      {},
      "urn:uuid:host",
      "http://127.0.0.1:1234/auth/callback",
      transaction,
    ),
  );
  assert.equal(url.searchParams.get("client_id"), "dynamic_agent_client");
  assert.equal(url.searchParams.get("ext_agent_host_id"), "urn:uuid:host");
  assert.equal(url.searchParams.get("code_challenge_method"), "S256");
  assert.notEqual(url.searchParams.get("code_challenge"), transaction.verifier);
  assert.equal(url.searchParams.get("nonce"), transaction.nonce);
  url = new URL(
    authorizationUrl(
      { clientId: "issued", idToken: "hint" },
      "urn:uuid:host",
      "http://127.0.0.1:4321/auth/callback",
      transaction,
    ),
  );
  assert.equal(url.searchParams.get("client_id"), "issued");
  assert.equal(url.searchParams.has("agent_name_hint"), false);
  assert.equal(url.searchParams.get("id_token_hint"), "hint");
});

test("callback rejects mismatched state, denial, missing code and changed registration", () => {
  const callback = (query) =>
    new URL(`http://127.0.0.1/auth/callback?${query}`);
  assert.throws(
    () => validateCallback(callback("state=bad&code=c&client_id=issued"), "s"),
    /state/u,
  );
  assert.throws(
    () => validateCallback(callback("state=s&error=access_denied"), "s"),
    /declined/u,
  );
  assert.throws(
    () => validateCallback(callback("state=s&code=c"), "s"),
    /client ID/u,
  );
  assert.throws(
    () => validateCallback(callback("state=s&client_id=issued"), "s"),
    /code/u,
  );
  assert.throws(
    () =>
      validateCallback(
        callback("state=s&code=c&client_id=other"),
        "s",
        "issued",
      ),
    /client ID/u,
  );
  assert.deepEqual(
    validateCallback(callback("state=s&code=c"), "s", "issued"),
    { code: "c", clientId: "issued" },
  );
});

test("loopback callback receives consent once and rejects unrelated paths", async (t) => {
  const listener = await callbackListener("s", undefined, 1000);
  t.after(() => listener.close());
  assert.equal(
    (await fetch(listener.redirectUri.replace("/auth/callback", "/other")))
      .status,
    404,
  );
  assert.equal(
    (await fetch(`${listener.redirectUri}?state=s&code=c&client_id=issued`))
      .status,
    200,
  );
  assert.deepEqual(await listener.result, { code: "c", clientId: "issued" });
});

test("login validates identity before activation and reuses registered host across restarts", async (t) => {
  const directory = await temporary(t);
  let nonce;
  let host;
  const client = new ChatGPT({
    directory,
    fetcher: async () =>
      Response.json({
        access_token: "access",
        refresh_token: "refresh",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: "chatgpt.tokens.use.direct",
      }),
    verify: async (_token, id, actualNonce) => {
      assert.equal(id, "issued");
      assert.equal(actualNonce, nonce);
      return { sub: "subject" };
    },
  });
  await client.run(async (auth) => {
    await auth.login(undefined, {
      browser: async (link) => {
        const url = new URL(link);
        nonce = url.searchParams.get("nonce");
        await fetch(
          `${url.searchParams.get("redirect_uri")}?state=${url.searchParams.get("state")}&code=c&client_id=issued`,
        );
      },
    });
    host = auth.state.hostId;
    assert.equal(await auth.accessToken(), "access");
    if (process.platform !== "win32")
      assert.equal(
        (await stat(join(directory, "auth.json"))).mode & 0o777,
        0o600,
      );
  });
  await new ChatGPT({ directory }).run(async (auth) =>
    assert.equal(auth.state.hostId, host),
  );
});

test(
  "login exchanges the code while the browser opener is still running",
  { timeout: 5000 },
  async (t) => {
    const { promise: browserOpened, resolve: openBrowser } =
      Promise.withResolvers();
    const client = new ChatGPT({
      directory: await temporary(t),
      fetcher: async (_url, { body }) => {
        assert.equal(body.get("code"), "c");
        return Response.json({
          access_token: "access",
          id_token: "signed",
          token_type: "Bearer",
          expires_in: 3600,
          scope: "chatgpt.tokens.use.direct",
        });
      },
      verify: async () => ({ sub: "subject" }),
    });
    const login = client.run((auth) =>
      auth.login(undefined, {
        browser: (link) => {
          openBrowser(new URL(link));
          return new Promise(() => {});
        },
        callbackTimeoutMs: 3000,
      }),
    );
    const url = await browserOpened;
    const callback = new URL(url.searchParams.get("redirect_uri"));
    callback.search = new URLSearchParams({
      state: url.searchParams.get("state"),
      code: "c",
      client_id: "issued",
    });
    assert.equal((await fetch(callback)).status, 200);
    await login;
    await client.run(async (auth) => {
      assert.equal(await auth.accessToken(), "access");
    });
  },
);

test(
  "login timeout releases the lock while the browser opener is still running",
  { timeout: 5000 },
  async (t) => {
    const directory = await temporary(t);
    const client = new ChatGPT({ directory });
    let redirect;
    const { promise: opening, reject: rejectBrowser } = Promise.withResolvers();
    await assert.rejects(
      client.run((auth) =>
        auth.login(undefined, {
          browser: (link) => {
            redirect = new URL(link).searchParams.get("redirect_uri");
            return opening;
          },
          callbackTimeoutMs: 20,
        }),
      ),
      /sign-in timed out/u,
    );
    assert.ok(redirect);
    await assert.rejects(
      fetch(redirect),
      (error) => error.cause?.code === "ECONNREFUSED",
    );
    await new ChatGPT({ directory }).run(() => {});
    rejectBrowser(new Error("Late browser launch failure"));
  },
);

test("login reports a browser launch failure before the callback", async (t) => {
  const directory = await temporary(t);
  const client = new ChatGPT({ directory });
  const launchError = new Error("Browser launch failed");
  await assert.rejects(
    client.run((auth) =>
      auth.login(undefined, {
        browser: () => {
          throw launchError;
        },
        callbackTimeoutMs: 1000,
      }),
    ),
    launchError,
  );
  await new ChatGPT({ directory }).run(() => {});
});

async function sendLoginCallback(link, issuedClientId) {
  const authorization = new URL(link);
  const callback = new URL(authorization.searchParams.get("redirect_uri"));
  callback.searchParams.set("state", authorization.searchParams.get("state"));
  callback.searchParams.set("code", "c");
  if (issuedClientId) callback.searchParams.set("client_id", issuedClientId);
  assert.equal((await fetch(callback)).status, 200);
}

test("login retry reuses the registration saved before a failed exchange", async (t) => {
  const directory = await temporary(t);
  const options = {
    directory,
    verify: async () => ({ sub: "subject" }),
  };
  let host;
  const firstClient = new ChatGPT({
    ...options,
    fetcher: async () => new Response(null, { status: 503 }),
  });
  await assert.rejects(
    firstClient.run((auth) =>
      auth.login(undefined, {
        browser: async (link) => {
          const url = new URL(link);
          assert.equal(
            url.searchParams.get("client_id"),
            "dynamic_agent_client",
          );
          host = url.searchParams.get("ext_agent_host_id");
          await sendLoginCallback(link, "issued");
        },
        callbackTimeoutMs: 1000,
      }),
    ),
    /HTTP 503/u,
  );
  const pending = JSON.parse(
    await readFile(join(directory, "auth.json"), "utf8"),
  );
  assert.equal(pending.active, null);
  const [id] = Object.keys(pending.profiles);
  assert.deepEqual(pending.profiles, { [id]: { clientId: "issued" } });
  const retryClient = new ChatGPT({
    ...options,
    fetcher: async (_url, { body }) => {
      assert.equal(body.get("client_id"), "issued");
      return Response.json({
        access_token: "access",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: "chatgpt.tokens.use.direct",
      });
    },
  });
  await retryClient.run(async (auth) => {
    await auth.login(undefined, {
      browser: async (link) => {
        const url = new URL(link);
        assert.equal(url.searchParams.get("client_id"), "issued");
        assert.equal(url.searchParams.get("ext_agent_host_id"), host);
        await sendLoginCallback(link);
      },
      callbackTimeoutMs: 1000,
    });
    assert.equal(auth.state.active, id);
    assert.deepEqual(Object.keys(auth.state.profiles), [id]);
  });
});

// Loopback fixture for the active-profile rules of login. The fetcher answers
// the token exchange with the scope the test sets in `grant.scope`.
const IDENTITY_ONLY = "openid profile";
const PLAN_USAGE = "chatgpt.tokens.use.direct";

function loginFixture(directory, grant) {
  return new ChatGPT({
    directory,
    fetcher: async () =>
      Response.json({
        access_token: `access-${grant.name}`,
        refresh_token: "refresh",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: grant.scope,
      }),
    verify: async () => ({ sub: `subject-${grant.name}` }),
  });
}

const loginOptions = (issued) => ({
  browser: (link) => sendLoginCallback(link, issued),
  callbackTimeoutMs: 1000,
});

test("identity-only login --new keeps the authorized active profile and a later login activates it", async (t) => {
  const directory = await temporary(t);
  const grant = { name: "old", scope: PLAN_USAGE };
  let oldId;
  await loginFixture(directory, grant).run(async (auth) => {
    await auth.login(undefined, loginOptions("issued-old"));
    oldId = auth.state.active;
  });

  grant.name = "new";
  grant.scope = IDENTITY_ONLY;
  let newId;
  let retryId;
  await loginFixture(directory, grant).run(async (auth) => {
    await assert.rejects(
      auth.login("--new", loginOptions("issued-new")),
      ({ message }) => {
        const printed =
          /^Signed in, but ChatGPT plan usage was not granted for registration (\S+)\. Run pnpm i18n:login (\S+) and enable it\.$/u.exec(
            message,
          );
        assert.ok(printed, message);
        assert.equal(printed[2], printed[1]);
        retryId = printed[2];
        return true;
      },
    );
    newId = Object.keys(auth.state.profiles).find((key) => key !== oldId);
    assert.ok(newId);
    assert.equal(retryId, newId);
    assert.equal(auth.state.active, oldId);
  });

  // A separate instance reloads the persisted state.
  const reloaded = loginFixture(directory, grant);
  await reloaded.run(async (auth) => {
    assert.equal(auth.state.active, oldId);
    assert.deepEqual(auth.state.profiles[newId].scopes, ["openid", "profile"]);
    assert.equal(await auth.accessToken(), "access-old");
  });

  grant.scope = PLAN_USAGE;
  await reloaded.run(async (auth) => {
    await auth.login(retryId, loginOptions("issued-new"));
    assert.equal(auth.state.active, newId);
    assert.equal(await auth.accessToken(), "access-new");
  });
});

test("fully authorized login --new becomes active", async (t) => {
  const directory = await temporary(t);
  const grant = { name: "old", scope: PLAN_USAGE };
  let oldId;
  await loginFixture(directory, grant).run(async (auth) => {
    await auth.login(undefined, loginOptions("issued-old"));
    oldId = auth.state.active;
  });
  grant.name = "new";
  await loginFixture(directory, grant).run(async (auth) => {
    await auth.login("--new", loginOptions("issued-new"));
    assert.notEqual(auth.state.active, oldId);
    assert.equal(await auth.accessToken(), "access-new");
  });
});

test("identity-only login without a usable active profile becomes active", async (t) => {
  const directory = await temporary(t);
  const grant = { name: "first", scope: IDENTITY_ONLY };
  let firstId;
  await loginFixture(directory, grant).run(async (auth) => {
    await assert.rejects(
      auth.login(undefined, loginOptions("issued-first")),
      /plan usage was not granted/u,
    );
    firstId = auth.state.active;
    assert.ok(firstId);
    // The next plain login retries the same identity-only profile.
    await assert.rejects(
      auth.login(undefined, loginOptions("issued-first")),
      /plan usage was not granted/u,
    );
    assert.equal(auth.state.active, firstId);
    // An identity-only login --new does not displace an unusable active profile.
    await assert.rejects(
      auth.login("--new", loginOptions("issued-second")),
      /plan usage was not granted/u,
    );
    assert.notEqual(auth.state.active, firstId);
  });
});

test("login with multiple pending registrations requires a profile choice", async (t) => {
  const client = new ChatGPT({
    directory: await temporary(t),
    fetcher: async () =>
      Response.json({
        access_token: "access",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: "chatgpt.tokens.use.direct",
      }),
    verify: async () => ({ sub: "subject" }),
  });
  await client.run(async (auth) => {
    auth.state.profiles = {
      first: { clientId: "issued-first" },
      second: { clientId: "issued-second" },
    };
    const browser = t.mock.fn();
    await assert.rejects(
      auth.login(undefined, { browser, callbackTimeoutMs: 1000 }),
      /i18n:profiles.*i18n:login <profile-id>/u,
    );
    assert.equal(browser.mock.callCount(), 0);
    const openSecond = async (link) => {
      assert.equal(
        new URL(link).searchParams.get("client_id"),
        "issued-second",
      );
      await sendLoginCallback(link);
    };
    await auth.login("second", {
      browser: openSecond,
      callbackTimeoutMs: 1000,
    });
    assert.equal(auth.state.active, "second");
    await auth.login(undefined, {
      browser: openSecond,
      callbackTimeoutMs: 1000,
    });
    assert.equal(auth.state.active, "second");
    await auth.login("--new", {
      browser: async (link) => {
        assert.equal(
          new URL(link).searchParams.get("client_id"),
          "dynamic_agent_client",
        );
        await sendLoginCallback(link, "issued-new");
      },
      callbackTimeoutMs: 1000,
    });
    assert.deepEqual(Object.keys(auth.state.profiles), [
      "first",
      "second",
      auth.state.active,
    ]);
    assert.equal(auth.state.profiles[auth.state.active].clientId, "issued-new");
  });
});

test("token validation rejects missing identity, wrong account and identity-only permission", async (t) => {
  const client = new ChatGPT({
    directory: await temporary(t),
    verify: async () => ({ sub: "other" }),
  });
  const tokens = {
    access_token: "a",
    token_type: "Bearer",
    expires_in: 3600,
    scope: "openid",
  };
  await assert.rejects(
    client.applyTokens({ clientId: "issued" }, tokens, "nonce"),
    /ID token/u,
  );
  await assert.rejects(
    client.applyTokens(
      { clientId: "issued", subject: "original" },
      { ...tokens, id_token: "signed" },
      "nonce",
    ),
    /account/u,
  );
  await client.run(async (auth) => {
    auth.state.active = "id";
    auth.state.profiles.id = { accessToken: "a", scopes: ["openid"] };
    await assert.rejects(auth.accessToken(), /authorize ChatGPT plan/u);
  });
});

test("ID token signature, issuer, audience, expiration, nonce and subject are verified", async () => {
  const { privateKey, publicKey } = await generateKeyPair("RS256");
  const key = {
    ...(await exportJWK(publicKey)),
    kid: "test-key",
    alg: "RS256",
  };
  const keys = createLocalJWKSet({ keys: [key] });
  const sign = async (overrides = {}) =>
    new SignJWT({
      sub: "subject",
      nonce: "nonce",
      iss: "https://auth.openai.com",
      aud: "issued",
      iat: Math.floor(Date.now() / 1000),
      exp: Math.floor(Date.now() / 1000) + 3600,
      ...overrides,
    })
      .setProtectedHeader({ alg: "RS256", kid: "test-key" })
      .sign(privateKey);
  const token = await sign();
  assert.equal(
    (await verifyIdentity(token, "issued", "nonce", keys)).sub,
    "subject",
  );
  for (const change of [
    { iss: "wrong" },
    { aud: "wrong" },
    { exp: 0 },
    { nonce: "wrong" },
    { sub: undefined },
  ])
    await assert.rejects(
      verifyIdentity(await sign(change), "issued", "nonce", keys),
    );
  const { publicKey: other } = await generateKeyPair("RS256");
  await assert.rejects(
    verifyIdentity(
      token,
      "issued",
      "nonce",
      createLocalJWKSet({
        keys: [{ ...(await exportJWK(other)), kid: "test-key", alg: "RS256" }],
      }),
    ),
  );
});

test("refresh rotates tokens atomically and lock excludes concurrent operations", async (t) => {
  const directory = await temporary(t);
  const client = new ChatGPT({
    directory,
    fetcher: async (_url, options) => {
      assert.equal(options.body.get("client_id"), "issued");
      assert.equal(options.body.get("refresh_token"), "old-refresh");
      return Response.json({
        access_token: "new-access",
        refresh_token: "new-refresh",
        token_type: "Bearer",
        expires_in: 3600,
      });
    },
  });
  await client.run(async (auth) => {
    auth.state.active = "id";
    auth.state.profiles.id = {
      clientId: "issued",
      subject: "s",
      accessToken: "old-access",
      refreshToken: "old-refresh",
      expiresAt: 0,
      scopes: ["chatgpt.tokens.use.direct"],
    };
    await assert.rejects(
      new ChatGPT({ directory }).run(() => {}),
      /Another translation/u,
    );
    assert.equal(await auth.accessToken(), "new-access");
    const saved = JSON.parse(
      await readFile(join(directory, "auth.json"), "utf8"),
    );
    assert.equal(saved.profiles.id.refreshToken, "new-refresh");
    assert.ok(saved.profiles.id.expiresAt > Date.now());
  });
});

const REVOCATION_WARNING =
  "Signed out locally. Remote revocation was not confirmed. Disconnect the app in ChatGPT Settings: https://chatgpt.com/settings/usage";

async function seedSignedInProfile(directory) {
  await new ChatGPT({ directory }).run(async (auth) => {
    auth.state.active = "id";
    auth.state.profiles.id = {
      clientId: "issued",
      subject: "s",
      email: "user@example.test",
      accessToken: "access",
      refreshToken: "refresh",
      expiresAt: Date.now() + 3_600_000,
      scopes: ["chatgpt.tokens.use.direct"],
    };
    await auth.save();
  });
}

const readAuth = async (directory) =>
  JSON.parse(await readFile(join(directory, "auth.json"), "utf8"));

const clearedProfile = {
  clientId: "issued",
  subject: "s",
  email: "user@example.test",
};

const isDiscovery = (url) =>
  String(url).endsWith("/.well-known/openid-configuration");
const discoveryResponse = () =>
  Response.json({
    revocation_endpoint: "https://auth.openai.com/oauth/revoke",
  });

test("logout still succeeds with one warning when revocation fails on every attempt", async (t) => {
  const directory = await temporary(t);
  await seedSignedInProfile(directory);
  const hostId = (await readAuth(directory)).hostId;
  let revocations = 0;
  const warnings = t.mock.method(console, "error", () => {});
  await new ChatGPT({
    directory,
    fetcher: async (url) => {
      if (isDiscovery(url)) return discoveryResponse();
      revocations++;
      return new Response("unavailable", { status: 503 });
    },
  }).run((auth) => auth.logout());
  assert.equal(revocations, 3);
  assert.deepEqual(
    warnings.mock.calls.map((call) => call.arguments),
    [[REVOCATION_WARNING]],
  );
  const saved = await readAuth(directory);
  assert.equal(saved.hostId, hostId);
  assert.equal(saved.active, "id");
  assert.deepEqual(saved.profiles.id, clearedProfile);
});

test("logout reports one warning when discovery fails or names a foreign endpoint", async (t) => {
  for (const discovery of [
    async () => new Response("unavailable", { status: 503 }),
    async () =>
      Response.json({ revocation_endpoint: "https://evil.example/revoke" }),
  ]) {
    const directory = await temporary(t);
    await seedSignedInProfile(directory);
    let revocations = 0;
    const warnings = t.mock.method(console, "error", () => {});
    await new ChatGPT({
      directory,
      fetcher: async (url) => {
        if (isDiscovery(url)) return discovery();
        revocations++;
        return new Response(null, { status: 200 });
      },
    }).run((auth) => auth.logout());
    assert.equal(revocations, 0);
    assert.deepEqual(
      warnings.mock.calls.map((call) => call.arguments),
      [[REVOCATION_WARNING]],
    );
    assert.deepEqual((await readAuth(directory)).profiles.id, clearedProfile);
    warnings.mock.restore();
  }
});

test("logout prints nothing when revocation is confirmed", async (t) => {
  const directory = await temporary(t);
  await seedSignedInProfile(directory);
  const bodies = [];
  const warnings = t.mock.method(console, "error", () => {});
  await new ChatGPT({
    directory,
    fetcher: async (url, options) => {
      if (isDiscovery(url)) return discoveryResponse();
      bodies.push(Object.fromEntries(options.body));
      return new Response(null, { status: 200 });
    },
  }).run((auth) => auth.logout());
  assert.deepEqual(bodies, [
    {
      token: "refresh",
      token_type_hint: "refresh_token",
      client_id: "issued",
    },
  ]);
  assert.equal(warnings.mock.callCount(), 0);
  assert.deepEqual((await readAuth(directory)).profiles.id, clearedProfile);
});

test("logout still rejects when the cleared profile cannot be saved", async (t) => {
  const directory = await temporary(t);
  await seedSignedInProfile(directory);
  const before = await readFile(join(directory, "auth.json"), "utf8");
  const warnings = t.mock.method(console, "error", () => {});
  const rename = fs.rename;
  const injected = t.mock.method(fs, "rename", async (from, to) => {
    if (to === join(directory, "auth.json"))
      throw new Error("Injected save failure");
    await rename(from, to);
  });
  syncBuiltinESMExports();
  try {
    await assert.rejects(
      new ChatGPT({
        directory,
        fetcher: async (url) =>
          isDiscovery(url)
            ? discoveryResponse()
            : new Response("unavailable", { status: 503 }),
      }).run((auth) => auth.logout()),
      /Injected save failure/u,
    );
  } finally {
    injected.mock.restore();
    syncBuiltinESMExports();
  }
  // The credentials stay on disk and no sign-out warning claims otherwise.
  assert.equal(warnings.mock.callCount(), 0);
  assert.equal(await readFile(join(directory, "auth.json"), "utf8"), before);
});

test("the logout command exits 0 with one warning after a failed revocation and 1 after a failed local save", async (t) => {
  const home = await temporary(t);
  const cwd = await temporary(t);
  const directory = join(home, ".config", "delino-translations");
  await seedSignedInProfile(directory);
  const seeded = await readFile(join(directory, "auth.json"), "utf8");
  const cli = fileURLToPath(new URL("./cli.mjs", import.meta.url));
  const fetcher =
    'globalThis.fetch=async(url)=>String(url).endsWith("/.well-known/openid-configuration")?Response.json({revocation_endpoint:"https://auth.openai.com/oauth/revoke"}):new Response("unavailable",{status:503});';
  const failSave =
    'import fs from "node:fs/promises";import{syncBuiltinESMExports}from"node:module";const rename=fs.rename;fs.rename=async(from,to)=>{if(String(to).endsWith("auth.json"))throw new Error("Injected save failure");return rename(from,to)};syncBuiltinESMExports();';
  const run = (preload) =>
    spawnSync(
      process.execPath,
      [
        "--import",
        `data:text/javascript,${encodeURIComponent(preload)}`,
        cli,
        "logout",
      ],
      {
        cwd,
        encoding: "utf8",
        env: {
          HOME: home,
          USERPROFILE: home,
          XDG_CONFIG_HOME: join(home, "xdg"),
        },
      },
    );

  const failedSave = run(failSave + fetcher);
  assert.equal(failedSave.status, 1);
  assert.equal(failedSave.stdout, "");
  assert.deepEqual(JSON.parse(failedSave.stderr), {
    event: "localization_failed",
    message: "Injected save failure",
  });
  assert.equal(await readFile(join(directory, "auth.json"), "utf8"), seeded);

  const result = run(fetcher);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, "");
  assert.equal(result.stderr, `${REVOCATION_WARNING}\n`);
  assert.deepEqual((await readAuth(directory)).profiles.id, clearedProfile);
});

const LOCK_CONFLICT = /Another translation authentication operation/u;

async function heldLock(t) {
  const directory = await temporary(t);
  await mkdir(join(directory, "operation.lock"));
  return directory;
}

// Fails with the elapsed time when the lock wait gives up, so tests can bound it.
async function timeLockWait(directory, options, run = {}) {
  const started = performance.now();
  let error;
  try {
    await new ChatGPT({ directory, ...options }).run(() => "acquired", run);
  } catch (caught) {
    error = caught;
  }
  return { error, elapsed: performance.now() - started };
}

for (const [direction, offset] of [
  ["backward", -3_600_000],
  ["forward", 3_600_000],
]) {
  test(
    `lock wait keeps its bound when the wall clock jumps ${direction} while it waits`,
    { timeout: 20_000 },
    async (t) => {
      const directory = await heldLock(t);
      const realNow = Date.now;
      let jump = 0;
      // The wall clock steps by one hour in the middle of the wait, as after an
      // NTP step or a resume from suspend. The wait must not notice it.
      t.mock.method(Date, "now", () => realNow() + jump);
      setTimeout(() => (jump = offset), 100);
      const { error, elapsed } = await timeLockWait(
        directory,
        { lockWaitMs: 500 },
        { wait: true },
      );
      assert.match(error?.message ?? "", LOCK_CONFLICT);
      assert.ok(elapsed >= 500, `gave up early after ${elapsed} ms`);
      assert.ok(elapsed < 5_000, `waited too long: ${elapsed} ms`);
    },
  );
}

test("lock wait succeeds when the held lock clears within the budget", async (t) => {
  const directory = await heldLock(t);
  setTimeout(
    () => rm(join(directory, "operation.lock"), { recursive: true }),
    150,
  );
  const { error, elapsed } = await timeLockWait(
    directory,
    { lockWaitMs: 10_000 },
    { wait: true },
  );
  assert.equal(error, undefined);
  assert.ok(elapsed < 5_000, `waited too long: ${elapsed} ms`);
  await assert.rejects(
    stat(join(directory, "operation.lock")),
    { code: "ENOENT" },
    "the operation releases its own lock",
  );
});

test("operations that do not wait report a held lock immediately", async (t) => {
  const directory = await heldLock(t);
  const { error, elapsed } = await timeLockWait(
    directory,
    { lockWaitMs: 10_000 },
    { wait: false },
  );
  assert.match(error?.message ?? "", LOCK_CONFLICT);
  assert.ok(elapsed < 1_000, `did not fail immediately: ${elapsed} ms`);
});
