// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test, rs } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { type Host, setHost, Workspace } from "./embed";
import { getHost, type Values } from "./operations";

const directory = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Default" }],
  Teams: [{ ID: "team-1", Name: "Default" }],
  Workspaces: [{ ID: "w", Name: "Default" }],
  Permissions: {
    w: ["view", "use", "manage", "manage_keys", "manage_roles"],
    "org-1": ["view", "manage", "manage_roles"],
    "team-1": ["view", "manage", "manage_roles"],
  },
};

const actions = [
  "identity.list",
  "workspace.create",
  "team.create",
  "provider.list",
  "provider.set",
  "credential.list",
  "credential.set",
  "catalog.search",
  "model.list",
  "model.compare",
  "model.retirements",
  "model.status",
  "alias.list",
  "simulate",
  "estimate",
  "policy.get",
  "key.list",
  "key.issue",
  "usage.get",
  "usage.list",
  "request.list",
  "request.get",
  "playground",
  "shadow.compare",
  // Without the other Configuration actions, this one must not show the page.
  "config.get",
];

const session = { ID: "alice" };
let token: string | undefined;
let calls: { url: string; action: string; input: Values; init: RequestInit }[];
let results: Values;
let pendingIdentity: Promise<Response> | undefined;
let pendingWorkspace: Promise<Response> | undefined;

beforeEach(() => {
  token = "access-token";
  calls = [];
  pendingIdentity = undefined;
  pendingWorkspace = undefined;
  results = { "identity.list": directory, "usage.get": { Requests: 3 } };
  const host: Host = {
    origin: "https://api.example",
    token: async () => token,
    actions: new Set(actions),
    accountUrl: "https://accounts.example",
    installations: () => <h1 id="title">Managed installations</h1>,
  };
  setHost(host);
  rs.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
    const { action, inputJson } = JSON.parse(String(init?.body));
    calls.push({
      url: String(url),
      action,
      input: JSON.parse(inputJson),
      init: init!,
    });
    if (action === "identity.list" && pendingIdentity) return pendingIdentity;
    if (action === "workspace.create" && pendingWorkspace)
      return pendingWorkspace;
    const result = results[action];
    return result instanceof Response
      ? result
      : Response.json({ resultJson: JSON.stringify(result ?? []) });
  });
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
  setHost(undefined);
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

function permit(permitted: string[]) {
  setHost({ ...getHost()!, actions: new Set(permitted) });
}

function open(hash = "") {
  window.history.replaceState(null, "", window.location.pathname + hash);
  const onReset = rs.fn();
  const onSignOut = rs.fn();
  render(
    <Workspace session={session} onReset={onReset} onSignOut={onSignOut} />,
  );
  return { onReset, onSignOut };
}

