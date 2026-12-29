// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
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

function policy(model: string) {
  return { Effective: { Models: [model] } };
}

/**
 * Signs in on the virtual key scope of Policies and holds each `policy.get`
 * reply until the test settles it.
 */
async function openKeyScope() {
  const waiting = new Map<string, (value: unknown) => void>();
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
    "key.list": [{ ID: "key-a" }, { ID: "key-b" }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const { Key } = JSON.parse(inputJson || "{}") as Values;
    const result =
      action !== "policy.get"
        ? results[action]
        : !Key
          ? policy("workspace-model")
          : await new Promise((resolve) => waiting.set(String(Key), resolve));
    if (result instanceof Error) {
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({ resultJson: JSON.stringify(result ?? null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/policies");
  render(<Console />);
  fireEvent.click(
    await screen.findByRole("button", { name: "Virtual key effective" }),
  );
  await screen.findByRole("option", { name: "key-a (key-a)" });

  return {
    async select(id: string) {
      fireEvent.change(screen.getByLabelText("Select virtual key to inspect"), {
        target: { value: id },
      });
      if (id) await waitFor(() => expect(waiting.has(id)).toBe(true));
    },
    async refresh(id: string) {
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(waiting.has(id)).toBe(true));
    },
    async settle(id: string, value: unknown) {
      // The console reads the reply before the timer fires, and act renders
      // the result before it returns. A timer alone can fire before React
      // renders.
      await act(async () => {
        waiting.get(id)!(value);
        waiting.delete(id);
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
    },
  };
}

function busy() {
  return screen.queryByText("Loading policy…") !== null;
}

test("a late reply cannot replace the policy of the selected key", async () => {
  const keys = await openKeyScope();
  await keys.select("key-a");
  await keys.select("key-b");

  await keys.settle("key-b", policy("model-b"));
  await keys.settle("key-a", policy("model-a"));

  expect(screen.getByText("model-b")).toBeTruthy();
  expect(screen.queryByText("model-a")).toBeNull();
  expect(busy()).toBe(false);
});

test("a superseded reply leaves the newer request loading", async () => {
  const keys = await openKeyScope();
  await keys.select("key-a");
  await keys.select("key-b");

  await keys.settle("key-a", policy("model-a"));
  expect(screen.queryByText("model-a")).toBeNull();
  expect(busy()).toBe(true);

  await keys.settle("key-b", policy("model-b"));
  expect(screen.getByText("model-b")).toBeTruthy();
  expect(busy()).toBe(false);
});

test("a late reply cannot fill the panel after the selection is cleared", async () => {
  const keys = await openKeyScope();
  await keys.select("key-a");
  await keys.select("");
  expect(busy()).toBe(false);

  await keys.settle("key-a", policy("model-a"));
  expect(screen.queryByText("model-a")).toBeNull();
});

test("a selected key shows its policy, and a failure shows only the error", async () => {
  const keys = await openKeyScope();
  await keys.select("key-a");
  expect(busy()).toBe(true);
  await keys.settle("key-a", policy("model-a"));
  expect(screen.getByText("model-a")).toBeTruthy();
  expect(busy()).toBe(false);

  await keys.select("key-b");
  await keys.settle("key-b", new Error("failed"));
  expect(screen.getByRole("alert").textContent).toContain("Request failed.");
  expect(screen.queryByText("model-a")).toBeNull();
  expect(busy()).toBe(false);
});

test("refresh reads the policy of the selected key again", async () => {
  const keys = await openKeyScope();
  await keys.select("key-a");
  await keys.settle("key-a", policy("model-a"));
  expect(screen.getByText("model-a")).toBeTruthy();

  await keys.refresh("key-a");
  await keys.settle("key-a", policy("model-a2"));
  expect(screen.getByText("model-a2")).toBeTruthy();
  expect(screen.queryByText("model-a")).toBeNull();
  expect(busy()).toBe(false);
});

test("a failed refresh does not leave the earlier key policy as current", async () => {
  const keys = await openKeyScope();
  await keys.select("key-a");
  await keys.settle("key-a", policy("model-a"));

  await keys.refresh("key-a");
  await keys.settle("key-a", new Error("failed"));
  expect(screen.getByRole("alert").textContent).toContain("Request failed.");
  expect(screen.queryByText("model-a")).toBeNull();
  expect(busy()).toBe(false);
});

test("a loading key shows no workspace policy and no active badge", async () => {
  const keys = await openKeyScope();
  expect(screen.getByText("workspace-model")).toBeTruthy();

  await keys.select("key-a");
  expect(busy()).toBe(true);
  expect(screen.queryByText("workspace-model")).toBeNull();
  expect(screen.queryByText("Effective limits")).toBeNull();
  expect(screen.queryByText("Effective policy active")).toBeNull();

  await keys.settle("key-a", policy("model-a"));
  expect(screen.getByText("model-a")).toBeTruthy();
  expect(screen.getByText("Effective policy active")).toBeTruthy();
});

test("a failed key shows no workspace policy, and clearing the selection restores it", async () => {
  const keys = await openKeyScope();
  await keys.select("key-a");
  await keys.settle("key-a", policy("model-a"));
  await keys.select("key-b");
  await keys.settle("key-b", new Error("failed"));

  expect(screen.getByRole("alert").textContent).toContain("Request failed.");
  expect(screen.queryByText("workspace-model")).toBeNull();
  expect(screen.queryByText("model-a")).toBeNull();
  expect(screen.queryByText("Effective limits")).toBeNull();
  expect(screen.queryByText("Effective policy active")).toBeNull();

  await keys.select("");
  expect(screen.getByText("workspace-model")).toBeTruthy();
  expect(screen.getByText("Effective policy active")).toBeTruthy();
});
