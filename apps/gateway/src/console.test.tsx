// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { toYamlPreview } from "./format";
import { pages } from "./navigation";
import { rememberSession, restoreSession, type Values } from "./operations";
import { ResultContent } from "./result";

const originalClipboard = Object.getOwnPropertyDescriptor(
  navigator,
  "clipboard",
);

afterEach(() => {
  cleanup();
  rs.useRealTimers();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  if (originalClipboard) {
    Object.defineProperty(navigator, "clipboard", originalClipboard);
  } else {
    Reflect.deleteProperty(navigator, "clipboard");
  }
  rs.restoreAllMocks();
});

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Organizations: [{ ID: "org-1", Name: "Acme Org" }],
  Teams: [{ ID: "team-1", Name: "Platform" }],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [{ User: "owner", Scope: "org-1", Role: "owner" }],
  Permissions: {
    w: ["manage_keys", "manage", "view", "use"],
    "org-1": ["view", "manage", "manage_roles"],
    "team-1": ["view", "manage", "manage_roles"],
  },
};

type MockResponse = unknown;

function mockGateway(responses: Record<string, MockResponse> = {}) {
  const calls: { action: string; workspace: string; input: Values }[] = [];
  const results: Record<string, MockResponse> = {
    login: { ID: "local" },
    "identity.list": directory,
    "usage.get": { Requests: 3, Tokens: 12, MicroUSD: 812500 },
    "provider.list": [],
    "credential.list": [],
    "alias.list": [],
    "key.list": [],
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    ...responses,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, workspace, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, workspace, input: JSON.parse(inputJson) });
    const result =
      typeof results[action] === "function"
        ? (results[action] as () => MockResponse)()
        : await results[action];
    if (result instanceof Response) return result;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  return calls;
}

function button(name: string) {
  return screen.getByRole("button", { name });
}

