// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { createClient, type Transport } from "@connectrpc/connect";
import {
  SnapshotService,
  type ListSnapshotsResponse,
  type ListTemplatesResponse,
} from "@delino/ownsand-protos/v1/snapshot_pb";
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

/**
 * Creates one template per name. A mock ID comes from the clock, a counter and
 * random bytes, and its abbreviation keeps only the start of the timestamp and
 * the last random bytes. So the clock is fixed and `lastIdByte` chooses the end
 * of each abbreviation: the abbreviations are then the same on every run.
 */
async function renderTemplates(names: string[], lastIdBytes: number[]) {
  const { transport, deleted } = recordingTransport();
  const client = createClient(SnapshotService, transport);
  const ids: string[] = [];
  const clock = rs.spyOn(Date, "now").mockReturnValue(Date.now());
  let lastIdByte = 0;
  const random = rs
    .spyOn(crypto, "getRandomValues")
    .mockImplementation(<T,>(array: T): T => {
      const bytes = array as Uint8Array;
      bytes.fill(0);
      bytes[bytes.length - 1] = lastIdByte;
      return array;
    });
  try {
    for (const [i, name] of names.entries()) {
      lastIdByte = lastIdBytes[i]!;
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
  } finally {
    random.mockRestore();
    clock.mockRestore();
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
/** The row that shows `label` as its template ID, the last ID of a row. */
const rowOf = (label: string) =>
  templateRows().find(
    (row) => [...row.querySelectorAll("code")].at(-1)?.textContent === label,
  );

// Each pair holds two names that render identically: one differs in the
// length of a space run, the other is a canonical-equivalence pair (precomposed
// `é` and `e` with a combining acute accent).
const collidingNamePairs = [
  { kind: "whitespace runs", names: ["Base image", "Base  image"] },
  {
    kind: "canonically equivalent names",
    names: ["Caf\u00e9", "Cafe\u0301"],
  },
] as const;

describe.each(
  collidingNamePairs.flatMap(({ kind, names }) => [
    { kind, names, abbreviations: "distinct", lastIdBytes: [1, 2] },
    { kind, names, abbreviations: "matching", lastIdBytes: [0, 0] },
  ]),
)(
  "templates whose names look the same, with $kind and $abbreviations ID abbreviations",
  ({ abbreviations, lastIdBytes, names }) => {
    async function renderColliding() {
      const { ids, deleted } = await renderTemplates(
        [names[0], names[1]],
        lastIdBytes,
      );
      const [first, second] = ids as [string, string];
      expect(first).not.toBe(second);
      expect(shortIdText(first) === shortIdText(second)).toBe(
        abbreviations === "matching",
      );
      // Rows that share an abbreviation show their full IDs.
      const labels = (
        abbreviations === "matching" ? ids : ids.map(shortIdText)
      ) as [string, string];
      return { ids: [first, second] as const, labels, deleted };
    }

    test("each row shows its template id and each Delete names its template", async () => {
      const { labels } = await renderColliding();
      const snapshotShort = shortIdText(MOCK_IDS.snapshot);
      for (const label of labels) {
        const row = rowOf(label)!;
        expect(row).toBeTruthy();
        expect(row.textContent).toContain(`Template ${label}`);
        const button = within(row).getByRole("button", { name: /^Delete/ });
        expect(button.textContent).toBe("Delete");
        const name = button.getAttribute("aria-label")!;
        expect(name.startsWith("Delete")).toBe(true);
        expect(name).toContain(`(${label})`);
        expect(name.endsWith(`from snapshot ${snapshotShort}`)).toBe(true);
      }
    });

    test("the confirmation names the selected template and deletes only it", async () => {
      const {
        ids: [, secondId],
        labels: [first, second],
        deleted,
      } = await renderColliding();
      const deleteButtonOf = (label: string) =>
        within(rowOf(label)!).getByRole("button", { name: /^Delete/ });

      // Cancel and Escape send no request.
      await press(deleteButtonOf(second));
      let dialog = await screen.findByRole("alertdialog");
      expect(dialog.textContent).toContain(`(${second})`);
      expect(dialog.textContent).not.toContain(`(${first})`);
      await press(within(dialog).getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("alertdialog")).toBeNull();
      await press(deleteButtonOf(first));
      dialog = await screen.findByRole("alertdialog");
      expect(dialog.textContent).toContain(`(${first})`);
      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, {
          key: "Escape",
        });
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
        `(${second})`,
      );
      await press(
        within(dialog).getByRole("button", { name: "Delete template" }),
      );
      expect(deleted).toEqual([secondId]);
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(rowOf(second)).toBeUndefined();
      // The other template remains. Its name is unique now, so its row drops
      // the template id and keeps the plain wording.
      const remaining = templateRows().filter(
        (row) => row.querySelector(".list-title")?.textContent === names[0],
      );
      expect(remaining).toHaveLength(1);
      expect(remaining[0]!.textContent).not.toContain("Template ");
      await act(async () => {
        fireEvent.click(screen.getByRole("radio", { name: /^Snapshots \(/ }));
      });
      expect(
        within(
          await screen.findByRole("list", { name: "Snapshots" }),
        ).getByText(shortIdText(MOCK_IDS.snapshot)),
      ).toBeTruthy();
    });
  },
);

describe("templates whose names differ", () => {
  test("ordinary distinct names keep the current wording", async () => {
    await renderTemplates(["Base image", "Other image"], [1, 2]);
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

  test("shows colliding source snapshot IDs on Templates and in Delete names", async () => {
    const snapshotIds = [
      "01900000-0000-7000-8010-000000001234",
      "01900000-0000-7000-8011-000000001234",
    ] as const;
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (method.name === "ListSnapshots") {
          const page = response.message as ListSnapshotsResponse;
          const original = page.snapshots[0]!;
          page.snapshots = snapshotIds.map((snapshotId) => ({
            ...original,
            snapshotId,
          }));
        }
        if (method.name === "ListTemplates") {
          const page = response.message as ListTemplatesResponse;
          page.templates = page.templates
            .filter((template) => template.name.startsWith("Collision source "))
            .map((template) => ({
              ...template,
              snapshotId:
                template.name === "Collision source A"
                  ? snapshotIds[0]
                  : snapshotIds[1],
            }));
        }
        return response;
      },
    };
    const client = createClient(SnapshotService, transport);
    for (const name of ["Collision source A", "Collision source B"]) {
      await client.createTemplate({
        organizationId: MOCK_IDS.acme,
        snapshotId: MOCK_IDS.snapshot,
        name,
      });
    }

    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
    const snapshots = await screen.findByRole("list", { name: "Snapshots" });
    for (const snapshotId of snapshotIds) {
      expect(within(snapshots).getByText(snapshotId)).toBeTruthy();
    }

    await press(screen.getByRole("radio", { name: /^Templates \(/ }));
    const templates = await screen.findByRole("list", { name: "Templates" });
    for (const snapshotId of snapshotIds) {
      const row = within(templates).getByText(snapshotId).closest("li");
      expect(row).toBeTruthy();
      expect(
        within(row!).getByRole("button", {
          name: new RegExp(`from snapshot ${snapshotId}$`),
        }),
      ).toBeTruthy();
    }
  });
});
