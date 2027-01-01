// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { OperationDialog } from "./dialog";
import type { Values } from "./operations";
import { VirtualKeysPage } from "./pages/access-policy";
import type { PageContext } from "./pages/types";

const now = Date.parse("2026-12-28T00:00:00Z");
const deadline = new Date(now + 3000).toISOString();
const past = new Date(now - 1000).toISOString();
const permissions = ["view", "manage", "use"];

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

function useDeadlineTimers() {
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
}

function renderKeys(rows: Values[]) {
  const context = { permissions, data: rows, open: () => {} };
  render(<VirtualKeysPage {...(context as unknown as PageContext)} />);
}

function key(name: string, fields: Values = {}) {
  return {
    ID: name,
    Name: name,
    Owner: "operator",
    Versions: [{ ID: "v1" }],
    ...fields,
  };
}

function row(name: string) {
  const inspect = screen.getByRole("button", {
    name: `Inspect ${name} (${name})`,
  });
  return within(inspect.closest("tr")!);
}

function activeCount() {
  return screen
    .getByText("Active keys")
    .closest("article")
    ?.querySelector("strong")?.textContent;
}

function revokedCount() {
  return screen
    .getByText("Revoked keys")
    .closest("article")
    ?.querySelector("strong")?.textContent;
}

function renderInspector(
  selected: Values,
  virtualKeys: Values[] = [selected],
  allowed = permissions,
) {
  const onOpen = rs.fn();
  const view = { page: "Virtual keys", row: selected } as const;
  const { rerender } = render(inspector(virtualKeys));

  function inspector(keys: Values[]) {
    return (
      <OperationDialog
        view={view}
        session={{ ID: "local" }}
        directory={{
          Actor: "operator",
          Users: [{ ID: "operator" }],
          Permissions: {},
        }}
        directoryFresh
        permissions={allowed}
        virtualKeys={keys}
        onOpen={onOpen}
        onClose={() => {}}
        onRefresh={() => {}}
        onReset={() => {}}
      />
    );
  }
  return { onOpen, refresh: (keys: Values[]) => rerender(inspector(keys)) };
}

function expectPrimaryActions(offered: boolean) {
  for (const name of [
    "Issue ephemeral key",
    "Change key limits",
    "Rotate key",
    "Schedule rotation",
    "Cancel rotation",
  ]) {
    expect(Boolean(screen.queryByRole("button", { name }))).toBe(offered);
  }
}

test("the row and Active filter change at expiry without reloading or changing the filter", () => {
  useDeadlineTimers();
  renderKeys([key("Direct", { ExpiresAt: deadline })]);

  expect(row("Direct").getByText("Active")).toBeTruthy();
  expect(
    row("Direct").getByRole("button", { name: "Rotate Direct (Direct)" }),
  ).toBeTruthy();
  expect(activeCount()).toBe("1");

  fireEvent.click(screen.getByRole("button", { name: "Active" }));
  act(() => rs.advanceTimersByTime(2999));
  expect(activeCount()).toBe("1");
  act(() => rs.advanceTimersByTime(1));
  expect(activeCount()).toBe("0");
  expect(
    screen.queryByRole("button", { name: "Inspect Direct (Direct)" }),
  ).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "All" }));
  expect(row("Direct").getByText("Expired")).toBeTruthy();
  expect(row("Direct").getAllByRole("button")).toHaveLength(1);
});

test("revoking the last version and losing a parent exclude keys from the active count", () => {
  useDeadlineTimers();
  renderKeys([
    key("Solo", { Versions: [{ ID: "v1", RevokedAt: past }] }),
    key("Parent", { RevokedAt: past }),
    key("Child", { ParentID: "Parent" }),
    key("Missing parent", { ParentID: "missing" }),
    key("Live parent", { ExpiresAt: deadline }),
    key("Live child", { ParentID: "Live parent" }),
  ]);

  for (const name of ["Solo", "Parent"]) {
    expect(row(name).getByText("Revoked")).toBeTruthy();
    expect(row(name).getAllByRole("button")).toHaveLength(1);
  }
  expect(row("Child").getByText("Parent unavailable")).toBeTruthy();
  expect(row("Missing parent").getByText("Parent unavailable")).toBeTruthy();
  expect(row("Live child").getByText("Active")).toBeTruthy();
  expect(activeCount()).toBe("2");

  act(() => rs.advanceTimersByTime(3000));
  expect(row("Live child").getByText("Parent unavailable")).toBeTruthy();
  expect(activeCount()).toBe("0");
});