function enter(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

test("a model without known context capacity stays unknown in the list and editor", async () => {
  mockGateway({
    "model.list": [
      {
        Provider: "manual",
        ID: "custom-model",
        Context: 0,
        Stale: false,
      },
    ],
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");

  fireEvent.click(within(screen.getByRole("navigation")).getByText("Models"));
  const model = await screen.findByText("custom-model");
  expect(model.closest("tr")?.children[3].textContent).toBe("Unknown");

  fireEvent.click(
    screen.getByRole("button", { name: "Edit custom-model from manual" }),
  );
  expect(
    (screen.getByLabelText(/Context limit/) as HTMLInputElement).value,
  ).toBe("");
});

test("editing a model context keeps a stored feature name that ends with a comma", async () => {
  const calls = mockGateway({
    "model.review": [],
    "model.list": [
      {
        Provider: "manual",
        ID: "comma-model",
        Context: 4096,
        Features: ["audio,", "text"],
        Stale: false,
      },
    ],
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");

  fireEvent.click(within(screen.getByRole("navigation")).getByText("Models"));
  await screen.findByText("comma-model");
  fireEvent.click(
    screen.getByRole("button", { name: "Edit comma-model from manual" }),
  );
  expect(
    (screen.getByLabelText(/Features, comma-separated/) as HTMLInputElement)
      .value,
  ).toBe("audio,, text");
  fireEvent.change(screen.getByLabelText(/Context limit/), {
    target: { value: "8192" },
  });
  fireEvent.submit(screen.getByLabelText(/Context limit/).closest("form")!);
  expect(screen.queryByRole("alert")).toBeNull();

  await expect
    .poll(() =>
      calls
        .filter(({ action }) => action === "model.set")
        .map(({ input }) => input),
    )
    .toEqual([{ Provider: "manual", ID: "comma-model", Context: 8192 }]);
});

test("local sign-in modes, password visibility toggle, and sign-out clear the tab session", async () => {
  const calls = mockGateway();
  render(<Console />);
  expect(document.activeElement).toBe(screen.getByLabelText("Email address"));
  const passwordInput = screen.getByLabelText("Password") as HTMLInputElement;
  expect(passwordInput.type).toBe("password");
  fireEvent.click(button("Show password"));
  expect(passwordInput.type).toBe("text");

  fireEvent.click(button("OIDC"));
  expect(document.activeElement).toBe(screen.getByLabelText("ID token"));
  expect(screen.queryByLabelText("Password")).toBeNull();

  fireEvent.click(button("Accept an invitation token"));
  expect(screen.getByLabelText("Invitation token")).toBeTruthy();
  fireEvent.click(button("← Back to sign in"));

  fireEvent.click(button("Password"));
  enter("Email address", "owner@example.org");
  enter("Password", "example password");
  fireEvent.click(button("Sign in"));
  await screen.findByText("$0.8125");
  expect(restoreSession(window)).toEqual({ ID: "local" });
  expect(calls.slice(0, 3).map((call) => call.action)).toEqual([
    "login",
    "identity.list",
    "usage.get",
  ]);
  expect(calls[2].workspace).toBe("w");
  fireEvent.click(button("Sign out"));
  await screen.findByLabelText("Email address");
  const revocations = calls.filter((call) => call.action === "session.revoke");
  expect(revocations.map((call) => call.input)).toEqual([{ ID: "local" }]);
  expect(restoreSession(window)).toBeNull();
});

test("reload restores the page and visible tab without loading Overview", async () => {
  const calls = mockGateway({
    "catalog.search": [{ ID: "demo", Name: "Demo preset" }],
  });
  rememberSession(window, { ID: "local" });
  const first = render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(button("Providers"));
  expect(location.hash).toBe("#!/providers");
  fireEvent.click(await screen.findByRole("tab", { name: "Preset catalog" }));
  expect(location.hash).toBe("#!/providers/presets");
  await screen.findByText("Demo preset");
  first.unmount();

  const before = calls.length;
  render(<Console />);
  await screen.findByRole("tab", { name: "Preset catalog", selected: true });
  await screen.findByText("Demo preset");
  expect(calls.slice(before).map((call) => call.action)).toEqual([
    "identity.list",
    "provider.list",
    "catalog.search",
  ]);
  const skip = screen.getByRole("link", { name: "Skip to content" });
  skip.focus();
  fireEvent.click(skip);
  expect(document.activeElement).toBe(
    screen.getByRole("heading", { name: "Providers" }),
  );
  expect(location.hash).toBe("#!/providers/presets");
});

test("Back and Forward restore shortcuts, tabs and multiword pages", async () => {
  mockGateway();
  rememberSession(window, { ID: "local" });
  render(<Console />);
  fireEvent.click(
    await screen.findByRole("button", { name: "Open Playground" }),
  );
  expect(location.hash).toBe("#!/requests/playground");
  fireEvent.click(await screen.findByRole("tab", { name: "Request log" }));
  fireEvent.click(button("Provider keys"));
  expect(location.hash).toBe("#!/provider-keys");
  await screen.findByRole("heading", { name: "Provider keys" });

  window.history.back();
  await screen.findByRole("tab", { name: "Request log", selected: true });
  window.history.back();
  await screen.findByRole("tab", { name: "Playground", selected: true });
  window.history.forward();
  await screen.findByRole("tab", { name: "Request log", selected: true });
  window.history.forward();
  await screen.findByRole("heading", { name: "Provider keys" });
  expect(button("Provider keys").getAttribute("aria-current")).toBe("page");
});

test("a deep link respects current grants and unknown routes fall back safely", async () => {
  mockGateway({
    "identity.list": { ...directory, Permissions: { w: ["view"] } },
  });
  window.history.replaceState(null, "", "#!/requests/playground");
  render(<Console />);
  enter("Email address", "owner@example.org");
  enter("Password", "example password");
  fireEvent.click(button("Sign in"));
  await screen.findByRole("tab", { name: "Request log", selected: true });
  expect(screen.queryByRole("tab", { name: "Playground" })).toBeNull();
  window.location.hash = "#!/unknown";
  await screen.findByText("$0.8125");
});

test("a restored session can inspect records and submit a provider form", async () => {
  const calls = mockGateway({
    "provider.list": [
      {
        Name: "Demo",
        BaseURL: "https://api.example.org/v1",
        Secret: "hidden-value",
        Models: {
          "gpt-5": {
            Status: "healthy",
            SuccessRate: 0.999,
            MeanLatencyMS: 142,
            Attempts: 42,
          },
        },
      },
      { Name: "Second", BaseURL: "https://second.example.org/v1" },
    ],
    "provider.set": { Name: "Local" },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  await screen.findByText("Demo");
  expect(screen.getByText("gpt-5")).toBeTruthy();
  enter("Filter providers", "demo");
  expect(screen.queryByText("Second")).toBeNull();
  fireEvent.click(button("Inspect Demo"));
  expect(screen.getByRole("dialog").textContent).not.toContain("hidden-value");
  fireEvent.click(button("Close"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.click(button("Add mock provider"));
  expect(document.activeElement).toBe(screen.getByLabelText("Name"));
  enter("Name", "Local");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Add mock provider",
    }),
  );
  await screen.findByText("Request ID request-1");
  expect(
    calls.find((call) => call.action === "provider.set")?.input,
  ).toMatchObject({ Name: "Local", CreateOnly: true, Mock: true });
});

test("a pending provider registration locks its draft until the reply arrives", async () => {
  let resolveProvider!: (value: unknown) => void;
  const providerReply = new Promise((resolve) => {
    resolveProvider = resolve;
  });
  const calls = mockGateway({
    "provider.list": [],
    "provider.set": providerReply,
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Add provider" }),
  );
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.change(dialog.getByLabelText("Name"), {
    target: { value: "example" },
  });
  fireEvent.change(dialog.getByLabelText("Base URL"), {
    target: { value: "https://fixture.invalid/" },
  });
  fireEvent.change(
    dialog.getByLabelText("Allowed API paths, comma-separated (optional)"),
    { target: { value: "/v1/chat/completions" } },
  );
  fireEvent.click(dialog.getByRole("button", { name: "Add provider" }));
  await dialog.findByText("Waiting for a response…");

  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  expect(name.value).toBe("example");
  expect(name.readOnly).toBe(true);
  expect(dialog.getByLabelText<HTMLInputElement>("Base URL").readOnly).toBe(
    true,
  );
  expect(
    dialog.getByLabelText<HTMLInputElement>(
      "Allowed API paths, comma-separated (optional)",
    ).readOnly,
  ).toBe(true);
  expect(
    dialog.getByRole<HTMLInputElement>("checkbox", {
      name: /Self-hosted provider/,
    }).disabled,
  ).toBe(true);
  expect(
    dialog.getByRole<HTMLInputElement>("checkbox", {
      name: /Require a provider key/,
    }).disabled,
  ).toBe(true);
  expect(
    dialog.getByRole<HTMLButtonElement>("button", {
      name: "Add provider",
    }).disabled,
  ).toBe(true);
  expect(
    dialog.getByRole<HTMLButtonElement>("button", { name: "Cancel" }).disabled,
  ).toBe(true);

  resolveProvider({ Name: "example" });
  await waitFor(() => expect(dialog.queryByLabelText("Name")).toBeNull());
  expect(calls.filter((call) => call.action === "provider.set")).toEqual([
    {
      action: "provider.set",
      workspace: "w",
      input: {
        Name: "example",
        BaseURL: "https://fixture.invalid/",
        Operations: ["/v1/chat/completions"],
        CreateOnly: true,
      },
    },
  ]);

  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Add provider" }),
  );
  const reopened = within(screen.getByRole("dialog"));
  expect(reopened.getByLabelText<HTMLInputElement>("Name").value).toBe("");
  expect(reopened.getByLabelText<HTMLInputElement>("Base URL").value).toBe("");
  expect(
    reopened.getByLabelText<HTMLInputElement>(
      "Allowed API paths, comma-separated (optional)",
    ).value,
  ).toBe("");
});

test("an unavailable provider registration keeps the request ID without a JSON body", async () => {
  const headers = { "X-Request-ID": "fixture-123" };
  const replies = [
    Response.json({ code: "unavailable" }, { status: 503, headers }),
    new Response("Service unavailable", { status: 503, headers }),
    new Response("", { status: 503, headers }),
  ];
  const total = replies.length;
  const calls = mockGateway({
    "provider.list": [],
    "provider.set": () => replies.shift()!,
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Add provider" }),
  );
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.change(dialog.getByLabelText("Name"), {
    target: { value: "example" },
  });
  fireEvent.change(dialog.getByLabelText("Base URL"), {
    target: { value: "https://fixture.invalid/" },
  });
  for (let attempt = 1; attempt <= total; attempt++) {
    fireEvent.click(dialog.getByRole("button", { name: "Add provider" }));
    await waitFor(() =>
      expect(dialog.getByRole("alert").textContent).toBe(
        "Could not verify the result. Check your connection and the current state before retrying. Request ID fixture-123",
      ),
    );
    expect(calls.filter((call) => call.action === "provider.set")).toHaveLength(
      attempt,
    );
    expect(dialog.getByLabelText<HTMLInputElement>("Name").value).toBe(
      "example",
    );
    expect(
      dialog.getByRole<HTMLButtonElement>("button", { name: "Add provider" })
        .disabled,
    ).toBe(false);
  }
});

test("a preset opens an editable provider draft and saves only the reviewed fields", async () => {
  const paths = ["/v1/messages", "/v1/messages/count_tokens"];
  const calls = mockGateway({
    "catalog.search": [
      {
        ID: "anthropic",
        Name: "Anthropic",
        BaseURL: "https://api.anthropic.com",
        RequiresKey: true,
        Operations: paths,
      },
    ],
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  fireEvent.click(await screen.findByRole("tab", { name: "Preset catalog" }));
  await screen.findByText("https://api.anthropic.com");
  fireEvent.click(button("Use preset for Anthropic"));
  expect(document.activeElement).toBe(screen.getByDisplayValue("anthropic"));
  expect(screen.getByDisplayValue("https://api.anthropic.com")).toBeTruthy();
  expect(screen.getByDisplayValue(paths.join(", "))).toBeTruthy();
  expect(
    screen.getByRole("checkbox", {
      name: /Require a provider key/,
      checked: true,
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("checkbox", {
      name: /Self-hosted provider/,
      checked: false,
    }),
  ).toBeTruthy();
  expect(calls.some((call) => call.action === "provider.set")).toBe(false);
  enter("Name", "claude-team");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Add provider",
    }),
  );
  await waitFor(() =>
    expect(calls.find((call) => call.action === "provider.set")?.input).toEqual(
      {
        Name: "claude-team",
        BaseURL: "https://api.anthropic.com",
        RequiresKey: true,
        Operations: paths,
        CreateOnly: true,
      },
    ),
  );
});

test("catalog listings without defaults never use a discovery URL as an endpoint", async () => {
  mockGateway({
    "catalog.search": [
      {
        ID: "amazon-bedrock",
        Name: "Bedrock",
        Listings: [{ URL: "https://example.org/docs" }],
      },
    ],
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  fireEvent.click(await screen.findByRole("tab", { name: "Preset catalog" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Set up manually for Bedrock" }),
  );
  expect(screen.queryByRole("button", { name: /^Use preset/ })).toBeNull();
  expect(screen.getByDisplayValue("amazon-bedrock")).toBeTruthy();
  expect((screen.getByLabelText("Base URL") as HTMLInputElement).value).toBe(
    "",
  );
  expect(
    screen.getByRole("checkbox", {
      name: /Require a provider key/,
      checked: false,
    }),
  ).toBeTruthy();
});

test("configuration confirmation submits exactly the previewed input", async () => {
  const calls = mockGateway({
    "config.get": { DefaultAlias: "coding-primary", TimeoutSeconds: 60 },
    "config.preview": { Confirmation: "preview-token" },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  fireEvent.click(button("Configuration"));
  fireEvent.click(await screen.findByRole("button", { name: "Preview YAML" }));
  enter("Configuration", "name: demo");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Preview YAML",
    }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "Apply revision" }),
  );
  await waitFor(() =>
    expect(calls.find((call) => call.action === "config.apply")?.input).toEqual(
      { YAML: "name: demo", Confirmation: "preview-token" },
    ),
  );
  expect(screen.queryByRole("button", { name: "Apply revision" })).toBeNull();
});

test("raw JSON views show token settings and hide token text", async () => {
  const route = { Provider: "my-token", Model: "m", BytesPerToken: 4 };
  const alias = { Name: "chat", Routes: [route], Rules: null };
  mockGateway({
    "config.get": {
      Providers: { "my-token": { Kind: "openai", ApiToken: "tok-test-value" } },
      Aliases: { chat: alias },
    },
    "alias.list": [alias],
    "usage.list": [
      { ID: "r1", Price: { BytesPerToken: 4 }, Usage: {}, MicroUSD: 0 },
    ],
    simulate: { Prices: [{ BytesPerToken: 4 }] },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  const navigate = (page: string) =>
    fireEvent.click(within(screen.getByRole("navigation")).getByText(page));
  // The text of each raw JSON block with the given summary.
  const raw = async (summary = "View raw JSON") =>
    (await screen.findByText(summary)).closest("details")?.querySelector("pre")
      ?.textContent ?? "";

  navigate("Configuration");
  const workspace = await raw("Full workspace JSON");
  expect(workspace).toContain('"BytesPerToken": 4');
  expect(JSON.parse(workspace).Providers["my-token"]).toEqual({
    Kind: "openai",
    ApiToken: "••••••",
  });
  expect(document.body.textContent).not.toContain("tok-test-value");

  navigate("Aliases");
  await screen.findByRole("list", { name: "Routes for chat" });
  fireEvent.click(button("Inspect chat"));
  expect(await raw()).toContain('"BytesPerToken": 4');
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Close" }),
  );

  fireEvent.click(button("Simulate chat"));
  enter("Virtual key ID", "vk_1");
  fireEvent.click(button("Simulate routing"));
  expect(await raw("Raw JSON")).toContain('"BytesPerToken": 4');

  navigate("Usage");
  fireEvent.click(await screen.findByRole("tab", { name: /records/i }));
  fireEvent.click(button("Inspect r1"));
  expect(await raw()).toContain('"BytesPerToken": 4');
});

test("the workspace YAML card carries the whole configuration into preview and copy", async () => {
  const config = {
    Providers: {
      local: {
        Name: "local",
        BaseURL: "",
        Mock: true,
        Steps: null,
        Operations: [],
      },
    },
    Aliases: {
      "my-token": {
        Name: "my-token",
        Routes: [{ Provider: "local", Model: "true", BytesPerToken: 4 }],
        Rules: null,
      },
    },
    Policy: { Access: { Providers: [], Models: null }, Secret: "hidden" },
    Keys: {},
    Customers: null,
    Queue: { Priorities: { "123": 1 } },
    DefaultAlias: "my-token",
    TimeoutSeconds: 60,
    ShadowAlias: "",
  };
  const calls = mockGateway({
    "config.get": config,
    "config.preview": { Confirmation: "preview-token" },
  });
  let copied = "";
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: {
      writeText: (text: string) => {
        copied = text;
        return Promise.resolve();
      },
    },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(button("Configuration"));
  const preview = await screen.findByRole("button", {
    name: "Preview changes",
  });
  const shown = preview.closest("article")?.querySelector("pre")?.textContent;
  expect(shown).toBe(
    [
      "Providers:",
      "  local:",
      "    Name: local",
      '    BaseURL: ""',
      "    Mock: true",
      "    Steps: null",
      "    Operations: []",
      "Aliases:",
      "  my-token:",
      "    Name: my-token",
      "    Routes:",
      "      - Provider: local",
      '        Model: "true"',
      "        BytesPerToken: 4",
      "    Rules: null",
      "Policy:",
      "  Access:",
      "    Providers: []",
      "    Models: null",
      '  Secret: "••••••"',
      "Keys: {}",
      "Customers: null",
      "Queue:",
      "  Priorities:",
      '    "123": 1',
      "DefaultAlias: my-token",
      "TimeoutSeconds: 60",
      'ShadowAlias: ""',
    ].join("\n"),
  );
  fireEvent.click(button("Copy YAML"));
  await screen.findByRole("button", { name: "Copied" });
  expect(copied).toBe(shown);
  fireEvent.click(preview);
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Preview YAML",
    }),
  );
  await waitFor(() =>
    expect(
      calls.find((call) => call.action === "config.preview")?.input,
    ).toEqual({ YAML: shown }),
  );
});

test("workspace YAML quotes strings that would not parse back as written", () => {
  expect(
    toYamlPreview({
      "": "",
      a: "null",
      b: "Yes",
      c: "1.5",
      d: "2026-01-01",
      e: "- item",
      f: " padded ",
      g: "line\nbreak\u0085next\u007f",
      h: "plain model/name.v1",
      i: null,
      j: [[], {}, [1, "x:y"]],
    }),
  ).toBe(
    [
      '"": ""',
      'a: "null"',
      'b: "Yes"',
      'c: "1.5"',
      'd: "2026-01-01"',
      'e: "- item"',
      'f: " padded "',
      'g: "line\\nbreak\\u0085next\\u007f"',
      "h: plain model/name.v1",
      "i: null",
      "j:",
      "  - []",
      "  - {}",
      "  - - 1",
      '    - "x:y"',
    ].join("\n"),
  );
});

test("an expired restored session returns to sign-in without exposing server details", async () => {
  mockGateway({
    "identity.list": Response.json(
      { code: "unauthenticated", message: "private details" },
      { status: 401 },
    ),
  });
  rememberSession(window, { ID: "expired" });
  render(<Console />);
  await screen.findByLabelText("Email address");
  expect(screen.getByRole("alert").textContent).toContain(
    "Authentication failed",
  );
  expect(screen.getByRole("alert").textContent).not.toContain(
    "private details",
  );
  expect(restoreSession(window)).toBeNull();
});

test("history restoration discards open forms and reloads the current directory", async () => {
  const calls = mockGateway({
    "config.get": { DefaultAlias: "coding-primary" },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(button("Configuration"));
  fireEvent.click(await screen.findByRole("button", { name: "Preview YAML" }));
  enter("Configuration", "private input");
  fireEvent(window, new Event("pagehide"));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(restoreSession(window)).toEqual({ ID: "local" });
  const before = calls.length;
  fireEvent(window, Object.assign(new Event("pageshow"), { persisted: true }));
  await screen.findByRole("button", { name: "Preview YAML" });
  expect(calls.slice(before, before + 2).map((call) => call.action)).toEqual([
    "identity.list",
    "config.get",
  ]);
  expect(screen.queryByDisplayValue("private input")).toBeNull();
});

test("personal actions remain available without a workspace and self-revocation signs out", async () => {
  mockGateway({
    "identity.list": { ...directory, Workspaces: [], Permissions: {} },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText(/No workspace selected/);
  fireEvent.click(
    within(screen.getByRole("navigation")).getByRole("button", {
      name: "Access",
    }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "Revoke session" }),
  );
  enter("Session ID", "local");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Revoke session",
    }),
  );
  await screen.findByLabelText("Email address");
  expect(restoreSession(window)).toBeNull();
});

test("self-hosted scope creation sends only the name and parent ID", async () => {
  const calls = mockGateway();
  rememberSession(window, { ID: "local" });
  window.history.replaceState(
    null,
    "",
    window.location.pathname + "#!/access/scopes",
  );
  render(<Console />);
  await screen.findByRole("button", { name: "+ Create team" });

  fireEvent.click(await screen.findByRole("button", { name: "+ Create team" }));
  let form = within(screen.getByRole("dialog", { name: "Create team" }));
  fireEvent.change(form.getByLabelText("Name"), {
    target: { value: "Self-hosted team" },
  });
  fireEvent.click(form.getByRole("button", { name: "Create team" }));
  await waitFor(() =>
    expect(calls.find((call) => call.action === "team.create")?.input).toEqual({
      Name: "Self-hosted team",
      Organization: "org-1",
    }),
  );

  fireEvent.click(
    await screen.findByRole("button", { name: "+ Create workspace" }),
  );
  form = within(screen.getByRole("dialog", { name: "Create workspace" }));
  fireEvent.change(form.getByLabelText("Name"), {
    target: { value: "Self-hosted workspace" },
  });
  fireEvent.click(form.getByRole("button", { name: "Create workspace" }));
  await waitFor(() =>
    expect(
      calls.find((call) => call.action === "workspace.create")?.input,
    ).toEqual({ Name: "Self-hosted workspace", Team: "team-1" }),
  );
});

test("grouped navigation covers every page and overview setup and copy work", async () => {
  mockGateway({ "provider.list": [] });
  const writeText = rs.fn(async () => {});
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  const nav = screen.getByRole("navigation", { name: "Workspace" });
  for (const name of Object.keys(pages)) {
    expect(within(nav).getByRole("button", { name })).toBeTruthy();
  }
  fireEvent.click(button("Copy"));
  await screen.findByRole("button", { name: "Copied" });
  expect(writeText).toHaveBeenCalledWith(location.origin + "/v1");
  // The tile shows its hint only after its own provider.list request settles,
  // which can follow the usage total.
  fireEvent.click(
    await screen.findByRole("button", {
      name: /Providers.*Register model endpoints/,
    }),
  );
  await screen.findByText("No records yet");
});

test("policies mask secrets and virtual key issuance exposes one-time copy control", async () => {
  mockGateway({
    "policy.get": {
      Secret: "top-secret",
      Limits: { Budget: 1000000, RPM: 60 },
      Direct: {
        Guard: {
          Rules: null,
          AllowNames: null,
          DenyNames: null,
          AllowTypes: null,
          DenyTypes: null,
        },
      },
      Effective: { Models: ["coding-primary"], Providers: ["openai"] },
      Rules: [{ Name: "default", Secret: "nested-secret", Enabled: true }],
    },
    "key.list": [],
    "key.issue": { ID: "key-1", Token: "gw-one-time-token" },
  });
  const writeText = rs.fn(async () => {});
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(button("Policies"));
  await screen.findByText("Effective limits");
  expect(document.body.textContent).not.toContain("top-secret");
  expect(document.body.textContent).not.toContain("nested-secret");
  fireEvent.click(button("Virtual keys"));
  fireEvent.click(
    await screen.findByRole("button", { name: "Issue virtual key" }),
  );
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }),
  );
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.click(button("Issue virtual key"));
  enter("Name", "ci-runner");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Issue virtual key",
    }),
  );
  await screen.findByText("Copy your token now");
  const dialog = screen.getByRole("dialog");
  fireEvent.click(within(dialog).getByRole("button", { name: "Copy" }));
  await within(dialog).findByRole("button", { name: "Copied" });
  expect(writeText).toHaveBeenCalledWith("gw-one-time-token");
});

async function openIssuedToken() {
  fireEvent.click(button("Virtual keys"));
  fireEvent.click(
    await screen.findByRole("button", { name: "Issue virtual key" }),
  );
  enter("Name", "ci-runner");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Issue virtual key",
    }),
  );
  await screen.findByText("Copy your token now");
  return screen.getByRole("dialog");
}

