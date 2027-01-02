// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
import { afterEach, rs, test } from "@rstest/core";
import { pages } from "./navigation";
import {
  type Action,
  type Directory,
  type ManagementError,
  type Session,
  canAccess,
  canOperate,
  changedModel,
  confirmationAction,
  display,
  execute,
  friendly,
  inputFor,
  operations,
  presetProvider,
  rememberSession,
  restoreSession,
} from "./operations";

afterEach(() => {
  rs.restoreAllMocks();
});

/** The located problem of a failure. */
interface Detail {
  message?: string;
  field?: string;
}

interface Init extends RequestInit {
  headers: Record<string, string>;
  body: string;
}

/** The console always passes a URL, plain headers and a text body. */
function mockFetch(reply: (url: string, init: Init) => Promise<Response>) {
  rs.spyOn(globalThis, "fetch").mockImplementation((url, init) =>
    reply(String(url), init as Init),
  );
}

function form(action: Action, data: Record<string, string>) {
  const fields = new FormData();
  for (const [key, value] of Object.entries(data)) fields.set(key, value);
  return inputFor(operations[action], fields);
}
test("a model edit sends only what the person changed", () => {
  const initial = {
    Provider: "p",
    ID: "m",
    "InputUSD?": "0.1",
    "OutputUSD?": "0.2",
    "Context?": "4096",
    "Features?": "tools, images",
  };
  const fields = new FormData();
  for (const [key, value] of Object.entries({
    ...initial,
    "OutputUSD?": "0.3",
    "Context?": "",
    "Replacement?": "next",
  }))
    fields.set(key, value);
  assert.deepEqual(
    changedModel(inputFor(operations["model.set"], fields), initial, fields),
    {
      Provider: "p",
      ID: "m",
      OutputUSD: "0.3",
      Replacement: "next",
      Clear: ["Context"],
    },
  );
});
test("a model retirement window stays within 0 to 3650 days", () => {
  assert.deepEqual(form("model.retirements", { Days: "0" }), { Days: 0 });
  assert.deepEqual(form("model.retirements", { Days: "3650" }), {
    Days: 3650,
  });
  assert.throws(
    () => form("model.retirements", { Days: "3651" }),
    /Enter a whole number from 0 to 3650 for Days ahead \(0–3650\)\./,
  );
});
test("a model context limit cannot be set to zero", () => {
  assert.throws(
    () => form("model.set", { Provider: "p", ID: "m", "Context?": "0" }),
    /Enter a whole number for Context limit\./,
  );
});
test("a preset keeps its documented headers only for its own endpoint", () => {
  const initial = {
    BaseURL: "https://plan.example.org",
    Connection: JSON.stringify({ Auth: "bearer", ForwardUserAgent: true }),
  };
  const params = { Name: "p", BaseURL: initial.BaseURL };
  assert.deepEqual(presetProvider(params, initial), {
    ...params,
    Auth: "bearer",
    ForwardUserAgent: true,
  });
  const other = { Name: "p", BaseURL: "https://other.example.org" };
  assert.deepEqual(presetProvider(other, initial), other);
});
test("mock defaults and alias order remain usable", () => {
  const steps = operations.mock.fields[1][3]!;
  const mock = form("mock", { Name: "mock", "Steps?": steps });
  assert.equal(mock.Mock, true);
  assert.equal(mock.CreateOnly, true);
  assert.deepEqual(
    form("provider.set", { Name: "team", BaseURL: "https://example.org" }),
    { Name: "team", BaseURL: "https://example.org", CreateOnly: true },
  );
  assert.equal(
    JSON.parse((mock.Steps as { Body: string }[])[0].Body).choices[0].message
      .content,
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
test("cost estimates and simulations preserve the exact input text", () => {
  const text = "        return True\n";
  for (const action of ["estimate", "simulate"] as const)
    assert.equal(
      form(action, { Key: "key", Model: "model", Text: text }).Text,
      text,
    );
  const lines = "  first line\n  second line\n\n";
  assert.equal(
    form("estimate", { Key: "key", Model: "model", Text: lines }).Text,
    lines,
  );
});
test("stored identifiers keep U+FEFF while surrounding Go whitespace trims", () => {
  const provider = "\uFEFFnorth";
  const id = "\uFEFFchat";
  assert.deepEqual(form("provider.delete", { Name: provider, Confirm: "on" }), {
    Name: provider,
  });
  assert.deepEqual(
    form("credential.revoke", { Name: provider, Confirm: "on" }),
    { Name: provider },
  );
  assert.deepEqual(
    form("provider.set", {
      Name: ` \t${provider}\u0085`,
      BaseURL: "https://example.org",
    }),
    { Name: provider, BaseURL: "https://example.org", CreateOnly: true },
  );
  assert.deepEqual(
    form("model.set", { Provider: provider, ID: id, "Context?": "2048" }),
    { Provider: provider, ID: id, Context: 2048 },
  );
});
test("model edits send the saved provider and upstream ID", () => {
  const initial = {
    Provider: "\uFEFFnorth",
    ID: "\uFEFFchat",
    "Context?": "512",
  };
  const fields = new FormData();
  for (const [key, value] of Object.entries({
    Provider: "north",
    ID: "chat",
    "Context?": "2048",
  }))
    fields.set(key, value);
  assert.deepEqual(
    changedModel(
      inputFor(operations["model.set"], fields, initial),
      initial,
      fields,
    ),
    {
      Provider: initial.Provider,
      ID: initial.ID,
      Context: 2048,
    },
  );
});
test("routing previews accept a task and an output token cap", () => {
  assert.deepEqual(
    form("estimate", {
      Key: "key",
      Model: "model",
      Text: "hello",
      "Task?": " quick ",
      "MaxTokens?": "64",
    }),
    {
      Key: "key",
      Model: "model",
      Text: "hello",
      Task: "quick",
      MaxTokens: 64,
    },
  );
  assert.deepEqual(
    form("simulate", {
      Key: "key",
      Model: "model",
      Text: "hello",
      "Task?": " ",
      "MaxTokens?": "",
    }),
    { Key: "key", Model: "model", Text: "hello" },
  );
  for (const invalid of ["-1", "1.5"])
    assert.throws(
      () =>
        form("estimate", {
          Key: "key",
          Model: "model",
          Text: "hello",
          "MaxTokens?": invalid,
        }),
      /Enter a whole number for Output token cap\./,
    );
});
test("other textarea inputs keep their existing whitespace normalization", () => {
  assert.equal(
    form("backup.restore", { Password: "p", Archive: "  YQ==\n" }).Archive,
    "YQ==",
  );
  assert.equal(
    form("config.preview", { YAML: "  key: value\n" }).YAML,
    "key: value",
  );
  assert.equal(
    form("config.import", { YAML: "  key: value\n" }).YAML,
    "key: value",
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
test("an explicit empty grant list differs from an omitted list", () => {
  assert.deepEqual(
    form("key.issue", { Name: "ci", "Models?": "[]", "Providers?": "[]" }),
    { Name: "ci", Models: [], Providers: [] },
  );
  assert.deepEqual(
    form("key.update", { KeyID: "k", "Models?": "[]", "Providers?": "[]" }),
    { KeyID: "k", Models: [], Providers: [] },
  );
  assert.deepEqual(
    form("key.derive", {
      KeyID: "k",
      Name: "child",
      ExpiresAt: "2027-01-01T00:00:00Z",
      "Models?": "[]",
    }),
    {
      KeyID: "k",
      Name: "child",
      ExpiresAt: "2027-01-01T00:00:00.000Z",
      Models: [],
    },
  );
  assert.deepEqual(
    form("key.issue", { Name: "ci", "Models?": "", "Providers?": "  " }),
    { Name: "ci" },
  );
  assert.deepEqual(
    form("key.update", { KeyID: "k", "Models?": "", "Providers?": "" }),
    { KeyID: "k" },
  );
  assert.throws(
    () => form("key.issue", { Name: "ci", "Models?": "fast, " }),
    /Remove empty entries in Models, comma-separated/,
  );
  assert.throws(
    () => form("key.update", { KeyID: "k", "Providers?": "openai," }),
    /Remove empty entries in Providers, comma-separated/,
  );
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
test("a name that ends in token hides text and lists, not settings", () => {
  const data = {
    Providers: { "my-token": { Kind: "openai", Secret: "provider-value" } },
    Routes: [{ BytesPerToken: 4 }],
    ApiToken: "api-value",
    RefreshToken: ["list-value"],
    Secret: { Kind: "whole-value" },
  };
  assert.deepEqual(JSON.parse(display(data)), {
    Providers: { "my-token": { Kind: "openai", Secret: "••••••" } },
    Routes: [{ BytesPerToken: 4 }],
    ApiToken: "••••••",
    RefreshToken: "••••••",
    Secret: "••••••",
  });
});
test("bearer actions use same-origin Connect without browser credentials or caching", async () => {
  const session = { Workspace: "w", Token: "session" };
  mockFetch(async (url, init) => {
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
test("local login restores only the session ID and asks for current grants", async () => {
  const tab = new Map<string, string>();
  const browser = {
    sessionStorage: {
      setItem: (key: string, value: string) => void tab.set(key, value),
      getItem: (key: string) => tab.get(key) ?? null,
      removeItem: (key: string) => void tab.delete(key),
    } as Storage,
  };
  const requests: string[][] = [];
  mockFetch(async (_, init) => {
    assert.equal(init.credentials, "same-origin");
    assert.equal(init.headers.Authorization, undefined);
    assert.equal(init.cache, "no-store");
    requests.push([
      JSON.parse(init.body).action,
      init.headers["X-Delino-Gateway-Console"],
    ]);
    return Response.json({
      resultJson: '{"ID":"tab-id","Workspace":"workspace","Actor":"user"}',
    });
  });
  const { data } = await execute<Session>({}, "login");
  rememberSession(browser, data);
  assert.deepEqual([...tab.values()], ["tab-id"]);
  const restored = restoreSession(browser);
  assert.deepEqual(restored, { ID: "tab-id" });
  await execute(restored, "identity.list");
  rememberSession(browser, null);
  assert.equal(restoreSession(browser), null);
  await execute(restored, "session.revoke", { ID: restored.ID });
  assert.deepEqual(requests, [
    ["login", "login"],
    ["identity.list", "tab-id"],
    ["session.revoke", "tab-id"],
  ]);
  rememberSession(browser, { ID: "other", Token: "bearer" });
  assert.equal(tab.size, 0);
});

test("blocked tab storage leaves sign-in usable without persistence", () => {
  const browser = {
    get sessionStorage(): Storage {
      throw Error("blocked");
    },
  };
  rememberSession(browser, { ID: "tab-id" });
  assert.equal(restoreSession(browser), null);
  rememberSession(browser, null);
});

test("denials preserve correlation and never echo diagnostic payloads", async () => {
  mockFetch(async () =>
    Response.json(
      { code: "permission_denied", message: "private content" },
      { status: 403, headers: { "X-Request-ID": "r-1" } },
    ),
  );
  await assert.rejects(execute({}, "key.list"), (err: ManagementError) => {
    assert.equal(err.code, "permission_denied");
    assert.match(err.message, /Access denied.*r-1/);
    assert.doesNotMatch(err.message, /private content/);
    return true;
  });
});

test("unavailable failures keep the request ID without a JSON body", async () => {
  const message =
    "Could not verify the result. Check your connection and the current state before retrying.";
  for (const failure of [
    {
      body: JSON.stringify({ code: "unavailable" }),
      status: 503,
      requestId: "fixture-123",
    },
    { body: "Service unavailable", status: 503, requestId: "fixture-123" },
    { body: "", status: 503, requestId: "fixture-123" },
    { body: "Internal error", status: 500, requestId: "fixture-500" },
  ]) {
    mockFetch(
      async () =>
        new Response(failure.body, {
          status: failure.status,
          headers: { "X-Request-ID": failure.requestId },
        }),
    );
    await assert.rejects(
      execute({}, "provider.set"),
      (err: ManagementError) => {
        assert.equal(err.message, `${message} Request ID ${failure.requestId}`);
        assert.equal(friendly(err), err.message);
        return true;
      },
    );
  }
});

test("a password attempt refusal shows the localized retry message", async () => {
  mockFetch(async () =>
    Response.json(
      {
        code: "resource_exhausted",
        message: "rate_limited",
        details: [{ debug: { code: "rate_limited", retryable: true } }],
      },
      { status: 429, headers: { "X-Request-ID": "r-429" } },
    ),
  );
  await assert.rejects(execute({}, "login"), (err: ManagementError) => {
    assert.match(
      err.message,
      /^Too many attempts\. Wait a while and try again\..*r-429/,
    );
    return true;
  });
});

test("located problems name the field without the untyped message", async () => {
  let code: string;
  let debug: Detail | undefined;
  mockFetch(async () =>
    Response.json(
      {
        code,
        message: "private content",
        details: [{ type: "delino.gateway.v1.Failure", value: "", debug }],
      },
      { status: 400, headers: { "X-Request-ID": "r-2" } },
    ),
  );
  for (const [failure, detail, expected] of [
    [
      "invalid_argument",
      { message: "This field is unknown.", field: "/Routes/0/Modle" },
      /^This field is unknown\. \(\/Routes\/0\/Modle\).*r-2/,
    ],
    [
      "invalid_argument",
      { message: "The input must be one JSON object." },
      /^The input must be one JSON object\..*r-2/,
    ],
    ["invalid_argument", undefined, /^Check your input and try again\..*r-2/],
    [
      "permission_denied",
      {
        message: "Gateway Cloud manages this setting for the installation.",
      },
      /^Gateway Cloud manages this setting for the installation\..*r-2/,
    ],
    [
      "permission_denied",
      {
        message: "This deployment does not support webhooks.",
        field: "/Rules/0/Destination",
      },
      /^This deployment does not support webhooks\. \(\/Rules\/0\/Destination\).*r-2/,
    ],
    ["permission_denied", { field: "/Name" }, /^Access denied\. Ask .*r-2/],
  ] as [string, Detail | undefined, RegExp][]) {
    code = failure;
    debug = detail;
    await assert.rejects(execute({}, "alias.set"), (err: ManagementError) => {
      assert.match(err.message, expected);
      assert.doesNotMatch(err.message, /private content/);
      return true;
    });
  }
});

test("a located denial or conflict explains itself", async () => {
  let code: string;
  let debug: Detail;
  mockFetch(async () =>
    Response.json(
      { code, message: "private content", details: [{ debug }] },
      { status: 400 },
    ),
  );
  for (const [action, failure, detail, expected] of [
    [
      "account.connect",
      "permission_denied",
      { message: "This pool belongs to another person.", field: "/Pool" },
      "This pool belongs to another person. (/Pool)",
    ],
    [
      "account.connect",
      "already_exists",
      { message: "The base URL is different.", field: "/Service" },
      "The base URL is different. (/Service)",
    ],
    [
      "provider.set",
      "already_exists",
      { message: "The name exists.", field: "/Name" },
      "The name exists. (/Name)",
    ],
    [
      "provider.set",
      "already_exists",
      {},
      "That provider already exists. Choose a new name.",
    ],
    [
      "model.resolve",
      "already_exists",
      {},
      "This price changed again. Review the new proposal before you decide.",
    ],
    [
      "key.rotate",
      "already_exists",
      {},
      "Request failed. Check its status before retrying.",
    ],
  ] as [Action, string, Detail, string][]) {
    code = failure;
    debug = detail;
    await assert.rejects(execute({}, action), { message: expected });
  }
});

test("personal and scope actions are independent of workspace selection", () => {
  const directory: Directory = {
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
  ] as const)
    assert.equal(canAccess(action, directory), true);
  for (const action of [
    "organization.create",
    "team.create",
    "recover",
    "team.transfer",
  ] as const)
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

test("the console reaches every v1 action with its required grant", () => {
  const proto = readFileSync(
    new URL(
      "../../../protos/delino/gateway/v1/management.proto",
      import.meta.url,
    ),
    "utf8",
  );
  const grants = new Map(
    Array.from(
      proto.matchAll(/name: "([^"]+)"\s+grant: GRANT_(\w+)/g),
      ([, action, grant]) => [action, grant.toLowerCase()],
    ),
  );
  assert.ok(grants.size >= 80);
  const covered = new Set([
    "login",
    "oidc.login",
    "accept",
    "reset",
    // Agents and the CLI use it. The console has its own form definitions.
    "action.describe",
    confirmationAction("config.preview", {}),
  ]);
  for (const [page, [method, , , buttons = []]] of Object.entries(pages)) {
    covered.add(method);
    for (const button of buttons) {
      const op = operations[button];
      assert.ok(op, button);
      const method = op.action || button;
      covered.add(method);
      if (page !== "Access")
        assert.equal(op.permission || "manage", grants.get(method), button);
    }
  }
  assert.deepEqual(covered, new Set(grants.keys()));
});

test("sensitive operations check both grants and preview changes once", () => {
  for (const action of ["backup.restore", "config.rollback"] as const) {
    assert.equal(canOperate(action, ["manage_keys"]), false);
    assert.equal(canOperate(action, ["manage_keys", "manage"]), true);
    assert.equal(confirmationAction(action, {}), action);
    assert.equal(
      confirmationAction(action, { Confirmation: "reviewed" }),
      null,
    );
  }
  assert.equal(canOperate("key.issue", ["manage"]), false);
  assert.equal(canOperate("key.issue", ["use", "manage"]), true);
  assert.equal(canOperate("model.sync", ["view"]), false);
  const person = { Actor: "u", Users: [{ ID: "u" }] };
  for (const op of ["hybrid.status", "hybrid.replay"] as const) {
    assert.equal(canAccess(op, person), false);
    assert.equal(canAccess(op, { ...person, InstallationOwner: true }), true);
  }
});

test("reconciliation preserves zero amounts and requires confirmation", () => {
  const fields = {
    Account: "p/acct",
    "Provider?": "p",
    From: "2026-01-01T00:00:00Z",
    To: "2026-01-02T00:00:00Z",
    Currency: "USD",
    MicroUSD: "0",
  };
  assert.throws(() => form("billing.set", fields));
  const query = form("billing.get", fields);
  assert.equal(query.From, "2026-01-01T00:00:00.000Z");
  assert.deepEqual(form("billing.set", { ...fields, Confirm: "on" }), {
    ...query,
    MicroUSD: 0,
  });
  assert.deepEqual(
    form("usage.reconcile", { ID: "r", ChargeUSD: "0.0000009", Confirm: "on" }),
    { ID: "r", ChargeUSD: "0.0000009" },
  );
  assert.throws(() => form("run.confirm", { RunID: "run" }));
  assert.deepEqual(form("key.update", { KeyID: "k", "Tokens?": "0" }), {
    KeyID: "k",
    Tokens: 0,
  });
});

test("policy lookup and replacement offer the customer target", () => {
  assert.deepEqual(form("policy.get", { "Customer?": " customer-a " }), {
    Customer: "customer-a",
  });
  assert.deepEqual(
    form("policy.get", {
      "Key?": "key-a",
      "Customer?": "customer-a",
    }),
    { Key: "key-a", Customer: "customer-a" },
  );
  assert.deepEqual(
    form("policy.set", {
      "Customer?": " customer-a ",
      Limits: "{}",
      Access: "{}",
      Guard: "{}",
      Confirm: "on",
    }),
    {
      Customer: "customer-a",
      Limits: {},
      Access: {},
      Guard: {},
    },
  );
});