test.each([
  { stage: "initial load", code: "unavailable", status: 503 },
  { stage: "refresh", code: "internal", status: 500 },
  { stage: "refresh", code: "unavailable", status: 503 },
])(
  "a hosted Policies key list failure during $stage ($code) lets the operator retry",
  async ({ stage, code, status }) => {
    const refresh = stage === "refresh";
    const onDirectoryFailure = rs.fn();
    setHost({ ...getHost()!, onDirectoryFailure });
    const failure = Response.json(
      { code, requestId: "key-list-failure" },
      { status },
    );
    results["policy.get"] = { Effective: { Models: ["workspace-model"] } };
    results["key.list"] = refresh ? [{ ID: "old-key" }] : failure;
    const { onReset } = open("#!/policies");
    await screen.findByText("workspace-model");
    fireEvent.click(
      screen.getByRole("button", { name: "Virtual key effective" }),
    );
    if (refresh) {
      await screen.findByRole("option", { name: "old-key (old-key)" });
      results["key.list"] = failure;
      results["policy.get"] = {
        Effective: { Models: ["refreshed-workspace-model"] },
      };
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    }

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Could not load virtual keys.");
    expect(alert.textContent).toContain("key-list-failure");
    expect(
      alert.textContent?.includes("The available choices may be stale."),
    ).toBe(refresh);
    expect(
      Boolean(screen.queryByRole("option", { name: "old-key (old-key)" })),
    ).toBe(refresh);
    const model = refresh ? "refreshed-workspace-model" : "workspace-model";
    expect(screen.getByText(model)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Look up by ID" })).toBeTruthy();

    results["key.list"] = [{ ID: "current-key" }];
    const beforeRetry = calls.length;
    fireEvent.click(screen.getByRole("button", { name: "Retry key list" }));
    await screen.findByRole("option", { name: "current-key (current-key)" });

    expect(calls.slice(beforeRetry).map(({ action }) => action)).toEqual([
      "key.list",
    ]);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(
      screen.queryByRole("option", { name: "old-key (old-key)" }),
    ).toBeNull();
    expect(screen.getByText(model)).toBeTruthy();
    expect(onDirectoryFailure).not.toHaveBeenCalled();
    expect(onReset).not.toHaveBeenCalled();
  },
);

test.each([
  {
    action: "team.create",
    button: "+ Create team",
    parentLabel: "Organization ID",
    oldParent: "org-1",
    newParent: "org-2",
    newParentName: "New manageable org",
    changed: {
      ...directory,
      Organizations: [
        { ID: "org-1", Name: "Default" },
        { ID: "org-2", Name: "New manageable org" },
      ],
      Permissions: {
        ...directory.Permissions,
        "org-1": ["view"],
        "org-2": ["manage"],
      },
    },
    input: { Name: "Moved team", Organization: "org-2" },
  },
  {
    action: "workspace.create",
    button: "+ Create workspace",
    parentLabel: "Team ID",
    oldParent: "team-1",
    newParent: "team-2",
    newParentName: "New manageable team",
    changed: {
      ...directory,
      Teams: [
        { ID: "team-1", Name: "Default" },
        { ID: "team-2", Name: "New manageable team" },
      ],
      Permissions: {
        ...directory.Permissions,
        "team-1": ["view"],
        "team-2": ["manage"],
      },
    },
    input: { Name: "Moved workspace", Team: "team-2" },
  },
])(
  "$action refreshes available parents and clears a parent that lost manage",
  async ({
    action,
    button,
    parentLabel,
    oldParent,
    newParent,
    newParentName,
    changed,
    input,
  }) => {
    open("#!/access/scopes");
    fireEvent.click(await screen.findByRole("button", { name: button }));
    const form = within(screen.getByRole("dialog"));
    expect(form.getByLabelText<HTMLSelectElement>(parentLabel).value).toBe(
      oldParent,
    );
    fireEvent.change(form.getByLabelText("Name"), {
      target: { value: String(input.Name) },
    });
    pendingIdentity = Promise.resolve(
      Response.json({ resultJson: JSON.stringify(changed) }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await screen.findByText(newParentName);

    const parent = form.getByLabelText<HTMLSelectElement>(parentLabel);
    expect([...parent.options].map((option) => option.value)).toEqual([
      "",
      newParent,
    ]);
    expect(parent.value).toBe("");
    expect(form.getByLabelText("Name")).toHaveProperty("value", input.Name);
    fireEvent.change(parent, { target: { value: newParent } });
    fireEvent.click(
      form.getByRole("button", { name: /Create (team|workspace)/ }),
    );
    await waitFor(() =>
      expect(calls.find((call) => call.action === action)?.input).toEqual(
        input,
      ),
    );
  },
);

test("an open row workspace form keeps its name and disables creation after a delayed refresh removes its team", async () => {
  results["identity.list"] = {
    ...directory,
    Teams: [
      { ID: "team-alpha", Name: "Alpha", Organization: "org-1" },
      { ID: "team-support", Name: "Support", Organization: "org-1" },
    ],
    Permissions: {
      ...directory.Permissions,
      "team-alpha": ["view", "manage", "manage_roles"],
      "team-support": ["view", "manage", "manage_roles"],
    },
  };
  open("#!/access/scopes");
  await screen.findByRole("button", { name: "+ Workspace for Alpha" });

  let release!: (response: Response) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  pendingIdentity = new Promise((resolve) => {
    release = resolve;
  });
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  fireEvent.click(
    screen.getByRole("button", { name: "+ Workspace for Alpha" }),
  );
  const dialog = within(
    screen.getByRole("dialog", { name: "Create workspace" }),
  );
  fireEvent.change(dialog.getByLabelText("Name"), {
    target: { value: "Alpha workspace" },
  });

  release(
    Response.json({
      resultJson: JSON.stringify({
        ...directory,
        Teams: [{ ID: "team-support", Name: "Support", Organization: "org-1" }],
        Permissions: {
          ...directory.Permissions,
          "team-support": ["view", "manage", "manage_roles"],
        },
      }),
    }),
  );
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toBe(
    "The selected team is no longer available in the current directory. Close this form and open it again from a listed team.",
  );
  expect(dialog.getByLabelText<HTMLInputElement>("Team ID").value).toBe(
    "team-alpha",
  );
  expect(dialog.getByLabelText("Name")).toHaveProperty(
    "value",
    "Alpha workspace",
  );
  const create = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Create workspace",
  });
  expect(create.disabled).toBe(true);
  fireEvent.click(create);
  fireEvent.submit(dialog.getByLabelText("Name").closest("form")!);
  expect(calls.some((call) => call.action === "workspace.create")).toBe(false);
});

test.each([
  {
    action: "team.create",
    rowButton: "+ Team",
    parentLabel: "Organization ID",
    parent: "org-1",
    newParentName: "New manageable org",
    changed: {
      ...directory,
      Organizations: [
        { ID: "org-1", Name: "Default" },
        { ID: "org-2", Name: "New manageable org" },
      ],
      Permissions: {
        ...directory.Permissions,
        "org-1": ["view"],
        "org-2": ["manage"],
      },
    },
  },
  {
    action: "workspace.create",
    rowButton: "+ Workspace for Default",
    parentLabel: "Team ID",
    parent: "team-1",
    newParentName: "New manageable team",
    changed: {
      ...directory,
      Teams: [
        { ID: "team-1", Name: "Default" },
        { ID: "team-2", Name: "New manageable team" },
      ],
      Permissions: {
        ...directory.Permissions,
        "team-1": ["view"],
        "team-2": ["manage"],
      },
    },
  },
])(
  "$action keeps its row parent fixed after manage moves",
  async ({
    action,
    rowButton,
    parentLabel,
    parent,
    newParentName,
    changed,
  }) => {
    open("#!/access/scopes");
    fireEvent.click(await screen.findByRole("button", { name: rowButton }));
    const form = within(screen.getByRole("dialog"));
    fireEvent.change(form.getByLabelText("Name"), {
      target: { value: "Fixed row parent" },
    });
    pendingIdentity = Promise.resolve(
      Response.json({ resultJson: JSON.stringify(changed) }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await screen.findByText(newParentName);

    const fixedParent = form.getByLabelText<HTMLInputElement>(parentLabel);
    expect(fixedParent.value).toBe(parent);
    expect(fixedParent.readOnly).toBe(true);
    expect(form.getByLabelText("Name")).toHaveProperty(
      "value",
      "Fixed row parent",
    );
    fireEvent.click(
      form.getByRole("button", { name: /Create (team|workspace)/ }),
    );
    expect(calls.some((call) => call.action === action)).toBe(false);
  },
);

test.each([
  {
    action: "team.create",
    button: "+ Team",
    submit: "Create team",
    parentLabel: "Organization ID",
    parent: "org-1",
  },
  {
    action: "workspace.create",
    button: "+ Workspace for Default",
    submit: "Create workspace",
    parentLabel: "Team ID",
    parent: "team-1",
  },
])(
  "$action restores the row draft after checking an unavailable result",
  async ({ action, button, submit, parentLabel, parent }) => {
    results[action] = Response.json(
      { code: "unavailable" },
      { status: 503, headers: { "X-Request-ID": "study-request" } },
    );
    open("#!/access/scopes");
    const openRow = async () => {
      fireEvent.click(await screen.findByRole("button", { name: button }));
      return within(screen.getByRole("dialog", { name: submit }));
    };
    const dialog = await openRow();
    fireEvent.change(dialog.getByLabelText("Name"), {
      target: { value: "Study" },
    });
    fireEvent.click(dialog.getByRole("button", { name: submit }));
    expect((await dialog.findByRole("alert")).textContent).toContain(
      "study-request",
    );
    fireEvent.click(dialog.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    const refresh = screen.getByRole("button", { name: "Refresh" });
    refresh.focus();
    expect(document.activeElement).toBe(refresh);
    fireEvent.click(refresh);
    await waitFor(() =>
      expect(
        calls.filter((call) => call.action === "identity.list"),
      ).toHaveLength(2),
    );
    const retry = await openRow();
    expect(retry.getByLabelText("Name")).toHaveProperty("value", "Study");
    expect(retry.getByLabelText(parentLabel)).toMatchObject({
      value: parent,
      readOnly: true,
    });
    expect(retry.getByRole("alert").textContent).toContain("study-request");
    const submissions = () => calls.filter((call) => call.action === action);
    expect(submissions()).toHaveLength(1);

    results[action] = {};
    fireEvent.click(retry.getByRole("button", { name: submit }));
    await waitFor(() => expect(submissions()).toHaveLength(2));
    expect(submissions()[1].input).toEqual(submissions()[0].input);
    await waitFor(() =>
      expect(
        calls.filter((call) => call.action === "identity.list"),
      ).toHaveLength(3),
    );
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect((await openRow()).getByLabelText("Name")).toHaveProperty(
      "value",
      "",
    );
  },
);

test("an unverified top-level draft stays separate from rows and cannot switch parents on refresh", async () => {
  results["workspace.create"] = new Response(null, {
    status: 503,
    headers: { "X-Request-ID": "uncertain" },
  });
  open("#!/access/scopes");
  const button = "+ Create workspace";
  fireEvent.click(await screen.findByRole("button", { name: button }));
  const form = within(screen.getByRole("dialog"));
  fireEvent.change(form.getByLabelText("Name"), { target: { value: "Study" } });
  fireEvent.click(form.getByRole("button", { name: "Create workspace" }));
  await form.findByRole("alert");
  fireEvent.click(form.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  fireEvent.click(
    screen.getByRole("button", { name: "+ Workspace for Default" }),
  );
  const row = within(screen.getByRole("dialog"));
  expect(row.getByLabelText("Name")).toHaveProperty("value", "");
  fireEvent.click(row.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  results["identity.list"] = {
    ...directory,
    Teams: [{ ID: "team-2", Name: "Other" }],
    Permissions: { ...directory.Permissions, "team-2": ["manage"] },
  };
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByRole("button", { name: "+ Workspace for Other" });
  fireEvent.click(screen.getByRole("button", { name: button }));
  const retry = within(screen.getByRole("dialog"));
  expect(retry.getByLabelText("Name")).toHaveProperty("value", "Study");
  expect(retry.getByLabelText("Team ID")).toHaveProperty("value", "");
  expect(retry.getByRole("alert").textContent).toContain("uncertain");
  expect(
    retry.getByRole("button", { name: "Create workspace" }),
  ).toHaveProperty("disabled", true);
  expect(
    calls.filter(({ action }) => action === "workspace.create"),
  ).toHaveLength(1);
});

test.each([
  {
    code: "unavailable",
    status: 503,
    reason: "Could not verify the result.",
  },
  {
    code: "internal",
    status: 500,
    reason: "Request failed. Check its status before retrying.",
  },
])(
  "a hosted team creation failure ($code) keeps the dialog and request ID",
  async ({ code, status, reason }) => {
    const onDirectoryFailure = rs.fn();
    setHost({ ...getHost()!, organizationId: "org-1", onDirectoryFailure });
    results["team.create"] = Response.json(
      { code, message: "state_unavailable" },
      { status, headers: { "X-Request-ID": "team-request-1" } },
    );
    const { onReset } = open("#!/access/scopes");
    fireEvent.click(await screen.findByRole("button", { name: "+ Team" }));
    const dialog = within(screen.getByRole("dialog", { name: "Create team" }));
    const name = dialog.getByRole("textbox", { name: "Name" });
    fireEvent.change(name, { target: { value: "New team" } });
    const create = dialog.getByRole("button", { name: "Create team" });
    fireEvent.click(create);

    const alert = await dialog.findByRole("alert");
    expect(alert.textContent).toContain(reason);
    expect(alert.textContent).toContain("team-request-1");
    expect(alert.textContent).not.toContain("Team created");
    expect(
      calls.filter(({ action }) => action === "identity.list"),
    ).toHaveLength(1);
    expect(name).toHaveProperty("value", "New team");
    expect(create).toHaveProperty("disabled", false);
    expect(calls.filter(({ action }) => action === "team.create")).toHaveLength(
      1,
    );
    expect(onDirectoryFailure).not.toHaveBeenCalled();
    expect(onReset).not.toHaveBeenCalled();
  },
);

test.each([
  {
    action: "team.create",
    button: "+ Create team",
    submit: "Create team",
    parent: { Organization: "org-1" },
  },
  {
    action: "workspace.create",
    button: "+ Create workspace",
    submit: "Create workspace",
    parent: { Team: "team-1" },
  },
])(
  "$action clears an obsolete Access name error after correction",
  async ({ action, button, submit, parent }) => {
    const label = action === "team.create" ? "Create team" : "Create workspace";
    const onDirectoryFailure = rs.fn();
    setHost({ ...getHost()!, organizationId: "org-1", onDirectoryFailure });
    open("#!/access/scopes");
    fireEvent.click(await screen.findByRole("button", { name: button }));
    const dialog = within(screen.getByRole("dialog", { name: label }));
    const name = dialog.getByLabelText<HTMLInputElement>("Name");

    fireEvent.change(name, { target: { value: "   " } });
    fireEvent.click(dialog.getByRole("button", { name: submit }));
    expect(dialog.getByRole("alert").textContent).toBe("Check Name.");
    expect(calls.some((call) => call.action === action)).toBe(false);

    fireEvent.change(name, { target: { value: "Study" } });
    fireEvent.blur(name);
    expect(dialog.queryByRole("alert")).toBeNull();
    expect(dialog.queryByText("Check Name.")).toBeNull();

    const tooLong = "a".repeat(129);
    const shortened = "a".repeat(128);
    results[action] = Response.json(
      {
        code: "invalid_argument",
        requestId: "name-request-1",
        details: [
          {
            debug: {
              field: "/Name",
              message: "The name must have 1 to 128 bytes.",
            },
          },
        ],
      },
      { status: 400 },
    );
    fireEvent.change(name, { target: { value: tooLong } });
    fireEvent.click(dialog.getByRole("button", { name: submit }));
    expect((await dialog.findByRole("alert")).textContent).toBe(
      "The name must have 1 to 128 bytes. (/Name) Request ID name-request-1",
    );

    fireEvent.change(name, { target: { value: shortened } });
    fireEvent.blur(name);
    expect(dialog.queryByRole("alert")).toBeNull();
    expect(dialog.queryByText(/The name must have/)).toBeNull();
    expect(dialog.getByText("Request ID name-request-1")).toBeTruthy();

    results[action] = Response.json({
      requestId: "created-request",
      resultJson: JSON.stringify({ ID: "new-id", Name: shortened }),
    });
    fireEvent.click(dialog.getByRole("button", { name: submit }));
    await waitFor(() =>
      expect(calls.filter((call) => call.action === action)).toHaveLength(2),
    );
    expect(calls.filter((call) => call.action === action)[1]?.input).toEqual({
      Name: shortened,
      ...parent,
    });
    expect(dialog.queryByText("Request ID name-request-1")).toBeNull();
    expect(onDirectoryFailure).not.toHaveBeenCalled();
  },
);

test("a rejected Access name marks the field invalid and associates its explanation", async () => {
  results["identity.list"] = {
    ...directory,
    Teams: [
      { ID: "team-alpha", Name: "Alpha", Organization: "org-1" },
      { ID: "team-beta", Name: "Beta", Organization: "org-1" },
    ],
    Permissions: {
      ...directory.Permissions,
      "team-alpha": ["view", "manage", "manage_roles"],
      "team-beta": ["view", "manage", "manage_roles"],
    },
  };
  open("#!/access/scopes");
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Workspace for Alpha" }),
  );
  const dialog = within(
    screen.getByRole("dialog", { name: "Create workspace" }),
  );
  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  const submit = dialog.getByRole("button", { name: "Create workspace" });

  fireEvent.change(name, { target: { value: "  " } });
  fireEvent.click(submit);
  const localAlert = dialog.getByRole("alert");
  expect(localAlert.textContent).toBe("Check Name.");
  expect(name.validity.valid).toBe(false);
  expect(name.getAttribute("aria-invalid")).toBe("true");
  expect(name.getAttribute("aria-describedby")).toBe(localAlert.id);
  expect(name.getAttribute("aria-errormessage")).toBe(localAlert.id);
  expect(calls.some((call) => call.action === "workspace.create")).toBe(false);

  results["workspace.create"] = Response.json(
    {
      code: "invalid_argument",
      requestId: "name-request-1",
      details: [
        {
          debug: {
            field: "/Name",
            message: "The name must have 1 to 128 bytes.",
          },
        },
      ],
    },
    { status: 400 },
  );
  const koreanName = "가".repeat(43);
  expect(new TextEncoder().encode(koreanName)).toHaveLength(129);
  fireEvent.change(name, { target: { value: koreanName } });
  fireEvent.click(submit);
  const serverAlert = await dialog.findByRole("alert");
  expect(serverAlert.textContent).toBe(
    "The name must have 1 to 128 bytes. (/Name) Request ID name-request-1",
  );
  expect(name.validity.valid).toBe(false);
  expect(name.getAttribute("aria-invalid")).toBe("true");
  expect(name.getAttribute("aria-describedby")).toBe(serverAlert.id);
  expect(name.getAttribute("aria-errormessage")).toBe(serverAlert.id);

  fireEvent.change(name, { target: { value: "Study" } });
  fireEvent.blur(name);
  expect(dialog.queryByRole("alert")).toBeNull();
  expect(name.validity.valid).toBe(true);
  expect(name.getAttribute("aria-invalid")).toBeNull();
  expect(name.getAttribute("aria-describedby")).toBeNull();
  expect(name.getAttribute("aria-errormessage")).toBeNull();
});

test.each([
  { action: "team.create", submit: "Create team", title: "Team created" },
  {
    action: "workspace.create",
    submit: "Create workspace",
    title: "Workspace created",
  },
])(
  "$action stays confirmed when the Access directory refresh fails",
  async ({ action, submit, title }) => {
    setHost({ ...getHost()!, organizationId: "org-1" });
    open("#!/access/scopes");
    fireEvent.click(await screen.findByRole("button", { name: "+ " + submit }));
    const form = within(screen.getByRole("dialog", { name: submit }));
    const record = { ID: "study-id", Name: "Study" };
    results[action] = Response.json({
      requestId: "create-request",
      resultJson: JSON.stringify(record),
    });
    results["identity.list"] = Response.json(
      { code: "unavailable", requestId: "refresh-request" },
      { status: 503 },
    );
    fireEvent.change(form.getByLabelText("Name"), {
      target: { value: "Study" },
    });
    fireEvent.click(form.getByRole("button", { name: submit }));

    await screen.findByText("Request ID create-request");
    const result = within(screen.getByRole("dialog", { name: title }));
    expect(result.getByText("Request ID create-request")).toBeTruthy();
    const warning = await result.findByRole("alert");
    expect(warning.textContent).toContain("Could not refresh the directory.");
    expect(warning.textContent).toContain("Request ID refresh-request");
    expect(warning.textContent).not.toContain("Could not verify the result");
    const close = result.getByRole("button", { name: "Close" });
    expect(document.activeElement).toBe(close);
    fireEvent.click(close);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    const page = screen.getByRole("alert").textContent;
    expect(page).toContain(title);
    expect(page).toContain("Could not refresh the directory.");
    expect(page).toContain("Select Refresh");
    expect(page).toContain("You do not need to create it again.");
    expect(page).toContain("Request ID refresh-request");
    expect(page).not.toContain("create-request");
    results["identity.list"] = {
      ...directory,
      ...(action === "team.create"
        ? { Teams: [...directory.Teams, { ...record, Organization: "org-1" }] }
        : {
            Workspaces: [
              ...directory.Workspaces,
              { ...record, Team: "team-1" },
            ],
          }),
    };
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByText("Study", { selector: "span" })).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(calls.map((call) => call.action)).toEqual([
      "identity.list",
      action,
      "identity.list",
      "identity.list",
    ]);
  },
);

test("Access keeps the creation confirmation when the refresh fails after dismissal", async () => {
  open("#!/access/scopes");
  fireEvent.click(await screen.findByRole("button", { name: "+ Team" }));
  const form = within(screen.getByRole("dialog"));
  let finish!: (response: Response) => void;
  pendingIdentity = new Promise((resolve) => {
    finish = resolve;
  });
  results["team.create"] = { ID: "study-id", Name: "Study" };
  fireEvent.change(form.getByLabelText("Name"), { target: { value: "Study" } });
  fireEvent.click(form.getByRole("button", { name: "Create team" }));
  const result = await screen.findByRole("dialog", { name: "Team created" });
  fireEvent.click(within(result).getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  finish(Response.json({ code: "unavailable" }, { status: 503 }));
  const warning = await screen.findByRole("alert");
  expect(warning.textContent).toContain("Team created");
  expect(warning.textContent).toContain("Could not refresh the directory.");
});

test("a failed workspace creation keeps keyboard focus inside the Access dialog", async () => {
  results["identity.list"] = {
    ...directory,
    Teams: [
      { ID: "team-alpha", Name: "Alpha", Organization: "org-1" },
      { ID: "team-beta", Name: "Beta", Organization: "org-1" },
    ],
    Permissions: {
      ...directory.Permissions,
      "team-alpha": ["view", "manage", "manage_roles"],
      "team-beta": ["view", "manage", "manage_roles"],
    },
  };
  let release!: (response: Response) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  pendingWorkspace = new Promise((resolve) => {
    release = resolve;
  });
  open("#!/access/scopes");
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Workspace for Alpha" }),
  );
  const dialogNode = screen.getByRole("dialog", { name: "Create workspace" });
  const dialog = within(dialogNode);
  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  await waitFor(() => expect(document.activeElement).toBe(name));
  fireEvent.change(name, { target: { value: "Study" } });
  const create = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Create workspace",
  });
  act(() => create.focus());
  fireEvent.click(create);
  await dialog.findByRole("status");

  expect(
    calls.find((call) => call.action === "workspace.create")?.input,
  ).toEqual({ Name: "Study", Team: "team-alpha" });
  expect(create.disabled).toBe(true);
  expect(dialogNode.contains(document.activeElement)).toBe(true);
  expect(
    (document.activeElement as HTMLElement | null)?.matches(":disabled"),
  ).toBe(false);

  release(
    Response.json(
      { code: "unavailable", message: "state_unavailable" },
      { status: 503, headers: { "X-Request-ID": "workspace-request-1" } },
    ),
  );
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toContain("workspace-request-1");
  expect(alert.textContent).toContain("Could not verify the result.");
  expect(alert.textContent).not.toContain("Workspace created");
  expect(create.disabled).toBe(false);
  expect(dialogNode.contains(document.activeElement)).toBe(true);
  expect(document.activeElement).not.toBe(document.body);
  expect(
    (document.activeElement as HTMLElement | null)?.matches(":disabled"),
  ).toBe(false);

  const controls = Array.from(
    document.querySelectorAll<HTMLElement>(
      "a[href], button, input, select, textarea, summary, [tabindex]",
    ),
  ).filter(
    (control) =>
      control.tabIndex >= 0 &&
      !control.hasAttribute("disabled") &&
      !control.closest("[hidden], [inert], [aria-hidden='true']"),
  );
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? controls.indexOf(active) : -1;
  act(() => controls[(index + 1) % controls.length]?.focus());
  expect(dialogNode.contains(document.activeElement)).toBe(true);
  expect(document.activeElement).toBe(create);
});

test("a shared console scopes all management calls to its organization", async () => {
  setHost({ ...getHost()!, organizationId: "studio" });
  open();
  await screen.findByText("https://api.example/v1");
  expect(screen.queryByRole("combobox", { name: "Language" })).toBeNull();
  expect(calls.length).toBeGreaterThan(0);
  for (const { init } of calls) {
    expect(new Headers(init.headers).get("Delino-Organization-Id")).toBe(
      "studio",
    );
  }
});

test("a hosted console calls its API with the access token only", async () => {
  const { onSignOut } = open();
  await screen.findByText("https://api.example/v1");
  await waitFor(() =>
    expect(calls.map((call) => call.action)).toContain("key.list"),
  );
  for (const { url, init } of calls) {
    expect(url).toBe(
      "https://api.example/delino.gateway.v1.ManagementService/Execute",
    );
    expect(init.credentials).toBe("omit");
    const headers = init.headers as Record<string, string>;
    expect(headers.Authorization).toBe("Bearer access-token");
    expect(headers["X-Delino-Gateway-Console"]).toBeUndefined();
  }
  // The service rejects this action, so Overview must not ask for it.
  expect(calls.map((call) => call.action)).not.toContain("status.get");
  expect(screen.queryByText("Workspace health")).toBeNull();

  expect(screen.getByText("Cloud")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Account" })).toHaveProperty(
    "href",
    "https://accounts.example/",
  );
  fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
  expect(onSignOut).toHaveBeenCalledTimes(1);
});

test("virtual key rotation submits with the destructive action treatment and keeps its draft on failure", async () => {
  permit([...actions, "key.rotate"]);
  results["key.list"] = [
    {
      ID: "key-1",
      Name: "primary",
      Owner: "alice",
      Versions: [{ ID: "v1" }],
    },
  ];
  results["key.rotate"] = Response.json(
    { code: "internal" },
    { status: 500, headers: { "X-Request-ID": "rotate-request-1" } },
  );
  open("#!/virtual-keys");
  const row = await screen.findByRole("row", { name: /primary/ });
  fireEvent.click(
    within(row).getByRole("button", { name: "Rotate primary (key-1)" }),
  );
  const dialog = within(screen.getByRole("dialog"));
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Rotate key",
  });
  expect(submit.className).toBe("danger");
  expect(submit.className).not.toBe("primary");

  const overlap = dialog.getByLabelText<HTMLInputElement>(
    "Overlap in seconds (optional)",
  );
  fireEvent.change(overlap, { target: { value: "60" } });
  fireEvent.submit(overlap.closest("form")!);

  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toBe(
    "Request failed. Check its status before retrying. Request ID rotate-request-1",
  );
  expect(calls.find((call) => call.action === "key.rotate")?.input).toEqual({
    KeyID: "key-1",
    OverlapSeconds: 60,
  });
  expect(submit.className).toBe("danger");
  expect(overlap.readOnly).toBe(false);
  expect(overlap.value).toBe("60");
});

