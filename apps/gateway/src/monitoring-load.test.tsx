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
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const emptyRules = "No monitoring alert rules configured.";
const emptyDeliveries = "No webhook deliveries recorded.";
const loadFailed = /^Could not load monitoring details\./;

type Reply = () => Response | Promise<Response>;

const reply = (value: unknown): Response =>
  Response.json({ requestId: "request-1", resultJson: JSON.stringify(value) });

const failures: [string, Reply][] = [
  ["server error", () => Response.json({ code: "internal" }, { status: 500 })],
  ["transport error", () => Promise.reject(new TypeError("network"))],
];

const monitoring = (Rules: Values[], Deliveries: Values[]): Reply => {
  return () => reply({ Config: { Rules, Publish: [] }, Deliveries });
};

/** Signs in as an owner and opens a Health sub-tab. */
function openHealth(route: string, monitorReplies: Reply[]) {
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
      Permissions: { w: ["manage", "view"] },
    },
    "status.get": [{ Provider: "local", Model: "m1", Health: "healthy" }],
    "budget.alerts": [],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action !== "monitor.get") return reply(results[action] ?? null);
    // The last reply answers every later request.
    const next =
      monitorReplies.length > 1 ? monitorReplies.shift() : monitorReplies[0];
    return next!();
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/health/" + route);
  render(<Console />);
}

const selectTab = (name: string | RegExp) =>
  fireEvent.click(screen.getByRole("tab", { name }));

const monitoringTab = () =>
  screen.getByRole("tab", { name: /^Alert rules & Webhooks/ });

for (const [name, failure] of failures) {
  test(`a ${name} from monitor.get is not an empty result`, async () => {
    openHealth("monitoring", [failure]);

    expect((await screen.findByRole("alert")).textContent).toMatch(loadFailed);
    expect(screen.queryByText(emptyRules)).toBeNull();
    expect(screen.queryByText(emptyDeliveries)).toBeNull();
    expect(screen.getByRole("heading", { name: "Alert rules" })).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Webhook deliveries" }),
    ).toBeTruthy();
    expect(monitoringTab().textContent).toContain("—");

    selectTab("Service health");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText("No failed deliveries")).toBeNull();
    expect(
      screen.getByText("Monitoring details could not be loaded"),
    ).toBeTruthy();
    expect(screen.getByText("local / m1")).toBeTruthy();

    selectTab("Budget alerts");
    expect(await screen.findByText("No budget alerts triggered")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });
}

test("a pending monitor.get is not an empty result", async () => {
  openHealth("monitoring", [() => new Promise<Response>(() => {})]);

  expect(await screen.findByText("Loading monitoring details…")).toBeTruthy();
  expect(screen.queryByText(emptyRules)).toBeNull();
  expect(screen.queryByText(emptyDeliveries)).toBeNull();
});

test("an empty monitor.get result shows both empty states", async () => {
  openHealth("monitoring", [monitoring([], [])]);

  expect(await screen.findByText(emptyRules)).toBeTruthy();
  expect(screen.getByText(emptyDeliveries)).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(monitoringTab().textContent).toBe("Alert rules & Webhooks");

  selectTab("Service health");
  expect(screen.getByText("No failed deliveries")).toBeTruthy();
});

test("monitor.get rules and deliveries render", async () => {
  openHealth("monitoring", [
    monitoring(
      [{ Name: "nightly-check", Kind: "anomaly" }],
      [{ Event: { ID: "evt-1" }, Held: true, Attempts: 2 }],
    ),
  ]);

  expect(await screen.findByText("nightly-check")).toBeTruthy();
  expect(screen.getByText("evt-1")).toBeTruthy();
  expect(screen.queryByText(emptyRules)).toBeNull();
  expect(screen.queryByText(emptyDeliveries)).toBeNull();
  expect(monitoringTab().textContent).toBe("Alert rules & Webhooks1");
});

test("a failed reload keeps the rows and reports the failure", async () => {
  openHealth("monitoring", [
    monitoring([{ Name: "nightly-check", Kind: "anomaly" }], []),
    failures[0][1],
  ]);
  await screen.findByText(emptyDeliveries);

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));

  await waitFor(() =>
    expect(screen.getByRole("alert").textContent).toMatch(loadFailed),
  );
  expect(screen.getByText("nightly-check")).toBeTruthy();
  expect(screen.queryByText(emptyDeliveries)).toBeNull();
});