test("virtual key forms send an explicit empty grant list apart from an omitted list", async () => {
  const failed = () => Response.json({ code: "internal" }, { status: 500 });
  const calls = mockGateway({
    "key.list": [
      {
        ID: "key-1",
        Name: "ci-key",
        Owner: "owner",
        Versions: [{ ID: "v1" }],
      },
    ],
    "key.issue": failed,
    "key.update": failed,
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(button("Virtual keys"));

  const dialog = () => within(screen.getByRole("dialog"));
  const sent = (action: string) =>
    calls.filter((call) => call.action === action).map((call) => call.input);
  const change = (label: RegExp, value: string) =>
    fireEvent.change(dialog().getByLabelText(label), { target: { value } });
  const submit = async (action: "key.issue" | "key.update", name: string) => {
    const before = sent(action).length;
    fireEvent.click(dialog().getByRole("button", { name }));
    await waitFor(() => expect(sent(action).length).toBe(before + 1));
    await waitFor(() =>
      expect(
        (dialog().getByRole("button", { name }) as HTMLButtonElement).disabled,
      ).toBe(false),
    );
    return sent(action).at(-1)!;
  };

  fireEvent.click(
    await screen.findByRole("button", { name: "Issue virtual key" }),
  );
  change(/^Name/, "issued-key");
  expect(await submit("key.issue", "Issue virtual key")).toEqual({
    Name: "issued-key",
  });
  change(/^Models, comma-separated/, "[]");
  expect(await submit("key.issue", "Issue virtual key")).toEqual({
    Name: "issued-key",
    Models: [],
  });
  change(/^Models, comma-separated/, "");
  change(/^Providers, comma-separated/, "[]");
  expect(await submit("key.issue", "Issue virtual key")).toEqual({
    Name: "issued-key",
    Providers: [],
  });
  const issueCount = sent("key.issue").length;
  change(/^Models, comma-separated/, "fast, ");
  fireEvent.click(dialog().getByRole("button", { name: "Issue virtual key" }));
  expect((await dialog().findByRole("alert")).textContent).toContain(
    "Remove empty entries in Models, comma-separated",
  );
  expect(sent("key.issue")).toHaveLength(issueCount);
  fireEvent.click(dialog().getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  fireEvent.click(
    await screen.findByRole("button", { name: "Edit ci-key (key-1)" }),
  );
  expect(await submit("key.update", "Change key limits")).toEqual({
    KeyID: "key-1",
  });
  change(/^Models, comma-separated/, "[]");
  expect(await submit("key.update", "Change key limits")).toEqual({
    KeyID: "key-1",
    Models: [],
  });
  change(/^Models, comma-separated/, "");
  change(/^Providers, comma-separated/, "[]");
  expect(await submit("key.update", "Change key limits")).toEqual({
    KeyID: "key-1",
    Providers: [],
  });
  const updateCount = sent("key.update").length;
  change(/^Providers, comma-separated/, "openai,");
  fireEvent.click(dialog().getByRole("button", { name: "Change key limits" }));
  expect((await dialog().findByRole("alert")).textContent).toContain(
    "Remove empty entries in Providers, comma-separated",
  );
  expect(sent("key.update")).toHaveLength(updateCount);
});

test("a pending key issuance survives native dismissal and refreshes after showing its token", async () => {
  let resolveIssue!: (response: Response) => void;
  const issue = new Promise<Response>((resolve) => {
    resolveIssue = resolve;
  });
  const calls = mockGateway({ "key.issue": issue });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/virtual-keys");
  render(<Console />);
  fireEvent.click(
    await screen.findByRole("button", { name: "Issue virtual key" }),
  );
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  const close = within(dialog).getByRole<HTMLButtonElement>("button", {
    name: "Close",
  });
  enter("Name", "ci-runner");
  fireEvent.submit(screen.getByLabelText("Name").closest("form")!);
  expect(close.disabled).toBe(true);
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(
    false,
  );
  dialog.close();
  await waitFor(() => expect(dialog.open).toBe(true));

  resolveIssue(
    Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify({ ID: "key-1", Token: "gw-one-time-token" }),
    }),
  );
  await within(dialog).findByText("gw-one-time-token");
  await waitFor(() =>
    expect(calls.filter(({ action }) => action === "key.list")).toHaveLength(2),
  );
  expect(close.disabled).toBe(false);
  fireEvent.click(close);
  await waitFor(() => expect(dialog.isConnected).toBe(false));
});

test("copy controls report failure instead of success when clipboard is unavailable", async () => {
  mockGateway({
    "key.list": [],
    "key.issue": { ID: "key-1", Token: "gw-one-time-token" },
  });
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: undefined,
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(button("Copy"));
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Select and copy the endpoint manually.",
  );
  expect(screen.queryByRole("button", { name: "Copied" })).toBeNull();
  const dialog = await openIssuedToken();
  fireEvent.click(within(dialog).getByRole("button", { name: "Copy" }));
  expect((await within(dialog).findByRole("alert")).textContent).toContain(
    "Select and copy the token manually.",
  );
  expect(within(dialog).queryByRole("button", { name: "Copied" })).toBeNull();
});

