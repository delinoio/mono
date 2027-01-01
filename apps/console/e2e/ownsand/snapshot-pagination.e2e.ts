// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "../../products/ownsand/e2e/dialog-exit.ts";
import { POLL_INTERVAL_MS } from "../../products/ownsand/src/api.ts";
import {
  FIRST_COLLIDING_SNAPSHOT_ID,
  SECOND_COLLIDING_SNAPSHOT_ID,
} from "../../products/ownsand/e2e/snapshot-row-fixture.ts";

const LATER_TEMPLATE = "Template 201";

const pagedSources = test.extend<{
  sources: {
    open(path: string, options?: Record<string, string>): Promise<void>;
    value(name: string): Promise<string>;
    tokens(method: string): Promise<string[]>;
    hold(...names: string[]): Promise<void>;
    release(name: string, result?: "denied"): Promise<void>;
  };
}>({
  sources: async ({ app, browser }, use) => {
    await use({
      async open(path, options = {}) {
        await app.open("/");
        await browser.evaluate((settings) => {
          sessionStorage.setItem("ownsand-e2e-paged-list", "SnapshotSources");
          for (const [key, value] of Object.entries(settings)) {
            sessionStorage.setItem(`ownsand-e2e-${key}`, value);
          }
          return true;
        }, options);
        await app.open(`/orgs/acme/ownsand/${path}`);
      },
      value(name) {
        return browser.evaluate(
          (key) => sessionStorage.getItem(`ownsand-e2e-${key}`) ?? "",
          name,
        );
      },
      async hold(...names) {
        await browser.evaluate((keys) => {
          for (const key of keys) {
            sessionStorage.setItem(`ownsand-e2e-${key}`, "hold");
          }
          return true;
        }, names);
      },
      async release(name, result) {
        await browser.evaluate(
          ({ name, result }) => {
            const key = `ownsand-e2e-${name}`;
            if (result) sessionStorage.setItem(key, result);
            window.dispatchEvent(new Event(`${key}-release`));
            return true;
          },
          { name, result: result ?? null },
        );
      },
      async tokens(method) {
        return JSON.parse(
          (await this.value(`${method}-tokens`)) || "[]",
        ) as string[];
      },
    });
  },
});

describe("template deletion", () => {
  const title = "Delete the template node-24-toolchain?";
  const target = /^Delete template node-24-toolchain from snapshot/;

  pagedSources(
    "keeps the other templates and source snapshot",
    async ({ browser, screen, sources }) => {
      await sources.open("snapshots");
      const source = screen.getByRole(
        "button",
        "Make template from snapshot 0193a000…00b1",
      );
      await expect(source).toBeVisible();

      await screen.getByRole("radio", /^Templates/).tap();
      const other = screen.getByRole(
        "button",
        /^Delete template Template 002 /,
      );
      await expect(other).toBeVisible();

      await screen.getByRole("button", target).tap();
      const confirmation = screen.getByRole("alertdialog", title);
      await confirmation.getByRole("button", "Delete template").tap();

      await expect(confirmation).toBeHidden();
      await waitForDialogExit(browser);
      await expect(screen.getByRole("button", target)).toHaveCount(0);
      await expect(other).toBeVisible();

      await screen.getByRole("radio", /^Snapshots/).tap();
      await expect(source).toBeVisible();
    },
  );

  pagedSources(
    "shows the missing template error in a stale confirmation",
    async ({ app, screen, sources }) => {
      await sources.open("snapshots?tab=templates", {
        "stale-template-delete": "true",
      });
      await screen.getByRole("button", target).tap();
      const confirmation = screen.getByRole("alertdialog", title);
      await confirmation.getByRole("button", "Delete template").tap();

      await expect(
        confirmation
          .getByRole("alert")
          .getByText(
            "This item was not found, or you no longer have access to it.",
          ),
      ).toBeVisible();
      await app.screenshot("stale-template-delete");
    },
  );
});

