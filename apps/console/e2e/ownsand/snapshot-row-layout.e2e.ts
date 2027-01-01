// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { waitForCompactTopBar } from "../compact-top-bar.ts";
import { expect } from "e2e";
import { waitForDialogExit } from "../../products/ownsand/e2e/dialog-exit.ts";
import {
  FIRST_COLLIDING_SNAPSHOT_ID,
  FIRST_COLLIDING_TEMPLATE_ID,
  SECOND_COLLIDING_SNAPSHOT_ID,
  SECOND_COLLIDING_TEMPLATE_ID,
  SNAPSHOT_COLLISION_FIXTURE,
  SNAPSHOT_DELETE_STATES_FIXTURE,
  SNAPSHOT_EXPORT_REFRESH_FIXTURE,
  TEMPLATE_COLLISION_FIXTURE,
  TEMPLATE_ROW_LAYOUT_FIXTURE,
  TEMPLATE_ROW_LAYOUT_NAMES,
} from "../../products/ownsand/e2e/snapshot-row-fixture.ts";

const ACME = "0193a000-0000-7000-8000-000000000001";
const SOURCE_SANDBOX = "0193a000-0000-7000-8000-0000000000a1";
const ACTION_NAMES = [
  "Export snapshot 0193a000…00b1",
  "Make template from snapshot 0193a000…00b1",
  "Delete snapshot 0193a000…00b1",
];

const snapshotPage = test.extend<{
  openSnapshots: (
    exportFailed?: boolean,
    collision?: boolean,
    templateCollision?: boolean,
  ) => Promise<void>;
  snapshotRequests: () => Promise<unknown>;
}>({
  openSnapshots: async ({ app, browser }, use) => {
    await use(
      async (
        exportFailed = false,
        collision = false,
        templateCollision = false,
      ) => {
        await app.open("/");
        if (exportFailed) {
          await browser.evaluate(() => {
            sessionStorage.setItem(
              "ownsand-e2e-snapshot-export-failed",
              "true",
            );
            return true;
          });
        }
        if (collision) {
          await browser.evaluate((key) => {
            sessionStorage.setItem(key, "true");
            return true;
          }, SNAPSHOT_COLLISION_FIXTURE);
        }
        if (templateCollision) {
          await browser.evaluate((key) => {
            sessionStorage.setItem(key, "true");
            return true;
          }, TEMPLATE_COLLISION_FIXTURE);
        }
        await app.open("/orgs/acme/ownsand/snapshots");
      },
    );
  },
  snapshotRequests: async ({ browser }, use) => {
    await use(() =>
      browser.evaluate(
        (key) => JSON.parse(sessionStorage.getItem(key) ?? "[]"),
        `${SNAPSHOT_COLLISION_FIXTURE}-requests`,
      ),
    );
  },
});

