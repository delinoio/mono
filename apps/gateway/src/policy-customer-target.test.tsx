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

function policy(extra: Values = {}): Values {
  return {
    Key: "",
    Customer: "",
    Access: { Models: ["model-a"] },
    Limits: { RPM: 120, Budget: 5000000 },
    Guard: { Rules: [] },
    Priorities: [],
    TrustedCustomer: false,
    ...extra,
  };
}

/** Opens Policies with workspace, key and customer policy replies. */
async function openPolicies() {
  const calls: { action: string; input: Values }[] = [];
  const workspace = policy();
  const keys: Record<string, Values> = {
    "key-a": policy({ Key: "key-a", Limits: { RPM: 60, Budget: 5000000 } }),
  };
  const customers: Record<string, Values> = {
    "customer-a": policy({
      Customer: "customer-a",
      Limits: { RPM: 90, Budget: 5000000 },
    }),
  };
  const results: Values = {
    "identity.list": directory,
    "usage.get": { Requests: 3, Tokens: 12, MicroUSD: 812500 },
    "key.list": [{ ID: "key-a", Name: "key-a" }],
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    "provider.list": [],
    "credential.list": [],
    "alias.list": [],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson || "{}") as Values;
    calls.push({ action, input });
    let result = results[action];
    if (action === "policy.get") {
      const key = String(input.Key ?? "");
      const customer = String(input.Customer ?? "");
      const inherited = [workspace];
      if (customer)
        inherited.push(customers[customer] ?? policy({ Customer: customer }));
      result = {
        Inherited: inherited,
        Direct: key ? (keys[key] ?? policy({ Key: key })) : {},
        Effective: {},
      };
    }
    if (action === "policy.set") result = input;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/policies");
  render(<Console />);
  await screen.findByText("Effective limits");
  return { calls };
}

test("policy lookup offers the customer target", async () => {
  const { calls } = await openPolicies();
  fireEvent.click(screen.getByRole("button", { name: "Look up by ID" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByLabelText("Virtual key ID (optional)")).toBeTruthy();
  const customer = dialog.getByLabelText("Customer ID (optional)");
  fireEvent.change(customer, { target: { value: "customer-a" } });
  fireEvent.click(dialog.getByRole("button", { name: "Inspect policy" }));
  await waitFor(() =>
    expect(
      calls.some(
        (call) =>
          call.action === "policy.get" && call.input.Customer === "customer-a",
      ),
    ).toBe(true),
  );
  expect(await dialog.findByText(/"RPM": 90/)).toBeTruthy();
});

test("policy replacement replaces the selected customer policy", async () => {
  const { calls } = await openPolicies();
  fireEvent.click(screen.getByRole("button", { name: "Replace policy" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(
    dialog.getByLabelText(
      "Virtual key ID (optional — blank for workspace policy)",
    ),
  ).toBeTruthy();
  const customer = dialog.getByLabelText(
    "Customer ID (optional — blank for workspace policy)",
  );
  fireEvent.change(customer, { target: { value: "customer-a" } });
  fireEvent.focusOut(customer);
  await waitFor(() =>
    expect(
      (dialog.getByLabelText("Requests / min (RPM)") as HTMLInputElement).value,
    ).toBe("90"),
  );
  fireEvent.change(dialog.getByLabelText("Requests / min (RPM)"), {
    target: { value: "70" },
  });
  fireEvent.click(dialog.getByLabelText("Replace the selected policy"));
  fireEvent.click(dialog.getByRole("button", { name: "Replace policy" }));
  await waitFor(() =>
    expect(calls.some((call) => call.action === "policy.set")).toBe(true),
  );
  const sent = calls.find((call) => call.action === "policy.set")!;
  expect(sent.input.Customer).toBe("customer-a");
  expect(sent.input.Key).toBeFalsy();
  expect(sent.input.Limits).toEqual({ RPM: 70, Budget: 5000000 });
});

test("a replacement target cannot be both a key and a customer", async () => {
  const { calls } = await openPolicies();
  fireEvent.click(screen.getByRole("button", { name: "Replace policy" }));
  const dialog = within(screen.getByRole("dialog"));
  const key = dialog.getByLabelText(
    "Virtual key ID (optional — blank for workspace policy)",
  );
  fireEvent.change(key, { target: { value: "key-a" } });
  fireEvent.focusOut(key);
  await waitFor(() =>
    expect(
      (dialog.getByLabelText("Requests / min (RPM)") as HTMLInputElement).value,
    ).toBe("60"),
  );
  const customer = dialog.getByLabelText(
    "Customer ID (optional — blank for workspace policy)",
  );
  fireEvent.change(customer, { target: { value: "customer-a" } });
  fireEvent.focusOut(customer);
  expect(
    await dialog.findByText(
      "Enter a virtual key ID or a customer ID, not both.",
    ),
  ).toBeTruthy();
  expect(dialog.queryByLabelText("Requests / min (RPM)")).toBeNull();
  expect(
    (
      dialog.getByRole("button", {
        name: "Replace policy",
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);
  fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
  expect(calls.some((call) => call.action === "policy.set")).toBe(false);
});