test("virtual key inspector version revocation actions name their version IDs", async () => {
  permit([...actions, "key.revoke"]);
  results["key.list"] = [
    {
      ID: "key-1",
      Name: "primary",
      Owner: "alice",
      Versions: [
        { ID: "v1", RevokedAt: new Date(Date.now() + 60_000).toISOString() },
        { ID: "v2" },
      ],
    },
  ];
  open("#!/virtual-keys");
  const row = await screen.findByRole("row", { name: /primary/ });
  fireEvent.click(
    within(row).getByRole("button", { name: "Inspect primary (key-1)" }),
  );

  const inspector = within(screen.getByRole("dialog"));
  expect(
    inspector
      .getAllByRole("button", { name: /^Revoke version / })
      .map((action) => action.getAttribute("aria-label")),
  ).toEqual(["Revoke version v1", "Revoke version v2"]);
});

test("navigation and routes contain only the pages that the host offers", async () => {
  open("#!/health");
  await screen.findByText("https://api.example/v1");
  expect(screen.getByRole("button", { name: "Refresh" })).toBeTruthy();
  const nav = screen.getByRole("navigation", { name: "Workspace" });
  expect(
    within(nav)
      .getAllByRole("button")
      .map((item) => item.textContent),
  ).toEqual([
    "Overview",
    "Providers",
    "Provider keys",
    "Models",
    "Aliases",
    "Virtual keys",
    "Policies",
    "Usage",
    "Requests",
    "Access",
    "Installations",
  ]);
  fireEvent.click(within(nav).getByRole("button", { name: "Installations" }));
  await screen.findByText("Managed installations");
  expect(window.location.hash).toBe("#!/installations");
  expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
  expect(screen.queryByText(/^Updated /)).toBeNull();
  fireEvent.click(within(nav).getByRole("button", { name: "Overview" }));
  await screen.findByText("https://api.example/v1");
  expect(screen.getByRole("button", { name: "Refresh" })).toBeTruthy();
});