function measureTemplateRow(browser: Browser, lookup: string) {
  return browser.evaluate((text) => {
    const notFound = {
      found: false,
      documentFits: false,
      codeFitsDetails: false,
      codeFitsList: false,
      detailsFitRow: false,
      actionFitsRow: false,
      detailsBesideAction: false,
    };
    const list = Array.from(document.querySelectorAll("ul.list")).find(
      (candidate) => candidate.querySelector("li.template-row"),
    );
    if (!list) return notFound;
    const rows = Array.from(list.children);
    const row = rows.find(
      (candidate) =>
        candidate.querySelector(".list-title")?.textContent === text ||
        Array.from(candidate.querySelectorAll("code")).some(
          (code) => code.textContent === text,
        ),
    );
    if (!row) return notFound;
    const details = row.querySelector<HTMLElement>(".list-main")!;
    const action = row.querySelector<HTMLElement>("button")!;
    const matchedCode = Array.from(row.querySelectorAll("code")).find(
      (candidate) => candidate.textContent === text,
    );
    const codes = matchedCode
      ? [matchedCode]
      : Array.from(row.querySelectorAll("code"));
    const detailBox = details.getBoundingClientRect();
    const actionBox = action.getBoundingClientRect();
    const rowBox = row.getBoundingClientRect();
    const listBox = list.getBoundingClientRect();
    const doc = document.documentElement;
    const isInside = (inner: DOMRect, outer: DOMRect) =>
      inner.left >= outer.left - 0.5 &&
      inner.right <= outer.right + 0.5 &&
      inner.top >= outer.top - 0.5 &&
      inner.bottom <= outer.bottom + 0.5;
    const textRange = document.createRange();
    textRange.selectNodeContents(details);
    const textRects = Array.from(textRange.getClientRects()).filter(
      (box) => box.width > 0,
    );
    const codeRects = codes.flatMap((code) => {
      const codeRange = document.createRange();
      codeRange.selectNodeContents(code);
      return Array.from(codeRange.getClientRects()).filter(
        (box) => box.width > 0,
      );
    });
    return {
      found: true,
      documentFits: doc.scrollWidth === doc.clientWidth,
      codeFitsDetails: codeRects.every((box) => isInside(box, detailBox)),
      codeFitsList: codeRects.every((box) => isInside(box, listBox)),
      detailsFitRow:
        isInside(detailBox, rowBox) &&
        textRects.every((box) => isInside(box, detailBox)),
      actionFitsRow: isInside(actionBox, rowBox),
      detailsBesideAction:
        detailBox.right <= actionBox.left &&
        detailBox.top < actionBox.bottom &&
        actionBox.top < detailBox.bottom,
    };
  }, lookup);
}

function measureSnapshotRow(browser: Browser, id = "0193a000…00b1") {
  return browser.evaluate((snapshotId) => {
    const rows = document.querySelectorAll('ul[aria-label="Snapshots"] > li');
    const row = Array.from(rows).find(
      (candidate) =>
        candidate.querySelector("code")?.textContent === snapshotId,
    )!;
    const details = row.firstElementChild!;
    const actions = row.lastElementChild!;
    const detailBox = details.getBoundingClientRect();
    const actionBox = actions.getBoundingClientRect();
    const rowBox = row.getBoundingClientRect();
    const doc = document.documentElement;
    const isInside = (inner: DOMRect, outer: DOMRect) =>
      inner.width > 0 &&
      inner.left >= outer.left - 0.5 &&
      inner.right <= outer.right + 0.5 &&
      inner.top >= outer.top - 0.5 &&
      inner.bottom <= outer.bottom + 0.5;

    // Text can extend past its element even when the list clips the overflow.
    const range = document.createRange();
    range.selectNodeContents(details);
    const detailsFit = Array.from(range.getClientRects())
      .filter((box) => box.width > 0)
      .every((box) => isInside(box, detailBox));
    const ids = Array.from(details.querySelectorAll("code"));

    return {
      documentFits: doc.scrollWidth === doc.clientWidth,
      detailsAboveActions: detailBox.bottom <= actionBox.top,
      detailsBesideActions:
        detailBox.right <= actionBox.left &&
        detailBox.top < actionBox.bottom &&
        actionBox.top < detailBox.bottom,
      detailsFit,
      idsFit:
        ids.length === 2 &&
        ids.every((id) => isInside(id.getBoundingClientRect(), detailBox)),
      actionsFit: isInside(actionBox, rowBox),
      buttonsFit: Array.from(actions.querySelectorAll("button")).every(
        (button) => isInside(button.getBoundingClientRect(), rowBox),
      ),
    };
  }, id);
}

