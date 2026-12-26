// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { deployFly } from "./fly-deploy.mjs";

const digest = "sha256:" + "1".repeat(64);
const target = {
  organization: "example-org",
  service: "sandrun-api",
  port: "8080",
  protocol: "h2c",
  image: `registry.fly.io/delino-sandrun-api@${digest}`,
};
const app = {
  name: "delino-sandrun-api",
  organization: { slug: "example-org" },
};
const machine = {
  id: "abc123",
  name: "api",
  state: "started",
  region: "iad",
  instance_id: "new",
  config: { metadata: { delino_service: "sandrun-api" } },
  checks: [{ status: "passing" }],
  image_ref: { digest },
};
const staged = {
  ...machine,
  state: "created",
  config: { ...machine.config, image: target.image },
};
const snapshot = "DATABASE_URL=  value=a # b  \nEMPTY=\n";
const secrets = { secrets: [{ name: "DATABASE_URL" }, { name: "OLD" }] };
const version = '{"version":18446744073709551614}';

function fixture(replies, drain = () => {}) {
  const calls = [];
  const request = async (url, options) => {
    assert.equal(options.headers.Authorization, "Bearer fixture");
    const path = new URL(url).pathname;
    calls.push({ method: options.method, path, body: options.body });
    const reply = replies.shift();
    if (reply instanceof Response) return reply;
    if (reply === undefined) throw new Error("Unexpected request");
    return new Response(
      typeof reply === "string" ? reply : JSON.stringify(reply),
    );
  };
  const run = (env = snapshot) =>
    deployFly(target, env, "fixture", request, async () => {}, drain);
  return { run, calls };
}

test("Fly creates one always-on Machine with the exact Infisical snapshot and waits for health", async () => {
  const { run, calls } = fixture([
    app,
    [],
    secrets,
    version,
    staged,
    staged,
    { status: "started" },
    { ...machine, checks: [] },
    { ...machine, instance_id: "old" },
    { ...machine, image_ref: { digest: "other" } },
    { ...machine, checks: [{ status: "critical" }] },
    machine,
  ]);
  await run();
  assert.deepEqual(
    calls.map(
      (c) => c.method + " " + c.path.replace("/v1/apps/delino-sandrun-api", ""),
    ),
    [
      "GET ",
      "GET /machines",
      "GET /secrets",
      "POST /secrets",
      "POST /machines",
      "GET /machines/abc123",
      "POST /machines/abc123/start",
      ...Array(5).fill("GET /machines/abc123"),
    ],
  );
  assert.deepEqual(JSON.parse(calls[3].body), {
    values: { DATABASE_URL: "  value=a # b  ", EMPTY: "", OLD: null },
  });
  assert.match(calls[4].body, /"min_secrets_version":18446744073709551614/);
  const { config, region, name } = JSON.parse(calls[4].body);
  assert.equal(JSON.parse(calls[4].body).skip_launch, true);
  assert.equal(region, "iad");
  assert.equal(name, "api");
  assert.deepEqual(config.env, { ADDR: "0.0.0.0:8080" });
  assert.equal(config.image, target.image);
  assert.equal(config.stop_config.timeout, "80s");
  const [service] = config.services;
  assert.equal(service.autostop, "off");
  assert.equal(service.checks[0].path, "/healthz");
  assert.equal(service.ports[1].http_options.h2_backend, true);
  assert.doesNotMatch(calls[4].body, /DATABASE_URL|value=a/);
});

test("Fly updates the existing Machine, never creating a second replica", async () => {
  const { run, calls } = fixture([
    app,
    [{ ...machine, instance_id: "old" }],
    { secrets: [] },
    version,
    machine,
    machine,
  ]);
  await run();
  assert.equal(calls[4].path, "/v1/apps/delino-sandrun-api/machines/abc123");
  assert.equal(calls[4].method, "POST");
});

test("Fly rejects a wrong owner, unexpected inventory or invalid snapshot before writing", async () => {
  for (const inventory of [
    [{ ...app, organization: { slug: "other" } }],
    [app, [machine, machine]],
    [app, [{ ...machine, region: "ord" }]],
    [app, [{ ...machine, config: {} }]],
    [app, [], {}],
  ]) {
    const { run, calls } = fixture(inventory);
    await assert.rejects(run());
    assert.ok(calls.every((c) => c.method === "GET"));
  }
  for (const env of [
    "",
    "ADDR=override",
    "FLY_APP_NAME=x",
    "BAD",
    "DUP=a\nDUP=b",
    "LINE=a\rb",
  ]) {
    const { run, calls } = fixture([]);
    await assert.rejects(run(env), /Invalid/);
    assert.deepEqual(calls, []);
  }
});

test("Fly fails closed without leaking provider diagnostics or retrying writes", async () => {
  for (const response of [
    new Response("sensitive-value", { status: 403 }),
    "not-json sensitive-value",
    {},
  ]) {
    const { run, calls } = fixture([app, [], secrets, response]);
    await assert.rejects(
      run(),
      (error) => !error.message.includes("sensitive-value"),
    );
    assert.equal(calls.length, 4);
  }
});

test("Fly starts only after verifying VPS shutdown", async () => {
  for (const current of [[], [staged]]) {
    const missing = fixture([app, current], null);
    await assert.rejects(missing.run(), /missing SSH configuration/);
    for (const state of ["started", "stopped"]) {
      let drained = false;
      const { run, calls } = fixture(
        [app, current, secrets, version, staged, { ...staged, state }],
        () => {
          drained = true;
          throw new Error("VPS failed");
        },
      );
      await assert.rejects(
        run(),
        state === "started" ? /staged Machine/ : /VPS failed/,
      );
      assert.equal(drained, state === "stopped");
      assert.ok(!calls.some((c) => c.path.endsWith("/start")));
    }
  }
});
