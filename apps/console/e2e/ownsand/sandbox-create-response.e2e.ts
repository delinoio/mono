// SPDX-License-Identifier: Apache-2.0
import { mountModule } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "../../products/ownsand/e2e/dialog-exit.ts";

const ACME = "0193a000-0000-7000-8000-000000000001";
const NORTHWIND = "0193a000-0000-7000-8000-000000000002";
const SANDBOXES = "/orgs/acme/ownsand/sandboxes";
const SANDBOX_LIST_HOLD = "ownsand-e2e-hold-sandbox-list";
const RESERVATION_MS = 24 * 60 * 60 * 1000;

type CreateResponse =
  | "missing-sandbox"
  | "empty-id"
  | "held"
  | "held-valid"
  | "valid"
  | "invalid"
  | "lost"
  | "lost-twice"
  | "lost-unauthenticated"
  | "lost-invalid";

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type BoxView = {
  visible: boolean;
  top: number;
  bottom: number;
};

type OutcomeView = {
  notice: BoxView;
  retry: BoxView & { present: boolean };
  panel: { top: number; bottom: number; scrollTop: number };
};

/**
 * Waits until the dialog panel stops moving and reports whether the outcome
 * notice and the retry action sit inside the visible part of the panel.
 * Evaluated in the page, so it cannot capture local variables.
 */
async function settledOutcomeView(): Promise<OutcomeView> {
  const panel = document.querySelector<HTMLElement>(".dui-dialog-content");
  if (panel === null) {
    const empty = { visible: false, top: -1, bottom: -1 };
    return {
      notice: empty,
      retry: { ...empty, present: false },
      panel: { top: 0, bottom: 0, scrollTop: 0 },
    };
  }
  for (let still = 0; still < 2;) {
    await new Promise((resolve) => requestAnimationFrame(resolve));
    const moving = panel
      .getAnimations({ subtree: true })
      .some((animation) => animation.playState !== "finished");
    still = moving ? 0 : still + 1;
  }
  const port = panel.getBoundingClientRect();
  const viewOf = (element: HTMLElement | null): BoxView => {
    if (element === null) return { visible: false, top: -1, bottom: -1 };
    const box = element.getBoundingClientRect();
    return {
      visible:
        box.width > 0 &&
        box.height > 0 &&
        box.top >= Math.max(port.top, 0) - 0.5 &&
        box.bottom <= Math.min(port.bottom, window.innerHeight) + 0.5 &&
        box.left >= Math.max(port.left, 0) - 0.5 &&
        box.right <= Math.min(port.right, window.innerWidth) + 0.5,
      top: box.top,
      bottom: box.bottom,
    };
  };
  const buttons = [...panel.querySelectorAll<HTMLButtonElement>("button")];
  const retry =
    buttons.find(
      (button) => button.textContent?.trim() === "Retry original request",
    ) ?? null;
  return {
    notice: viewOf(panel.querySelector<HTMLElement>('[role="alert"]')),
    retry: { present: retry !== null, ...viewOf(retry) },
    panel: { top: port.top, bottom: port.bottom, scrollTop: panel.scrollTop },
  };
}

interface ListOptions {
  hold?: { organizationId: string; includeEnded: boolean };
  paged?: boolean;
}