test("Accounts and price reviews need the permission of the host", async () => {
  open("#!/models");
  await screen.findByRole("tab", { name: /^Catalog/ });
  expect(screen.queryByRole("button", { name: "Accounts" })).toBeNull();
  expect(calls.map((call) => call.action)).not.toContain("model.review");
  cleanup();

  permit([
    ...actions,
    "account.usage",
    "account.connect",
    "pool.list",
    "model.review",
  ]);
  results["account.usage"] = {
    Accounts: [],
    Pools: [{ Name: "mine", Owner: "alice", Strategy: "balanced" }],
  };
  open("#!/accounts");
  await screen.findByRole("heading", { name: "mine" });
  expect(
    screen.getByRole("button", { name: "+ Connect account" }),
  ).toBeTruthy();
  // The host does not permit `pool.set`.
  expect(screen.queryByRole("button", { name: /^Edit pool/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Models" }));
  await waitFor(() =>
    expect(calls.map((call) => call.action)).toContain("model.review"),
  );
});

test("hosted Accounts explains an empty service catalog", async () => {
  permit([...actions, "account.usage", "account.connect", "pool.list"]);
  results["account.usage"] = { Accounts: [], Pools: [] };
  results["catalog.search"] = [];
  open("#!/accounts");
  await screen.findByRole("heading", { name: "No accounts yet" });
  fireEvent.click(screen.getByRole("button", { name: "+ Connect account" }));
  const dialog = within(await screen.findByRole("dialog"));
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toContain(
    "No supported service is available to connect.",
  );
  const service = dialog.getByLabelText("Service") as HTMLSelectElement;
  expect(service.disabled).toBe(true);
  expect(
    within(service)
      .getAllByRole("option")
      .map((option) => option.textContent),
  ).toEqual(["No supported services available"]);
  expect(
    (
      dialog.getByRole("button", {
        name: "Connect account",
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);
});

test("a page needs every action behind its tabs", async () => {
  permit(actions.filter((name) => name !== "shadow.compare"));
  open("#!/requests/shadow");
  await screen.findByText("https://api.example/v1");
  expect(screen.queryByRole("button", { name: "Requests" })).toBeNull();
});

test("a failed request list keeps Shadow comparison and Find by ID available", async () => {
  results["identity.list"] = {
    ...directory,
    Permissions: { ...directory.Permissions, w: ["view"] },
  };
  results["request.list"] = Response.json(
    { code: "unavailable" },
    { status: 503, headers: { "X-Request-ID": "request-list-1" } },
  );
  results["request.get"] = {
    ID: "req-lookup",
    Status: "200",
    Alias: "alias-lookup",
  };
  results["shadow.compare"] = {
    Primary: { Requests: 3 },
    Shadow: { Requests: 1 },
  };
  open("#!/requests/shadow");

  expect(
    await screen.findByRole("tab", {
      name: "Shadow comparison",
      selected: true,
    }),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: "Find by ID" })).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Compare shadow traffic" }),
  ).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Find by ID" }));
  const find = within(screen.getByRole("dialog"));
  fireEvent.change(find.getByLabelText("Request ID"), {
    target: { value: "req-lookup" },
  });
  fireEvent.click(find.getByRole("button", { name: "Find request" }));
  await waitFor(() =>
    expect(calls.find((call) => call.action === "request.get")?.input).toEqual({
      ID: "req-lookup",
    }),
  );
  expect(await find.findByText(/"ID": "req-lookup"/)).toBeTruthy();
  fireEvent.click(find.getByRole("button", { name: "Close" }));

  fireEvent.click(screen.getByRole("tab", { name: "Request log" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(
    "Could not verify the result. Check your connection and the current state before retrying. Request ID request-list-1",
  );
  expect(screen.queryByText("No records yet")).toBeNull();
  expect(
    screen.queryByText(
      "Send an inference request to /v1 to see it in the request log.",
    ),
  ).toBeNull();

  fireEvent.click(screen.getByRole("tab", { name: "Shadow comparison" }));
  expect(screen.queryByRole("alert")).toBeNull();
  results["request.list"] = [];
  const beforeRefresh = calls.filter(
    (call) => call.action === "request.list",
  ).length;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(calls.filter((call) => call.action === "request.list").length).toBe(
      beforeRefresh + 1,
    ),
  );
  fireEvent.click(
    screen.getByRole("button", { name: "Compare shadow traffic" }),
  );
  await screen.findByText(/"Requests": 3/);

  fireEvent.click(screen.getByRole("tab", { name: "Request log" }));
  expect(
    await screen.findByText(
      "Send an inference request to /v1 to see it in the request log.",
    ),
  ).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a failed request list refresh keeps the master-detail layout", async () => {
  results["request.list"] = [
    { ID: "req-retained", Status: "200", Alias: "alias-retained" },
    { ID: "req-second", Status: "200", Alias: "alias-second" },
  ];
  open("#!/requests");
  await screen.findByRole("button", { name: "Inspect req-retained" });
  const grid = document.querySelector<HTMLElement>(".master-detail");
  expect(grid).not.toBeNull();
  expect(
    within(grid!).getByRole("region", { name: "Requests table" }),
  ).toBeTruthy();
  expect(
    await within(grid!).findByRole("region", {
      name: "Request trace · req-retained",
    }),
  ).toBeTruthy();

  results["request.list"] = Response.json(
    { code: "unavailable" },
    { status: 503, headers: { "X-Request-ID": "request-list-refresh" } },
  );
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(
    "Could not verify the result. Check your connection and the current state before retrying. Request ID request-list-refresh",
  );
  const retained = document.querySelector<HTMLElement>(".master-detail");
  expect(retained).not.toBeNull();
  expect(alert.parentElement).toBe(retained);
  expect(retained!.firstElementChild).toBe(alert);
  const table = within(retained!).getByRole("region", {
    name: "Requests table",
  });
  expect(within(table).getByText("req-retained")).toBeTruthy();
  expect(
    await within(retained!).findByRole("region", {
      name: "Request trace · req-retained",
    }),
  ).toBeTruthy();
});

test("reselecting Requests keeps the Playground draft in the current workspace", async () => {
  setHost({ ...getHost()!, organizationId: "org-1" });
  results["identity.list"] = {
    ...directory,
    Workspaces: [...directory.Workspaces, { ID: "other", Name: "Other" }],
    Permissions: { ...directory.Permissions, other: ["view", "use"] },
  };
  open("#!/requests/playground");
  await screen.findByRole("tab", { name: "Playground", selected: true });
  const aliases = "Model aliases, comma-separated";
  fireEvent.change(screen.getByLabelText(aliases), {
    target: { value: "coding-primary" },
  });
  fireEvent.change(screen.getByLabelText("Input"), {
    target: { value: "Explain this example" },
  });

  const nav = screen.getByRole("navigation", { name: "Workspace" });
  const requests = within(nav).getByRole("button", { name: "Requests" });
  expect(requests.getAttribute("aria-current")).toBe("page");
  results["request.list"] = [{ ID: "refreshed-request" }];
  fireEvent.click(requests);
  await screen.findByText("refreshed-request");
  expect(
    screen.getByRole("tab", { name: "Request log", selected: true }),
  ).toBeTruthy();
  expect(location.hash).toBe("#!/requests");
  fireEvent.click(screen.getByRole("tab", { name: "Playground" }));
  expect(screen.getByLabelText(aliases)).toHaveProperty(
    "value",
    "coding-primary",
  );
  expect(screen.getByLabelText("Input")).toHaveProperty(
    "value",
    "Explain this example",
  );

  fireEvent.change(screen.getByRole("combobox", { name: "Workspace" }), {
    target: { value: "other" },
  });
  await screen.findByRole("tab", { name: "Playground", selected: true });
  expect(screen.getByLabelText(aliases)).toHaveProperty("value", "");
  expect(screen.getByLabelText("Input")).toHaveProperty("value", "");
});

test("Overview links only to the pages that the host offers", async () => {
  open();
  await screen.findByRole("button", { name: "Open Playground" });
  expect(
    screen.getByRole("button", { name: /Metered requests: 3/ }),
  ).toBeTruthy();
  expect(await screen.findByText("1 / 6 ready")).toBeTruthy();
  cleanup();

  // The host permits the playground, but not the page that contains it.
  permit(actions.filter((name) => name !== "shadow.compare"));
  open();
  await screen.findByText("0 / 5 ready");
  expect(screen.queryByRole("button", { name: "Open Playground" })).toBeNull();
  expect(screen.queryByRole("button", { name: /Requests/ })).toBeNull();
});

test("a view-only Overview offers administrator guidance and keeps each setup tile", async () => {
  results["identity.list"] = {
    ...directory,
    Permissions: { ...directory.Permissions, w: ["view"] },
  };
  results["provider.list"] = [];
  results["credential.list"] = [];
  results["alias.list"] = [];
  results["key.list"] = [];
  results["policy.get"] = {};
  results["usage.get"] = { Requests: 0 };
  open();
  const steps = [
    ["Providers", "Ask a workspace administrator to register model endpoints"],
    [
      "Provider keys",
      "Ask a workspace administrator to add upstream credentials",
    ],
    ["Aliases", "Ask a workspace administrator to map model names"],
    ["Policies", "Ask a workspace administrator to set routing limits"],
    ["Virtual keys", "Ask a workspace administrator to issue client tokens"],
    ["Requests", "Inspect live traffic"],
  ] as const;
  for (const [page, hint] of steps) {
    const tile = await screen.findByRole("button", {
      name: new RegExp(`${page}.*${hint}`),
    });
    fireEvent.click(tile);
    await screen.findByRole("heading", { level: 1, name: page });
    window.history.back();
    await screen.findByRole("heading", { level: 1, name: "Overview" });
    await screen.findByRole("button", {
      name: new RegExp(`${page}.*${hint}`),
    });
  }
  expect(await screen.findByText("0 / 6 ready")).toBeTruthy();
});

test("Overview setup failures show the request ID and unavailable guidance", async () => {
  const setupResults: Values = {
    "provider.list": [
      { Name: "a", Mock: true },
      { Name: "b", Mock: true },
    ],
    "credential.list": [{ ID: "c" }],
    "alias.list": [{ Name: "m", Routes: [{ Model: "m" }] }],
    "key.list": [{ ID: "k", Versions: [{ ID: "v1" }] }],
    "policy.get": { Inherited: [{ Limits: { RPM: 60 } }] },
    "status.get": [{ Provider: "a", Model: "m", Health: "healthy" }],
  };
  results = {
    ...results,
    ...setupResults,
  };
  open();
  await screen.findByText("2 configured · 2 mock");
  expect(screen.getByText("6 / 6 ready")).toBeTruthy();

  results["provider.list"] = Response.json(
    { code: "unavailable", requestId: "provider-unavailable" },
    { status: 503 },
  );
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  expect(
    await screen.findByText("2 configured · 2 mock · not refreshed"),
  ).toBeTruthy();
  expect(screen.getByRole("alert").textContent).toBe(
    "Could not load some setup checks. Refresh to try again. Providers: Could not verify the result. Check your connection and the current state before retrying. Request ID provider-unavailable",
  );
  expect(screen.getByText("1 active credential")).toBeTruthy();
  expect(screen.getByText("1 model route")).toBeTruthy();
  expect(screen.getByText("1 active key")).toBeTruthy();
  expect(screen.getByText("Effective policy active")).toBeTruthy();
  cleanup();

  results = {
    ...results,
    ...setupResults,
    "alias.list": Response.json(
      { code: "internal", requestId: "alias-internal" },
      { status: 500 },
    ),
  };
  open();
  expect(
    await screen.findByRole("button", { name: "Aliases Status unknown" }),
  ).toBeTruthy();
  expect(await screen.findByText("2 configured · 2 mock")).toBeTruthy();
  expect(screen.getByRole("alert").textContent).toBe(
    "Could not load some setup checks. Refresh to try again. Aliases: Request failed. Check its status before retrying. Request ID alias-internal",
  );
  expect(screen.getByText("1 active credential")).toBeTruthy();
  expect(screen.getByText("1 active key")).toBeTruthy();
  expect(screen.getByText("Effective policy active")).toBeTruthy();
});

test("Overview announces a readiness change when a key version expires without moving focus", async () => {
  const now = Date.parse("2027-01-02T00:00:00Z");
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  const revokedAt = new Date(now + 3000).toISOString();
  results = {
    ...results,
    "provider.list": [{ Name: "openai" }],
    "credential.list": [
      {
        ID: "credential-1",
        Provider: "openai",
        Status: { LastAttempt: new Date(now).toISOString(), Verified: true },
      },
    ],
    "alias.list": [
      { Name: "chat", Routes: [{ Provider: "openai", Model: "m" }] },
    ],
    "policy.get": { Inherited: [{ Limits: { RPM: 60 } }] },
    "key.list": [
      {
        ID: "primary",
        Name: "primary",
        Owner: "alice",
        Versions: [{ ID: "v1", RevokedAt: revokedAt }],
      },
      {
        ID: "derived",
        Name: "derived",
        Owner: "alice",
        ParentID: "primary",
        Versions: [{ ID: "v1" }],
      },
    ],
    "usage.get": {},
  };
  open();
  // Settle the directory and Overview requests while timers stay fake.
  for (
    let round = 0;
    round < 5 && !screen.queryByText("5 / 6 ready");
    round++
  ) {
    await act(async () => {
      for (let i = 0; i < 20; i++) await Promise.resolve();
    });
  }
  expect(screen.getByText("2 active keys")).toBeTruthy();
  expect(screen.getByText("5 / 6 ready")).toBeTruthy();
  const readiness = screen
    .getByText("5 / 6 ready")
    .closest<HTMLElement>('[role="status"]');
  expect(readiness).not.toBeNull();
  expect(readiness?.getAttribute("aria-live")).toBe("polite");

  const providers = screen.getByRole("button", {
    name: "Providers 1 configured",
  });
  providers.focus();
  expect(document.activeElement).toBe(providers);

  act(() => rs.advanceTimersByTime(3000));
  expect(screen.getByText("Issue client tokens")).toBeTruthy();
  expect(screen.getByText("4 / 6 ready")).toBeTruthy();
  expect(screen.getByText("4 / 6 ready").closest('[role="status"]')).toBe(
    readiness,
  );
  expect(readiness?.textContent).toBe("4 / 6 ready");
  expect(document.activeElement).toBe(providers);
});

test("a run trace links to a request only if the host offers Requests", async () => {
  const runs = [{ ID: "run-1", KeyID: "key-1" }];
  const event = { RunID: "run-1", At: "2026-01-02T00:00:00Z", DurationMS: 4 };
  results["run.list"] = runs;
  results["run.get"] = {
    Runs: runs,
    Timeline: [{ ...event, Kind: "request", RequestID: "req-1" }],
    Tools: [
      {
        ...event,
        RequestID: "req-2",
        CallID: "call-1",
        Name: "read",
        Outcome: "success",
      },
    ],
  };
  const permitted = [...actions, "run.list", "run.get"];
  permit(permitted);
  open("#!/agent-runs");
  await screen.findByRole("button", { name: "req-1 →" });
  expect(screen.getByRole("button", { name: "req-2 →" })).toBeTruthy();
  cleanup();

  permit(permitted.filter((name) => name !== "shadow.compare"));
  open("#!/agent-runs");
  expect((await screen.findByText("req-1")).tagName).toBe("SPAN");
  expect(screen.getByText("req-2").tagName).toBe("SPAN");
  expect(screen.queryByRole("button", { name: /^req-/ })).toBeNull();
});

test("no page requests an action that the host does not permit", async () => {
  const permitted = [
    "identity.list",
    "usage.get",
    "alias.list",
    "policy.get",
    "policy.set",
  ];
  permit(permitted);
  results["identity.list"] = { ...directory, InstallationOwner: true };
  open();
  await screen.findByText("0 / 1 ready");
  const nav = screen.getByRole("navigation", { name: "Workspace" });
  fireEvent.click(within(nav).getByRole("button", { name: "Policies" }));
  await screen.findByRole("button", { name: "Replace policy" });
  expect(screen.queryByRole("button", { name: "Clear cache" })).toBeNull();
  fireEvent.click(within(nav).getByRole("button", { name: "Access" }));
  await screen.findByRole("heading", { name: /^Workspaces/ });
  expect(screen.queryByRole("tab")).toBeNull();
  // The console offers no Aliases page here, so Overview needs no alias list.
  expect(new Set(calls.map((call) => call.action))).toEqual(
    new Set(["identity.list", "usage.get", "policy.get"]),
  );
});

test("Access keeps the team and workspace actions and drops the rest", async () => {
  open("#!/access");
  await screen.findByRole("button", { name: "+ Create workspace" });
  expect(screen.getByRole("button", { name: "+ Create team" })).toBeTruthy();
  for (const name of [
    "+ Invite user",
    "Revoke session",
    "+ Create organization",
  ])
    expect(screen.queryByRole("button", { name })).toBeNull();
  expect(screen.queryByRole("tab")).toBeNull();
});

test("scope creation actions stay hidden when the host does not permit them", async () => {
  permit(["identity.list", "usage.get"]);
  open("#!/access/scopes");
  await screen.findByRole("heading", { name: /^Workspaces/ });
  for (const name of ["+ Create team", "+ Create workspace", "+ Team"])
    expect(screen.queryByRole("button", { name })).toBeNull();
  expect(screen.queryByRole("button", { name: /^\+ Workspace/ })).toBeNull();
});

test.each([
  { action: "team.create", parent: "org-1", button: "+ Create team" },
  {
    action: "workspace.create",
    parent: "team-1",
    button: "+ Create workspace",
  },
])(
  "$action is blocked during refresh and after its parent loses manage access",
  async ({ action, parent, button }) => {
    open("#!/access/scopes");
    fireEvent.click(await screen.findByRole("button", { name: button }));
    const create = within(screen.getByRole("dialog"));
    fireEvent.change(create.getByLabelText("Name"), {
      target: { value: "Pending scope" },
    });

    let release!: (response: Response) => void;
    pendingIdentity = new Promise((resolve) => {
      release = resolve;
    });
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    fireEvent.click(
      create.getByRole("button", { name: /Create (team|workspace)/ }),
    );
    expect(calls.some((call) => call.action === action)).toBe(false);

    const changedDirectory = {
      ...directory,
      Permissions: { ...directory.Permissions, [parent]: ["view"] },
    };
    release(Response.json({ resultJson: JSON.stringify(changedDirectory) }));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: button })).toBeNull(),
    );
    fireEvent.click(
      create.getByRole("button", { name: /Create (team|workspace)/ }),
    );
    expect(calls.some((call) => call.action === action)).toBe(false);
  },
);

test.each([
  {
    action: "team.create",
    button: "+ Create team",
    parent: "org-1",
    name: "Refreshed org",
    changed: {
      ...directory,
      Organizations: [{ ID: "org-1", Name: "Refreshed org" }],
    },
    input: { Name: "Created after refresh", Organization: "org-1" },
  },
  {
    action: "workspace.create",
    button: "+ Create workspace",
    parent: "team-1",
    name: "Refreshed team",
    changed: {
      ...directory,
      Teams: [{ ID: "team-1", Name: "Refreshed team" }],
    },
    input: { Name: "Created after refresh", Team: "team-1" },
  },
])(
  "$action succeeds when its successful refresh arrives after the previous directory expires",
  async ({ action, button, name, changed, input }) => {
    const now = Date.parse("2026-12-30T00:00:00Z");
    rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
    open("#!/access/scopes");
    await act(async () => {
      for (let i = 0; i < 20; i++) await Promise.resolve();
    });
    fireEvent.click(screen.getByRole("button", { name: button }));
    const form = within(screen.getByRole("dialog"));
    fireEvent.change(form.getByLabelText("Name"), {
      target: { value: "Created after refresh" },
    });
    act(() => rs.advanceTimersByTime(59_000));

    let release!: (response: Response) => void;
    pendingIdentity = new Promise((resolve) => {
      release = resolve;
    });
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    act(() => rs.advanceTimersByTime(1000));
    release(Response.json({ resultJson: JSON.stringify(changed) }));
    await act(async () => {
      for (let i = 0; i < 20; i++) await Promise.resolve();
    });
    expect(screen.getByText(name)).toBeTruthy();

    fireEvent.click(
      form.getByRole("button", { name: /Create (team|workspace)/ }),
    );
    await act(async () => {
      for (let i = 0; i < 20; i++) await Promise.resolve();
    });
    expect(calls.find((call) => call.action === action)?.input).toEqual(input);
    expect(screen.getByText(name)).toBeTruthy();
  },
);

test("top-level scope creation offers available parents and submits only accepted fields", async () => {
  open("#!/access/scopes");
  fireEvent.click(await screen.findByRole("button", { name: "+ Create team" }));
  let form = within(screen.getByRole("dialog", { name: "Create team" }));
  expect(form.queryByLabelText("ID")).toBeNull();
  expect(form.getByLabelText("Organization ID")).toHaveProperty(
    "value",
    "org-1",
  );
  fireEvent.change(form.getByLabelText("Name"), {
    target: { value: "New team" },
  });
  fireEvent.click(form.getByRole("button", { name: "Create team" }));
  await waitFor(() =>
    expect(calls.find((call) => call.action === "team.create")?.input).toEqual({
      Name: "New team",
      Organization: "org-1",
    }),
  );

  fireEvent.click(
    await screen.findByRole("button", { name: "+ Create workspace" }),
  );
  form = within(screen.getByRole("dialog", { name: "Create workspace" }));
  expect(form.queryByLabelText("ID")).toBeNull();
  expect(form.getByLabelText("Team ID")).toHaveProperty("value", "team-1");
  fireEvent.change(form.getByLabelText("Name"), {
    target: { value: "New workspace" },
  });
  fireEvent.click(form.getByRole("button", { name: "Create workspace" }));
  await waitFor(() =>
    expect(
      calls.find((call) => call.action === "workspace.create")?.input,
    ).toEqual({ Name: "New workspace", Team: "team-1" }),
  );
});

test("scope row actions keep the parent fixed and submit no child ID", async () => {
  open("#!/access/scopes");
  fireEvent.click(await screen.findByRole("button", { name: "+ Team" }));
  let form = within(screen.getByRole("dialog", { name: "Create team" }));
  expect(form.queryByLabelText("ID")).toBeNull();
  expect(
    form.getByLabelText<HTMLInputElement>("Organization ID").readOnly,
  ).toBe(true);
  fireEvent.change(form.getByLabelText("Name"), {
    target: { value: "Row team" },
  });
  fireEvent.click(form.getByRole("button", { name: "Create team" }));
  await waitFor(() =>
    expect(calls.find((call) => call.action === "team.create")?.input).toEqual({
      Name: "Row team",
      Organization: "org-1",
    }),
  );

  fireEvent.click(
    await screen.findByRole("button", { name: "+ Workspace for Default" }),
  );
  form = within(screen.getByRole("dialog", { name: "Create workspace" }));
  expect(form.queryByLabelText("ID")).toBeNull();
  expect(form.getByLabelText<HTMLInputElement>("Team ID").readOnly).toBe(true);
  fireEvent.change(form.getByLabelText("Name"), {
    target: { value: "Row workspace" },
  });
  fireEvent.click(form.getByRole("button", { name: "Create workspace" }));
  await waitFor(() =>
    expect(
      calls.find((call) => call.action === "workspace.create")?.input,
    ).toEqual({ Name: "Row workspace", Team: "team-1" }),
  );
});

test("top-level scope creation offers only manageable parents", async () => {
  results["identity.list"] = {
    ...directory,
    Organizations: [
      ...directory.Organizations,
      { ID: "org-2", Name: "Second org" },
      { ID: "org-3", Name: "Read only org" },
    ],
    Teams: [
      ...directory.Teams,
      { ID: "team-2", Name: "Second team" },
      { ID: "team-3", Name: "Read only team" },
    ],
    Permissions: {
      ...directory.Permissions,
      "org-2": ["manage", "manage_roles"],
      "org-3": ["view", "manage_roles"],
      "team-2": ["manage", "manage_roles"],
      "team-3": ["view", "manage_roles"],
    },
  };
  open("#!/access/scopes");
  fireEvent.click(await screen.findByRole("button", { name: "+ Create team" }));
  let form = within(screen.getByRole("dialog", { name: "Create team" }));
  const organization =
    form.getByLabelText<HTMLSelectElement>("Organization ID");
  expect([...organization.options].map((option) => option.value)).toEqual([
    "",
    "org-1",
    "org-2",
  ]);
  expect(screen.getAllByRole("button", { name: "+ Team" })).toHaveLength(2);
  fireEvent.change(organization, { target: { value: "org-2" } });
  expect(organization.value).toBe("org-2");
  fireEvent.click(form.getByRole("button", { name: "Cancel" }));

  fireEvent.click(
    await screen.findByRole("button", { name: "+ Create workspace" }),
  );
  form = within(screen.getByRole("dialog", { name: "Create workspace" }));
  const team = form.getByLabelText<HTMLSelectElement>("Team ID");
  expect([...team.options].map((option) => option.value)).toEqual([
    "",
    "team-1",
    "team-2",
  ]);
  expect(
    screen.getByRole("button", { name: "+ Workspace for Default" }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "+ Workspace for Second team" }),
  ).toBeTruthy();
  expect(
    screen.queryByRole("button", { name: "+ Workspace for Read only team" }),
  ).toBeNull();
  fireEvent.change(team, { target: { value: "team-2" } });
  expect(team.value).toBe("team-2");
});

