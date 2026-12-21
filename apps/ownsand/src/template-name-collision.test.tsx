// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { createClient, type Transport } from "@connectrpc/connect";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { shortIdText } from "./components/ui.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function press(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

/** A mock transport that records the template ids of DeleteTemplate requests. */
function recordingTransport() {
  const mock = createMockTransport();
  const deleted: string[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "DeleteTemplate") {
        deleted.push((rest[3] as { templateId: string }).templateId);
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, deleted };
}

async function renderTemplates(names: string[]) {
  const { transport, deleted } = recordingTransport();
  const client = createClient(SnapshotService, transport);
  const ids: string[] = [];
  for (const name of names) {
    ids.push(
      (
        await client.createTemplate({
          organizationId: MOCK_IDS.acme,
          snapshotId: MOCK_IDS.snapshot,
          name,
        })
      ).template!.templateId,
    );
  }
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`, {
    transport,
  });
  await screen.findByRole("list", { name: "Templates" });
  await settle(60);
  return { ids, deleted };
}

const templateRows = () =>
  within(screen.getByRole("list", { name: "Templates" })).getAllByRole(
    "listitem",
  );
const rowOf = (templateId: string) =>
  templateRows().find((row) =>
    row.querySelector(`code[title="${templateId}"]`),
  )!;

describe("templates whose names look the same", () => {
  test("each row shows its template id and each Delete names its template", async () => {
    // The two names differ only in the length of the space run, which the
    // rendered row collapses.
    const { ids } = await renderTemplates(["Base image", "Base  image"]);
    const snapshotShort = shortIdText(MOCK_IDS.snapshot);
    const buttons: string[] = [];
    for (const id of ids) {
      const row = rowOf(id);
      expect(row).toBeTruthy();
      expect(row.textContent).toContain("Template");
      expect(within(row).getByText(shortIdText(id))).toBeTruthy();
      const button = within(row).getByRole("button", { name: /^Delete/ });
      expect(button.textContent).toBe("Delete");
      const name = button.getAttribute("aria-label")!;
      expect(name.startsWith("Delete")).toBe(true);
      expect(name).toContain(shortIdText(id));
      expect(name.endsWith(`from snapshot ${snapshotShort}`)).toBe(true);
      buttons.push(name);
    }
    expect(new Set(buttons).size).toBe(2);
  });

  test("the confirmation names the selected template and deletes only it", async () => {
    const { ids, deleted } = await renderTemplates([
      "Base image",
      "Base  image",
    ]);
    const [first, second] = ids as [string, string];
    const deleteButtonOf = (id: string) =>
      within(rowOf(id)).getByRole("button", { name: /^Delete/ });

    // Cancel and Escape send no request.
    await press(deleteButtonOf(second));
    let dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain(`(${shortIdText(second)})`);
    expect(dialog.textContent).not.toContain(`(${shortIdText(first)})`);
    await press(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await press(deleteButtonOf(first));
    dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain(`(${shortIdText(first)})`);
    await act(async () => {
      fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(deleted).toEqual([]);

    // Confirming deletes only the selected template; the other template and
    // the snapshot remain.
    await press(deleteButtonOf(second));
    dialog = await screen.findByRole("alertdialog");
    // The accessible name of the dialog is its visible title.
    const title = dialog.getAttribute("aria-labelledby");
    expect(title).toBeTruthy();
    expect(document.getElementById(title!)?.textContent).toContain(
      `(${shortIdText(second)})`,
    );
    await press(
      within(dialog).getByRole("button", { name: "Delete template" }),
    );
    expect(deleted).toEqual([second]);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(
      templateRows().some((row) =>
        row.querySelector(`code[title="${second}"]`),
      ),
    ).toBe(false);
    // The other template remains. Its name is unique now, so its row drops
    // the template id and keeps the plain wording.
    const remaining = templateRows().filter(
      (row) => row.querySelector(".list-title")?.textContent === "Base image",
    );
    expect(remaining).toHaveLength(1);
    expect(remaining[0]!.textContent).not.toContain("Template ");
    await act(async () => {
      fireEvent.click(screen.getByRole("radio", { name: /^Snapshots \(/ }));
    });
    expect(
      within(await screen.findByRole("list", { name: "Snapshots" })).getByText(
        shortIdText(MOCK_IDS.snapshot),
      ),
    ).toBeTruthy();
  });

  test("ordinary distinct names keep the current wording", async () => {
    await renderTemplates(["Base image", "Other image"]);
    const snapshotShort = shortIdText(MOCK_IDS.snapshot);
    const names = within(screen.getByRole("list", { name: "Templates" }))
      .getAllByRole("button", { name: /^Delete/ })
      .map((button) => button.getAttribute("aria-label"));
    expect(names).toContain(
      `Delete template Base image from snapshot ${snapshotShort}`,
    );
    expect(names).toContain(
      `Delete template Other image from snapshot ${snapshotShort}`,
    );
    for (const row of templateRows()) {
      expect(row.textContent).not.toContain("Template ");
    }
    await press(
      within(screen.getByRole("list", { name: "Templates" })).getByRole(
        "button",
        { name: `Delete template Other image from snapshot ${snapshotShort}` },
      ),
    );
    await screen.findByRole("alertdialog", {
      name: "Delete the template Other image?",
    });
  });
});