describe("focus after a template deletion removed the opener", () => {
  const title = "Delete the template node-24-toolchain?";
  const target = /^Delete template node-24-toolchain from snapshot/;
  const refresh = "hold-initial-ListTemplates";

  /** Whether the Snapshots heading holds the focus and is not a Tab stop. */
  const headingFocused = (browser: { evaluate<T>(fn: () => T): Promise<T> }) =>
    browser.evaluate(() => {
      const heading = document.querySelector("main h1");
      return (
        heading !== null &&
        heading.textContent === "Snapshots" &&
        document.activeElement === heading &&
        heading.getAttribute("tabindex") === "-1"
      );
    });

  /** Confirms the deletion while the list refresh is held, and waits for the exit. */
  const deleting = pagedSources.extend<{
    deleteWithHeldRefresh: () => Promise<void>;
  }>({
    deleteWithHeldRefresh: async ({ browser, screen, sources }, use) => {
      await use(async () => {
        await sources.open("snapshots?tab=templates");
        const opener = screen.getByRole("button", target);
        await expect(opener).toBeVisible();
        await sources.hold(refresh);
        await opener.tap();
        const confirmation = screen.getByRole("alertdialog", title);
        await confirmation.getByRole("button", "Delete template").tap();
        await expect(confirmation).toBeHidden();
        await expect.poll(() => sources.value(refresh)).toBe("held");
        await waitForDialogExit(browser);
      });
    },
  });

  deleting(
    "moves the focus to the Snapshots heading once the refresh after the exit removes the row",
    async ({ app, browser, deleteWithHeldRefresh, screen, sources }) => {
      await deleteWithHeldRefresh();
      const opener = screen.getByRole("button", target);
      // The exit finished first: the SDK returned the focus to the opener.
      await expect(opener).toBeFocused();
      const scrollBefore = await browser.evaluate(() => window.scrollY);
      await sources.release(refresh);
      await expect(opener).toHaveCount(0);
      await expect.poll(() => headingFocused(browser)).toEqual(true);
      expect(await browser.evaluate(() => window.scrollY)).toBe(scrollBefore);
      await app.screenshot("template-delete-focus-heading");
    },
  );

  deleting(
    "moves the focus to the heading with reduced motion",
    async ({ app, browser, deleteWithHeldRefresh, screen, sources }) => {
      await browser.emulateMedia({ reducedMotion: "reduce" });
      await deleteWithHeldRefresh();
      const opener = screen.getByRole("button", target);
      await sources.release(refresh);
      await expect(opener).toHaveCount(0);
      await expect.poll(() => headingFocused(browser)).toEqual(true);
      await app.screenshot("template-delete-focus-heading-reduced-motion");
    },
  );

  deleting(
    "keeps the focus on a control that the user focused before the refresh",
    async ({ browser, deleteWithHeldRefresh, screen, sources }) => {
      await deleteWithHeldRefresh();
      const other = screen.getByRole(
        "button",
        /^Delete template Template 002 /,
      );
      await other.focus();
      await expect(other).toBeFocused();
      await sources.release(refresh);
      await expect(screen.getByRole("button", target)).toHaveCount(0);
      await expect(other).toBeFocused();
      expect(await headingFocused(browser)).toBe(false);
    },
  );

  pagedSources(
    "keeps the focus on the opener when the deletion is cancelled",
    async ({ browser, screen, sources }) => {
      await sources.open("snapshots?tab=templates");
      const opener = screen.getByRole("button", target);
      await opener.tap();
      const confirmation = screen.getByRole("alertdialog", title);
      await confirmation.getByRole("button", "Cancel").tap();
      await expect(confirmation).toBeHidden();
      await waitForDialogExit(browser);
      await expect(opener).toBeFocused();
    },
  );
});