test("starting another endpoint copy clears the previous copied result until it settles", async () => {
  mockGateway({ "provider.list": [] });
  let rejectPending: ((reason: Error) => void) | undefined;
  let writeCount = 0;
  const writeText = rs.fn(() => {
    writeCount += 1;
    if (writeCount === 1) return Promise.resolve();
    // The gateway tsconfig targets ES2023, which has no Promise.withResolvers.
    return new Promise<void>((_, reject) => {
      rejectPending = reject;
    });
  });
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");

  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  fireEvent.click(button("Copy"));
  await act(async () => {
    await Promise.resolve();
  });
  expect(button("Copied")).toBeTruthy();
  expect(writeText).toHaveBeenCalledWith(location.origin + "/v1");

  fireEvent.click(button("Copied"));
  expect(screen.queryByRole("button", { name: "Copied" })).toBeNull();
  expect(writeText).toHaveBeenCalledTimes(2);

  await act(async () => {
    rs.advanceTimersByTime(2100);
    await Promise.resolve();
  });
  expect(screen.queryByRole("button", { name: "Copied" })).toBeNull();

  await act(async () => {
    rejectPending?.(new Error("denied"));
    await Promise.resolve();
  });
  expect(screen.getByRole("alert").textContent).toContain(
    "Select and copy the endpoint manually.",
  );
  expect(screen.queryByRole("button", { name: "Copied" })).toBeNull();
});

test("copy controls report failure instead of success when the clipboard write rejects", async () => {
  mockGateway({
    "key.list": [],
    "key.issue": { ID: "key-1", Token: "gw-one-time-token" },
  });
  const writeText = rs.fn(async () => {
    throw new Error("denied");
  });
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  const dialog = await openIssuedToken();
  // The copy control is idle, so only the rejection can show the alert.
  expect(within(dialog).queryByRole("alert")).toBeNull();
  fireEvent.click(within(dialog).getByRole("button", { name: "Copy" }));
  expect((await within(dialog).findByRole("alert")).textContent).toContain(
    "Select and copy the token manually.",
  );
  expect(writeText).toHaveBeenCalledTimes(1);
  expect(within(dialog).queryByRole("button", { name: "Copied" })).toBeNull();
});

