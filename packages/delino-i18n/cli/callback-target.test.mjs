// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { access, mkdtemp, rm } from "node:fs/promises";
import { connect } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { callbackListener, ChatGPT } from "./chatgpt.mjs";

// Targets that the Node HTTP parser accepts but `new URL` rejects.
const MALFORMED = [
  "//[",
  "//",
  "///",
  "//a:99999",
  "http://[",
  "http://",
  "/\\",
];
const TIMEOUT = "ChatGPT sign-in timed out. Run i18n:login again.";
const SCOPE = "chatgpt.tokens.use.direct";

// `fetch` normalizes targets, so write the request line over a raw socket.
function rawStatus(redirectUri, target) {
  const { port } = new URL(redirectUri);
  return new Promise((resolve, reject) => {
    let reply = "";
    const socket = connect(Number(port), "127.0.0.1", () => {
      socket.write(
        `GET ${target} HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n`,
      );
    });
    socket.setEncoding("latin1");
    socket.setTimeout(5_000, () =>
      socket.destroy(new Error(`No reply for ${target}`)),
    );
    socket.on("data", (chunk) => {
      reply += chunk;
    });
    socket.on("error", reject);
    socket.on("close", () => resolve(Number(reply.split(" ")[1])));
  });
}

async function temporaryDirectory(t) {
  const root = await mkdtemp(join(tmpdir(), "delino-callback-target-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  return root;
}

async function assertUnlocked(client, directory) {
  await assert.rejects(access(join(directory, "operation.lock")), {
    code: "ENOENT",
  });
  assert.equal(await client.run(() => 1), 1);
}

// Sends every malformed target before `finish` gets the authorization URL, so
// the sign-in is still pending when a later callback or the timeout settles it.
async function login(t, { callbackTimeoutMs, finish = async () => {} }) {
  const directory = await temporaryDirectory(t);
  const client = new ChatGPT({
    directory,
    fetcher: async () =>
      Response.json({
        access_token: "access",
        refresh_token: "refresh",
        id_token: "signed",
        token_type: "Bearer",
        expires_in: 3600,
        scope: SCOPE,
      }),
    verify: async () => ({ sub: "subject" }),
  });
  const statuses = [];
  const browser = async (link) => {
    const url = new URL(link);
    const redirectUri = url.searchParams.get("redirect_uri");
    for (const target of MALFORMED)
      statuses.push(await rawStatus(redirectUri, target));
    await finish(redirectUri, url.searchParams.get("state"));
  };
  const result = client.run((auth) =>
    auth.login(undefined, { browser, callbackTimeoutMs }),
  );
  return { client, directory, result, statuses };
}

test("malformed callback targets get 4xx and leave sign-in pending", async (t) => {
  const listener = await callbackListener("s", undefined, 10_000);
  t.after(() => listener.close());
  for (const target of MALFORMED)
    assert.equal(
      await rawStatus(listener.redirectUri, target),
      400,
      `target ${target}`,
    );
  // The Node HTTP parser rejects this target before the request handler.
  assert.equal(await rawStatus(listener.redirectUri, "/a b"), 400);
  // These targets parse, but name no callback path.
  for (const target of ["/other", "*", "//a", "/%"])
    assert.equal(await rawStatus(listener.redirectUri, target), 404, target);
  assert.equal(
    await rawStatus(
      listener.redirectUri,
      "/auth/callback?state=s&code=c&client_id=issued",
    ),
    200,
  );
  assert.deepEqual(await listener.result, { code: "c", clientId: "issued" });
});

test("a malformed callback target keeps the sign-in timeout", async (t) => {
  const listener = await callbackListener("s", undefined, 1_000);
  t.after(() => listener.close());
  assert.equal(await rawStatus(listener.redirectUri, "//["), 400);
  await assert.rejects(listener.result, { message: TIMEOUT });
});

test("login times out and unlocks after malformed callback targets", async (t) => {
  const { client, directory, result, statuses } = await login(t, {
    callbackTimeoutMs: 1_500,
  });
  await assert.rejects(result, { message: TIMEOUT });
  assert.deepEqual(statuses, Array(MALFORMED.length).fill(400));
  await assertUnlocked(client, directory);
});

test("login completes and unlocks after malformed callback targets", async (t) => {
  const { client, directory, result, statuses } = await login(t, {
    callbackTimeoutMs: 10_000,
    finish: async (redirectUri, state) => {
      const response = await fetch(
        `${redirectUri}?state=${state}&code=c&client_id=issued`,
      );
      assert.equal(response.status, 200);
    },
  });
  await result;
  assert.deepEqual(statuses, Array(MALFORMED.length).fill(400));
  await assertUnlocked(client, directory);
});

test("a failed callback still unlocks after malformed callback targets", async (t) => {
  const { client, directory, result, statuses } = await login(t, {
    callbackTimeoutMs: 10_000,
    finish: async (redirectUri) => {
      const response = await fetch(`${redirectUri}?state=wrong&code=c`);
      assert.equal(response.status, 400);
    },
  });
  await assert.rejects(result, { message: "Sign-in state did not match." });
  assert.deepEqual(statuses, Array(MALFORMED.length).fill(400));
  await assertUnlocked(client, directory);
});