describe("focus after a snapshot deletion removed the opener", () => {
  const refresh = "hold-initial-ListSnapshots";
  const anySnapshot = /^Delete snapshot/;

  /** Whether the Snapshots heading holds the focus and is not a Tab stop. */
  const headingFocused = (browser: { evaluate<T>(fn: () => T): Promise<T> }) =>
    browser.evaluate(() => {
      const heading = document.querySelector("main h1");
      return (
        heading !== null &&
        heading.textContent === "Snapshots" &&
        document.activeElement === heading &&
        heading.getAttribute("tabindex") === "-1"
      );
    });

  /**
   * Confirms the deletion of the second snapshot, which no template
   * references, while the list refresh is held, and waits for the exit.
   * Resolves with the name of the deleted row's Delete button.
   */
  const deleting = pagedSources.extend<{
    deleteWithHeldRefresh: () => Promise<string>;
  }>({
    deleteWithHeldRefresh: async ({ browser, screen, sources }, use) => {
      await use(async () => {
        await sources.open("snapshots");
        await expect(
          screen.getByRole("button", anySnapshot).nth(1),
        ).toBeVisible();
        const name = await browser.evaluate(
          (prefix) =>
            [...document.querySelectorAll("button")]
              .map((button) => button.getAttribute("aria-label") ?? "")
              .filter((label) => label.startsWith(prefix))[1] ?? "",
          "Delete snapshot",
        );
        expect(name).not.toBe("");
        const opener = screen.getByRole("button", name);
        await sources.hold(refresh);
        await opener.tap();
        const confirmation = screen.getByRole(
          "alertdialog",
          /^Delete the snapshot/,
        );
        await confirmation.getByRole("button", "Delete snapshot").tap();
        await expect(confirmation).toBeHidden();
        await expect.poll(() => sources.value(refresh)).toBe("held");
        await waitForDialogExit(browser);
        return name;
      });
    },
  });

  deleting(
    "moves the focus to the Snapshots heading once the refresh after the exit removes the row",
    async ({ app, browser, deleteWithHeldRefresh, screen, sources }) => {
      const opener = screen.getByRole("button", await deleteWithHeldRefresh());
      // The exit finished first: the SDK returned the focus to the opener.
      await expect(opener).toBeFocused();
      const scrollBefore = await browser.evaluate(() => window.scrollY);
      await sources.release(refresh);
      await expect(opener).toHaveCount(0);
      await expect.poll(() => headingFocused(browser)).toEqual(true);
      expect(await browser.evaluate(() => window.scrollY)).toBe(scrollBefore);
      await app.screenshot("snapshot-delete-focus-heading");
    },
  );

  deleting(
    "keeps the focus on a control that the user focused before the refresh",
    async ({ browser, deleteWithHeldRefresh, screen, sources }) => {
      const opener = screen.getByRole("button", await deleteWithHeldRefresh());
      const other = screen.getByRole("radio", /^Templates \(/);
      await other.focus();
      await expect(other).toBeFocused();
      await sources.release(refresh);
      await expect(opener).toHaveCount(0);
      await expect(other).toBeFocused();
      expect(await headingFocused(browser)).toBe(false);
    },
  );

  pagedSources(
    "keeps the focus on the opener when the deletion is cancelled",
    async ({ browser, screen, sources }) => {
      await sources.open("snapshots");
      const opener = screen.getByRole("button", anySnapshot).nth(1);
      await opener.tap();
      const confirmation = screen.getByRole(
        "alertdialog",
        /^Delete the snapshot/,
      );
      await confirmation.getByRole("button", "Cancel").tap();
      await expect(confirmation).toBeHidden();
      await waitForDialogExit(browser);
      await expect(opener).toBeFocused();
    },
  );
});

describe("open template form after a snapshot refresh", () => {
  const sourceAction = "Make template from snapshot 0193a000…00b1";
  const draft = "review-template-draft";
  const unavailable =
    "The source snapshot is no longer available for templates.";

  const refreshingSource = pagedSources.extend<{
    refreshSource: (state: string) => Promise<void>;
  }>({
    refreshSource: async ({ browser, screen, sources }, use) => {
      await sources.open("snapshots", { "template-source-state": "initial" });
      await screen.getByRole("button", sourceAction).tap();
      await screen
        .getByRole("dialog", "Make a template")
        .getByLabel("Template name")
        .fill(draft);
      await use(async (state) => {
        await browser.evaluate((value) => {
          sessionStorage.setItem("ownsand-e2e-template-source-state", value);
          return true;
        }, state);
      });
    },
  });

  for (const state of ["missing", "non-ready"] as const) {
    refreshingSource(
      `blocks template submission when the refreshed source is ${state}`,
      async ({ app, browser, refreshSource, screen, sources }) => {
        await refreshSource(state);

        const form = screen.getByRole("dialog", "Make a template");
        const name = form.getByLabel("Template name");
        const submit = form.getByRole("button", "Create template");
        await expect(form.getByRole("alert")).toHaveText(unavailable);
        await expect(name).toHaveValue(draft);
        await expect(submit).toBeDisabled();

        await browser.evaluate(() => {
          const form = document.querySelector<HTMLFormElement>(
            '[role="dialog"] form',
          );
          if (!form) throw new Error("Missing template form");
          form
            .querySelector<HTMLButtonElement>('button[type="submit"]')
            ?.click();
          form.querySelector("input")?.focus();
          return true;
        });
        await browser.keyboard.press("Enter");
        await browser.evaluate(() => {
          document
            .querySelector<HTMLFormElement>('[role="dialog"] form')
            ?.requestSubmit();
          return true;
        });
        expect(await sources.value("template-source-snapshot")).toBe("");
        await app.screenshot(`template-source-${state}-draft`);
      },
    );
  }

  refreshingSource(
    "keeps the draft through a failed refresh and submits when the source stays ready",
    async ({ browser, refreshSource, screen, sources }) => {
      const form = screen.getByRole("dialog", "Make a template");
      const name = form.getByLabel("Template name");
      const submit = form.getByRole("button", "Create template");
      await refreshSource("transient");
      await expect(
        screen.getByText("OwnSand is not available right now.", {
          exact: false,
        }),
      ).toBeVisible({ timeout: 10_000 });
      await expect(name).toHaveValue(draft);
      await expect(submit).toBeEnabled();

      await refreshSource("ready");
      await expect(
        browser.locator('ul[aria-label="Snapshots"] li'),
      ).toHaveCount(1, { timeout: 10_000 });
      await expect(name).toHaveValue(draft);
      await submit.tap();
      await expect(form).toBeHidden();
      await waitForDialogExit(browser);
      await screen.getByRole("radio", /^Templates/).tap();
      await expect(screen.getByText(draft, { exact: true })).toBeVisible();
      expect(await sources.value("template-source-snapshot")).toBe(
        "0193a000-0000-7000-8000-0000000000b1",
      );
    },
  );

  refreshingSource(
    "keeps the source through a partial refresh and failed continuation",
    async ({ browser, refreshSource, screen, sources }) => {
      const form = screen.getByRole("dialog", "Make a template");
      const name = form.getByLabel("Template name");
      const submit = form.getByRole("button", "Create template");
      const sourceButton = browser.locator(
        `button[aria-label="${sourceAction}"]`,
      );
      const more = browser.locator('button[aria-label="Show more snapshots"]');
      await refreshSource("partial");
      await expect(more).toBeEnabled();
      await expect(sourceButton).toHaveCount(0);
      await expect(name).toHaveValue(draft);
      await expect(submit).toBeEnabled();

      // Simulate a continuation from the underlying list while the modal is open.
      const showMore = (error: Code | null) =>
        browser.evaluate((code) => {
          sessionStorage.setItem("ownsand-e2e-source-fault", "ListSnapshots");
          if (code === null)
            sessionStorage.removeItem("ownsand-e2e-page-error");
          else sessionStorage.setItem("ownsand-e2e-page-error", String(code));
          document
            .querySelector<HTMLButtonElement>(
              'button[aria-label="Show more snapshots"]',
            )
            ?.click();
          return true;
        }, error);
      await showMore(Code.Unavailable);
      await expect(
        screen.getByText("OwnSand is not available right now.", {
          exact: false,
        }),
      ).toBeVisible({ timeout: 10_000 });
      await expect(name).toHaveValue(draft);
      await expect(submit).toBeEnabled();

      await showMore(null);
      await expect(sourceButton).toHaveCount(1);
      await expect(name).toHaveValue(draft);
      await submit.tap();
      await expect(form).toBeHidden();
      expect(await sources.value("template-source-snapshot")).toBe(
        "0193a000-0000-7000-8000-0000000000b1",
      );
    },
  );

  refreshingSource(
    "dismisses the form when the snapshot refresh fails with a terminal error",
    async ({ refreshSource, screen, sources }) => {
      const form = screen.getByRole("dialog", "Make a template");
      await refreshSource("terminal");
      await expect(form).toBeHidden();
      await expect(
        screen.getByText("You do not have permission to do this."),
      ).toBeVisible();
      expect(await sources.value("template-source-snapshot")).toBe("");
    },
  );
});

describe("snapshot write completion", () => {
  const reads = ["hold-initial-ListSnapshots", "hold-initial-ListTemplates"];
  const permissionError = "You do not have permission to do this.";
  const actions = [
    {
      method: "CreateTemplate",
      action: /^Make template from snapshot/,
      dialog: "Make a template",
      role: "dialog",
      submit: "Create template",
    },
    {
      method: "DeleteTemplate",
      action: /^Delete template node-24-toolchain from snapshot/,
      dialog: "Delete the template node-24-toolchain?",
      role: "alertdialog",
      submit: "Delete template",
    },
    {
      method: "DeleteSnapshot",
      action: /^Delete snapshot/,
      dialog: /^Delete the snapshot/,
      role: "alertdialog",
      submit: "Delete snapshot",
    },
    { method: "ExportSnapshot", action: /^Export snapshot/ },
  ] as const;

  for (const action of actions) {
    pagedSources(
      `${action.method} reports the write result while list refreshes wait`,
      async ({ app, screen, sources }) => {
        // The second snapshot has no template references and can be deleted.
        const deletingSnapshot = action.method === "DeleteSnapshot";
        const onTemplatesTab = action.method === "DeleteTemplate";
        await sources.open(
          onTemplatesTab ? "snapshots?tab=templates" : "snapshots",
          deletingSnapshot ? {} : { "paged-list": "" },
        );
        await expect(
          screen.getByRole("list", onTemplatesTab ? "Templates" : "Snapshots"),
        ).toBeVisible();
        await expect(
          screen.getByRole("radio", /^Templates \([1-9]/),
        ).toBeVisible();
        const opener = screen
          .getByRole("button", action.action)
          .nth(deletingSnapshot ? 1 : 0);
        await expect(opener).toBeVisible();

        const write = `hold-write-${action.method}`;
        const dialog =
          "role" in action
            ? screen.getByRole(action.role, action.dialog)
            : undefined;
        if (dialog) await opener.tap();
        if (dialog && action.method === "CreateTemplate") {
          await dialog.getByLabel("Template name").fill("Refresh regression");
        }
        const submit =
          dialog && "submit" in action
            ? dialog.getByRole("button", action.submit)
            : opener;

        await sources.hold(write, ...reads);
        await submit.tap();
        await expect.poll(() => sources.value(write)).toBe("held");
        await sources.release(write, "denied");
        const denied =
          action.method === "ExportSnapshot"
            ? `Export failed for snapshot 0193a000…00b1. ${permissionError}`
            : permissionError;
        await expect(
          (dialog ?? screen.getByRole("region", "Notifications")).getByText(
            denied,
          ),
        ).toBeVisible();
        await expect(submit).toBeEnabled();
        for (const read of reads) {
          expect(await sources.value(read)).toBe("hold");
        }

        await sources.hold(write);
        await submit.tap();
        await expect.poll(() => sources.value(write)).toBe("held");
        await sources.release(write);
        try {
          for (const read of reads) {
            await expect.poll(() => sources.value(read)).toBe("held");
          }
          if (dialog) {
            await expect(dialog).toBeHidden();
          } else {
            // Scope the toast to its region: the toast announcer, a live
            // region of the same page, briefly repeats the text.
            await expect(
              screen
                .getByRole("region", "Notifications")
                .getByText(
                  "Export already complete for snapshot 0193a000…00b1.",
                ),
            ).toBeVisible();
          }
          await app.screenshot(`${action.method}-completed-during-refresh`);
        } finally {
          for (const read of reads) await sources.release(read);
        }
      },
    );
  }
});

describe("snapshot and template pagination", () => {
  pagedSources(
    "refreshes an uncached Templates page after a dismissed create",
    async ({ app, browser, screen, sources }) => {
      await sources.open("snapshots", {
        "template-first-page": "hold",
        "paged-list": "",
      });
      await expect
        .poll(() => sources.value("template-first-page"))
        .toBe("held");
      const opener = screen.getByRole("button", /^Make template/);
      await opener.tap();
      const form = screen.getByRole("dialog", "Make a template");
      const name = form.getByLabel("Template name");
      await name.fill("review-template");
      const submit = form.getByRole("button", "Create template");
      await submit.tap();
      await expect(submit).toBeDisabled();
      expect(await sources.value("template-create")).toBe("held");
      expect(await sources.value("template-list-tokens")).toBe('[""]');

      await browser.keyboard.press("Escape");
      await expect(form).toBeHidden();
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
      await opener.tap();
      await name.fill("another-template");
      await browser.evaluate(() => {
        window.dispatchEvent(new Event("ownsand-e2e-template-create-release"));
        return true;
      });

      await expect
        .poll(() => sources.value("template-list-tokens"))
        .toBe('["",""]');
      await expect(
        browser.locator('[role="radio"]').filter({ hasText: "Templates (2)" }),
      ).toHaveCount(1);
      await expect(name).toHaveValue("another-template");
      expect(await sources.value("template-first-page")).toBe("held");
      await browser.evaluate(() => {
        window.dispatchEvent(
          new Event("ownsand-e2e-template-first-page-release"),
        );
        return true;
      });

      await expect
        .poll(() => sources.value("template-first-page"))
        .toBe("delivered");
      await expect(name).toHaveValue("another-template");
      await browser.keyboard.press("Escape");
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
      await screen.getByRole("radio", /^Templates/).tap();
      const deleteTemplate = screen.getByRole(
        "button",
        /^Delete template review-template /,
      );
      const row = browser
        .locator('ul[aria-label="Templates"] li')
        .filter({ hasText: "review-template" });
      await expect(row).toHaveCount(1);
      await expect(deleteTemplate).toBeVisible();
      await app.screenshot("fresh-template-after-late-first-page");
    },
  );

  pagedSources(
    "refreshes the uncached Source picker after a dismissed create",
    async ({ app, browser, screen, sources }) => {
      await sources.open("snapshots", { "paged-list": "" });
      await expect(screen.getByRole("list", "Snapshots")).toBeVisible();
      await expect(screen.getByRole("radio", "Templates (1)")).toBeVisible();
      await screen.getByRole("button", /^Make template from snapshot/).tap();

      const write = "hold-write-CreateTemplate";
      const read = "template-first-page";
      const form = screen.getByRole("dialog", "Make a template");
      const name = "From a dismissed form";
      await form.getByLabel("Template name").fill(name);
      await sources.hold(write);
      await form.getByRole("button", "Create template").tap();
      await expect.poll(() => sources.value(write)).toBe("held");
      await browser.keyboard.press("Escape");
      await expect(form).toBeHidden();
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
      await screen.getByRole("link", "Sandboxes").tap();
      await expect(browser).toHaveURL(/\/sandboxes$/);

      await sources.hold(read);
      await screen.getByRole("button", "Create sandbox").tap();
      const sandbox = screen.getByRole("dialog", "Create a sandbox");
      const select = sandbox.getByRole("combobox", "Source");
      await expect.poll(() => sources.value(read)).toBe("held");
      expect(await sources.value("template-list-tokens")).toBe('[""]');

      await sources.release(write);
      await expect
        .poll(() => sources.value("template-list-tokens"))
        .toBe('["",""]');
      await select.tap();
      const option = screen.getByRole("option", `Template: ${name}`);
      await expect(option).toBeVisible();
      expect(await sources.value(read)).toBe("held");
      await sources.release(read);
      await expect.poll(() => sources.value(read)).toBe("delivered");
      await expect(option).toBeVisible();
      await app.screenshot("source-picker-after-late-first-page");
    },
  );

  pagedSources(
    "loads management pages independently and refreshes a later snapshot",
    async ({ app, browser, screen, sources }) => {
      await sources.open("snapshots", {
        "snapshot-export-phase": "exporting",
      });
      const snapshots = screen
        .getByRole("list", "Snapshots")
        .getByRole("listitem");
      const templates = screen
        .getByRole("list", "Templates")
        .getByRole("listitem");
      await expect(snapshots).toHaveCount(200);
      await expect(screen.getByRole("radio", "Templates (200)")).toBeVisible();
      const showSnapshots = screen.getByRole("button", "Show more snapshots");
      const showTemplates = screen.getByRole("button", "Show more templates");

      await showSnapshots.tap();
      await expect(snapshots).toHaveCount(201);
      await expect(snapshots.last().getByText(/Exporting/)).toBeVisible();
      await expect(showSnapshots).toBeHidden();
      await expect(screen.getByRole("radio", "Templates (200)")).toBeVisible();
      expect((await sources.tokens("ListTemplates")).filter(Boolean)).toEqual(
        [],
      );
      const showMoreToken =
        (await sources.tokens("ListSnapshots")).find(Boolean) ?? "";
      expect(showMoreToken).toBeTruthy();

      // Wait for a continuation poll in addition to the Show more request.
      await expect
        .poll(
          async () =>
            (await sources.tokens("ListSnapshots")).filter(Boolean).length,
          { timeout: 10_000 },
        )
        .toBeGreaterThanOrEqual(2);
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-snapshot-export-phase", "complete");
        return true;
      });
      const exportButton = snapshots
        .last()
        .getByRole("button", "Export snapshot", { exact: false });
      await expect(exportButton).toBeVisible();
      expect(await sources.value("snapshot-completion-token")).toBe(
        showMoreToken,
      );

      // Observe a full polling interval before Export triggers its own refresh.
      await browser.evaluate(async (delay) => {
        await new Promise<void>((resolve) => setTimeout(resolve, delay));
        return true;
      }, POLL_INTERVAL_MS + 100);
      const snapshotTokens = await sources.tokens("ListSnapshots");
      expect([...new Set(snapshotTokens.filter(Boolean))]).toEqual([
        showMoreToken,
      ]);
      expect(snapshotTokens).toHaveLength(
        Number(await sources.value("snapshot-completion-request-count")),
      );

      await exportButton.tap();
      await expect(snapshots.last().getByText(/Exported/)).toBeVisible();
      await app.screenshot("later-snapshot-exported");

      await screen.getByRole("radio", /^Templates/).tap();
      await expect(templates).toHaveCount(200);
      await showTemplates.tap();
      await expect(templates).toHaveCount(201);
      await expect(showTemplates).toBeHidden();
      const laterTemplate = templates.filter({ hasText: LATER_TEMPLATE });
      await expect(laterTemplate).toHaveCount(1);
      await app.screenshot("later-template-loaded");
      await laterTemplate
        .getByRole("button", "Delete template", { exact: false })
        .tap();
      await screen.getByRole("button", "Delete template").tap();
      await expect(laterTemplate).toBeHidden();
      await expect(templates).toHaveCount(200);
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);

      const laterSnapshotId = await sources.value("later-snapshot");
      expect(laterSnapshotId).toMatch(
        /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/,
      );
      await screen.getByRole("radio", /^Snapshots/).tap();
      await snapshots
        .last()
        .getByRole("button", "Make template", { exact: false })
        .tap();
      const form = screen.getByRole("dialog", "Make a template");
      await form.getByLabel("Template name").fill("From snapshot 201");
      await form.getByRole("button", "Create template").tap();
      await expect(form).toBeHidden();
      await waitForDialogExit(browser);
      await screen.getByRole("radio", /^Templates/).tap();
      await expect(
        templates.filter({ hasText: "From snapshot 201" }),
      ).toHaveCount(1);
      expect(await sources.value("template-source-snapshot")).toBe(
        laterSnapshotId,
      );
    },
  );

  for (const [choice, selectedId] of [
    ["first", FIRST_COLLIDING_SNAPSHOT_ID],
    ["second", SECOND_COLLIDING_SNAPSHOT_ID],
  ] as const) {
    pagedSources(
      `creates a sandbox from the ${choice} colliding snapshot`,
      async ({ app, browser, screen, sources }) => {
        const continuation = "snapshot-source-continuation";
        await sources.open("sandboxes", { [continuation]: "hold" });
        await screen.getByRole("button", "Create sandbox").tap();
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const select = dialog.getByRole("combobox", "Source");
        await expect.poll(() => sources.value(continuation)).toBe("held");

        const abbreviated = /^Snapshot 0193a001…1234 · /;
        await select.tap();
        await screen.getByRole("option", abbreviated).tap();
        await expect(select).toHaveText(abbreviated);
        await app.screenshot(`${choice}-collision-before-continuation`);

        await sources.release(continuation);
        const firstFull = new RegExp(
          `^Snapshot ${FIRST_COLLIDING_SNAPSHOT_ID} · `,
        );
        const secondFull = new RegExp(
          `^Snapshot ${SECOND_COLLIDING_SNAPSHOT_ID} · `,
        );
        await expect(select).toHaveText(firstFull);
        await select.tap();
        await expect(screen.getByRole("option", firstFull)).toBeVisible();
        await expect(screen.getByRole("option", secondFull)).toBeVisible();
        await expect(
          screen.getByRole("option", /^Snapshot 0193a000…00b1 · /),
        ).toBeVisible();
        const popup = ".dui-select-content";
        await expect(
          browser.locator(`${popup}[data-starting-style]`),
        ).toHaveCount(0);
        await browser.evaluate(async (selector) => {
          const animations = document.querySelector(selector)?.getAnimations();
          await Promise.allSettled(
            (animations ?? []).map((animation) => animation.finished),
          );
          return null;
        }, popup);
        await app.screenshot(`${choice}-collision-options`);
        if (choice === "first") {
          await browser.keyboard.press("Escape");
        } else {
          await screen.getByRole("option", secondFull).tap();
          await expect(select).toHaveText(secondFull);
        }
        await app.screenshot(`${choice}-collision-selected`);
        await dialog.getByRole("button", "Create").tap();
        await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
        expect(JSON.parse(await sources.value("created-source"))).toEqual({
          case: "snapshotId",
          value: selectedId,
        });
      },
    );
  }

  for (const kind of ["snapshot", "template"] as const) {
    pagedSources(
      `creates a sandbox from a later ${kind}`,
      async ({ app, browser, screen, sources }) => {
        await sources.open("sandboxes");
        await screen.getByRole("button", "Create sandbox").tap();
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        // Both lists load in parallel, and an empty initial fixture value
        // cannot look like a loaded option.
        await expect(
          dialog.getByText(/Loading (sources|more snapshots|more templates)/),
        ).toBeHidden();
        expect(
          (await sources.tokens("ListSnapshots")).filter(Boolean),
        ).toHaveLength(1);
        expect(
          (await sources.tokens("ListTemplates")).filter(Boolean),
        ).toHaveLength(1);
        const id = await sources.value(`later-${kind}`);
        expect(id).toMatch(/^[0-9a-f-]{36}$/);

        await dialog.getByRole("combobox", "Source").tap();
        const option =
          kind === "template"
            ? screen.getByRole("option", `Template: ${LATER_TEMPLATE}`)
            : screen.getByRole(
                "option",
                `Snapshot ${id.slice(0, 8)}…${id.slice(-4)}`,
                { exact: false },
              );
        await expect(option).toHaveCount(1);
        await option.tap();
        await app.screenshot(`later-${kind}-selected`);
        await dialog.getByRole("button", "Create").tap();
        await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
        expect(JSON.parse(await sources.value("created-source"))).toEqual({
          case: `${kind}Id`,
          value: id,
        });

        await screen.getByRole("link", "Snapshots").tap();
        await expect(
          screen.getByRole("list", "Snapshots").getByRole("listitem"),
        ).toHaveCount(200);
        await screen.getByRole("radio", /^Templates/).tap();
        await expect(
          screen.getByRole("list", "Templates").getByRole("listitem"),
        ).toHaveCount(200);
      },
    );
  }

  pagedSources(
    "keeps typed values and loaded choices when a picker continuation fails",
    async ({ app, browser, screen, sources }) => {
      await sources.open("sandboxes", {
        "source-fault": "ListTemplates",
        "page-error": "hold",
      });
      await screen.getByRole("button", "Create sandbox").tap();
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await expect(dialog.getByText("Loading more templates")).toBeVisible();
      await dialog.getByLabel("Labels").fill("owner=qa");
      const select = dialog.getByRole("combobox", "Source");
      await select.tap();
      await screen.getByRole("option", "Template: node-24-toolchain").tap();

      await browser.evaluate((code) => {
        sessionStorage.setItem("ownsand-e2e-page-error", String(code));
        window.dispatchEvent(new Event("ownsand-e2e-release-page"));
        return true;
      }, Code.Unavailable);

      const notice = dialog.getByText("Some templates are not shown yet.");
      await expect(notice).toBeVisible();
      await expect(select).toHaveText("Template: node-24-toolchain");
      await expect(dialog.getByLabel("Labels")).toHaveValue("owner=qa");
      await app.screenshot("partial-template-choices");
      const failedTokens = await sources.tokens("ListTemplates");

      await browser.evaluate(() => {
        sessionStorage.removeItem("ownsand-e2e-page-error");
        return true;
      });
      await dialog.getByRole("button", "Try again loading templates").tap();
      await expect(dialog.getByText(/Loading more templates/)).toBeHidden();
      await expect(notice).toBeHidden();
      expect(await sources.tokens("ListTemplates")).toEqual([
        ...failedTokens,
        failedTokens.at(-1),
      ]);
      await expect(dialog.getByLabel("Labels")).toHaveValue("owner=qa");
      await select.tap();
      await expect(
        screen.getByRole("option", `Template: ${LATER_TEMPLATE}`),
      ).toHaveCount(1);
    },
  );

  pagedSources(
    "removes a selected source after its list returns a terminal error",
    async ({ app, browser, screen, sources }) => {
      await sources.open("sandboxes", {
        "source-fault": "ListTemplates",
        "page-error": "hold",
      });
      await screen.getByRole("button", "Create sandbox").tap();
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await expect(dialog.getByText("Loading more templates")).toBeVisible();
      const select = dialog.getByRole("combobox", "Source");
      await select.tap();
      await screen.getByRole("option", "Template: node-24-toolchain").tap();

      await browser.evaluate((code) => {
        sessionStorage.setItem("ownsand-e2e-page-error", String(code));
        window.dispatchEvent(new Event("ownsand-e2e-release-page"));
        return true;
      }, Code.Unauthenticated);

      await expect(
        dialog.getByRole("button", "Sign in with Delino"),
      ).toBeVisible();
      await expect(dialog.getByRole("button", "Create")).toHaveAttribute(
        "disabled",
        "",
      );
      await app.screenshot("template-choices-session-error");
      await select.tap();
      await expect(
        screen.getByRole("option", "Template: node-24-toolchain"),
      ).toHaveCount(0);
      await expect(
        screen.getByRole("option", "Linux base image"),
      ).toBeVisible();
      await expect(
        screen.getByRole("option", /^Snapshot /).first(),
      ).toBeVisible();
    },
  );
});

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type HighlightedOptionView = {
  text: string;
  focused: boolean;
  highlighted: boolean;
  /** The whole highlighted option is inside the viewport. */
  visible: boolean;
  /** The whole highlighted option is inside the open menu's scrollport. */
  inMenu: boolean;
  viewport: number;
};

