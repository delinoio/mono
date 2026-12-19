// SPDX-License-Identifier: Apache-2.0
import test from "node:test";
import assert from "node:assert/strict";
import {
  canAccess,
  display,
  execute,
  inputFor,
  operations,
} from "./operations.js";

function form(action, data) {
  return inputFor(operations[action], new Map(Object.entries(data)));
}
test("mock defaults and alias order remain usable", () => {
  const steps = operations.mock.fields[1][3];
  const mock = form("mock", { Name: "mock", "Steps?": steps });
  assert.equal(mock.Mock, true);
  assert.equal(mock.CreateOnly, true);
  assert.deepEqual(
    form("provider.set", { Name: "team", BaseURL: "https://example.org" }),
    { Name: "team", BaseURL: "https://example.org", CreateOnly: true },
  );
  assert.equal(
    JSON.parse(mock.Steps[0].Body).choices[0].message.content,
    "Hello!",
  );
  const fallback = { Provider: "mock", Model: "second" };
  assert.deepEqual(
    form("alias.set", {
      Name: "coding",
      Provider: "mock",
      Model: "first",
      Context: "8192",
      "Free?": "on",
      "Fallbacks?": JSON.stringify([fallback]),
    }),
    {
      Name: "coding",
      Routes: [
        { Provider: "mock", Model: "first", Context: 8192, Free: true },
        fallback,
      ],
    },
  );
});
test("omitted grants inherit, invalid limits and ambiguous credentials fail locally", () => {
  assert.deepEqual(
    form("key.issue", { Name: "ci", "Providers?": "a, b", "MicroUSD?": "300" }),
    { Name: "ci", Providers: ["a", "b"], MicroUSD: 300 },
  );
  for (const invalid of ["-1", "1.2", "9007199254740993"])
    assert.throws(() =>
      form("key.issue", { Name: "ci", "MicroUSD?": invalid }),
    );
  assert.throws(() =>
    form("credential.set", {
      Name: "a",
      Provider: "b",
      "Secret?": "secret",
      "Ref?": "ref",
    }),
  );
  assert.throws(() =>
    form("playground", { Token: "key", Models: "test", Text: "x" }),
  );
  assert.throws(() => form("key.revoke", { KeyID: "id" }));
});
test("one-time disclosure never exposes provider secrets", () => {
  const data = {
    Token: "one-time",
    nested: [{ Secret: "provider", Password: "value" }],
  };
  assert.doesNotMatch(display(data), /one-time|provider|value/);
  assert.match(display(data, true), /one-time/);
  assert.doesNotMatch(display(data, true), /provider|value/);
});
test("management actions use same-origin Connect without browser credentials or caching", async (t) => {
  const session = { Workspace: "w", Token: "session" };
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(url, "/delino.gateway.v1.ManagementService/Execute");
    assert.equal(init.method, "POST");
    assert.equal(init.headers.Authorization, "Bearer session");
    assert.equal(init.headers["Connect-Protocol-Version"], "1");
    assert.equal(init.credentials, "omit");
    assert.equal(init.cache, "no-store");
    assert.equal(init.redirect, "error");
    assert.deepEqual(JSON.parse(init.body), {
      action: "request.get",
      workspace: "w",
      inputJson: '{"ID":"id"}',
    });
    return Response.json({ requestId: "r", resultJson: '{"ID":"id"}' });
  });
  assert.deepEqual(await execute(session, "request.get", { ID: "id" }), {
    id: "r",
    data: { ID: "id" },
  });
});
test("denials preserve correlation and never echo diagnostic payloads", async (t) => {
  t.mock.method(globalThis, "fetch", async () =>
    Response.json(
      { code: "permission_denied", message: "private content" },
      { status: 403, headers: { "X-Request-ID": "r-1" } },
    ),
  );
  await assert.rejects(execute({}, "key.list"), (err) => {
    assert.equal(err.code, "permission_denied");
    assert.match(err.message, /Access denied.*r-1/);
    assert.doesNotMatch(err.message, /private content/);
    return true;
  });
});

test("personal and scope actions are independent of workspace selection", () => {
  const directory = {
    Actor: "a",
    Users: [{ ID: "a" }],
    Workspaces: [],
    Teams: [{ ID: "team" }],
    Organizations: [{ ID: "org" }],
    Permissions: { team: ["manage", "manage_roles"], org: ["view"] },
  };
  for (const action of [
    "session.list",
    "session.revoke",
    "oidc.link",
    "workspace.create",
    "invite",
  ])
    assert.equal(canAccess(action, directory), true);
  for (const action of [
    "organization.create",
    "team.create",
    "recover",
    "team.transfer",
  ])
    assert.equal(canAccess(action, directory), false);
  directory.Permissions = { org: ["manage", "manage_roles"] };
  assert.equal(canAccess("team.create", directory), true);
  assert.equal(canAccess("workspace.create", directory), false);
  assert.equal(canAccess("session.list", { ...directory, Users: [] }), false);
  assert.equal(
    canAccess("recover", { ...directory, InstallationOwner: true }),
    true,
  );
});
