// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  MOCK_IDS,
  createMockTransport,
  type MockTransportOptions,
} from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

type SourceMethod = "ListTemplates" | "ListSnapshots";

/**
 * Fails one request of each source list with the same transient internal
 * error. In `first` mode the first page of each list fails; in `later` mode
 * the continuation page fails after the first page loaded. The retry of each
 * list succeeds, and the mock records every request token.
 */
function scriptedSourceTransport(
  phase: "first" | "later",
  options: MockTransportOptions = {},
) {
  const mock = createMockTransport(options);
  const failed = new Set<SourceMethod>();
  const tokens: Record<SourceMethod, string[]> = {
    ListTemplates: [],
    ListSnapshots: [],
  };
  const seen: Record<string, number> = {};
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      seen[method.name] = (seen[method.name] ?? 0) + 1;
      if (method.name === "ListTemplates" || method.name === "ListSnapshots") {
        const source = method.name;
        const token =
          (rest[3] as { pageToken?: string } | undefined)?.pageToken ?? "";
        tokens[source].push(token);
        const selected = phase === "first" ? token === "" : token !== "";
        if (selected && !failed.has(source)) {
          failed.add(source);
          throw new ConnectError("the same transient failure", Code.Internal);
        }
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, tokens, seen };
}

async function openCreateDialog(transport: Transport) {
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }, WAIT),
    );
  });
  return screen.findByRole("dialog", { name: "Create a sandbox" }, WAIT);
}

function sourceAlerts(alerts: HTMLElement[]) {
  expect(alerts).toHaveLength(2);
  const templates = alerts.find((alert) =>
    alert.textContent?.includes("Templates:"),
  );
  const snapshots = alerts.find((alert) =>
    alert.textContent?.includes("Snapshots:"),
  );
  expect(templates).toBeTruthy();
  expect(snapshots).toBeTruthy();
  expect(templates!.textContent).toContain("Something went wrong. Try again.");
  expect(templates!.textContent).not.toContain("Snapshots");
  expect(snapshots!.textContent).toContain("Something went wrong. Try again.");
  expect(snapshots!.textContent).not.toContain("Templates");
  return { templates: templates!, snapshots: snapshots! };
}

async function pressEnter(control: HTMLElement) {
  control.focus();
  await act(async () => {
    fireEvent.keyDown(control, { key: "Enter" });
    // A native button fires click for Enter; happy-dom does not synthesize it.
    fireEvent.click(control);
  });
}

test("names each failed source list and retries each source separately", async () => {
  const fixture = scriptedSourceTransport("first");
  const dialog = within(await openCreateDialog(fixture.transport));
  await waitFor(
    () => expect(dialog.getAllByRole("alert")).toHaveLength(2),
    WAIT,
  );
  const { templates, snapshots } = sourceAlerts(dialog.getAllByRole("alert"));
  const templatesRetry = within(templates).getByRole("button", {
    name: "Try again loading templates",
  });
  const snapshotsRetry = within(snapshots).getByRole("button", {
    name: "Try again loading snapshots",
  });
  expect(
    within(templates).queryByRole("button", { name: "Try again" }),
  ).toBeNull();
  expect(
    within(snapshots).queryByRole("button", { name: "Try again" }),
  ).toBeNull();

  const labels = dialog.getByLabelText<HTMLTextAreaElement>("Labels");
  await act(async () => {
    fireEvent.input(labels, { target: { value: "team=keep" } });
  });

  await pressEnter(templatesRetry);
  await waitFor(
    () => expect(dialog.getAllByRole("alert")).toHaveLength(1),
    WAIT,
  );
  expect(fixture.tokens.ListTemplates).toEqual(["", ""]);
  expect(fixture.tokens.ListSnapshots).toEqual([""]);
  const remaining = dialog.getByRole("alert");
  expect(remaining.textContent).toContain("Snapshots:");
  expect(labels.value).toBe("team=keep");

  await pressEnter(snapshotsRetry);
  await waitFor(
    () => expect(dialog.queryAllByRole("alert")).toHaveLength(0),
    WAIT,
  );
  expect(fixture.tokens.ListSnapshots).toEqual(["", ""]);
  expect(labels.value).toBe("team=keep");
  expect(fixture.seen.CreateSandbox ?? 0).toBe(0);
}, 30_000);

test("keeps the two continuation retries distinct on the second page", async () => {
  const fixture = scriptedSourceTransport("later", {
    extraSnapshots: 200,
    extraTemplates: 200,
  });
  const dialog = within(await openCreateDialog(fixture.transport));
  await waitFor(
    () => expect(dialog.getAllByRole("alert")).toHaveLength(2),
    WAIT,
  );
  expect(dialog.getByText("Some templates are not shown yet.")).toBeTruthy();
  expect(dialog.getByText("Some snapshots are not shown yet.")).toBeTruthy();
  const { templates, snapshots } = sourceAlerts(dialog.getAllByRole("alert"));
  const templatesRetry = within(templates).getByRole("button", {
    name: "Try again loading templates",
  });
  const snapshotsRetry = within(snapshots).getByRole("button", {
    name: "Try again loading snapshots",
  });
  const failedTemplateToken = fixture.tokens.ListTemplates.at(-1)!;
  const failedSnapshotToken = fixture.tokens.ListSnapshots.at(-1)!;
  expect(failedTemplateToken).not.toBe("");
  expect(failedSnapshotToken).not.toBe("");
  const templateRequests = fixture.tokens.ListTemplates.length;
  const snapshotRequests = fixture.tokens.ListSnapshots.length;

  await pressEnter(templatesRetry);
  await waitFor(
    () => expect(dialog.getAllByRole("alert")).toHaveLength(1),
    WAIT,
  );
  expect(fixture.tokens.ListTemplates).toHaveLength(templateRequests + 1);
  expect(fixture.tokens.ListTemplates.at(-1)).toBe(failedTemplateToken);
  expect(fixture.tokens.ListSnapshots).toHaveLength(snapshotRequests);
  expect(dialog.queryByText("Some templates are not shown yet.")).toBeNull();

  await pressEnter(snapshotsRetry);
  await waitFor(
    () => expect(dialog.queryAllByRole("alert")).toHaveLength(0),
    WAIT,
  );
  expect(fixture.tokens.ListSnapshots).toHaveLength(snapshotRequests + 1);
  expect(fixture.tokens.ListSnapshots.at(-1)).toBe(failedSnapshotToken);
  expect(dialog.queryByText("Some snapshots are not shown yet.")).toBeNull();
  expect(fixture.seen.CreateSandbox ?? 0).toBe(0);
}, 60_000);
