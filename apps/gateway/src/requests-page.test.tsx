// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

// Signs in on a Requests view. Each queued shadow comparison reply is used once.
function openRequests(route: string, shadowReplies: Response[] = []) {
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
      Permissions: { w: ["manage", "view", "use"] },
    },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "shadow.compare") return shadowReplies.shift()!;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", route);
  render(<Console />);
}

test("a failed shadow comparison removes the earlier report", async () => {
  openRequests("#!/requests/shadow", [
    Response.json({
      requestId: "request-2",
      resultJson: JSON.stringify({ Primary: { Requests: 41 } }),
    }),
    Response.json(
      { code: "invalid_argument", message: "invalid" },
      { status: 400 },
    ),
  ]);
  await screen.findByRole("tab", {
    name: "Shadow comparison",
    selected: true,
  });
  const submit = () =>
    fireEvent.click(
      screen.getByRole("button", { name: "Compare shadow traffic" }),
    );

  submit();
  await screen.findByText(/"Requests": 41/);
  submit();
  await screen.findByRole("alert");
  expect(screen.queryByText(/"Requests": 41/)).toBeNull();
});

function tab(name: string) {
  return screen.getByRole("tab", { name });
}

function press(key: string) {
  fireEvent.keyDown(document.activeElement!, { key });
}

function tabStops() {
  return screen
    .getAllByRole("tab")
    .filter((item) => item.tabIndex === 0)
    .map((item) => item.textContent);
}

test("arrow, Home and End keys move focus between tabs without selecting", async () => {
  openRequests("#!/requests");
  await screen.findByRole("tab", { name: "Request log", selected: true });
  expect(tabStops()).toEqual(["Request log"]);

  act(() => tab("Request log").focus());
  press("ArrowRight");
  expect(document.activeElement).toBe(tab("Playground"));
  expect(tabStops()).toEqual(["Playground"]);
  press("End");
  expect(document.activeElement).toBe(tab("Shadow comparison"));
  press("ArrowRight");
  expect(document.activeElement).toBe(tab("Request log"));
  press("ArrowLeft");
  expect(document.activeElement).toBe(tab("Shadow comparison"));
  press("Home");
  expect(document.activeElement).toBe(tab("Request log"));
  press("End");
  expect(tab("Request log").getAttribute("aria-selected")).toBe("true");
  expect(location.hash).toBe("#!/requests");

  // Leaving the list returns the tab stop to the selected tab.
  act(() => screen.getByRole("tabpanel").focus());
  expect(tabStops()).toEqual(["Request log"]);
});

test("every tab controls the panel that shows the selected tab", async () => {
  openRequests("#!/requests");
  await screen.findByRole("tab", { name: "Request log", selected: true });
  const panel = screen.getByRole("tabpanel", { name: "Request log" });
  for (const item of screen.getAllByRole("tab")) {
    expect(item.getAttribute("aria-controls")).toBe(panel.id);
  }

  fireEvent.click(tab("Shadow comparison"));
  expect(screen.getByRole("tabpanel", { name: "Shadow comparison" })).toBe(
    panel,
  );
  expect(tabStops()).toEqual(["Shadow comparison"]);
  expect(panel.textContent).toContain("Compare shadow traffic");
});
