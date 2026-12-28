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
  const inspect = screen.getByRole("button", { name: `Inspect ${name}` });
  return within(inspect.closest("tr")!);
}

function activeCount() {
  return screen
    .getByText("Active keys")
    .closest("article")
    ?.querySelector("strong")?.textContent;
}

test("the row and Active filter change at expiry without reloading or changing the filter", () => {
  useDeadlineTimers();
  renderKeys([key("Direct", { ExpiresAt: deadline })]);

  expect(row("Direct").getByText("Active")).toBeTruthy();
  expect(row("Direct").getByRole("button", { name: "Rotate" })).toBeTruthy();
  expect(activeCount()).toBe("1");

  fireEvent.click(screen.getByRole("button", { name: "Active" }));
  act(() => rs.advanceTimersByTime(2999));
  expect(activeCount()).toBe("1");
  act(() => rs.advanceTimersByTime(1));
  expect(activeCount()).toBe("0");
  expect(screen.queryByRole("button", { name: "Inspect Direct" })).toBeNull();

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

test("only the previous version loses its immediate revoke action when grace ends", () => {
  useDeadlineTimers();
  const onOpen = rs.fn();
  render(
    <OperationDialog
      view={{
        page: "Virtual keys",
        row: key("Overlap", {
          Versions: [{ ID: "v1", RevokedAt: deadline }, { ID: "v2" }],
        }),
      }}
      session={{ ID: "local" }}
      permissions={permissions}
      onOpen={onOpen}
      onClose={() => {}}
      onRefresh={() => {}}
      onReset={() => {}}
    />,
  );
  const previous = within(screen.getByText("v1").closest(".version-row")!);
  const current = within(screen.getByText("v2").closest(".version-row")!);

  expect(previous.getByText("Active")).toBeTruthy();
  fireEvent.click(previous.getByRole("button", { name: "Revoke version" }));
  expect(onOpen).toHaveBeenCalledWith({
    action: "key.revoke",
    initial: { KeyID: "Overlap", "VersionID?": "v1" },
  });

  act(() => rs.advanceTimersByTime(3000));
  expect(previous.getByText("Revoked")).toBeTruthy();
  expect(previous.queryByRole("button", { name: "Revoke version" })).toBeNull();
  expect(current.getByText("Active")).toBeTruthy();
  expect(current.getByRole("button", { name: "Revoke version" })).toBeTruthy();
});