test("top-level creation preselects the only manageable parent", async () => {
  results["identity.list"] = {
    ...directory,
    Organizations: [
      ...directory.Organizations,
      { ID: "org-read-only", Name: "Read only org" },
    ],
    Teams: [
      ...directory.Teams,
      { ID: "team-read-only", Name: "Read only team" },
    ],
    Permissions: {
      ...directory.Permissions,
      "org-read-only": ["view", "manage_roles"],
      "team-read-only": ["view", "manage_roles"],
    },
  };
  open("#!/access/scopes");
  fireEvent.click(await screen.findByRole("button", { name: "+ Create team" }));
  let form = within(screen.getByRole("dialog", { name: "Create team" }));
  expect(form.getByLabelText<HTMLSelectElement>("Organization ID").value).toBe(
    "org-1",
  );
  expect(
    [...form.getByLabelText<HTMLSelectElement>("Organization ID").options].map(
      (option) => option.value,
    ),
  ).toEqual(["", "org-1"]);
  fireEvent.click(form.getByRole("button", { name: "Cancel" }));

  fireEvent.click(
    await screen.findByRole("button", { name: "+ Create workspace" }),
  );
  form = within(screen.getByRole("dialog", { name: "Create workspace" }));
  expect(form.getByLabelText<HTMLSelectElement>("Team ID").value).toBe(
    "team-1",
  );
  expect(
    [...form.getByLabelText<HTMLSelectElement>("Team ID").options].map(
      (option) => option.value,
    ),
  ).toEqual(["", "team-1"]);
});