test("redesigned Models multi-select comparison, Requests trace waterfall, and Health services work end-to-end", async () => {
  const calls = mockGateway({
    "model.list": [
      {
        Provider: "openai",
        ID: "gpt-5",
        Context: 128000,
        InputUSD: "0.0000025",
        OutputUSD: "0.00001",
        Features: ["tools", "vision"],
        Stale: false,
      },
      {
        Provider: "anthropic",
        ID: "claude-sonnet-4",
        Context: 200000,
        InputUSD: "0.000003",
        OutputUSD: "0.000015",
        Features: ["tools"],
        Stale: false,
      },
    ],
    "model.compare": [
      { Provider: "openai", ID: "gpt-5", Context: 128000 },
      { Provider: "anthropic", ID: "claude-sonnet-4", Context: 200000 },
    ],
    "request.list": [
      {
        ID: "req_1",
        Alias: "coding-primary",
        Model: "gpt-5",
        Provider: "openai",
        Status: "200",
        DurationMS: 1420,
        MicroUSD: 4200,
        Attempts: [
          {
            Provider: "anthropic",
            Model: "claude-sonnet-4",
            Status: 429,
            DurationMS: 180,
            Reason: "rate_limited",
          },
          {
            Provider: "openai",
            Model: "gpt-5",
            Status: 200,
            DurationMS: 1240,
          },
        ],
      },
    ],
    "request.get": {
      ID: "req_1",
      Alias: "coding-primary",
      Model: "gpt-5",
      Provider: "openai",
      Status: "200",
      FirstMS: 310,
      DurationMS: 1420,
      MicroUSD: 4200,
      Tokens: 1284,
      Attempts: [
        {
          Provider: "anthropic",
          Model: "claude-sonnet-4",
          Status: 429,
          DurationMS: 180,
          Reason: "rate_limited",
        },
        {
          Provider: "openai",
          Model: "gpt-5",
          Status: 200,
          DurationMS: 1240,
        },
      ],
    },
    "status.get": [
      {
        Provider: "openai",
        Model: "gpt-5",
        Health: "healthy",
        Updated: new Date().toISOString(),
        Availability: { [new Date().toISOString().slice(0, 10)]: 99.98 },
      },
    ],
  });

  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");

  // Models multi-select compare without JSON typing
  fireEvent.click(within(screen.getByRole("navigation")).getByText("Models"));
  await screen.findByText("gpt-5");
  fireEvent.click(
    screen.getByLabelText("Select gpt-5 from openai for comparison"),
  );
  fireEvent.click(
    screen.getByLabelText(
      "Select claude-sonnet-4 from anthropic for comparison",
    ),
  );
  fireEvent.click(button("Compare selected (2)"));
  await screen.findByText("Request ID request-1");
  expect(calls.find((call) => call.action === "model.compare")?.input).toEqual({
    Models: [
      { Provider: "openai", ID: "gpt-5" },
      { Provider: "anthropic", ID: "claude-sonnet-4" },
    ],
  });
  fireEvent.click(button("Close"));

  // Requests live trace inspector
  fireEvent.click(within(screen.getByRole("navigation")).getByText("Requests"));
  await screen.findByText("req_1");
  fireEvent.click(button("Inspect req_1"));
  await screen.findByText("TTFT 310 ms");
  expect(screen.getByText("Attempts (2)")).toBeTruthy();

  // Health renders structured service cards instead of "0" indexed cards
  fireEvent.click(within(screen.getByRole("navigation")).getByText("Health"));
  await screen.findByText("openai / gpt-5");
  expect(screen.getByText("Healthy")).toBeTruthy();
});

const traceEvent = {
  RunID: "run-1",
  Kind: "attempt",
  RequestID: "req-1",
  At: "2026-01-01T00:00:00Z",
  DurationMS: 12,
};

function toolCall(overrides: Values) {
  return {
    RunID: "run-1",
    RequestID: "req-1",
    CallID: "call-1",
    Name: "shell",
    Rule: "",
    Outcome: "success",
    DurationMS: 5,
    At: "2026-01-01T00:00:01Z",
    ...overrides,
  };
}

async function openRunTrace(trace: Values) {
  const runs = [{ ID: "run-1", KeyID: "key-1" }];
  mockGateway({ "run.list": runs, "run.get": { Runs: runs, ...trace } });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/agent-runs");
  render(<Console />);
  await screen.findByRole("heading", { name: "Run tree" });
}

// The Raw JSON block repeats every trace value, so look outside it.
function visibleTrace(text: string | RegExp) {
  return screen.queryAllByText(text, { ignore: "script, style, pre" });
}

function toolEntry(name: string) {
  const section = screen.getByRole("region", { name: "Tool calls" });
  return within(section)
    .getByText(name)
    .closest<HTMLElement>(".timeline-item")!;
}

test("the run trace shows blocked, failed and successful tool calls", async () => {
  await openRunTrace({
    Timeline: [traceEvent],
    Tools: [
      toolCall({ Outcome: "blocked", Rule: "no-network" }),
      toolCall({ CallID: "call-2", Name: "fetch", Outcome: "failed" }),
      toolCall({ CallID: "call-3", Name: "read", DurationMS: 7 }),
    ],
  });

  const blocked = toolEntry("shell");
  expect(within(blocked).getByText("blocked")).toBeTruthy();
  expect(within(blocked).getByText("rule: no-network")).toBeTruthy();
  expect(within(blocked).getByText("5 ms")).toBeTruthy();
  expect(within(blocked).getByText("Run run-1")).toBeTruthy();
  expect(blocked.classList.contains("timeline-item-danger")).toBe(true);

  const failed = toolEntry("fetch");
  expect(within(failed).getByText("failed")).toBeTruthy();
  expect(within(failed).queryByText(/rule:/)).toBeNull();

  const succeeded = toolEntry("read");
  expect(within(succeeded).getByText("success")).toBeTruthy();
  expect(within(succeeded).getByText("7 ms")).toBeTruthy();
  expect(succeeded.classList.contains("timeline-item-danger")).toBe(false);
  fireEvent.click(within(succeeded).getByRole("button", { name: "req-1 →" }));
  expect(location.hash).toBe("#!/requests/log");
});

test("the run trace attributes a tool call to the child run that reported it", async () => {
  await openRunTrace({
    Runs: [
      { ID: "run-1", KeyID: "key-1" },
      { ID: "run-child", ParentID: "run-1", KeyID: "key-1" },
    ],
    Timeline: [{ ...traceEvent, RunID: "run-child" }],
    Tools: [toolCall({ RunID: "run-child" })],
  });

  const entry = toolEntry("shell");
  expect(within(entry).getByText("Run run-child")).toBeTruthy();
  expect(within(entry).queryByText("Run run-1")).toBeNull();
});

test("a run trace without tool calls keeps only the request timeline", async () => {
  await openRunTrace({ Timeline: [traceEvent], Tools: null });

  expect(visibleTrace("attempt")).toHaveLength(1);
  expect(button("req-1 →")).toBeTruthy();
  expect(screen.queryByRole("heading", { name: "Tool calls" })).toBeNull();
});

test("an empty run trace still reports that no timeline events exist", async () => {
  await openRunTrace({ Timeline: [], Tools: [] });

  expect(screen.getByText("No timeline events recorded.")).toBeTruthy();
  expect(screen.queryByRole("heading", { name: "Tool calls" })).toBeNull();
});

test("unified suite shell renders top bar brand, actor chip, sign-in highlights, and overview readiness badge", async () => {
  mockGateway({
    "provider.list": [{ Name: "openai", BaseURL: "https://api.openai.com/v1" }],
    "credential.list": [{ ID: "cred-1", Provider: "openai" }],
    "alias.list": [{ Name: "coding-primary", Routes: [{ Model: "large" }] }],
    "key.list": [{ ID: "key-1", Name: "prod", Versions: [{ ID: "v1" }] }],
  });

  // Sign-in view shows minimal top bar with Delino / Gateway lockup and local highlights
  const signInView = render(<Console />);
  const signInBanner = screen.getByRole("banner");
  expect(within(signInBanner).getByText("Delino")).toBeTruthy();
  expect(within(signInBanner).getByText("Gateway")).toBeTruthy();
  expect(within(signInBanner).getByText("Self-hosted")).toBeTruthy();
  expect(within(signInBanner).getByText("Apache-2.0")).toBeTruthy();
  expect(screen.getByText("Local credentials")).toBeTruthy();
  expect(screen.getByText("Zero prompt storage")).toBeTruthy();
  signInView.unmount();

  // Signed-in workspace renders unified top bar with actor chip and overview readiness badge
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  const topbar = screen.getByRole("banner");
  expect(within(topbar).getByText("Delino")).toBeTruthy();
  expect(within(topbar).getByText("Gateway")).toBeTruthy();
  expect(within(topbar).getByText("owner@example.org")).toBeTruthy();
  expect(within(topbar).getByText("Owner")).toBeTruthy();
  expect(within(topbar).getByLabelText("Workspace")).toBeTruthy();
  await screen.findByText("5 / 6 ready");
});

