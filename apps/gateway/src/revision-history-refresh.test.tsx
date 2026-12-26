// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

/**
 * Signs in as an owner on the revisions tab. Each confirmed apply or rollback
 * adds a revision, unless the confirmation fails.
 */
function openHistory(failConfirmation = false) {
  const revisions = [{ Version: 1 }, { Version: 2, Actor: "applier" }];
  const calls: string[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson || "{}") as Values;
    calls.push(action);
    if (input.Confirmation) {
      if (failConfirmation) {
        return Response.json({ code: "internal" }, { status: 500 });
      }
      revisions.push({ Version: revisions.length + 1 });
    }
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
      "config.get": {},
      "config.history": [...revisions],
    };
    return Response.json({
      resultJson: JSON.stringify(
        results[action] ?? { Changes: [], Confirmation: "token-1" },
      ),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/configuration/history");
  render(<Console />);
  return calls;
}

function loads(calls: string[]) {
  return calls.filter((action) => action === "config.history").length;
}

interface Flow {
  action: string;
  open: string;
  field: [string, string];
  confirm: string;
}

const flows: Flow[] = [
  {
    action: "config.apply",
    open: "Preview YAML",
    field: ["Configuration", "DefaultAlias: demo"],
    confirm: "Apply revision",
  },
  {
    action: "config.rollback",
    open: "Preview rollback by version",
    field: ["Revision number", "1"],
    confirm: "Roll back configuration",
  },
];

async function confirm({ open, field: [label, value], confirm }: Flow) {
  fireEvent.click(await screen.findByRole("button", { name: open }));
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
  fireEvent.submit(document.querySelector("dialog form")!);
  fireEvent.click(await screen.findByRole("button", { name: confirm }));
}

for (const flow of flows) {
  test(`the revision list includes the result of ${flow.action}`, async () => {
    const calls = openHistory();
    await screen.findByText("v2");

    await confirm(flow);
    await screen.findByText("v3");
    expect(loads(calls)).toBe(2);
  });

  test(`a failed ${flow.action} leaves the revision list unchanged`, async () => {
    const calls = openHistory(true);
    await screen.findByText("v2");

    await confirm(flow);
    await within(screen.getByRole("dialog")).findByRole("alert");
    expect(screen.queryByText("v3")).toBeNull();
    expect(screen.getByText("v2")).toBeTruthy();
    expect(loads(calls)).toBe(1);
  });
}

test("a revision row shows its applier only when one is recorded", async () => {
  openHistory();
  const actor = async (version: string) =>
    within((await screen.findByText(version)).closest("tr")!).getAllByRole(
      "cell",
    )[2].textContent;

  expect(await actor("v2")).toBe("applier");
  expect(await actor("v1")).toBe("—");
});

test("opening the revisions tab again keeps the first load", async () => {
  const calls = openHistory();
  await screen.findByText("v2");

  fireEvent.click(screen.getByRole("tab", { name: "Runtime & YAML" }));
  fireEvent.click(screen.getByRole("tab", { name: "Revisions & Rollback" }));
  await waitFor(() => expect(screen.getByText("v2")).toBeTruthy());
  expect(loads(calls)).toBe(1);
});
