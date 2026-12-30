// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { MOCK_IDS } from "../../../../packages/console-ownsand/src/mock/mock-api.ts";

useModuleFixture("ownsand");

const prefix = "ownsand-e2e-device-removal";
const devices = `/orgs/${MOCK_IDS.acme}/devices`;
const detail = `${devices}/${MOCK_IDS.buildBox}`;

const deviceTest = test.extend<{
  removal: {
    openDetail(): Promise<void>;
    open(): Promise<void>;
    refreshRole(role: Role): Promise<void>;
    countRequests(): Promise<number>;
    hold(): Promise<void>;
    held(): Promise<boolean>;
    release(): Promise<void>;
  };
}>({
  removal: async ({ app, browser, screen }, use) => {
    await use({
      async openDetail() {
        await app.open("/");
        await screen.getByRole("button", "Sign in with Delino").tap();
        await expect(
          screen.getByRole("heading", "Organizations"),
        ).toBeVisible();
        await browser.evaluate(
          ([key, role]) => {
            sessionStorage.setItem(key, role);
            return null;
          },
          [`${prefix}-role`, String(Role.ADMIN)] as const,
        );
        await app.open(detail);
      },
      async open() {
        await this.openDetail();
        await screen.getByRole("button", "Remove device").tap();
        await expect(screen.getByRole("alertdialog")).toBeVisible();
      },
      async refreshRole(role) {
        await browser.evaluate(
          async ([key, role]) => {
            sessionStorage.setItem(key, role);
            const now = Date.now;
            // Make the organization query stale for the normal visibility refresh.
            Date.now = () => now() + 11_000;
            try {
              window.dispatchEvent(new Event("visibilitychange"));
              await Promise.resolve();
            } finally {
              Date.now = now;
            }
            return null;
          },
          [`${prefix}-role`, String(role)] as const,
        );
      },
      countRequests() {
        return browser.evaluate(
          (key) =>
            (JSON.parse(sessionStorage.getItem(key) ?? "[]") as string[])
              .length,
          `${prefix}-requests`,
        );
      },
      async hold() {
        await browser.evaluate((key) => {
          sessionStorage.setItem(key, "true");
          return null;
        }, `${prefix}-hold`);
      },
      held() {
        return browser.evaluate(
          (key) => sessionStorage.getItem(key) === "true",
          `${prefix}-held`,
        );
      },
      async release() {
        await browser.evaluate((event) => {
          window.dispatchEvent(new Event(event));
          return null;
        }, `${prefix}-release`);
      },
    });
  },
});

describe("device removal after an organization role refresh", () => {
  deviceTest(
    "closes on demotion and requires a fresh confirmation after recovery",
    async ({ app, browser, screen, removal }) => {
      const dialog = screen.getByRole("alertdialog");
      const opener = screen.getByRole("button", "Remove device");
      await removal.open();
      await removal.refreshRole(Role.MEMBER);
      await expect(
        screen
          .getByRole("navigation", "Organization")
          .getByText("Member", { exact: true }),
      ).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await expect(opener).toHaveCount(0);
      await expect(screen.getByRole("heading", "build-box-1")).toBeVisible();
      await expect(browser).toHaveURL(detail);
      await browser.keyboard.press("Enter");
      expect(await removal.countRequests()).toBe(0);
      await app.screenshot("device-detail-after-demotion");

      await removal.refreshRole(Role.ADMIN);
      await expect(opener).toBeVisible();
      await expect(dialog).toHaveCount(0);
      expect(await removal.countRequests()).toBe(0);
      await opener.tap();
      await expect(dialog).toBeVisible();
    },
  );

  deviceTest(
    "shows the saved limits when demotion makes the limits form read-only",
    async ({ app, screen, removal }) => {
      await removal.openDetail();
      const memory = screen.getByLabel("Memory limit (MiB)");
      const saved = await memory.inputValue();
      await memory.fill("99999");
      await expect(memory).toHaveValue("99999");

      await removal.refreshRole(Role.MEMBER);
      await expect(
        screen
          .getByRole("navigation", "Organization")
          .getByText("Member", { exact: true }),
      ).toBeVisible();
      await expect(memory).toBeDisabled();
      await expect(memory).toHaveValue(saved);
      await app.screenshot("device-limits-read-only-after-demotion");

      await removal.refreshRole(Role.ADMIN);
      await expect(memory).toBeEnabled();
      await expect(memory).toHaveValue(saved);
    },
  );

  deviceTest(
    "shows the saved agent policy when demotion makes the policy form read-only",
    async ({ app, screen, removal }) => {
      await removal.openDetail();
      await app.open(`/orgs/${MOCK_IDS.acme}/settings`);
      const pin = screen.getByRole("radio", "Pin a version");
      const follow = screen.getByRole("radio", "Follow the default version");
      await expect(follow).toHaveAttribute("aria-checked", "true");
      await pin.tap();
      const version = screen.getByLabel("Pinned version");
      await version.fill("9.9.9");
      await expect(version).toHaveValue("9.9.9");

      await removal.refreshRole(Role.MEMBER);
      await expect(
        screen
          .getByRole("navigation", "Organization")
          .getByText("Member", { exact: true }),
      ).toBeVisible();
      await expect(follow).toHaveAttribute("aria-checked", "true");
      await expect(follow).toBeDisabled();
      await expect(version).toHaveCount(0);
      await app.screenshot("agent-policy-read-only-after-demotion");

      await removal.refreshRole(Role.ADMIN);
      await expect(screen.getByRole("button", "Save policy")).toBeVisible();
      await expect(follow).toHaveAttribute("aria-checked", "true");
      await expect(follow).toBeEnabled();
      await expect(version).toHaveCount(0);
      await app.screenshot("agent-policy-editable-after-promotion");
    },
  );

  deviceTest(
    "keeps the confirmation open when the refreshed role can remove devices",
    async ({ browser, screen, removal }) => {
      await removal.open();
      await removal.refreshRole(Role.OWNER);
      await expect(
        screen
          .getByRole("navigation", "Organization")
          .getByText("Owner", { exact: true }),
      ).toBeVisible();
      const dialog = screen.getByRole("alertdialog");
      await expect(dialog).toBeVisible();
      await dialog.getByRole("button", "Remove device").tap();
      await expect(browser).toHaveURL(devices);
      expect(await removal.countRequests()).toBe(1);
    },
  );

  deviceTest(
    "refreshes the device without redirecting after a removal started before demotion",
    async ({ browser, screen, removal }) => {
      await removal.open();
      await removal.hold();
      const dialog = screen.getByRole("alertdialog");
      await dialog.getByRole("button", "Remove device").tap();
      await expect.poll(removal.held).toBe(true);

      await removal.refreshRole(Role.MEMBER);
      await expect(
        screen
          .getByRole("navigation", "Organization")
          .getByText("Member", { exact: true }),
      ).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await removal.release();

      await expect(screen.getByText("Removed", { exact: true })).toBeVisible();
      await expect(browser).toHaveURL(detail);
      await expect(dialog).toHaveCount(0);
      expect(await removal.countRequests()).toBe(1);
    },
  );
});