/** Waits for the open menu to settle and reports its highlighted option. */
async function highlightedOptionView(): Promise<HighlightedOptionView> {
  const empty: HighlightedOptionView = {
    text: "",
    focused: false,
    highlighted: false,
    visible: false,
    inMenu: false,
    viewport: window.innerHeight,
  };
  const menu = document.querySelector<HTMLElement>(".dui-select-content");
  if (!menu) return empty;
  for (let still = 0; still < 2;) {
    await new Promise((resolve) => requestAnimationFrame(resolve));
    const moving = menu
      .getAnimations({ subtree: true })
      .some((animation) => animation.playState !== "finished");
    still = moving ? 0 : still + 1;
  }
  const active = document.activeElement;
  if (!(active instanceof HTMLElement)) return empty;
  if (active.getAttribute("role") !== "option") return empty;
  const box = active.getBoundingClientRect();
  const menuBox = menu.getBoundingClientRect();
  return {
    text: active.textContent ?? "",
    focused: document.activeElement === active,
    highlighted: active.hasAttribute("data-highlighted"),
    visible:
      box.top >= -0.5 &&
      box.bottom <= window.innerHeight + 0.5 &&
      box.left >= -0.5 &&
      box.right <= window.innerWidth + 0.5,
    inMenu:
      box.top >= menuBox.top - 0.5 &&
      box.bottom <= menuBox.bottom + 0.5 &&
      box.left >= menuBox.left - 0.5 &&
      box.right <= menuBox.right + 0.5,
    viewport: window.innerHeight,
  };
}

