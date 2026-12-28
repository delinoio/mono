// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, restoreSession, type Values } from "./operations";

// The first test of this file pays for the cold start of the console. On a busy
// runner the sign-in form then appears after more than the 1 s default of
// findBy, although each request and render still follows in order.
const signOutWait = { timeout: 10_000 };
rs.setConfig({ testTimeout: 30_000 });

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const expired = () =>
  Response.json(
    { code: "unauthenticated", message: "private details" },
    { status: 401 },
  );
const denied = () =>
  Response.json(
    { code: "permission_denied", message: "private details" },
    { status: 403 },
  );

// Signs in as an owner at `route`. A `Response` result answers its action.
function openAt(route: string, results: Values) {
  const answers: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: ["manage", "manage_keys", "view"] },
    },
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    "key.list": [{ ID: "key-a" }],
    "config.get": { DefaultAlias: "coding-primary" },
    ...results,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const result = answers[action];
    if (result instanceof Response) return result.clone();
    return Response.json({ resultJson: JSON.stringify(result ?? null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/" + route);
  return render(<Console />);
}

async function expectSignedOut() {
  await screen.findByLabelText("Email address", {}, signOutWait);
  expect(restoreSession(window)).toBeNull();
  const notice = screen.getByRole("alert").textContent;
  expect(notice).toContain("Authentication failed");
  expect(document.body.textContent).not.toContain("private details");
}

test.each([
  ["Budget alerts", "health/budgets", "budget.alerts"],
  ["Audit log", "health/audit", "audit.list"],
  ["My sessions", "access/sessions", "session.list"],
  ["Hybrid", "access/hybrid", "hybrid.status"],
  ["Revisions", "configuration/history", "config.history"],
  ["Provider presets", "providers/presets", "catalog.search"],
  ["Health monitoring, which has no visible error", "health", "monitor.get"],
])("%s returns to sign-in when its session ended", async (_, route, action) => {
  openAt(route, { [action]: expired() });
  await expectSignedOut();
});

test("a key policy that finds the session ended returns to sign-in", async () => {
  openAt("policies", { "policy.get": {} });
  fireEvent.click(
    await screen.findByRole("button", { name: "Virtual key effective" }),
  );
  await screen.findByRole("option", { name: "key-a (key-a)" });
  // The workspace policy loads before the selection. Fail the key's reply.
  rs.spyOn(globalThis, "fetch").mockImplementation(async () => expired());
  fireEvent.change(screen.getByLabelText("Select virtual key to inspect"), {
    target: { value: "key-a" },
  });
  await expectSignedOut();
});

test("a denied request keeps the session and shows its own message", async () => {
  openAt("health/budgets", { "budget.alerts": denied() });
  await screen.findByText(/Access denied/);
  expect(restoreSession(window)).toEqual({ ID: "local" });
  expect(screen.queryByLabelText("Email address")).toBeNull();
  expect(document.body.textContent).not.toContain("private details");
});

test("a failed sign-in keeps its own error on the form", async () => {
  rs.spyOn(globalThis, "fetch").mockImplementation(async () => expired());
  render(<Console />);
  fireEvent.change(await screen.findByLabelText("Email address"), {
    target: { value: "owner@example.org" },
  });
  fireEvent.change(screen.getByPlaceholderText("Enter your password"), {
    target: { value: "wrong" },
  });
  fireEvent.submit(document.getElementById("signin")!);
  await waitFor(() =>
    expect(screen.getByRole("alert").textContent).toContain(
      "Authentication failed",
    ),
  );
  expect(screen.getByLabelText("Email address")).toBeTruthy();
});