test("keeps the route and Forward entry when removal completes just after unmount", async ({
  app,
  browser,
  screen,
}) => {
  const sandboxes = `/orgs/${MOCK_IDS.acme}/sandboxes`;
  await app.open("/device-removal.html");
  await screen.getByRole("button", "Remove device").tap();
  const dialog = screen.getByRole("alertdialog");
  await dialog.getByRole("button", "Remove device").tap();
  await expect
    .poll(() =>
      browser.evaluate(() => Boolean(window.deviceRemovalFixture.release)),
    )
    .toBe(true);

  await browser.evaluate(() => {
    const pushState = history.pushState.bind(history);
    const { latePushes } = window.deviceRemovalFixture;
    history.pushState = (state, unused, url) => {
      latePushes.push(String(url));
      pushState(state, unused, url);
    };
    const confirmation = document.querySelector('[role="alertdialog"]');
    if (!confirmation) throw new Error("Missing removal confirmation");
    const observer = new MutationObserver(() => {
      if (confirmation.isConnected) return;
      observer.disconnect();
      // Release in the microtask checkpoint after the DOM commit. The
      // default-priority commit schedules passive cleanup in a later task.
      window.deviceRemovalFixture.release?.();
    });
    observer.observe(document.body, { childList: true, subtree: true });
    window.deviceRemovalFixture.backAtDefaultPriority();
    return null;
  });

  await expect
    .poll(() => browser.evaluate(() => window.deviceRemovalFixture.completed))
    .toBe(1);
  const result = await browser.evaluate(() => {
    const fixture = window.deviceRemovalFixture;
    const { requests, latePushes } = fixture;
    return {
      requests,
      latePushes,
      invalidated: [...fixture.invalidated].sort(),
      seededLists: [...fixture.seededLists].sort(),
      invalidatedLists: [...fixture.invalidatedLists].sort(),
    };
  });
  expect(result.latePushes).toEqual([]);
  expect(result.requests).toBe(1);
  expect(result.invalidated).toEqual(
    [
      DeviceService.typeName,
      SandboxService.typeName,
      SnapshotService.typeName,
    ].sort(),
  );
  expect(result.seededLists).toEqual([
    "sandboxes",
    "snapshots:management",
    "snapshots:picker",
    "templates:management",
    "templates:picker",
  ]);
  expect(result.invalidatedLists).toEqual(result.seededLists);
  await expect(browser).toHaveURL(sandboxes);
  await expect(dialog).toHaveCount(0);
  await expect(screen.getByRole("heading", "Sandboxes")).toBeVisible();
  // The mounted page reuses the seeded entry instead of creating another one.
  expect(
    await browser.evaluate(() =>
      window.deviceRemovalFixture.sandboxListCount(),
    ),
  ).toBe(1);
  await app.screenshot("sandboxes-after-device-removal");

  await browser.evaluate(() => {
    history.forward();
    return null;
  });
  await expect(browser).toHaveURL(detail);
  await expect(screen.getByText("Removed", { exact: true })).toBeVisible();
});