const storedAlias = {
  Name: "chat",
  LocalOnly: true,
  Strategy: "cost",
  Rules: [
    {
      Name: "code",
      Task: "code",
      Model: "small",
      Keywords: null,
      MinComplexity: 0,
    },
  ],
  Routes: ["large", "small"].map((Model, index) => ({
    Provider: "local",
    Key: "",
    Model,
    Version: `v${index}`,
    Region: "kr",
    Features: ["tools"],
    Context: 8192,
    Priority: index,
    KeyPriority: index + 1,
    Weight: index + 2,
    TimeoutSeconds: 30,
    RetentionDays: index,
    Free: false,
    InputUSD: "0.1",
    OutputUSD: "0.2",
    CachedUSD: "0.01",
    CacheWriteUSD: "0.12",
    Tiers: [{ AboveInput: 1000, InputUSD: "0.2" }],
    ReasoningUSD: "0.02",
    ImageUSD: "0.03",
    AudioSecondUSD: "0.04",
    VideoSecondUSD: "0.05",
    ExpectedOutput: 100,
    BytesPerToken: 4,
  })),
};

async function openAliasDialog(
  action: string,
  stored: Values = storedAlias,
  save: MockResponse = {},
) {
  const calls = mockGateway({
    "alias.list": [stored],
    "alias.set": save,
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(within(screen.getByRole("navigation")).getByText("Aliases"));
  await screen.findByRole("list", { name: "Routes for chat" });
  fireEvent.click(button(action === "Edit" ? "Edit chat" : action));
  const dialog = within(screen.getByRole("dialog"));
  return {
    dialog,
    async submit() {
      fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
      await waitFor(() =>
        expect(calls.some((call) => call.action === "alias.set")).toBe(true),
      );
      return calls.find((call) => call.action === "alias.set")?.input;
    },
    calls,
  };
}

test("editing an alias keeps the settings that the form does not show", async () => {
  const { dialog, submit } = await openAliasDialog("Edit");
  const [primary] = dialog.getAllByLabelText("Upstream model");
  fireEvent.change(primary, { target: { value: "larger" } });
  const [first, second] = storedAlias.Routes;
  const { Key: _firstKey, ...expectedFirst } = first;
  const { Key: _secondKey, ...expectedSecond } = second;
  expect(await submit()).toEqual({
    ...storedAlias,
    Routes: [{ ...expectedFirst, Model: "larger" }, expectedSecond].map(
      ({ Free: _free, ...route }) => route,
    ),
  });
});

test("editing an alias keeps a stored feature that contains a comma", async () => {
  const features = ["foo,bar", "abc"];
  const { dialog, submit } = await openAliasDialog("Edit", {
    ...storedAlias,
    Routes: storedAlias.Routes.map((route) => ({
      ...route,
      Features: features,
    })),
  });
  const [primary] = dialog.getAllByLabelText("Upstream model");
  fireEvent.change(primary, { target: { value: "larger" } });
  const routes = (await submit())?.Routes as Values[];
  expect(routes.map((route) => route.Features)).toEqual([features, features]);
});

test("editing an alias keeps an untouched explicit empty features list", async () => {
  const { dialog, submit } = await openAliasDialog("Edit", {
    ...storedAlias,
    Rules: [],
    Routes: [{ ...storedAlias.Routes[0], Features: [] }],
  });
  fireEvent.change(dialog.getByLabelText("Context limit in tokens"), {
    target: { value: "8193" },
  });
  const routes = (await submit())?.Routes as Values[];
  expect(routes[0].Features).toEqual([]);
});

test("editing an alias keeps untouched features that contain a comma", async () => {
  const features = ["tools,vision", "streaming"];
  const { dialog, submit } = await openAliasDialog("Edit", {
    ...storedAlias,
    Rules: [],
    Routes: [{ ...storedAlias.Routes[0], Features: features }],
  });
  fireEvent.change(dialog.getByLabelText("Context limit in tokens"), {
    target: { value: "8193" },
  });
  const routes = (await submit())?.Routes as Values[];
  expect(routes[0].Features).toEqual(features);
});

test("editing the features text of a route replaces its stored features", async () => {
  const { dialog, submit } = await openAliasDialog("Edit", {
    ...storedAlias,
    Routes: storedAlias.Routes.map((route) => ({
      ...route,
      Features: ["foo,bar", "abc"],
    })),
  });
  const [primary] = dialog.getAllByLabelText(
    "Features, comma-separated (optional)",
  );
  fireEvent.change(primary, { target: { value: "foo, bar" } });
  const routes = (await submit())?.Routes as Values[];
  expect(routes.map((route) => route.Features)).toEqual([
    ["foo", "bar"],
    ["foo,bar", "abc"],
  ]);
});

test("marking a reordered paid route as free drops its visible and hidden rates", async () => {
  const { dialog, submit } = await openAliasDialog("Edit");
  fireEvent.click(dialog.getByRole("button", { name: "Move down" }));
  const [fallbackFree] = dialog
    .getAllByRole("checkbox", { name: /This model is free/ })
    .slice(1);
  fireEvent.click(fallbackFree);
  const routes = (await submit())?.Routes as Values[];
  expect(routes[0]).toMatchObject({
    Model: "small",
    Weight: 3,
    InputUSD: "0.1",
    OutputUSD: "0.2",
    CachedUSD: "0.01",
  });
  expect(routes[1]).toMatchObject({ Model: "large", Weight: 2, Free: true });
  for (const rate of [
    "InputUSD",
    "OutputUSD",
    "CachedUSD",
    "CacheWriteUSD",
    "Tiers",
    "ReasoningUSD",
    "ImageUSD",
    "AudioSecondUSD",
    "VideoSecondUSD",
  ]) {
    expect(routes[1]).not.toHaveProperty(rate);
  }
});

test("toggling a route back to paid restores its draft token rates", async () => {
  const { dialog, submit } = await openAliasDialog("Edit");
  const [free] = dialog.getAllByRole("checkbox", {
    name: /This model is free/,
  });
  const [input] = dialog.getAllByLabelText<HTMLInputElement>(
    "Input USD per token (optional)",
  );
  const [output] = dialog.getAllByLabelText<HTMLInputElement>(
    "Output USD per token (optional)",
  );
  fireEvent.change(input, { target: { value: "0.3" } });
  fireEvent.click(free);
  expect(input.disabled).toBe(true);
  expect(output.disabled).toBe(true);
  expect(input.value).toBe("");
  expect(output.value).toBe("");

  fireEvent.click(free);
  expect(input.disabled).toBe(false);
  expect(output.disabled).toBe(false);
  expect(input.value).toBe("0.3");
  expect(output.value).toBe("0.2");
  const [route] = (await submit())?.Routes as Values[];
  expect(route).toMatchObject({ InputUSD: "0.3", OutputUSD: "0.2" });
  expect(route).not.toHaveProperty("Free");
});

test("editing a free alias route keeps zero-valued hidden rates and tiers", async () => {
  const {
    InputUSD: _input,
    OutputUSD: _output,
    CachedUSD: _cached,
    CacheWriteUSD: _cacheWrite,
    Tiers: _tiers,
    ReasoningUSD: _reasoning,
    ImageUSD: _image,
    AudioSecondUSD: _audio,
    VideoSecondUSD: _video,
    ...base
  } = storedAlias.Routes[0];
  const zeroRates = {
    CachedUSD: "0",
    Tiers: [{ AboveInput: 1000, InputUSD: "0", OutputUSD: "0" }],
  };
  const { dialog, submit } = await openAliasDialog(
    "Edit",
    {
      ...storedAlias,
      Rules: [],
      Routes: [
        { ...base, ...zeroRates, Free: true },
        {
          ...base,
          ...zeroRates,
          Model: "small",
          Priority: 1,
          KeyPriority: 2,
          Free: false,
        },
      ],
    },
    Response.json(
      { code: "invalid_argument", requestId: "req-zero-tier", details: [] },
      { status: 400 },
    ),
  );
  const [primary] = dialog.getAllByLabelText("Upstream model");
  fireEvent.change(primary, { target: { value: "larger" } });
  const routes = (await submit())?.Routes as Values[];
  expect(routes[0]).toMatchObject({
    Model: "larger",
    Free: true,
    ...zeroRates,
  });
  expect(routes[1]).toMatchObject({ Model: "small", ...zeroRates });
  expect(routes[1]).not.toHaveProperty("Free");
});

test("an edit that leaves a routing rule without its model is not submitted", async () => {
  const { dialog, calls } = await openAliasDialog("Edit");
  const fallback = dialog.getAllByLabelText("Upstream model")[1];
  fireEvent.change(fallback, { target: { value: "other" } });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(dialog.getByRole("alert").textContent).toBe(
    "Routing rule code prefers model small. Keep a route with that model.",
  );
  expect(calls.some((call) => call.action === "alias.set")).toBe(false);
});

test("an alias route can name a pool and keeps its stored settings", async () => {
  const pooled = {
    Provider: "",
    Key: "",
    Version: "",
    Region: "",
    Pool: "plans",
    Model: "glm",
    Features: null,
    Context: 0,
    Priority: 2,
    KeyPriority: 0,
    Weight: 0,
    TimeoutSeconds: 30,
    RetentionDays: null,
    Free: false,
    InputUSD: "0.1",
    OutputUSD: "0.2",
    CachedUSD: "0.01",
  };
  const { dialog, submit } = await openAliasDialog("Edit", {
    Name: "chat",
    Strategy: "",
    Routes: [pooled, storedAlias.Routes[1]],
  });
  const targets = dialog.getAllByLabelText("Route to") as HTMLSelectElement[];
  expect(targets.map((target) => target.value)).toEqual(["Pool", "Provider"]);
  expect((dialog.getByLabelText("Pool name") as HTMLInputElement).value).toBe(
    "plans",
  );
  // The second route moves from a provider to the pool.
  fireEvent.change(targets[1], { target: { value: "Pool" } });
  expect(dialog.queryByLabelText("Provider name")).toBeNull();
  expect(dialog.queryByLabelText("Provider key name (optional)")).toBeNull();
  fireEvent.change(dialog.getAllByLabelText("Pool name")[1], {
    target: { value: "spare" },
  });
  const [first, second] = (await submit())?.Routes as Values[];
  expect(first).toEqual({
    Pool: "plans",
    Model: "glm",
    Context: 0,
    Priority: 2,
    TimeoutSeconds: 30,
    InputUSD: "0.1",
    OutputUSD: "0.2",
    CachedUSD: "0.01",
  });
  expect(second).toMatchObject({
    Pool: "spare",
    Model: "small",
    Context: 0,
    Priority: 1,
    TimeoutSeconds: 30,
    Features: ["tools"],
  });
  for (const field of [
    "Provider",
    "Key",
    "Version",
    "Region",
    "RetentionDays",
    "KeyPriority",
    "Weight",
  ])
    expect(second).not.toHaveProperty(field);
});

test("switching an alias route to a pool and back keeps its stored zero context", async () => {
  const { dialog, submit } = await openAliasDialog(
    "Edit",
    {
      ...storedAlias,
      Routes: [{ ...storedAlias.Routes[0], Context: 0 }, storedAlias.Routes[1]],
    },
    Response.json(
      {
        code: "invalid_argument",
        requestId: "req-route-context",
        details: [
          {
            debug: {
              field: "/Routes/0/Model",
              message: "This model is unavailable.",
            },
          },
        ],
      },
      { status: 400 },
    ),
  );
  const target = dialog.getAllByLabelText("Route to")[0] as HTMLSelectElement;

  expect(
    (dialog.getAllByLabelText(/Context limit/)[0] as HTMLInputElement).value,
  ).toBe("0");
  fireEvent.change(target, { target: { value: "Pool" } });
  expect(
    (dialog.getAllByLabelText(/Context limit/)[0] as HTMLInputElement).value,
  ).toBe("0");
  fireEvent.change(target, { target: { value: "Provider" } });
  expect(
    (dialog.getAllByLabelText(/Context limit/)[0] as HTMLInputElement).value,
  ).toBe("0");

  fireEvent.change(dialog.getAllByLabelText("Upstream model")[0], {
    target: { value: "larger" },
  });
  const submitted = await submit();
  expect((submitted?.Routes as Values[])[0]).toMatchObject({
    Provider: "local",
    Model: "larger",
    Context: 0,
  });
});

test("a pool route needs the name of a pool", async () => {
  const { dialog, calls } = await openAliasDialog("Bind alias");
  fireEvent.change(dialog.getByLabelText("Alias name"), {
    target: { value: "fresh" },
  });
  fireEvent.change(dialog.getByLabelText("Route to"), {
    target: { value: "Pool" },
  });
  fireEvent.change(dialog.getByLabelText("Upstream model"), {
    target: { value: "small" },
  });
  fireEvent.submit(dialog.getByLabelText("Alias name").closest("form")!);
  expect(dialog.getByRole("alert").textContent).toBe(
    "Route 1 requires both Pool and Upstream model.",
  );
  expect(calls.some((call) => call.action === "alias.set")).toBe(false);
});

test("a local-only alias explains its restriction and keeps account pools unavailable", async () => {
  const { dialog, calls } = await openAliasDialog("Edit");
  expect(
    dialog.getByText(
      "This alias is local only, so its routes can use only self-hosted or mock providers. Account pools are not available.",
    ),
  ).toBeTruthy();
  const target = dialog.getAllByLabelText("Route to")[0] as HTMLSelectElement;
  const accountPool = within(target).getByRole("option", {
    name: "Account pool",
  }) as HTMLOptionElement;
  expect(accountPool.disabled).toBe(true);
  fireEvent.change(target, { target: { value: "Pool" } });
  expect(target.value).toBe("Provider");
  expect(dialog.queryByLabelText("Pool name")).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  await waitFor(() =>
    expect(calls.some((call) => call.action === "alias.set")).toBe(true),
  );
  const input = calls.find((call) => call.action === "alias.set")!.input;
  expect(input).toMatchObject({ Name: "chat", LocalOnly: true });
  expect((input.Routes as Values[])[0]).toMatchObject({
    Provider: "local",
    Model: "large",
  });
  expect((input.Routes as Values[])[0]).not.toHaveProperty("Pool");
});

test("a local-only alias blocks a stored account pool route before submission", async () => {
  const { dialog, calls } = await openAliasDialog("Edit", {
    ...storedAlias,
    Rules: [],
    Routes: [{ Pool: "pool1", Model: "large", Context: 0 }],
  });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(dialog.getByRole("alert").textContent).toBe(
    "Route 1 cannot use an account pool because this alias is local only. Choose “Provider” in “Route to”.",
  );
  expect(calls.some((call) => call.action === "alias.set")).toBe(false);
});

test.each([
  {
    field: "Provider",
    message: "This provider does not exist in the workspace.",
    survivesRetarget: false,
  },
  {
    field: "Model",
    message: "This model is unavailable.",
    survivesRetarget: true,
  },
])(
  "alias validation for $field after switching to an account pool",
  async ({ field, message, survivesRetarget }) => {
    const { dialog, calls } = await openAliasDialog(
      "Bind alias",
      storedAlias,
      Response.json(
        {
          code: "invalid_argument",
          requestId: "req-invalid-alias",
          details: [{ debug: { field: `/Routes/0/${field}`, message } }],
        },
        { status: 400 },
      ),
    );
    enter("Alias name", "fresh");
    enter("Provider name", "local");
    enter("Upstream model", "small");
    const bind = dialog.getByRole("button", { name: "Bind alias" });
    fireEvent.click(bind);
    const serverError = `${message} (/Routes/0/${field}) Request ID req-invalid-alias`;
    expect((await dialog.findByRole("alert")).textContent).toBe(serverError);

    enter("Route to", "Pool");
    expect(dialog.queryByLabelText("Provider name")).toBeNull();
    expect(dialog.queryByText(serverError) !== null).toBe(survivesRetarget);
    enter("Pool name", "plans");
    enter("Features, comma-separated (optional)", "a,,b");
    fireEvent.click(bind);

    expect(
      dialog.getAllByRole("alert").map((alert) => alert.textContent),
    ).toEqual([
      "Remove empty entries from Features in route 1.",
      ...(survivesRetarget ? [serverError] : []),
    ]);
    expect(calls.filter((call) => call.action === "alias.set")).toHaveLength(1);
  },
);

test("moving a route keeps focus on the moved route", async () => {
  const { dialog } = await openAliasDialog("Edit");

  fireEvent.click(dialog.getByRole("button", { name: "Move down" }));

  expect(document.activeElement).toBe(dialog.getAllByLabelText("Route to")[1]);
});

test("adding a fallback route moves focus into the new route", async () => {
  const { dialog } = await openAliasDialog("Edit", {
    ...storedAlias,
    Rules: [],
    Routes: ["first", "second", "third"].map((Model) => ({
      Provider: "local",
      Key: "",
      Model,
      Context: 8192,
      Priority: 0,
    })),
  });
  const add = dialog.getByRole("button", { name: "+ Add fallback route" });
  add.focus();
  expect(document.activeElement).toBe(add);
  fireEvent.click(add);

  const routes = dialog.getAllByRole("group");
  expect(routes).toHaveLength(4);
  const routeTo = within(routes[3]).getByLabelText("Route to");
  expect(document.activeElement).toBe(routeTo);
  // The new route precedes the Add button and the dialog footer in tab order,
  // so Tab from the new route reaches the new form before Cancel.
  const cancel = dialog.getByRole("button", { name: "Cancel" });
  for (const following of [add, cancel]) {
    expect(
      routeTo.compareDocumentPosition(following) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).not.toBe(0);
  }
});

test("moving the third alias route up twice moves it to the first position", async () => {
  const { dialog } = await openAliasDialog("Edit", {
    ...storedAlias,
    Rules: [],
    Routes: ["first", "second", "third"].map((Model) => ({
      Pool: "plans",
      Model,
      Context: 0,
      Priority: 0,
    })),
  });
  const thirdMoveUp = dialog.getAllByRole("button", { name: "Move up" })[1];
  thirdMoveUp.focus();
  expect(document.activeElement).toBe(thirdMoveUp);

  fireEvent.click(thirdMoveUp);
  expect(
    dialog
      .getAllByLabelText("Upstream model")
      .map((input) => (input as HTMLInputElement).value),
  ).toEqual(["first", "third", "second"]);
  expect(document.activeElement).toBe(
    dialog.getAllByRole("button", { name: "Move up" })[0],
  );

  fireEvent.click(document.activeElement as HTMLElement);
  expect(
    dialog
      .getAllByLabelText("Upstream model")
      .map((input) => (input as HTMLInputElement).value),
  ).toEqual(["third", "first", "second"]);
  expect(document.activeElement).toBe(dialog.getAllByLabelText("Route to")[0]);
});

test("alias provider feedback follows its submitted route after reordering", async () => {
  let resolveSave!: (response: Response) => void;
  const delayedSave = new Promise<Response>((resolve) => {
    resolveSave = resolve;
  });
  const stored = {
    ...storedAlias,
    LocalOnly: false,
    Rules: [],
    Routes: [
      storedAlias.Routes[0],
      { Pool: "plans", Model: "fallback", Context: 0 },
    ],
  };
  const { dialog, calls } = await openAliasDialog("Edit", stored, delayedSave);

  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  await waitFor(() =>
    expect(calls.some((call) => call.action === "alias.set")).toBe(true),
  );
  fireEvent.click(dialog.getByRole("button", { name: "Move down" }));
  resolveSave(
    Response.json(
      {
        code: "invalid_argument",
        requestId: "req-moved-provider",
        details: [
          {
            debug: {
              field: "/Routes/0/Provider",
              message: "This provider does not exist in the workspace.",
            },
          },
        ],
      },
      { status: 400 },
    ),
  );

  expect((await dialog.findByRole("alert")).textContent).toBe(
    "This provider does not exist in the workspace. (/Routes/0/Provider) Request ID req-moved-provider",
  );
  const submittedRoutes = calls.find((call) => call.action === "alias.set")
    ?.input.Routes as Values[];
  expect(submittedRoutes).toEqual([
    expect.objectContaining({ Provider: "local", Model: "large" }),
    expect.objectContaining({ Pool: "plans", Model: "fallback" }),
  ]);
  expect(submittedRoutes.every((route) => !("id" in route))).toBe(true);
});

test("alias provider feedback stays hidden after its route is retargeted and moved", async () => {
  const { dialog } = await openAliasDialog(
    "Edit",
    { ...storedAlias, LocalOnly: false },
    Response.json(
      {
        code: "invalid_argument",
        requestId: "req-retargeted-provider",
        details: [
          {
            debug: {
              field: "/Routes/0/Provider",
              message: "This provider does not exist in the workspace.",
            },
          },
        ],
      },
      { status: 400 },
    ),
  );
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  const error = await dialog.findByRole("alert");
  expect(error.textContent).toContain("req-retargeted-provider");

  fireEvent.change(dialog.getAllByLabelText("Route to")[0], {
    target: { value: "Pool" },
  });
  expect(dialog.queryByText(/req-retargeted-provider/)).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: "Move down" }));
  expect(dialog.queryByText(/req-retargeted-provider/)).toBeNull();
});

