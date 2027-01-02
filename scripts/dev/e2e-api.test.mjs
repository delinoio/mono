// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { access, mkdtemp, rm } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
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

test("a suite holds its listener until its siblings reserve their ports", async () => {
  const firstReserved = Promise.withResolvers();
  const origins = new Map();
  await runSuites(["accounts", "sandrun"], async (app, waitForPorts) => {
    await using resources = new AsyncDisposableStack();
    if (app === "sandrun") {
      const port = await firstReserved.promise;
      // Give the first suite a chance to release its listener while this suite
      // is still setting up. A new kernel allocation could take that port.
      await new Promise(setImmediate);
      const probe = resources.use(createServer());
      probe.listen(port, "127.0.0.1");
      await assert.rejects(once(probe, "listening"), { code: "EADDRINUSE" });
    }
    const reservation = await reservePort(resources);
    origins.set(app, reservation.origin);
    if (app === "accounts")
      firstReserved.resolve(Number(new URL(reservation.origin).port));
    await waitForPorts();
    await reservation.release();
  }).catch((error) => {
    throw error.errors[0].cause;
  });
  assert.notEqual(origins.get("accounts"), origins.get("sandrun"));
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

const service = `
  process.on("SIGTERM", () => {
    console.log(JSON.stringify({ stopping: true }));
    setTimeout(() => process.exit(0), 1000);
  });
  // Bound the service lifetime even if a broken runner never stops it.
  setTimeout(() => process.exit(2), 12_000);
  console.log(JSON.stringify({ pid: process.pid }));
`;

const runnerScript = `
  import { once } from "node:events";
  import { rm } from "node:fs/promises";
  import { listenForShutdown, Processes } from ${JSON.stringify(new URL("./e2e-api/process.ts", import.meta.url).href)};

  const processes = new Processes();
  const unlisten = listenForShutdown(processes.controller);
  processes.resources.defer(() => rm(process.argv[1], { recursive: true }));
  try {
    processes.start(process.execPath, ["-e", ${JSON.stringify(service)}], {
      mode: "service",
      onLog(event) {
        if (event.stopping) {
          process.stdout.write("Stopping service");
          process.stderr.write("Stopping service");
        }
        process.send(event);
      },
    });
    await once(processes.signal, "abort");
    processes.signal.throwIfAborted();
  } finally {
    try {
      await processes.resources.disposeAsync();
    } finally {
      unlisten();
    }
  }
`;

for (const { signal, repeat } of [
  { signal: "SIGHUP" },
  { signal: "SIGINT", repeat: true },
  { signal: "SIGTERM" },
]) {
  test(
    `${repeat ? "repeated " : ""}${signal} stops the API service and removes its temporary directory`,
    { skip: process.platform === "win32", timeout: 10_000 },
    async (context) => {
      const dir = await mkdtemp(join(tmpdir(), "e2e-api-shutdown-"));
      context.after(() => rm(dir, { recursive: true, force: true }));
      const runner = spawn(
        process.execPath,
        ["--input-type=module", "-e", runnerScript, dir],
        { stdio: ["ignore", "pipe", "pipe", "ipc"] },
      );
      const closed = once(runner, "close");
      context.after(async () => {
        if (runner.exitCode === null && runner.signalCode === null)
          runner.kill("SIGKILL");
        await closed;
      });
      const [{ pid }] = await once(runner, "message", {
        signal: AbortSignal.timeout(4000),
      });
      if (signal === "SIGHUP") {
        runner.stdout.destroy();
        runner.stderr.destroy();
      }
      const stopping = once(runner, "message", {
        signal: AbortSignal.timeout(4000),
      });
      assert.ok(runner.kill(signal));
      const [event] = await stopping;
      assert.deepEqual(event, { stopping: true });
      if (repeat) assert.ok(runner.kill(signal));
      assert.deepEqual(await closed, [1, null]);
      assert.throws(() => process.kill(pid, 0), { code: "ESRCH" });
      await assert.rejects(access(dir), { code: "ENOENT" });
    },
  );
}

test(
  "API suites start together and report all failures after cleanup",
  { timeout: 10_000 },
  async () => {
    const gate = Promise.withResolvers();
    const started = [];
    let cleaned = false;
    const run = runSuites(consoles, async (app, waitForPorts) => {
      started.push(app);
      if (app === consoles[0]) throw new Error("first failure");
      await gate.promise;
      await waitForPorts();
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
  },
);
