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

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Organizations: [],
  Teams: [],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [],
  Permissions: { w: ["manage_keys", "manage", "view", "use"] },
};

function mockGateway(responses: Values) {
  const results: Values = {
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
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
}

function queueRow(label: string) {
  return screen.getByText(label).nextElementSibling as HTMLElement;
}

async function openPolicies(responses: Values) {
  mockGateway(responses);
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(screen.getByRole("button", { name: "Policies" }));
  await screen.findByText("Effective limits");
}

test("policies show the configured queue limits in the workspace and key scopes", async () => {
  const policy: Values = {
    Queue: {
      Enabled: true,
      Depth: 100,
      MaxWaitSeconds: 30,
      Priorities: { fast: 3, slow: 1 },
    },
  };
  await openPolicies({
    "policy.get": policy,
    "key.list": [{ ID: "key-1", Name: "ci-runner" }],
  });
  expect(queueRow("Request queueing").textContent).toBe("Enabled");
  expect(queueRow("Max queue depth").textContent).toBe("100 requests");
  expect(queueRow("Queue deadline").textContent).toBe("30 s");
  const classes = within(queueRow("Priority classes"));
  expect(classes.getByText("fast")).toBeTruthy();
  expect(classes.getByText("slow")).toBeTruthy();

  // A different key policy proves that the rows read the selected scope.
  policy.Queue = { Enabled: true, Depth: 2500, MaxWaitSeconds: 45 };
  fireEvent.click(
    screen.getByRole("button", { name: "Virtual key effective" }),
  );
  await screen.findByRole("option", { name: "ci-runner (key-1)" });
  fireEvent.change(screen.getByLabelText("Select virtual key to inspect"), {
    target: { value: "key-1" },
  });
  await waitFor(() =>
    expect(queueRow("Max queue depth").textContent).toBe("2,500 requests"),
  );
  expect(queueRow("Queue deadline").textContent).toBe("45 s");
  expect(queueRow("Priority classes").textContent).toBe("Default");
});

test.each([{ Queue: { Enabled: false, Depth: 0, MaxWaitSeconds: 0 } }, {}])(
  "policies show Default for unset queue limits: %j",
  async (policy) => {
    await openPolicies({ "policy.get": policy });
    expect(queueRow("Request queueing").textContent).toBe("Disabled");
    expect(queueRow("Max queue depth").textContent).toBe("Default");
    expect(queueRow("Queue deadline").textContent).toBe("Default");
  },
);

test("policies show that a disabled queue does not queue requests", async () => {
  await openPolicies({
    "policy.get": {
      Queue: { Enabled: false, Depth: 100, MaxWaitSeconds: 75 },
    },
  });
  expect(queueRow("Request queueing").textContent).toBe("Disabled");
  expect(queueRow("Max queue depth").textContent).toBe("100 requests");
  expect(queueRow("Queue deadline").textContent).toBe("75 s");
});
