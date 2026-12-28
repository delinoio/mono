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

/**
 * Opens Overview for workspaces with two mock providers and a healthy model.
 * The actions in `failing` fail until the test removes them. The actions in
 * `held` do not settle until the test calls `release`.
 */
function openOverview(
  failing: Set<string>,
  overrides: Values = {},
  held: string[] = [],
) {
  const gates = new Map<string, Promise<void>>();
  const releases = new Map<string, () => void>();
  function hold(action: string) {
    gates.set(
      action,
      new Promise<void>((resolve) =>
        releases.set(action, () => {
          gates.delete(action);
          resolve();
        }),
      ),
    );
  }
  held.forEach(hold);
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [
        { ID: "w", Name: "Workspace one" },
        { ID: "x", Name: "Workspace two" },
      ],
      Permissions: { w: ["view"], x: ["view"] },
    },
    "provider.list": [
      { Name: "a", Mock: true },
      { Name: "b", Mock: true },
    ],
    "credential.list": [],
    "alias.list": [],
    "key.list": [],
    "status.get": [{ Provider: "a", Model: "m", Health: "healthy" }],
    ...overrides,
  };
  const requests: {
    action: string;
    workspace: string;
    signal?: AbortSignal | null;
  }[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, workspace } = JSON.parse(String(options?.body));
    requests.push({ action, workspace, signal: options?.signal });
    const failed = failing.has(action);
    const result = results[action];
    if (workspace === "w") await gates.get(action);
    if (failed) {
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  return {
    hold,
    release: (action: string) => releases.get(action)!(),
    requests,
    results,
  };
}

const setupAlert = "Could not load some setup checks. Refresh to try again.";

function refresh() {
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
}

test("a failed provider refresh keeps the known setup status", async () => {
  const failing = new Set<string>();
  openOverview(failing);
  expect(await screen.findByText("2 configured · 2 mock")).toBeTruthy();
  expect(screen.getByText("1 / 6 ready")).toBeTruthy();

  failing.add("provider.list");
  refresh();
  expect(
    await screen.findByText("2 configured · 2 mock · not refreshed"),
  ).toBeTruthy();
  expect(screen.getByRole("alert").textContent).toBe(setupAlert);
  expect(screen.getByText("1 / 6 ready").className).toBe("badge badge-warning");

  failing.clear();
  refresh();
  expect(await screen.findByText("2 configured · 2 mock")).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.getByText("1 / 6 ready").className).toBe("badge badge-success");
});

test("a failed first load shows an unknown setup status", async () => {
  openOverview(new Set(["provider.list", "status.get"]));
  expect(await screen.findByText("Status unknown")).toBeTruthy();
  expect(screen.getByText("0 / 6 ready · 1 unknown")).toBeTruthy();
  expect(screen.queryByText("Register model endpoints")).toBeNull();
  expect(screen.getByText("Health status unknown")).toBeTruthy();
  expect(screen.queryByText("No probe data yet")).toBeNull();
  expect(screen.getAllByRole("alert").map((a) => a.textContent)).toEqual([
    setupAlert,
    "Could not load health status. Refresh to try again.",
  ]);
});

test("a failed health refresh marks the last result as old", async () => {
  const failing = new Set<string>();
  openOverview(failing);
  await screen.findByText("2 configured · 2 mock");
  expect(screen.getByText("1 model healthy").className).toBe(
    "badge badge-success",
  );

  failing.add("status.get");
  refresh();
  expect((await screen.findByRole("alert")).textContent).toBe(
    "Could not refresh health status. This is the last known result.",
  );
  expect(screen.getByText("1 model healthy").className).toBe("badge");
});

test("a failed check never shows the result of another workspace", async () => {
  const failing = new Set<string>();
  openOverview(failing);
  await screen.findByText("2 configured · 2 mock");

  failing.add("provider.list");
  fireEvent.change(screen.getByRole("combobox", { name: "Workspace" }), {
    target: { value: "x" },
  });
  expect(await screen.findByText("Status unknown")).toBeTruthy();
  expect(screen.queryByText("2 configured · 2 mock", { exact: false })).toBe(
    null,
  );
});

const configured: Values = {
  "credential.list": [{ ID: "c" }],
  "alias.list": [{ Name: "m" }],
  "key.list": [{ ID: "k", Versions: [{ ID: "v1" }] }],
};