test("a key with every version revoked stays revoked after expiry", () => {
  useDeadlineTimers();
  renderKeys([
    key("Gone", {
      ExpiresAt: new Date(now - 50_000).toISOString(),
      Versions: [{ ID: "v1", RevokedAt: new Date(now - 90_000).toISOString() }],
    }),
  ]);

  expect(row("Gone").getByText("Revoked")).toBeTruthy();
  expect(revokedCount()).toBe("1");

  fireEvent.click(screen.getByRole("button", { name: "Revoked" }));
  expect(row("Gone").getByText("Revoked")).toBeTruthy();
});

test("request caps stay exact while token caps keep their compact display", () => {
  renderKeys([key("Direct", { Requests: 1500, Tokens: 1500 })]);

  expect(row("Direct").getAllByRole("cell")[3].textContent).toBe(
    "1,500 req · 2K tok",
  );
});

test("duplicate virtual key names keep row actions distinguishable by key ID", () => {
  const open = rs.fn();
  const keys = [
    key("key-1", { Name: "Valid" }),
    key("key-2", { Name: "Valid" }),
  ];
  const context = { permissions, data: keys, open };
  render(<VirtualKeysPage {...(context as unknown as PageContext)} />);

  for (const label of ["Rotate Valid", "Edit Valid", "Inspect Valid"]) {
    expect(
      screen.getByRole("button", { name: `${label} (key-1)` }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", { name: `${label} (key-2)` }),
    ).toBeTruthy();
  }
  for (const label of ["Revoke Valid (key-1)", "Revoke Valid (key-2)"]) {
    expect(screen.getByRole("button", { name: label })).toBeTruthy();
  }

  fireEvent.click(screen.getByRole("button", { name: "Rotate Valid (key-2)" }));
  expect(open).toHaveBeenCalledWith({
    action: "key.rotate",
    initial: { KeyID: "key-2" },
  });
});

test("the active primary inspector loses lifecycle actions as the key expires while open", () => {
  useDeadlineTimers();
  renderInspector(key("Direct", { ExpiresAt: deadline }));
  expectPrimaryActions(true);
  const limits = screen.getByRole("button", { name: "Change key limits" });
  limits.focus();
  expect(document.activeElement).toBe(limits);

  act(() => rs.advanceTimersByTime(3000));
  expectPrimaryActions(false);
  expect(screen.getByRole("button", { name: "Inspect policy" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Revoke key" })).toBeTruthy();
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Inspect policy" }),
  );
});

test("a primary inspector follows the refreshed key even while open", () => {
  useDeadlineTimers();
  const selected = key("Direct");
  const { refresh } = renderInspector(selected);
  expectPrimaryActions(true);

  refresh([{ ...selected, RevokedAt: past }]);
  expectPrimaryActions(false);
  expect(screen.getByRole("button", { name: "Inspect policy" })).toBeTruthy();
});

test("an inspector omits primary actions for a derived key with or without an active parent", () => {
  useDeadlineTimers();
  const child = key("Child", { ParentID: "Parent" });
  const parent = key("Parent", { ExpiresAt: deadline });
  const { onOpen } = renderInspector(child, [parent, child]);
  expectPrimaryActions(false);
  fireEvent.click(screen.getByRole("button", { name: "Inspect policy" }));
  expect(onOpen).toHaveBeenCalledWith({
    action: "policy.get",
    initial: { KeyID: "Child", "Key?": "Child" },
  });

  act(() => rs.advanceTimersByTime(3000));
  expectPrimaryActions(false);
  expect(screen.getByRole("button", { name: "Revoke key" })).toBeTruthy();
});

test("an active primary inspector still requires management permissions", () => {
  useDeadlineTimers();
  const selected = key("Direct");
  renderInspector(selected, [selected], ["view"]);
  expectPrimaryActions(false);
  expect(screen.getByRole("button", { name: "Inspect policy" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Revoke key" })).toBeNull();
});

test("version revocation actions name their own version ID", () => {
  useDeadlineTimers();
  renderInspector(
    key("Overlap", {
      Versions: [{ ID: "v1", RevokedAt: deadline }, { ID: "v2" }],
    }),
  );

  expect(
    screen
      .getAllByRole("button", { name: /^Revoke version / })
      .map((action) => action.getAttribute("aria-label")),
  ).toEqual(["Revoke version v1", "Revoke version v2"]);
});

test("only the previous version loses its immediate revoke action when grace ends", () => {
  useDeadlineTimers();
  const { onOpen } = renderInspector(
    key("Overlap", {
      Versions: [{ ID: "v1", RevokedAt: deadline }, { ID: "v2" }],
    }),
  );
  const previous = within(screen.getByText("v1").closest(".version-row")!);
  const current = within(screen.getByText("v2").closest(".version-row")!);

  expect(previous.getByText("Active")).toBeTruthy();
  fireEvent.click(previous.getByRole("button", { name: "Revoke version v1" }));
  expect(onOpen).toHaveBeenCalledWith({
    action: "key.revoke",
    initial: { KeyID: "Overlap", "VersionID?": "v1" },
  });

  act(() => rs.advanceTimersByTime(3000));
  expect(previous.getByText("Revoked")).toBeTruthy();
  expect(
    previous.queryByRole("button", { name: "Revoke version v1" }),
  ).toBeNull();
  expect(current.getByText("Active")).toBeTruthy();
  expect(
    current.getByRole("button", { name: "Revoke version v2" }),
  ).toBeTruthy();
  expectPrimaryActions(true);
});

test("focus stays in the open key inspector when the focused version action disappears", () => {
  useDeadlineTimers();
  renderInspector(
    key("Grace", {
      ExpiresAt: new Date(now + 60_000).toISOString(),
      Versions: [{ ID: "v1", RevokedAt: new Date(now + 2650).toISOString() }],
    }),
  );
  const revoke = screen.getByRole("button", { name: "Revoke version v1" });
  revoke.focus();
  expect(document.activeElement).toBe(revoke);

  act(() => rs.advanceTimersByTime(2650));
  expect(
    screen.queryByRole("button", { name: "Revoke version v1" }),
  ).toBeNull();
  expect(screen.getByRole("dialog").contains(document.activeElement)).toBe(
    true,
  );
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Inspect policy" }),
  );
});

test("focus stays on the dialog close button when an unfocused version action disappears", () => {
  useDeadlineTimers();
  renderInspector(
    key("Grace", {
      ExpiresAt: new Date(now + 60_000).toISOString(),
      Versions: [{ ID: "v1", RevokedAt: new Date(now + 2650).toISOString() }],
    }),
  );
  const revoke = screen.getByRole("button", { name: "Revoke version v1" });
  revoke.focus();
  const close = screen.getByRole("button", { name: "Close" });
  close.focus();
  expect(document.activeElement).toBe(close);

  act(() => rs.advanceTimersByTime(2650));
  expect(
    screen.queryByRole("button", { name: "Revoke version v1" }),
  ).toBeNull();
  expect(document.activeElement).toBe(close);
});

test("a named ephemeral row shows its key ID with the parent name", () => {
  renderKeys([
    key("parent-id", { Name: "Parent" }),
    key("child-id", { Name: "Child", ParentID: "parent-id" }),
  ]);

  const child = within(
    screen
      .getByRole("button", { name: "Inspect Child (child-id)" })
      .closest("tr")!,
  );
  expect(child.getByText("child-id · parent: Parent")).toBeTruthy();
});
