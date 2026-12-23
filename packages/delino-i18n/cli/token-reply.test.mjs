// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { ChatGPT } from "./chatgpt.mjs";
import { writeJson } from "./catalog.mjs";

// Short enough that the JSON decoder quotes the whole reply in its error.
const MARKER = "zqx-secret";
const FIXED =
  "ChatGPT returned an unreadable token response. Retry the command.";
const SCOPE = "chatgpt.tokens.use.direct";
const EXPIRED = {
  hostId: "urn:uuid:00000000-0000-4000-8000-000000000000",
  active: "saved",
  profiles: {
    saved: {
      clientId: "test-client",
      subject: "subject",
      accessToken: "old-access",
      refreshToken: "old-refresh",
      scopes: [SCOPE],
      expiresAt: 0,
    },
  },
};
const GRANTED = {
  access_token: "new-access",
  token_type: "Bearer",
  expires_in: 3600,
  refresh_token: "new-refresh",
  scope: SCOPE,
};

const replies = {
  malformed: () => new Response(MARKER),
  unreadable: () =>
    new Response(
      new ReadableStream({
        pull(controller) {
          controller.error(new Error(MARKER));
        },
      }),
    ),
};

async function temporaryDirectory(t) {
  const root = await mkdtemp(join(tmpdir(), "delino-localization-token-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  return root;
}

async function savedProfiles(directory) {
  const path = join(directory, "auth.json");
  return Object.values(JSON.parse(await readFile(path, "utf8")).profiles);
}

function chatGPT(directory, reply) {
  return new ChatGPT({
    directory,
    fetcher: async () => reply(),
    verify: async () => ({ sub: "subject" }),
  });
}

function signIn(directory, reply) {
  const client = chatGPT(directory, reply);
  const browser = async (address) => {
    const url = new URL(address);
    const callback = new URL(url.searchParams.get("redirect_uri"));
    callback.search = new URLSearchParams({
      state: url.searchParams.get("state"),
      code: "code",
      client_id: "test-client",
    }).toString();
    await (await fetch(callback)).text();
  };
  return client.run(() => client.login(undefined, { browser }));
}

async function refresh(directory, reply) {
  await writeJson(join(directory, "auth.json"), EXPIRED);
  const client = chatGPT(directory, reply);
  return client.run(() => client.accessToken());
}

for (const [name, reply] of Object.entries(replies)) {
  test(`login and refresh omit the token reply when it is ${name}`, async (t) => {
    t.mock.method(console, "log", () => {});
    for (const operation of [signIn, refresh]) {
      const directory = await temporaryDirectory(t);
      await assert.rejects(operation(directory, reply), (error) => {
        assert.equal(error.message, FIXED);
        assert.equal(error.cause, undefined);
        return true;
      });
      const [profile] = await savedProfiles(directory);
      assert.notEqual(profile.accessToken, GRANTED.access_token);
    }
  });
}

test("login and refresh apply a valid token reply", async (t) => {
  t.mock.method(console, "log", () => {});
  for (const operation of [signIn, refresh]) {
    const directory = await temporaryDirectory(t);
    await operation(directory, () =>
      Response.json({ ...GRANTED, id_token: "identity" }),
    );
    const [profile] = await savedProfiles(directory);
    assert.equal(profile.accessToken, GRANTED.access_token);
    assert.equal(profile.refreshToken, GRANTED.refresh_token);
  }
});

test("the CLI reports an undecodable refresh reply without its content", async (t) => {
  const home = await temporaryDirectory(t);
  await writeJson(
    join(home, ".config", "delino-translations", "auth.json"),
    EXPIRED,
  );
  const transport = `globalThis.fetch = async () => new Response("${MARKER}");`;
  const result = spawnSync(
    process.execPath,
    [
      "--import",
      `data:text/javascript,${encodeURIComponent(transport)}`,
      fileURLToPath(new URL("./cli.mjs", import.meta.url)),
      "models",
    ],
    { cwd: home, encoding: "utf8", env: { HOME: home, USERPROFILE: home } },
  );
  assert.equal(result.status, 1, result.stderr);
  assert.equal(result.stdout, "");
  assert.deepEqual(JSON.parse(result.stderr), {
    event: "localization_failed",
    message: FIXED,
  });
});