test("one refresh checks readiness once and shows pending checks after usage updates", async () => {
  const { hold, release, requests, results } = openOverview(
    new Set(),
    configured,
  );
  expect(await screen.findByText("4 / 6 ready")).toBeTruthy();
  expect(await screen.findByText("1 model healthy")).toBeTruthy();

  requests.length = 0;
  results["usage.get"] = { Requests: 42 };
  hold("usage.get");
  hold("provider.list");
  hold("credential.list");
  refresh();
  await waitFor(() =>
    expect(screen.getAllByText("Loading status…")).toHaveLength(3),
  );
  release("usage.get");
  expect(await screen.findByText("42")).toBeTruthy();
  expect(screen.getAllByText("Loading status…")).toHaveLength(3);
  expect(screen.queryByText(/\/ 6 ready/)).toBeNull();
  expect(screen.queryByText("2 configured · 2 mock")).toBeNull();
  expect(screen.queryByText("1 active credential")).toBeNull();
  expect(screen.getByText("1 model route")).toBeTruthy();
  expect(screen.getByText("1 active key")).toBeTruthy();

  release("provider.list");
  expect(await screen.findByText("2 configured · 2 mock")).toBeTruthy();
  expect(screen.getAllByText("Loading status…")).toHaveLength(2);
  expect(screen.queryByText(/\/ 6 ready/)).toBeNull();
  release("credential.list");
  expect(await screen.findByText("5 / 6 ready")).toBeTruthy();
  expect(screen.queryByText("Loading status…")).toBeNull();
  expect(requests.map(({ action }) => action).sort()).toEqual([
    "alias.list",
    "credential.list",
    "identity.list",
    "key.list",
    "provider.list",
    "status.get",
    "usage.get",
  ]);
});

test("a workspace switch aborts refresh checks and ignores a late result", async () => {
  const failing = new Set<string>();
  const { hold, release, requests } = openOverview(failing);
  await screen.findByText("2 configured · 2 mock");

  requests.length = 0;
  hold("provider.list");
  refresh();
  const pending = await waitFor(() => {
    const request = requests.find(
      ({ action, workspace }) =>
        action === "provider.list" && workspace === "w",
    );
    expect(request).toBeDefined();
    return request!;
  });
  failing.add("provider.list");
  fireEvent.change(screen.getByRole("combobox", { name: "Workspace" }), {
    target: { value: "x" },
  });
  expect(await screen.findByText("Status unknown")).toBeTruthy();
  expect(pending.signal?.aborted).toBe(true);
  await act(async () => release("provider.list"));
  expect(screen.getByText("Status unknown")).toBeTruthy();
  expect(
    screen.queryByText("2 configured · 2 mock", { exact: false }),
  ).toBeNull();
});

test("a pending check is not shown as incomplete or empty", async () => {
  const { release } = openOverview(new Set(), configured, [
    "provider.list",
    "status.get",
  ]);
  // The other checks do not wait for the pending ones.
  expect(await screen.findByText("1 active credential")).toBeTruthy();
  expect(await screen.findByText("1 model route")).toBeTruthy();
  expect(await screen.findByText("1 active key")).toBeTruthy();
  // The provider step, the readiness badge and the health card.
  expect(screen.getAllByText("Loading status…")).toHaveLength(3);
  expect(screen.queryByText("Register model endpoints")).toBeNull();
  expect(screen.queryByText("/ 6 ready", { exact: false })).toBeNull();
  expect(screen.queryByText("No probe data yet")).toBeNull();
  expect(
    screen.queryByText("Send traffic or configure monitoring probes"),
  ).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();

  release("provider.list");
  expect(await screen.findByText("2 configured · 2 mock")).toBeTruthy();
  expect(screen.getByText("4 / 6 ready")).toBeTruthy();
  expect(screen.getByText("Loading status…")).toBeTruthy();
  release("status.get");
  expect(await screen.findByText("1 model healthy")).toBeTruthy();
  expect(screen.queryByText("Loading status…")).toBeNull();
});

test("a failed check is shown while another one is pending", async () => {
  openOverview(new Set(["status.get"]), configured, ["provider.list"]);
  expect((await screen.findByRole("alert")).textContent).toBe(
    "Could not load health status. Refresh to try again.",
  );
  expect(screen.getByText("Health status unknown")).toBeTruthy();
  // The provider step and the readiness badge.
  expect(screen.getAllByText("Loading status…")).toHaveLength(2);
});

test("a failed provider check keeps the other configured steps", async () => {
  openOverview(new Set(["provider.list"]), configured);
  expect(await screen.findByText("3 / 6 ready · 1 unknown")).toBeTruthy();
  expect(screen.getByText("Status unknown")).toBeTruthy();
  expect(screen.queryByText("Register model endpoints")).toBeNull();
  expect(screen.getByText("1 active credential")).toBeTruthy();
  expect(screen.getByText("1 model route")).toBeTruthy();
  expect(screen.getByText("1 active key")).toBeTruthy();
});

test("a confirmed empty provider list asks to register one", async () => {
  openOverview(new Set(), { ...configured, "provider.list": [] });
  expect(await screen.findByText("Register model endpoints")).toBeTruthy();
  expect(await screen.findByText("3 / 6 ready")).toBeTruthy();
});

test("a workspace whose only virtual key has expired is not ready for inference", async () => {
  openOverview(new Set(), {
    ...configured,
    "key.list": [
      {
        ID: "expired",
        ExpiresAt: "2026-01-06T00:00:00Z",
        Versions: [{ ID: "v1" }],
      },
    ],
  });
  expect(await screen.findByText("Issue client tokens")).toBeTruthy();
  expect(screen.queryByText("1 active key")).toBeNull();
  expect(screen.getByText("3 / 6 ready")).toBeTruthy();
});
