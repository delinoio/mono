// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer } from "node:net";
import test from "node:test";
import { appId, consoles, startIssuer } from "./e2e-api/issuer.ts";
import { Processes, reservePort } from "./e2e-api/process.ts";
import { runSuites } from "./e2e-api/suites.ts";

for (const app of consoles) {
  test(`${app} provisions separate users with console-specific sessions`, async (context) => {
    const resources = new AsyncDisposableStack();
    context.after(() => resources.disposeAsync());
    const issuer = await startIssuer(resources, app);
    const post = (path) => fetch(issuer.origin + path, { method: "POST" });
    const first = await (await post("/users")).json();
    const second = await (await post("/users")).json();
    assert.notEqual(first.userId, second.userId);
    const audience = `https://${app}.api.delino.io`;
    const scope = app === "accounts" ? "accounts:billing" : `${app}:use`;
    const storage = Object.fromEntries(first.items);
    const tokens = JSON.parse(storage[`logto:${appId}:accessToken`]);
    const entry = tokens[`@${audience}`];
    assert.equal(entry.scope, scope);
    assert.equal(entry.token, first.accessToken);
    const claims = JSON.parse(
      Buffer.from(entry.token.split(".")[1], "base64url"),
    );
    assert.equal(claims.sub, first.userId);
    assert.equal(claims.iss, `${issuer.origin}/oidc`);
    assert.equal(claims.aud, audience);
    assert.equal(claims.scope, `openid ${scope}`);
    assert.equal((await post("/users/device-owner")).status, 404);
    assert.equal((await post("/oidc/token")).status, 404);
  });
}

test("the issuer serves only configured fixture identities", async (context) => {
  const resources = new AsyncDisposableStack();
  context.after(() => resources.disposeAsync());
  const issuer = await startIssuer(resources, "sandcrew", undefined, "machine");
  const token = await fetch(`${issuer.origin}/oidc/token`, { method: "POST" });
  assert.equal((await token.json()).access_token, "machine");
  const owner = await issuer.deviceOwner();
  const response = await fetch(`${issuer.origin}/users/device-owner`, {
    method: "POST",
  });
  assert.equal((await response.json()).userId, owner.userId);
});

test("a reserved port can be released before the suite ends", async (context) => {
  const resources = new AsyncDisposableStack();
  context.after(() => resources.disposeAsync());
  const reservation = await reservePort(resources);
  const port = Number(new URL(reservation.origin).port);
  const server = resources.use(createServer());
  server.listen(port, "127.0.0.1");
  await assert.rejects(once(server, "listening"), { code: "EADDRINUSE" });
  await reservation.release();
  server.listen(port, "127.0.0.1");
  await once(server, "listening");
});

test("a service failure interrupts the runner and fixtures receive EOF", async (context) => {
  const processes = new Processes();
  context.after(() => processes.resources.disposeAsync());
  const fixture = processes.start(
    process.execPath,
    ["-e", 'process.stdin.resume().on("end", () => process.exit(0))'],
    { mode: "fixture" },
  );
  const runner = processes.start(
    process.execPath,
    ["-e", "setInterval(() => {}, 1000)"],
    { mode: "command" },
  );
  processes.start(process.execPath, ["-e", "process.exit(7)"], {
    mode: "service",
  });
  await assert.rejects(runner.closed, /exited with 7/);
  await processes.resources.disposeAsync();
  assert.equal(fixture.child.exitCode, 0);
  assert.equal(runner.child.signalCode, "SIGTERM");
});

test("API suites start together and report all failures after cleanup", async () => {
  const gate = Promise.withResolvers();
  const started = [];
  let cleaned = false;
  const run = runSuites(consoles, async (app) => {
    started.push(app);
    if (app === consoles[0]) throw new Error("first failure");
    await gate.promise;
    cleaned = true;
    if (app === consoles[1]) throw new Error("second failure");
  });
  assert.deepEqual(started, consoles);
  gate.resolve();
  await assert.rejects(run, (error) => {
    assert.ok(cleaned);
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(
      error.errors.map((failure) => failure.cause.message),
      ["first failure", "second failure"],
    );
    return true;
  });
});