test("removing an alias route hides its validation feedback", async () => {
  const { dialog } = await openAliasDialog(
    "Edit",
    storedAlias,
    Response.json(
      {
        code: "invalid_argument",
        requestId: "req-removed-provider",
        details: [
          {
            debug: {
              field: "/Routes/0/Provider",
              message: "This provider does not exist in the workspace.",
            },
          },
        ],
      },
      { status: 400 },
    ),
  );
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  await dialog.findByRole("alert");

  fireEvent.click(dialog.getAllByRole("button", { name: "Remove" })[0]);
  expect(dialog.queryByText(/req-removed-provider/)).toBeNull();
  expect(document.activeElement).toBe(dialog.getByLabelText("Route to"));
});

test("removing a duplicate alias route hides its whole-route validation feedback", async () => {
  const { dialog } = await openAliasDialog(
    "Edit",
    { ...storedAlias, Rules: [] },
    Response.json(
      {
        code: "invalid_argument",
        requestId: "req-duplicate-route",
        details: [
          {
            debug: {
              field: "/Routes/1",
              message:
                "Another route has the same provider, credential, model and version.",
            },
          },
        ],
      },
      { status: 400 },
    ),
  );
  const models = dialog.getAllByLabelText(
    "Upstream model",
  ) as HTMLInputElement[];
  fireEvent.change(models[1], { target: { value: models[0].value } });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  const error = await dialog.findByRole("alert");
  expect(error.textContent).toBe(
    "Another route has the same provider, credential, model and version. (/Routes/1) Request ID req-duplicate-route",
  );

  fireEvent.click(dialog.getByRole("button", { name: "Move up" }));
  expect(dialog.getByText(/req-duplicate-route/)).toBeTruthy();

  fireEvent.click(dialog.getAllByRole("button", { name: "Remove" })[0]);
  expect(dialog.queryByText(/req-duplicate-route/)).toBeNull();
  expect(dialog.queryByRole("alert")).toBeNull();
  expect(document.activeElement).toBe(dialog.getByLabelText("Route to"));
});

