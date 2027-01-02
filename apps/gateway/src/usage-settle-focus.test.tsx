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

const directory: Values = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Organizations: [],
  Teams: [],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [],
  Permissions: { w: ["manage", "view"] },
};

const record = (ID: string, eligible: boolean): Values => ({
  ID,
  At: "2026-12-27T02:15:05Z",
  Provider: "openai",
  Account: "acme",
  Model: "gpt-5",
  Basis: "unknown",
  Usage: { Input: 1, Output: 0 },
  MicroUSD: eligible ? 0 : 1200,
  ReconciliationEligible: eligible,
});

function openUsage(afterSettlement: () => Promise<Values[]> | Values[]) {
  let reconciled = false;
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    let result: unknown = [];
    if (action === "identity.list") result = directory;
    if (action === "usage.list")
      result = reconciled
        ? await afterSettlement()
        : [record("request-a", true)];
    if (action === "usage.reconcile") {
      reconciled = true;
      result = { ID: "request-a", MicroUSD: 1200 };
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage/records");
  render(<Console />);
}

async function submitSettlement(requestId = "request-a") {
  const settle = await screen.findByRole("button", {
    name: `Settle ${requestId}`,
  });
  await waitFor(() =>
    expect(document.activeElement).toBe(
      screen.getByRole("heading", { name: "Usage" }),
    ),
  );
  settle.focus();
  expect(document.activeElement).toBe(settle);
  fireEvent.click(settle);

  const form = within(screen.getByRole("dialog"));
  fireEvent.change(form.getByLabelText("Verified charge in USD"), {
    target: { value: "0.0012" },
  });
  fireEvent.click(
    form.getByLabelText("I verified the final charge with the provider"),
  );
  fireEvent.click(form.getByRole("button", { name: "Settle a request" }));
  return await screen.findByRole<HTMLDialogElement>("dialog", {
    name: "Settle a request",
  });
}

async function dismissResult(dialog: HTMLDialogElement, ready: () => void) {
  await waitFor(() => expect(dialog.textContent).toContain("Request ID"));
  await waitFor(ready);
  // The browser closes a dialog on Escape after an unprevented cancel event.
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(
    true,
  );
  dialog.close();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
}

test("closing a Usage settlement result focuses the settled row after Settle disappears", async () => {
  openUsage(() => [record("request-a", false)]);
  const dialog = await submitSettlement();
  await dismissResult(dialog, () =>
    expect(
      screen.queryByRole("button", { name: "Settle request-a" }),
    ).toBeNull(),
  );
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Inspect request-a" }),
  );
});

test("closing a Usage settlement result focuses the ledger when the settled row is gone", async () => {
  openUsage(() => [record("request-b", false)]);
  const dialog = await submitSettlement();
  await dismissResult(dialog, () =>
    expect(
      screen.queryByRole("button", { name: "Inspect request-a" }),
    ).toBeNull(),
  );
  expect(document.activeElement).toBe(
    screen.getByRole("region", { name: "Usage records table" }),
  );
});

test("a delayed Usage refresh focuses the settled row after its dialog closed", async () => {
  let finishRefresh: (() => void) | undefined;
  openUsage(
    () =>
      new Promise<Values[]>((resolve) => {
        finishRefresh = () => resolve([record("request-a", false)]);
      }),
  );
  const dialog = await submitSettlement();
  await dismissResult(dialog, () => expect(finishRefresh).toBeDefined());
  const settle = screen.getByRole("button", { name: "Settle request-a" });
  expect(document.activeElement).toBe(settle);
  finishRefresh?.();
  await waitFor(() =>
    expect(
      screen.queryByRole("button", { name: "Settle request-a" }),
    ).toBeNull(),
  );
  await waitFor(() =>
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Inspect request-a" }),
    ),
  );
});