describe("source picker template continuation", () => {
  for (const width of [1280, 320]) {
    pagedSources(
      `keeps the highlighted snapshot visible after a template page arrives at ${width}px`,
      async ({ app, browser, screen, sources }) => {
        const continuation = "source-picker-templates";
        await browser.setViewport({ width, height: 720 });
        await sources.open("sandboxes", { [continuation]: "hold" });
        await screen.getByRole("button", "Create sandbox").tap();
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const source = dialog.getByRole("combobox", "Source");
        await expect(source).toBeVisible();
        await expect.poll(() => sources.value(continuation)).toBe("held");

        await source.focus();
        await browser.keyboard.press("Enter");
        const popup = browser.locator(".dui-select-content");
        await expect(popup).toBeVisible();
        await expect(browser.locator('[role="option"]')).toHaveCount(205);
        const opened = await browser.evaluate(highlightedOptionView);
        expect(opened.focused, "the selected option has focus").toBe(true);
        await browser.keyboard.press("End");
        const before = await browser.evaluate(highlightedOptionView);
        expect(before.text).toMatch(/^Snapshot /);
        expect(before.focused, "the highlighted snapshot has focus").toBe(true);
        expect(before.highlighted, "the snapshot is highlighted").toBe(true);
        expect(
          before.visible,
          "the highlighted snapshot starts inside the viewport",
        ).toBe(true);
        expect(
          before.inMenu,
          "the highlighted snapshot starts inside the menu",
        ).toBe(true);

        await sources.release(continuation);
        await expect(browser.locator('[role="option"]')).toHaveCount(405);
        const after = await browser.evaluate(highlightedOptionView);
        expect(after.text).toBe(before.text);
        expect(after.focused, "the highlighted snapshot keeps focus").toBe(
          true,
        );
        expect(after.highlighted, "the snapshot stays highlighted").toBe(true);
        expect(after.viewport).toBe(720);
        expect(
          after.visible,
          "the highlighted snapshot stays inside the viewport",
        ).toBe(true);
        expect(
          after.inMenu,
          "the highlighted snapshot stays inside the menu",
        ).toBe(true);

        await browser.keyboard.press("Enter");
        await expect(source).toHaveText(before.text);
        await expect(popup).toBeHidden();
        await app.screenshot(`source-picker-continuation-${width}`);
      },
    );
  }
});