describe("snapshot row layout", () => {
  for (const { status, exportFailed } of [
    { status: "Only on its device", exportFailed: false },
    { status: "Export failed", exportFailed: true },
  ]) {
    snapshotPage(
      "keeps narrow snapshot details and all three actions visible for " +
        status,
      async ({ browser, screen, openSnapshots }) => {
        await openSnapshots(exportFailed);
        const row = screen.getByRole("list", "Snapshots").getByRole("listitem");
        await expect(row.getByText("0193a000…00b1")).toBeVisible();
        await expect(row.getByText("Ready")).toBeVisible();
        await expect(row.getByText(status)).toBeVisible();
        const source = row.getByRole("link", "0193a000…00a1");
        await expect(source).toHaveAttribute(
          "href",
          "/orgs/acme/ownsand/sandboxes/" + SOURCE_SANDBOX,
        );
        await expect(row.getByRole("button")).toHaveCount(ACTION_NAMES.length);

        for (const width of [320, 360, 390, 760]) {
          await browser.setViewport({ width, height: 844 });
          await waitForCompactTopBar(browser);
          const metrics = await measureSnapshotRow(browser);
          expect(metrics, "Snapshot row at " + width + " px").toEqual({
            documentFits: true,
            detailsAboveActions: true,
            detailsBesideActions: false,
            detailsFit: true,
            idsFit: true,
            actionsFit: true,
            buttonsFit: true,
          });
          await source.focus();
          for (const name of ACTION_NAMES) {
            const action = row.getByRole("button", name);
            await expect(action).toBeVisible();
            await browser.keyboard.press("Tab");
            await expect(action).toBeFocused();
          }
        }
      },
    );
  }

  snapshotPage(
    "keeps snapshot and template details beside their actions on wide screens",
    async ({ browser, screen, openSnapshots }) => {
      await openSnapshots();
      await expect(screen.getByRole("button", ACTION_NAMES[0])).toBeVisible();
      for (const width of [761, 1024]) {
        await browser.setViewport({ width, height: 844 });
        expect((await measureSnapshotRow(browser)).detailsBesideActions).toBe(
          true,
        );
      }
      await screen.getByRole("radio", /^Templates \(/).tap();
      await expect(screen.getByText("node-24-toolchain")).toBeVisible();
      for (const width of [761, 1024]) {
        await browser.setViewport({ width, height: 844 });
        const templateDetailsBesideAction = await browser.evaluate(() => {
          const row = document.querySelector(
            'ul[aria-label="Templates"] > li',
          )!;
          const details = row.firstElementChild!.getBoundingClientRect();
          const action = row.lastElementChild!.getBoundingClientRect();
          return (
            details.right <= action.left &&
            details.top < action.bottom &&
            action.top < details.bottom
          );
        });
        expect(
          templateDetailsBesideAction,
          "Template row at " + width + " px",
        ).toBe(true);
      }
    },
  );

  snapshotPage(
    "keeps the available actions reachable after export on a narrow screen",
    async ({ app, browser, screen, openSnapshots }) => {
      await browser.setViewport({ width: 320, height: 844 });
      await openSnapshots();
      const row = screen.getByRole("list", "Snapshots").getByRole("listitem");
      const exportButton = row.getByRole("button", ACTION_NAMES[0]);
      await row.getByRole("link", "0193a000…00a1").focus();
      await browser.keyboard.press("Tab");
      await expect(exportButton).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(row.getByText("0193a000…00b1")).toBeVisible();
      await expect(row.getByText("Ready")).toBeVisible();
      await expect(row.getByText("Exported")).toBeVisible();
      await expect(exportButton).toHaveCount(0);
      await expect(row.getByRole("button")).toHaveCount(2);
      // The focus stays in the row without any manual move.
      await expect(row.getByRole("button", ACTION_NAMES[1])).toBeFocused();
      await app.screenshot("snapshot-focus-after-export");
      await browser.keyboard.press("Tab");
      await expect(row.getByRole("button", ACTION_NAMES[2])).toBeFocused();
    },
  );
});

describe("snapshot export focus", () => {
  for (const { width, refresh } of [
    { width: 320, refresh: "remove" },
    { width: 1280, refresh: "remove" },
    { width: 320, refresh: "retain" },
    { width: 1280, refresh: "retain" },
    { width: 320, refresh: "hold-removal" },
  ]) {
    test(`restores focus after an export with ${refresh} at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await app.open("/");
      await browser.evaluate(
        ({ key, refresh }) => {
          sessionStorage.setItem(key, refresh);
          return true;
        },
        { key: SNAPSHOT_EXPORT_REFRESH_FIXTURE, refresh },
      );
      await app.open("/orgs/acme/ownsand/snapshots");
      await expect(screen.getByRole("radio", "Templates (1)")).toBeVisible();

      const row = screen.getByRole("list", "Snapshots").getByRole("listitem");
      const exportButton = row.getByRole("button", ACTION_NAMES[0]);
      const makeTemplate = row.getByRole("button", ACTION_NAMES[1]);
      await expect(row.getByText("Only on its device")).toBeVisible();
      await exportButton.focus();
      await browser.keyboard.press("Enter");

      if (refresh !== "remove") {
        await expect
          .poll(() =>
            browser.evaluate(
              (key) => sessionStorage.getItem(key),
              SNAPSHOT_EXPORT_REFRESH_FIXTURE,
            ),
          )
          .toBe(refresh === "retain" ? "retained" : "held");
        await expect(row.getByText("Exporting")).toBeVisible();
        await expect(exportButton).toHaveCount(0);
        await expect(makeTemplate).toBeFocused();
        if (refresh === "retain") return;

        await browser.evaluate((key) => {
          sessionStorage.setItem(key, "released");
          window.dispatchEvent(new Event(`${key}-release`));
          return true;
        }, SNAPSHOT_EXPORT_REFRESH_FIXTURE);
      }

      await expect(screen.getByText("No snapshots")).toBeVisible();
      await expect(row).toHaveCount(0);
      await expect(screen.getByRole("heading", "Snapshots")).toBeFocused();
    });
  }
});

function waitForVisibleConfirmation(browser: Browser) {
  return expect
    .poll(() =>
      browser.evaluate(() => {
        const dialog = document.querySelector('[role="alertdialog"]');
        return dialog ? getComputedStyle(dialog).opacity : "";
      }),
    )
    .toBe("1");
}

describe("snapshot deletion export warning", () => {
  for (const width of [320, 1280]) {
    test(`describes export effects for each snapshot at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "true");
        return true;
      }, SNAPSHOT_DELETE_STATES_FIXTURE);
      await app.open("/orgs/acme/ownsand/snapshots");
      const rows = screen.getByRole("list", "Snapshots").getByRole("listitem");
      await expect(rows).toHaveCount(3);
      await expect(screen.getByRole("radio", "Templates (1)")).toBeVisible();
      for (const { badge, description } of [
        {
          badge: "Only on its device",
          description:
            "Delete its templates first. Sandboxes made from it keep running.",
        },
        {
          badge: "Exporting",
          description:
            "Delete its templates first. Deleting this snapshot cancels its in-progress export. Sandboxes made from it keep running.",
        },
        {
          badge: "Exported",
          description:
            "Delete its templates first. Deleting this snapshot also removes its exported copy from remote storage. Sandboxes made from it keep running.",
        },
      ]) {
        const row = rows.filter({ hasText: badge });
        await expect(row).toHaveCount(1);
        await row.getByRole("button", /^Delete snapshot /).tap();
        const dialog = screen.getByRole("alertdialog");
        await expect(dialog).toBeVisible();
        await expect(dialog.getByText(description)).toBeVisible();
        await dialog.getByRole("button", "Cancel").tap();
        await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
      }
      await expect(rows).toHaveCount(3);
    });
  }
});

