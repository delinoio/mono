// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { HostOs } from "@delino/ownsand-protos/v1/common_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { uuidV7 } from "../src/uuid.ts";

const SANDBOXES = "/orgs/0193a000-0000-7000-8000-000000000001/sandboxes";

describe("sandbox restores", () => {
  test("keeps the backing snapshot ID after deleting the template", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/sandbox-idempotency.html");
    await expect(screen.getByText("Sandbox RPC fixture ready")).toBeVisible();
    const result = await browser.evaluate(() =>
      window.restoreFromDeletedTemplate(),
    );

    expect(result.created.sandboxId).toMatch(/^[0-9a-f-]{36}$/);
    expect(result.created.sourceSnapshotId).toBe(
      "0193a000-0000-7000-8000-0000000000b1",
    );
    expect(result.read).toEqual(result.created);
    expect(result.templateExists).toBe(false);
    expect(result.readAfterDelete).toEqual(result.created);
    expect(result.replay).toEqual(result.created);
  });

  for (const source of ["snapshotId", "templateId"] as const) {
    test(`checks host platform before availability for ${source}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/sandbox-idempotency.html");
      await expect(screen.getByText("Sandbox RPC fixture ready")).toBeVisible();

      const result = await browser.evaluate(
        async ({ source, key, studioMac, hostOs }) => {
          const fixture = await window.exportedSnapshotRestoreFixture(source);
          const before = await fixture.listIds();
          const explicit = await fixture.restore(key, { deviceId: studioMac });
          const filtered = await fixture.restore(key, { hostOs });
          const afterRejection = await fixture.listIds();
          const retry = await fixture.restore(key);
          const afterRetry = await fixture.listIds();

          const offline = await window.exportedSnapshotRestoreFixture(
            source,
            true,
          );
          const beforeOffline = await offline.listIds();
          const unavailable = await offline.restore(key);
          const afterOffline = await offline.listIds();
          return {
            before,
            explicit,
            filtered,
            afterRejection,
            retry,
            afterRetry,
            beforeOffline,
            unavailable,
            afterOffline,
          };
        },
        {
          source,
          key: uuidV7(),
          studioMac: MOCK_IDS.studioMac,
          hostOs: HostOs.MACOS,
        },
      );

      expect(result.explicit).toEqual({
        code: Code.FailedPrecondition,
        message:
          "the snapshot needs a device with the same OS and architecture",
      });
      expect(result.filtered).toMatchObject({ code: Code.FailedPrecondition });
      expect(result.afterRejection).toEqual(result.before);
      expect(result.retry).toMatchObject({
        deviceId: MOCK_IDS.buildBox,
        sourceSnapshotId: MOCK_IDS.snapshot,
      });
      expect(result.afterRetry.length).toBe(result.before.length + 1);
      expect(result.unavailable).toMatchObject({ code: Code.Unavailable });
      expect(result.afterOffline).toEqual(result.beforeOffline);
    });
  }

  for (const [kind, source] of [
    ["snapshot", /^Snapshot 0193a000…00b1 · /],
    ["template", "Template: node-24-toolchain"],
  ] as const) {
    test(`restores the seeded ${kind} with enough disk on the holder`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-restore-devices", "true");
        return true;
      });
      await app.open(SANDBOXES);
      await screen.getByRole("button", "Create sandbox").tap();

      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByRole("combobox", "Source").tap();
      await screen.getByRole("option", source).tap();

      const disk = dialog.getByLabel("Disk (GiB)");
      const create = dialog.getByRole("button", "Create");
      await disk.fill("19");
      await create.tap();
      await expect(dialog.getByRole("alert")).toContainText(
        "invalid resources.disk_gib: must be at least the snapshot's disk size",
      );
      await app.screenshot(`${kind}-restore-small-disk`);

      const device = dialog.getByRole("combobox", "Device");
      await disk.fill("20");
      await device.tap();
      await screen.getByRole("option", "Device 003 (Online)").tap();
      await create.tap();
      await expect(dialog.getByRole("alert")).toContainText(
        "the snapshot is not on this device and is not exported",
      );
      await app.screenshot(`${kind}-restore-non-holder`);

      await device.tap();
      await screen.getByRole("option", "build-box-1 (Online)").tap();
      await create.tap();
      await expect(browser).toHaveURL(
        new RegExp(`${SANDBOXES}/[0-9a-f-]{36}$`),
      );
      await expect(dialog).toBeHidden();
      await expect(screen.getByRole("link", "build-box-1")).toBeVisible();
      await expect(screen.getByText(/20 GiB disk$/)).toBeVisible();
      await app.screenshot(`${kind}-restore-holder`);
    });
  }
});