test("hosted Access organization row shows the host organization name and its identifier", async () => {
  const org = "0193a000-0000-7000-8000-000000000010";
  results["identity.list"] = {
    ...directory,
    Organizations: [{ ID: org, Name: org }],
    Permissions: {
      ...directory.Permissions,
      [org]: ["view", "manage", "manage_roles"],
    },
  };
  setHost({
    ...getHost()!,
    organizationId: org,
    organizationName: "Acme Robotics",
  });
  open("#!/access/scopes");
  const heading = await screen.findByRole("heading", {
    name: "Organizations (1)",
  });
  const row = heading
    .closest("article")!
    .querySelector<HTMLElement>(".inset-row")!;
  expect(within(row).getByText("Acme Robotics").className).toContain(
    "cell-strong",
  );
  expect(within(row).getAllByText(org)).toHaveLength(1);
  expect(within(row).getByText(org).className).toContain("cell-mono");
});

test("hosted Access organization row shows one copy of an identifier without a host name", async () => {
  const org = "0193a000-0000-7000-8000-000000000010";
  results["identity.list"] = {
    ...directory,
    Organizations: [{ ID: org, Name: org }],
    Permissions: {
      ...directory.Permissions,
      [org]: ["view", "manage", "manage_roles"],
    },
  };
  setHost({ ...getHost()!, organizationId: org });
  open("#!/access/scopes");
  const heading = await screen.findByRole("heading", {
    name: "Organizations (1)",
  });
  const row = heading
    .closest("article")!
    .querySelector<HTMLElement>(".inset-row")!;
  expect(within(row).getByText(org).className).toContain("cell-strong");
  expect(within(row).getAllByText(org)).toHaveLength(1);
});

