// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

/** Signs in as an owner on `route`. An `Error` reply fails the request. */
function openConsole(route: string, action: string, reply: unknown) {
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
    [action]: reply,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const request = JSON.parse(String(options?.body));
    const result = results[request.action];
    if (result instanceof Error) {
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({ resultJson: JSON.stringify(result ?? null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/" + route);
  render(<Console />);
}

const lists = [
  {
    action: "config.history",
    route: "configuration/history",
    empty: "No revisions recorded yet",
    rows: [{ Version: 7 }],
    row: "v7",
  },
  {
    action: "session.list",
    route: "access/sessions",
    empty: "No active sessions returned.",
    rows: [{ ID: "session-other" }],
    row: "session-other",
  },
];

for (const { action, route, empty, rows, row } of lists) {
  test(`a failed ${action} load is not shown as an empty list`, async () => {
    openConsole(route, action, new Error("failed"));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Request failed.",
    );
    expect(screen.queryByText(empty)).toBeNull();
  });

  test(`an empty ${action} result shows the empty state`, async () => {
    openConsole(route, action, []);
    expect(await screen.findByText(empty)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  test(`${action} rows still render`, async () => {
    openConsole(route, action, rows);
    expect(await screen.findByText(row)).toBeTruthy();
    expect(screen.queryByText(empty)).toBeNull();
  });
}