test("a new alias stores only the entered fields", async () => {
  const { dialog, submit } = await openAliasDialog("Bind alias");
  fireEvent.change(dialog.getByLabelText("Alias name"), {
    target: { value: "fresh" },
  });
  fireEvent.change(dialog.getByLabelText("Provider name"), {
    target: { value: "local" },
  });
  fireEvent.change(dialog.getByLabelText("Upstream model"), {
    target: { value: "small" },
  });
  expect(await submit()).toEqual({
    Name: "fresh",
    Routes: [{ Provider: "local", Model: "small", Context: 8192 }],
  });
});

test.each([403, 429, 500])(
  "playground marks only the alias that failed with status %i",
  (status) => {
    render(
      <ResultContent
        method="playground"
        oneTime={false}
        data={[
          {
            Alias: "ok",
            Model: "m1",
            Provider: "p1",
            Status: 200,
            Text: "answer",
            DurationMS: 90,
          },
          { Alias: "bad", Status: status, Code: "permission", Text: "" },
        ]}
      />,
    );
    const card = (name: string) =>
      within(screen.getByRole("heading", { name }).closest("article")!);
    expect(
      card("bad").getByText(`Failed · ${status} · permission`),
    ).toBeTruthy();
    expect(card("ok → m1").queryByText(/^Failed/)).toBeNull();
    expect(card("ok → m1").getByText("answer")).toBeTruthy();
  },
);
