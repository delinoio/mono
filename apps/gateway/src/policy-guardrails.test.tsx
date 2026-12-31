// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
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

// The server's `policy` struct. Its guard is never omitted, and unset guard
// lists are encoded as null.
function policyLayer(guard: Values = {}, key = "") {
  return {
    Key: key,
    Customer: "",
    Access: {},
    Limits: {},
    Guard: {
      Rules: null,
      AllowNames: null,
      DenyNames: null,
      AllowTypes: null,
      DenyTypes: null,
      ...guard,
    },
    Priorities: null,
    TrustedCustomer: false,
  };
}

const workspaceGuard = {
  Rules: [{ ID: "r1", Pattern: "sk-live-secret", Action: "block" }],
  DenyNames: ["shell.exec"],
};

// Opens Policies and returns the guardrail card.
async function openGuardrails(policyGet: (input: Values) => Values) {
  const results: Values = {
    "identity.list": directory,
    "usage.get": { Requests: 3, Tokens: 12, MicroUSD: 812500 },
    "key.list": [{ ID: "key-1", Name: "ci-runner" }],
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    "provider.list": [],
    "credential.list": [],
    "alias.list": [],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const result =
      action === "policy.get"
        ? policyGet(JSON.parse(inputJson))
        : results[action];
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(screen.getByRole("button", { name: "Policies" }));
  const heading = await screen.findByRole("heading", {
    name: "Content & tool guardrails",
  });
  return heading.closest("article") as HTMLElement;
}

async function selectKey() {
  fireEvent.click(
    screen.getByRole("button", { name: "Virtual key effective" }),
  );
  await screen.findByRole("option", { name: "ci-runner (key-1)" });
  fireEvent.change(screen.getByLabelText("Select virtual key to inspect"), {
    target: { value: "key-1" },
  });
}

test("long guard tool identifiers render in a policy card badge list", async () => {
  const tool = `tool-${"x".repeat(73)}`;
  const card = await openGuardrails(() => ({
    Inherited: [policyLayer({ AllowNames: [tool] })],
    Direct: policyLayer(),
  }));
  const badge = within(card).getByText(tool, { selector: ".badge" });
  expect(badge.closest(".policy-grid .pill-list")).not.toBeNull();
});

test("policies show the workspace guard and never render its patterns", async () => {
  const card = await openGuardrails(() => ({
    Inherited: [policyLayer(workspaceGuard)],
    Direct: policyLayer(),
  }));
  await within(card).findByText("r1 · block");
  expect(within(card).getByText("Workspace policy")).toBeTruthy();
  expect(within(card).getByText("shell.exec")).toBeTruthy();
  expect(card.textContent).not.toContain("No custom content");
  expect(card.textContent).not.toContain("0 rules");
  expect(card.textContent).not.toContain("Virtual key policy");
  expect(document.body.textContent).not.toContain("sk-live-secret");
});

test("policies show the inherited and own guards of a virtual key", async () => {
  await openGuardrails(({ Key }) =>
    Key
      ? {
          Inherited: [
            policyLayer(workspaceGuard),
            policyLayer({}, "key-1"),
            policyLayer({ DenyTypes: ["custom"] }, "parent-1"),
          ],
          Direct: policyLayer(
            { DenyNames: ["web.search"], AllowTypes: [] },
            "key-1",
          ),
        }
      : { Inherited: [policyLayer()], Direct: policyLayer() },
  );
  await selectKey();
  // The card of a loading key is gone, so find the card of the loaded key.
  const card = (await screen.findByText("web.search")).closest(
    "article",
  ) as HTMLElement;
  expect(within(card).getByText("r1 · block")).toBeTruthy();
  expect(within(card).getByText("shell.exec")).toBeTruthy();
  expect(within(card).getByText("Parent key policy: parent-1")).toBeTruthy();
  expect(within(card).getByText("custom")).toBeTruthy();
  expect(
    within(card).getByText("Allowed tool types").nextElementSibling
      ?.textContent,
  ).toBe("None: all tool calls are denied");
  expect(card.textContent).not.toContain("0 rules");
  expect(document.body.textContent).not.toContain("sk-live-secret");
});

test("policies report no guard rules when no layer sets one", async () => {
  const card = await openGuardrails(() => ({
    Inherited: [policyLayer({ DenyNames: [], Rules: [] })],
    Direct: policyLayer(),
  }));
  await within(card).findByText(/No custom content or tool guardrails/);
});

// Submits the Look up by ID dialog for the workspace and returns its result.
async function lookUpPolicy() {
  fireEvent.click(screen.getByRole("button", { name: "Look up by ID" }));
  const dialog = screen.getByRole("dialog");
  fireEvent.click(
    within(dialog).getByRole("button", { name: "Inspect policy" }),
  );
  await within(dialog).findByText("Request ID request-1");
  return dialog;
}

test("a looked up policy never renders guard patterns", async () => {
  await openGuardrails(() => ({
    Inherited: [policyLayer(workspaceGuard)],
    Direct: policyLayer(),
  }));
  const dialog = await lookUpPolicy();
  expect(dialog.textContent).toContain('"ID": "r1"');
  expect(dialog.textContent).toContain('"Action": "block"');
  expect(dialog.textContent).toContain('"Pattern": "••••••"');
  expect(document.body.textContent).not.toContain("sk-live-secret");
});

test("a looked up policy shows its other fields and masks secret names", async () => {
  await openGuardrails(() => ({
    Inherited: [{ ...policyLayer(), Limits: { RPM: 4321 }, Token: "tk-1" }],
    Direct: policyLayer(),
  }));
  const dialog = await lookUpPolicy();
  expect(dialog.textContent).toContain('"RPM": 4321');
  expect(dialog.textContent).toContain('"Token": "••••••"');
  expect(dialog.textContent).not.toContain("tk-1");
});