const createSandbox = test.extend<{
  fixture: {
    open(response: CreateResponse, options?: ListOptions): Promise<void>;
    openList(response: CreateResponse, options?: ListOptions): Promise<void>;
    listState(): Promise<string | null>;
    listCalls(kind: "requests" | "devices"): Promise<number>;
    releaseList(): Promise<unknown>;
    releaseCreate(): Promise<unknown>;
    openWithClockRollback(elapsedMs: number, ticking?: boolean): Promise<void>;
    creates(): Promise<{ request: string; sandboxId: string }[]>;
  };
}>({
  fixture: async ({ app, browser, screen }, use) => {
    const openList = async (
      response: CreateResponse,
      options: ListOptions = {},
    ) => {
      // The embedded switcher reloads the document. Only the module can
      // switch organizations while retaining an in-flight list request.
      const switchInPlace = options.hold?.organizationId === NORTHWIND;
      if (switchInPlace) await mountModule(browser, "ownsand");
      await app.open("/");
      if (switchInPlace)
        await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate(
        ({ mode, holdKey, hold, paged }) => {
          sessionStorage.setItem("ownsand-e2e-create-response", mode);
          if (hold) {
            sessionStorage.setItem(
              holdKey,
              `${hold.organizationId}:${hold.includeEnded}`,
            );
          }
          if (paged)
            sessionStorage.setItem("ownsand-e2e-paged-list", "ListSandboxes");
          return true;
        },
        { mode: response, holdKey: SANDBOX_LIST_HOLD, ...options },
      );
      await app.open(switchInPlace ? `/orgs/${ACME}/sandboxes` : SANDBOXES);
      if (options.hold?.includeEnded) {
        await screen.getByRole("checkbox", "Show ended sandboxes").tap();
      }
    };
    const open = async (response: CreateResponse, options?: ListOptions) => {
      await openList(response, options);
      await screen.getByRole("button", "Create sandbox").tap();
    };
    const creates = () =>
      browser.evaluate(() =>
        JSON.parse(sessionStorage.getItem("ownsand-e2e-creates") ?? "[]"),
      );
    await use({
      open,
      openList,
      creates,
      listState: () =>
        browser.evaluate(
          (key) => sessionStorage.getItem(`${key}-state`),
          SANDBOX_LIST_HOLD,
        ),
      listCalls: (kind) =>
        browser.evaluate(
          (key) =>
            JSON.parse(sessionStorage.getItem(key) ?? "[]").length as number,
          `${SANDBOX_LIST_HOLD}-${kind}`,
        ),
      releaseList: () =>
        browser.evaluate(
          (key) => window.dispatchEvent(new Event(`${key}-release`)),
          SANDBOX_LIST_HOLD,
        ),
      releaseCreate: () =>
        browser.evaluate(() =>
          window.dispatchEvent(new Event("ownsand-e2e-release-create")),
        ),
      async openWithClockRollback(elapsedMs, ticking = false) {
        await open("held");
        const wallStart = await browser.evaluate(() => {
          const start = Date.now();
          Date.now = () => start;
          performance.now = () => 0;
          return start;
        });
        await screen
          .getByRole("dialog", "Create a sandbox")
          .getByRole("button", "Create")
          .tap();
        // The mock stores the held create only after the base RPC resolves, so
        // wait for exactly one stored create before reading its sandbox ID.
        await expect.poll(async () => (await creates()).length).toBe(1);
        const [first] = await creates();
        expect(first?.sandboxId).toMatch(/^[0-9a-f-]{36}$/);
        await browser.evaluate(
          ({ wallTime, elapsed, ticking }) => {
            Date.now = () => wallTime;
            const nativeNow = Performance.prototype.now.bind(performance);
            const releasedAt = nativeNow();
            performance.now = () =>
              elapsed + (ticking ? nativeNow() - releasedAt : 0);
            window.dispatchEvent(new Event("ownsand-e2e-release-create"));
            return true;
          },
          {
            wallTime: wallStart - 60 * 60 * 1000,
            elapsed: elapsedMs,
            ticking,
          },
        );
      },
    });
  },
});

