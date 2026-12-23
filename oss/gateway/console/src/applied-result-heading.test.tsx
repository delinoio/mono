// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

// Signs in as an owner on a Configuration tab. The management API returns a
// confirmation token for every request, as the server does in both phases.
function openConfiguration(tab: string, failConfirmation = false) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: ["manage_keys", "manage", "view"] },
    },
    "status.get": [],
    "config.history": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  const calls: { action: string; input: Values }[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson || "{}") as Values;
    calls.push({ action, input });
    if (failConfirmation && input.Confirmation) {
      return Response.json(
        { code: "internal", message: "internal" },
        { status: 500 },
      );
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(
        results[action] ?? { Version: 2, Changes: [], Confirmation: "token-1" },
      ),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", `#!/configuration/${tab}`);
  render(<Console />);
  return calls;
}

function button(name: string) {
  return screen.getByRole("button", { name });
}

function enter(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

// The accessible name of the dialog comes from its heading.
function dialogNamed(name: string) {
  return screen.findByRole("dialog", { name });
}

interface Flow {
  action: string;
  tab: string;
  open: string;
  preview: string;
  confirm: string;
  fields: Record<string, string>;
}

const flows: Flow[] = [
  {
    action: "backup.restore",
    tab: "backups",
    open: "Preview restore",
    preview: "Preview restore",
    confirm: "Restore backup",
    fields: {
      "Backup password": "example password",
      "Encrypted archive": "archive",
    },
  },
  {
    action: "config.rollback",
    tab: "history",
    open: "Preview rollback by version",
    preview: "Preview rollback",
    confirm: "Roll back configuration",
    fields: { "Revision number": "1" },
  },
];

async function submitPreview({ open, confirm, fields }: Flow) {
  fireEvent.click(await screen.findByRole("button", { name: open }));
  for (const [label, value] of Object.entries(fields)) enter(label, value);
  fireEvent.submit(document.querySelector("dialog form")!);
  await screen.findByRole("button", { name: confirm });
}

for (const flow of flows) {
  test(`${flow.action} heads the applied result differently from the preview`, async () => {
    const calls = openConfiguration(flow.tab);
    await submitPreview(flow);
    await dialogNamed(flow.preview);

    fireEvent.click(button(flow.confirm));
    await dialogNamed("Result");
    expect(screen.queryByRole("heading", { name: flow.preview })).toBeNull();
    expect(screen.queryByRole("button", { name: flow.confirm })).toBeNull();
    const [preview, confirmed] = calls.filter((c) => c.action === flow.action);
    expect(confirmed.input).toEqual({
      ...preview.input,
      Confirmation: "token-1",
    });
  });

  test(`${flow.action} keeps the preview heading when the confirmation fails`, async () => {
    openConfiguration(flow.tab, true);
    await submitPreview(flow);

    fireEvent.click(button(flow.confirm));
    await screen.findByRole("alert");
    await dialogNamed(flow.preview);
    expect(button(flow.confirm)).toBeTruthy();
  });
}

test("a confirmed config.apply keeps its Result heading", async () => {
  openConfiguration("runtime");
  await submitPreview({
    action: "config.preview",
    tab: "runtime",
    open: "Preview YAML",
    preview: "Preview YAML",
    confirm: "Apply revision",
    fields: { Configuration: "DefaultAlias: demo" },
  });
  await dialogNamed("Preview YAML");

  fireEvent.click(button("Apply revision"));
  await dialogNamed("Result");
  expect(screen.queryByRole("button", { name: "Apply revision" })).toBeNull();
});