test("Usage has no statement tab without the billing actions", async () => {
  open("#!/usage/billing");
  await screen.findByRole("tab", { name: "Breakdown" });
  expect(
    screen.queryByRole("tab", { name: "Billing reconciliation" }),
  ).toBeNull();
});

test("provider forms send only the inputs that the service accepts", async () => {
  open("#!/providers");
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Add provider" }),
  );
  expect(screen.queryByLabelText(/Self-hosted provider/)).toBeNull();
  expect(screen.queryByLabelText(/Require a provider key/)).toBeNull();
  fireEvent.change(screen.getByLabelText("Name"), {
    target: { value: "openai" },
  });
  fireEvent.change(screen.getByLabelText("Base URL"), {
    target: { value: "https://api.openai.com" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Add provider" }));
  await waitFor(() =>
    expect(calls.find((call) => call.action === "provider.set")?.input).toEqual(
      {
        Name: "openai",
        BaseURL: "https://api.openai.com",
        RequiresKey: true,
        CreateOnly: true,
      },
    ),
  );
});

test("a provider name conflict shows its explanation and field with the request ID", async () => {
  setHost({ ...getHost()!, organizationId: "org-1" });
  results["provider.list"] = [{ Name: "alpha" }];
  results["provider.set"] = Response.json(
    {
      code: "already_exists",
      details: [
        {
          debug: {
            field: "/Name",
            message: "A provider with this name already exists.",
          },
        },
      ],
    },
    { status: 409, headers: { "X-Request-ID": "fixture-123" } },
  );
  open("#!/providers");
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Add provider" }),
  );
  fireEvent.change(screen.getByLabelText("Name"), {
    target: { value: "alpha" },
  });
  fireEvent.change(screen.getByLabelText("Base URL"), {
    target: { value: "https://alpha.example/v1" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Add provider" }));
  expect((await screen.findByRole("alert")).textContent).toBe(
    "A provider with this name already exists. (/Name) Request ID fixture-123",
  );

  results["provider.set"] = Response.json(
    {
      code: "invalid_argument",
      details: [
        {
          debug: {
            field: "/Name",
            message: "A provider name must not contain a slash.",
          },
        },
      ],
    },
    { status: 400, headers: { "X-Request-ID": "fixture-123" } },
  );
  const submit = screen.getByRole<HTMLButtonElement>("button", {
    name: "Add provider",
  });
  await waitFor(() => expect(submit.disabled).toBe(false));
  fireEvent.click(submit);
  await waitFor(() =>
    expect(screen.getByRole("alert").textContent).toBe(
      "A provider name must not contain a slash. (/Name) Request ID fixture-123",
    ),
  );
});

test("hosted provider presets require replacing loopback endpoints", async () => {
  const operations = ["/v1/chat/completions"];
  const loopbackPresets = [
    ["litellm", "LiteLLM", "http://localhost:4000"],
    ["lm-studio", "LM Studio", "http://127.0.0.1:1234"],
    ["ollama", "Ollama", "http://[::1]:11434"],
    ["vllm", "vLLM", "http://vllm.localhost:8000"],
  ];
  results["catalog.search"] = loopbackPresets.map(([ID, Name, BaseURL]) => ({
    ID,
    Name,
    BaseURL,
    RequiresKey: true,
    Operations: operations,
  }));
  setHost({ ...getHost()!, organizationId: "org-1" });

  open("#!/providers");
  fireEvent.click(await screen.findByRole("tab", { name: "Preset catalog" }));

  expect(
    await screen.findAllByText(
      "This local endpoint is unavailable in Gateway Cloud. Use a supported public HTTPS endpoint.",
    ),
  ).toHaveLength(4);
  expect(screen.queryByRole("button", { name: /^Use preset/ })).toBeNull();
  expect(
    screen.getAllByRole("button", { name: /^Set up manually for / }),
  ).toHaveLength(4);

  fireEvent.click(
    screen.getByRole("button", { name: "Set up manually for LiteLLM" }),
  );
  expect((screen.getByLabelText("Base URL") as HTMLInputElement).value).toBe(
    "",
  );
  expect(screen.getByDisplayValue(operations.join(", "))).toBeTruthy();
  expect(calls.some((call) => call.action === "provider.set")).toBe(false);
});

test("hosted provider deletion stays bound to the selected provider", async () => {
  permit([...actions, "provider.delete"]);
  results["provider.list"] = [{ Name: "alpha" }, { Name: "beta" }];
  results["provider.delete"] = Response.json(
    { code: "unavailable" },
    { status: 503 },
  );
  open("#!/providers");

  const alpha = await screen.findByRole("heading", { name: "alpha" });
  await screen.findByRole("heading", { name: "beta" });
  fireEvent.click(
    within(alpha.closest("article")!).getByRole("button", { name: "Delete" }),
  );
  const dialog = within(await screen.findByRole("dialog"));
  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  const confirmation = dialog.getByRole<HTMLInputElement>("checkbox", {
    name: "Remove this provider",
  });
  const deletions = () =>
    calls
      .filter(({ action }) => action === "provider.delete")
      .map(({ input }) => input);

  expect(name.value).toBe("alpha");
  expect(confirmation.checked).toBe(false);
  fireEvent.submit(name.form!);
  expect(deletions()).toEqual([]);

  fireEvent.click(confirmation);
  fireEvent.change(name, { target: { value: "beta" } });
  fireEvent.submit(name.form!);
  await dialog.findByRole("alert");
  expect(deletions()).toEqual([{ Name: "alpha" }]);
  expect(name.readOnly).toBe(true);
});

test("provider keys accept a secret and no reference", async () => {
  open("#!/provider-keys");
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Save provider key" }),
  );
  expect(screen.queryByRole("button", { name: "Secret reference" })).toBeNull();
  expect(screen.getByLabelText("New secret")).toBeTruthy();
  expect(
    screen.getByLabelText<HTMLInputElement>("Provider name").readOnly,
  ).toBe(false);
  expect(screen.getByLabelText<HTMLInputElement>("Name").readOnly).toBe(false);
  const account = screen.getByLabelText<HTMLInputElement>(
    "Upstream account (optional)",
  );
  expect(account.readOnly).toBe(false);
});

test.each([
  { binding: "assigned", fields: { Account: "test-team" }, value: "test-team" },
  { binding: "unassigned", fields: {}, value: "" },
])(
  "rotation keeps the selected key and its $binding upstream account",
  async ({ fields, value }) => {
    results["credential.list"] = [
      { Provider: "openai", Name: "shared", ...fields },
      { Provider: "anthropic", Name: "another", Account: "other-team" },
    ];
    open("#!/provider-keys");
    const row = await screen.findByRole("row", { name: /shared/ });
    fireEvent.click(within(row).getByRole("button", { name: "Rotate shared" }));
    const dialog = within(screen.getByRole("dialog"));
    const provider = dialog.getByLabelText<HTMLInputElement>("Provider name");
    const name = dialog.getByLabelText<HTMLInputElement>("Name");
    expect(provider.value).toBe("openai");
    expect(name.value).toBe("shared");
    expect(provider.readOnly).toBe(true);
    expect(name.readOnly).toBe(true);
    fireEvent.click(dialog.getByText(/^Optional account, quota group/));
    const account =
      dialog.getByLabelText<HTMLInputElement>(/^Upstream account/);
    expect(account.value).toBe(value);
    expect(account.readOnly).toBe(true);

    fireEvent.change(provider, { target: { value: "anthropic" } });
    fireEvent.change(name, { target: { value: "another" } });
    fireEvent.change(dialog.getByLabelText("New secret"), {
      target: { value: "new-key" },
    });
    fireEvent.submit(account.closest("form")!);
    await waitFor(() =>
      expect(
        calls
          .filter(({ action }) => action === "credential.set")
          .map(({ input }) => input),
      ).toEqual([{ Provider: "openai", Name: "shared", Secret: "new-key" }]),
    );
  },
);

test("provider keys include additional endpoints in search and provider counts", async () => {
  results["credential.list"] = [
    { Name: "alpha-account", Provider: "alpha", Endpoints: ["beta"] },
  ];
  open();
  fireEvent.click(await screen.findByRole("button", { name: "Provider keys" }));

  expect(await screen.findByText("Across 2 providers")).toBeTruthy();
  const search = screen.getByRole("searchbox", {
    name: "Filter provider keys",
  });
  fireEvent.change(search, { target: { value: "beta" } });
  expect(await screen.findByText("alpha-account")).toBeTruthy();

  const providerFilter = screen.getByRole("combobox", {
    name: "Filter by provider",
  });
  expect(
    within(providerFilter).getByRole("option", { name: "beta" }),
  ).toBeTruthy();
  fireEvent.change(providerFilter, { target: { value: "beta" } });
  expect(screen.getByText("alpha-account")).toBeTruthy();
});

test("an ended session returns to the host without a request", async () => {
  token = undefined;
  const { onReset } = open();
  await waitFor(() =>
    expect(onReset).toHaveBeenCalledWith("Your session ended. Sign in again."),
  );
  expect(calls).toEqual([]);
});