describe("template row layout", () => {
  for (const { language, templatesTab, templatesList } of [
    {
      language: "en",
      templatesTab: /^Templates \(/,
      templatesList: "Templates",
    },
    {
      language: "de",
      templatesTab: /^Vorlagen \(/,
      templatesList: "Vorlagen",
    },
  ] as const) {
    snapshotPage(
      `keeps template details and Delete beside each other at all widths in ${language}`,
      async ({ app, browser, screen }) => {
        await browser.setViewport({ width: 320, height: 844 });
        await app.open("/");
        await browser.evaluate(
          ({ fixture, lang }) => {
            sessionStorage.setItem(fixture, "true");
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang, generation: 1 }),
            );
            return true;
          },
          { fixture: TEMPLATE_ROW_LAYOUT_FIXTURE, lang: language },
        );
        await app.open("/orgs/acme/ownsand/snapshots");
        await screen.getByRole("radio", templatesTab).tap();
        const rows = screen
          .getByRole("list", templatesList)
          .getByRole("listitem");
        await expect(rows).toHaveCount(2);
        for (const width of [320, 360, 760, 761]) {
          await browser.setViewport({ width, height: 844 });
          if (width <= 760) await waitForCompactTopBar(browser);
          for (const name of TEMPLATE_ROW_LAYOUT_NAMES) {
            const row = rows.filter({ hasText: name });
            await expect(row).toBeVisible();
            const metrics = await measureTemplateRow(browser, name);
            expect(
              metrics,
              `Template row ${name} at ${width} px in ${language}`,
            ).toEqual({
              found: true,
              documentFits: true,
              codeFitsDetails: true,
              codeFitsList: true,
              detailsFitRow: true,
              actionFitsRow: true,
              detailsBesideAction: true,
            });
          }
        }
      },
    );
  }
});