describe("sandbox create replies", () => {
  for (const response of ["missing-sandbox", "empty-id", "lost"] as const) {
    createSandbox(
      `recovers a committed create after ${response}`,
      async ({ app, browser, screen, fixture }) => {
        await fixture.open(response);
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const labels = dialog.getByLabel("Labels");
        await labels.fill("team=recovery-test");
        const vcpus = dialog.getByLabel("vCPUs");
        await vcpus.fill("3");
        await dialog.getByRole("combobox", "Network").tap();
        await screen.getByRole("option", "No network").tap();
        await dialog.getByRole("combobox", "Device").tap();
        await screen.getByRole("option", "build-box-1 (Online)").tap();
        await dialog.getByRole("button", "Create").tap();
        await expect(dialog.getByRole("alert")).toContainText(
          "The sandbox may have been created.",
        );
        await expect(browser).toHaveURL(SANDBOXES);
        await expect(labels).toHaveValue("team=recovery-test");
        await expect(labels).toBeDisabled();
        await expect(vcpus).toHaveValue("3");
        const [initial] = await fixture.creates();
        expect(initial?.sandboxId).toMatch(/^[0-9a-f-]{36}$/);
        await app.screenshot(`sandbox-create-${response}`);

        await dialog.getByRole("button", "Retry original request").tap();
        await expect(browser).toHaveURL(`${SANDBOXES}/${initial!.sandboxId}`);
        await expect(dialog).toBeHidden();
        expect(await fixture.creates()).toEqual([initial, initial]);
        await app.screenshot(`sandbox-create-recovered-${response}`);

        await screen.getByRole("link", "Sandboxes", { exact: true }).tap();
        await expect(screen.getByText("team=recovery-test")).toHaveCount(1);
      },
    );
  }

  createSandbox(
    "blocks retry at the original deadline after two lost replies",
    async ({ app, browser, screen, fixture }) => {
      await fixture.open("lost-twice");
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const start = await browser.evaluate(() => {
        const now = Date.now();
        Date.now = () => now;
        return now;
      });
      await dialog.getByRole("button", "Create").tap();

      const retry = dialog.getByRole("button", "Retry original request");
      await expect(retry).toBeEnabled();
      await expect(dialog.getByLabel("vCPUs")).toBeDisabled();
      await browser.evaluate(
        (time) => {
          Date.now = () => time;
          return true;
        },
        start + RESERVATION_MS - 60_000,
      );
      await retry.tap();
      await expect(retry).toBeEnabled();
      const [first] = await fixture.creates();
      expect(first?.sandboxId).toMatch(/^[0-9a-f-]{36}$/);
      expect(await fixture.creates()).toEqual([first, first]);

      // Advance the wall clock without waiting for the scheduled timer.
      await browser.evaluate((time) => {
        Date.now = () => time;
        return true;
      }, start + RESERVATION_MS);
      await expect(retry).toBeEnabled();
      await retry.tap();
      await expect(retry).toBeDisabled();
      await expect(dialog.getByRole("alert")).toContainText(
        "Check the sandbox list",
      );
      await expect(browser).toHaveURL(SANDBOXES);
      expect(await fixture.creates()).toEqual([first, first]);
      await app.screenshot("sandbox-create-lost-expired");
    },
  );

  createSandbox(
    "shows the reason of a rejected replay with the uncertainty notice",
    async ({ app, browser, screen, fixture }) => {
      await fixture.open("lost-invalid");
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const labels = dialog.getByLabel("Labels");
      await labels.fill("team=rejected-replay");
      await dialog.getByRole("button", "Create").tap();
      const retry = dialog.getByRole("button", "Retry original request");
      await expect(retry).toBeEnabled();
      await retry.tap();

      const alert = dialog.getByRole("alert");
      await expect(alert).toContainText("The sandbox may have been created.");
      await expect(alert).toContainText("Change the team label.");
      await expect(labels).toBeDisabled();
      await expect(browser).toHaveURL(SANDBOXES);
      const [first] = await fixture.creates();
      expect(await fixture.creates()).toEqual([first, first]);
      await app.screenshot("sandbox-create-replay-rejected");
    },
  );

  createSandbox(
    "offers sign-in and no retry when the replay is unauthenticated",
    async ({ app, browser, screen, fixture }) => {
      await fixture.open("lost-unauthenticated");
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const labels = dialog.getByLabel("Labels");
      await labels.fill("team=expired-session");
      await dialog.getByRole("button", "Create").tap();
      const retry = dialog.getByRole("button", "Retry original request");
      await expect(retry).toBeEnabled();
      await retry.tap();

      await expect(dialog.getByRole("alert")).toContainText(
        "The sandbox may have been created.",
      );
      await expect(
        dialog.getByRole("button", "Sign in with Delino"),
      ).toBeVisible();
      await expect(retry).toBeDisabled();
      await expect(labels).toBeDisabled();
      await expect(labels).toHaveValue("team=expired-session");
      await expect(browser).toHaveURL(SANDBOXES);
      const [first] = await fixture.creates();
      expect(await fixture.creates()).toEqual([first, first]);
      await app.screenshot("sandbox-create-replay-unauthenticated");
    },
  );

  for (const extraMs of [0, 1]) {
    createSandbox(
      `blocks forced replay ${extraMs} ms past the monotonic cutoff after wall-clock rollback`,
      async ({ app, browser, screen, fixture }) => {
        await fixture.openWithClockRollback(10);
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const [first] = await fixture.creates();

        const retry = dialog.getByRole("button", "Retry original request");
        await expect(retry).toBeEnabled();
        await browser.evaluate((elapsed) => {
          performance.now = () => elapsed;
          const form = document.querySelector('[role="dialog"] form');
          if (!(form instanceof HTMLFormElement)) {
            throw new Error("The sandbox create form is missing");
          }
          form.dispatchEvent(
            new Event("submit", { bubbles: true, cancelable: true }),
          );
          return true;
        }, RESERVATION_MS + extraMs);

        await expect(retry).toBeDisabled();
        await expect(dialog.getByRole("alert")).toContainText(
          "Check the sandbox list",
        );
        await expect(browser).toHaveURL(SANDBOXES);
        expect(await fixture.creates()).toEqual([first]);
        await app.screenshot(`sandbox-create-rollback-cutoff-${extraMs}ms`);
      },
    );
  }

  createSandbox(
    "disables retry at the monotonic cutoff without a submit after wall-clock rollback",
    async ({ app, screen, fixture }) => {
      // Leave a short remainder so Chromium can run the actual retry timer.
      await fixture.openWithClockRollback(RESERVATION_MS - 750, true);
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await expect(
        dialog.getByRole("button", "Retry original request"),
      ).toBeDisabled();
      await expect(dialog.getByRole("alert")).toContainText(
        "Check the sandbox list",
      );
      expect(await fixture.creates()).toHaveLength(1);
      await app.screenshot("sandbox-create-rollback-timer-expired");
    },
  );

  createSandbox(
    "shows why no device can run the sandbox and accepts a smaller request",
    async ({ app, browser, screen, fixture }) => {
      await fixture.open("valid");
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByRole("combobox", "Device").tap();
      await screen.getByRole("option", "build-box-1 (Online)").tap();
      // The device allows 16 vCPUs for one sandbox and has 14 free.
      const vcpus = dialog.getByLabel("vCPUs");
      await vcpus.fill("16");
      await dialog.getByRole("button", "Create").tap();
      const alert = dialog.getByRole("alert");
      await expect(alert).toContainText(
        "No device can run the sandbox now, so no sandbox was created.",
      );
      await expect(alert).toContainText(
        "no device can run the sandbox: running sandboxes hold the vCPU capacity",
      );
      await expect(vcpus).toBeEnabled();
      await expect(vcpus).toHaveValue("16");
      await expect(browser).toHaveURL(SANDBOXES);
      expect(await fixture.creates()).toEqual([]);
      await app.screenshot("sandbox-create-no-device");

      await vcpus.fill("2");
      await dialog.getByRole("button", "Create").tap();
      await expect(browser).toHaveURL(
        new RegExp(`${SANDBOXES}/[0-9a-f-]{36}$`),
      );
      const [created] = await fixture.creates();
      await expect(browser).toHaveURL(`${SANDBOXES}/${created!.sandboxId}`);
      await app.screenshot("sandbox-create-after-no-device");
    },
  );

  createSandbox(
    "opens the sandbox when the current reply has a valid ID",
    async ({ browser, screen, fixture }) => {
      await fixture.open("valid");
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByRole("button", "Create").tap();
      await expect(browser).toHaveURL(
        new RegExp(`${SANDBOXES}/[0-9a-f-]{36}$`),
      );
      await expect(dialog).toBeHidden();
      const [first] = await fixture.creates();
      await expect(browser).toHaveURL(`${SANDBOXES}/${first!.sandboxId}`);
    },
  );

  createSandbox(
    "refreshes the list when an incomplete reply arrives after dismissal",
    async ({ app, browser, screen, fixture }) => {
      await fixture.open("held");
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByLabel("Labels").fill("team=late-create");
      await dialog.getByRole("button", "Create").tap();
      await expect(dialog.getByRole("button", "Create")).toBeDisabled();
      // Cancel and start a new draft before delivering the previous response.
      await dialog.getByRole("button", "Cancel").tap();
      await expect(dialog).toBeHidden();
      const opener = screen.getByRole("button", "Create sandbox");
      await expect(opener).toBeFocused();
      // The closing modal's backdrop swallows taps until its exit ends.
      await waitForDialogExit(browser);
      await opener.tap();
      // The new draft must be open before the previous response is released.
      await expect(dialog).toBeVisible();
      await dialog.getByLabel("Labels").fill("team=new-draft");
      await browser.evaluate(() => {
        window.dispatchEvent(new Event("ownsand-e2e-release-create"));
        return true;
      });

      await expect(screen.getByText("team=late-create")).toBeVisible();
      await expect(dialog.getByLabel("Labels")).toHaveValue("team=new-draft");
      await expect(dialog.getByRole("button", "Create")).toBeEnabled();
      await expect(dialog.getByRole("alert")).toBeHidden();
      await expect(browser).toHaveURL(SANDBOXES);
      await app.screenshot("sandbox-create-late-reply");
    },
  );

  for (const dismissed of [false, true]) {
    createSandbox(
      dismissed
        ? "restarts an uncached filtered read when a valid reply arrives after dismissal"
        : "restarts an uncached read when the submitting form is still open",
      async ({ app, browser, screen, fixture }) => {
        await fixture.open(dismissed ? "held-valid" : "held", {
          hold: { organizationId: ACME, includeEnded: dismissed },
        });
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        await expect.poll(fixture.listState).toBe("held");
        await dialog.getByLabel("Labels").fill("team=first-page-restart");
        await dialog.getByRole("button", "Create").tap();
        await expect.poll(async () => (await fixture.creates()).length).toBe(1);
        if (dismissed) await dialog.getByRole("button", "Cancel").tap();
        await fixture.releaseCreate();

        const row = browser
          .locator("table")
          .getByText("team=first-page-restart");
        await expect(row).toBeVisible();
        expect(await fixture.listCalls("requests")).toBeGreaterThanOrEqual(2);
        expect(await fixture.listState()).toBe("held");
        await fixture.releaseList();
        await expect.poll(fixture.listState).toBe("aborted");
        await expect(row).toHaveCount(1);
        if (dismissed) {
          await expect(dialog).toBeHidden();
          await expect(
            screen.getByRole("checkbox", "Show ended sandboxes"),
          ).toBeChecked();
        } else {
          await expect(dialog.getByRole("alert")).toContainText(
            "The sandbox may have been created.",
          );
        }
        await expect(browser).toHaveURL(SANDBOXES);
        await app.screenshot(
          dismissed
            ? "sandbox-list-restarted-dismissed"
            : "sandbox-list-restarted-open",
        );
      },
    );
  }

  createSandbox(
    "refreshes the loaded continuation page after creation",
    async ({ app, screen, fixture }) => {
      await fixture.openList("held-valid", { paged: true });
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const list = screen.getByRole("region", "Sandbox list");
      await expect(list.getByRole("link")).toHaveCount(1);
      await screen.getByRole("button", "Show more").tap();
      await expect(list.getByRole("link")).toHaveCount(3);

      await screen.getByRole("button", "Create sandbox").tap();
      await dialog.getByLabel("Labels").fill("team=cached-pagination");
      await dialog.getByRole("button", "Create").tap();
      await expect.poll(async () => (await fixture.creates()).length).toBe(1);
      await dialog.getByRole("button", "Cancel").tap();
      await fixture.releaseCreate();

      await expect(list.getByText("team=cached-pagination")).toBeVisible();
      await expect(list.getByRole("link")).toHaveCount(4);
      await app.screenshot("sandbox-list-refreshed-continuation");
    },
  );

  createSandbox(
    "keeps another organization's pending first page after creation",
    async ({ app, browser, screen, fixture }) => {
      await fixture.open("held-valid", {
        hold: { organizationId: NORTHWIND, includeEnded: false },
      });
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByLabel("Labels").fill("team=original-organization");
      await dialog.getByRole("button", "Create").tap();
      await expect.poll(async () => (await fixture.creates()).length).toBe(1);
      await dialog.getByRole("button", "Cancel").tap();
      // Wait for the backdrop to leave before tapping the organization switcher.
      await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
      await screen.getByRole("combobox", "Organization").tap();
      await screen.getByRole("option", "Northwind Labs").tap();
      await expect.poll(fixture.listState).toBe("held");
      await expect(screen.getByRole("status", "Loading devices")).toBeHidden();
      const devicesBefore = await fixture.listCalls("devices");

      await fixture.releaseCreate();
      // The device refresh confirms the create response reached the console.
      await expect
        .poll(() => fixture.listCalls("devices"))
        .toBeGreaterThan(devicesBefore);
      await fixture.releaseList();
      await expect.poll(fixture.listState).toBe("released");
      expect(await fixture.listCalls("requests")).toBe(1);
      await expect(
        screen.getByText("No sandboxes match", { exact: false }),
      ).toBeVisible();
      await expect(browser).toHaveURL(`/orgs/${NORTHWIND}/sandboxes`);
      await app.screenshot("sandbox-list-other-organization");
    },
  );

  for (const width of [320, 390] as const) {
    createSandbox(
      `brings an uncertain create outcome and retry into view after Enter at ${width} by 590`,
      async ({ app, browser, screen, fixture }) => {
        await browser.setViewport({ width, height: 590 });
        await fixture.open("lost");
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const vcpus = dialog.getByLabel("vCPUs");
        await vcpus.focus();
        await browser.evaluate(() => {
          const panel = document.querySelector<HTMLElement>(
            ".dui-dialog-content",
          );
          if (panel !== null) panel.scrollTop = 0;
          return true;
        });
        await browser.keyboard.press("Enter");

        const alert = dialog.getByRole("alert");
        await expect(alert).toContainText("The sandbox may have been created.");
        await expect(dialog.getByLabel("vCPUs")).toBeDisabled();
        const view = await browser.evaluate(settledOutcomeView);
        expect(view.notice.visible, JSON.stringify(view)).toBe(true);
        expect(view.retry.present, JSON.stringify(view)).toBe(true);
        expect(view.retry.visible, JSON.stringify(view)).toBe(true);
        await app.screenshot(`sandbox-create-uncertain-view-${width}x590`);
      },
    );

    createSandbox(
      `brings a definitive create rejection into view after Enter at ${width} by 590`,
      async ({ app, browser, screen, fixture }) => {
        await browser.setViewport({ width, height: 590 });
        await fixture.open("invalid");
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const vcpus = dialog.getByLabel("vCPUs");
        await vcpus.focus();
        await browser.evaluate(() => {
          const panel = document.querySelector<HTMLElement>(
            ".dui-dialog-content",
          );
          if (panel !== null) panel.scrollTop = 0;
          return true;
        });
        await browser.keyboard.press("Enter");

        const alert = dialog.getByRole("alert");
        await expect(alert).toContainText("Change the team label.");
        await expect(dialog.getByLabel("vCPUs")).toBeEnabled();
        const view = await browser.evaluate(settledOutcomeView);
        expect(view.notice.visible, JSON.stringify(view)).toBe(true);
        expect(view.retry.present, JSON.stringify(view)).toBe(false);
        expect(await fixture.creates()).toEqual([]);
        await app.screenshot(`sandbox-create-rejection-view-${width}x590`);
      },
    );
  }
});