describe("template IDs with the same abbreviation", () => {
  snapshotPage(
    "shows both full template IDs inside their rows at narrow widths",
    async ({ browser, openSnapshots, screen }) => {
      await browser.setViewport({ width: 320, height: 844 });
      await openSnapshots(false, false, true);
      await screen.getByRole("radio", /^Templates \(/).tap();
      const rows = screen.getByRole("list", "Templates").getByRole("listitem");
      await expect(rows).toHaveCount(2);
      for (const width of [320, 360]) {
        await browser.setViewport({ width, height: 844 });
        await waitForCompactTopBar(browser);
        for (const id of [
          FIRST_COLLIDING_TEMPLATE_ID,
          SECOND_COLLIDING_TEMPLATE_ID,
        ]) {
          const row = rows.filter({ hasText: id });
          await expect(row).toBeVisible();
          const metrics = await measureTemplateRow(browser, id);
          expect(metrics, `Template row ${id} at ${width} px`).toMatchObject({
            found: true,
            documentFits: true,
            codeFitsDetails: true,
            codeFitsList: true,
            detailsFitRow: true,
            actionFitsRow: true,
          });
        }
      }
    },
  );
});

describe("snapshot IDs with the same abbreviation", () => {
  snapshotPage(
    "distinguishes both rows and deletes only the confirmed snapshot",
    async ({ app, browser, openSnapshots, screen, snapshotRequests }) => {
      await browser.setViewport({ width: 320, height: 844 });
      await openSnapshots(false, true);
      const rows = screen.getByRole("list", "Snapshots").getByRole("listitem");
      const firstId = FIRST_COLLIDING_SNAPSHOT_ID;
      const secondId = SECOND_COLLIDING_SNAPSHOT_ID;
      for (const id of [firstId, secondId]) {
        const row = rows.filter({ hasText: id });
        await expect(row.getByText(id)).toBeVisible();
        await expect(row.getByText("Ready")).toBeVisible();
        await expect(row.getByText("Only on its device")).toBeVisible();
        for (const action of [
          `Export snapshot ${id}`,
          `Make template from snapshot ${id}`,
          `Delete snapshot ${id}`,
        ]) {
          await expect(row.getByRole("button", action)).toBeVisible();
        }
        expect(await measureSnapshotRow(browser, id)).toMatchObject({
          documentFits: true,
          detailsAboveActions: true,
          detailsFit: true,
          idsFit: true,
          buttonsFit: true,
        });
      }
      const control = rows.filter({ hasText: "0193a000…00b1" });
      for (const action of ACTION_NAMES) {
        await expect(control.getByRole("button", action)).toBeVisible();
      }
      await browser.evaluate(() => {
        document
          .querySelector('ul[aria-label="Snapshots"]')
          ?.scrollIntoView({ block: "end" });
        return true;
      });
      await app.screenshot("snapshot-id-collision-narrow-rows");

      await control.getByRole("button", ACTION_NAMES[2]).tap();
      const controlDialog = screen.getByRole(
        "alertdialog",
        "Delete the snapshot 0193a000…00b1?",
      );
      await expect(controlDialog).toBeVisible();
      await controlDialog.getByRole("button", "Cancel").tap();
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);

      const firstDelete = rows
        .filter({ hasText: firstId })
        .getByRole("button", `Delete snapshot ${firstId}`);
      await firstDelete.tap();
      const firstDialog = screen.getByRole(
        "alertdialog",
        `Delete the snapshot ${firstId}?`,
      );
      await expect(firstDialog).toBeVisible();
      await waitForVisibleConfirmation(browser);
      await app.screenshot("snapshot-id-collision-first-confirmation");
      await firstDialog.getByRole("button", "Cancel").tap();
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
      expect(await snapshotRequests()).toEqual([]);

      const secondDelete = rows
        .filter({ hasText: secondId })
        .getByRole("button", `Delete snapshot ${secondId}`);
      await secondDelete.tap();
      const secondDialog = screen.getByRole(
        "alertdialog",
        `Delete the snapshot ${secondId}?`,
      );
      await expect(secondDialog).toBeVisible();
      await waitForVisibleConfirmation(browser);
      await app.screenshot("snapshot-id-collision-second-confirmation");
      await browser.keyboard.press("Escape");
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
      expect(await snapshotRequests()).toEqual([]);

      await secondDelete.tap();
      await secondDialog.getByRole("button", "Delete snapshot").tap();
      await expect(rows.filter({ hasText: secondId })).toHaveCount(0);
      await expect(
        rows
          .filter({ hasText: "0193a001…1234" })
          .getByRole("button", "Delete snapshot 0193a001…1234"),
      ).toBeVisible();
      expect(await snapshotRequests()).toEqual([
        {
          method: "DeleteSnapshot",
          organizationId: ACME,
          snapshotId: secondId,
        },
      ]);
    },
  );

  snapshotPage(
    "exports and creates a template from the selected snapshots",
    async ({ browser, openSnapshots, screen, snapshotRequests }) => {
      await openSnapshots(false, true);
      const firstId = FIRST_COLLIDING_SNAPSHOT_ID;
      const secondId = SECOND_COLLIDING_SNAPSHOT_ID;
      const rows = screen.getByRole("list", "Snapshots").getByRole("listitem");
      const firstRow = rows.filter({ hasText: firstId });
      const exportButton = firstRow.getByRole(
        "button",
        `Export snapshot ${firstId}`,
      );
      await exportButton.tap();
      await expect(firstRow.getByText(firstId)).toBeVisible();
      await expect(firstRow.getByText("Ready")).toBeVisible();
      await expect(firstRow.getByText("Exported")).toBeVisible();
      await expect(exportButton).toHaveCount(0);

      await rows
        .filter({ hasText: secondId })
        .getByRole("button", `Make template from snapshot ${secondId}`)
        .tap();
      const dialog = screen.getByRole("dialog", "Make a template");
      await dialog
        .getByRole("textbox", "Template name")
        .fill("collision-template");
      await dialog.getByRole("button", "Create template").tap();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await screen.getByRole("radio", /^Templates \(/).tap();
      await expect(screen.getByText("collision-template")).toBeVisible();
      expect(await snapshotRequests()).toEqual([
        { method: "ExportSnapshot", organizationId: ACME, snapshotId: firstId },
        {
          method: "CreateTemplate",
          organizationId: ACME,
          snapshotId: secondId,
        },
      ]);
    },
  );
});
