// SPDX-License-Identifier: Apache-2.0
import { beforeEach, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { waitForDialogExit } from "./dialog-exit.ts";
import {
  FIRST_MEMBER,
  MEMBER_IDENTITY_FIXTURE,
  SECOND_MEMBER,
  SHARED_NAME,
  UNNAMED_MEMBER,
} from "./member-identity-fixture.ts";

const identity = (userId: string) => `${SHARED_NAME} (${userId})`;

describe("Members account identity", () => {
  beforeEach(async ({ app }) => {
    await app.open("/");
  });

  for (const [target, peer] of [
    [FIRST_MEMBER, SECOND_MEMBER],
    [SECOND_MEMBER, FIRST_MEMBER],
  ] as const) {
    test(`updates only ${target} from its role selector`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "loaded");
        return null;
      }, MEMBER_IDENTITY_FIXTURE);
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await app.open(`/orgs/${MOCK_IDS.acme}/members`);

      const role = (userId: string) =>
        screen.getByRole("combobox", `Role of ${identity(userId)}`, {
          exact: true,
        });
      await expect(role(peer)).toHaveText("Member");
      await expect(
        screen.getByText(`Role of ${identity(target)}`, { exact: true }),
      ).toBeVisible();
      await expect(
        screen.getByText(`Role of ${identity(peer)}`, { exact: true }),
      ).toBeVisible();
      await app.screenshot(`member-role-${target}`);

      await role(target).tap();
      await screen.getByRole("option", "Member", { exact: true }).tap();
      await expect(
        screen.getByRole("option", "Member", { exact: true }),
      ).toBeHidden();
      expect(
        await browser.evaluate(() => window.sandrunMemberIdentity!.updates),
      ).toEqual([]);

      await role(target).tap();
      await screen.getByRole("option", "Admin", { exact: true }).tap();
      await expect(role(target)).toHaveText("Admin");
      await expect(role(peer)).toHaveText("Member");
      expect(
        await browser.evaluate(() => window.sandrunMemberIdentity!.updates),
      ).toEqual([
        { organizationId: MOCK_IDS.acme, userId: target, role: Role.ADMIN },
      ]);
    });

    test(`confirms only ${target} and refreshes the roster`, async ({
      app,
      browser,
      screen,
    }) => {
      const held = target === FIRST_MEMBER;
      await browser.evaluate(
        ([key, mode]) => {
          sessionStorage.setItem(key, mode);
          return null;
        },
        [MEMBER_IDENTITY_FIXTURE, held ? "hold" : "loaded"],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await app.open(`/orgs/${MOCK_IDS.acme}/members`);

      const remove = (userId: string) =>
        screen.getByRole("button", `Remove ${identity(userId)}`, {
          exact: true,
        });
      const targetRow = browser
        .locator(".member-row")
        .filter({ hasText: held ? SHARED_NAME : identity(target) });
      const reads = () =>
        browser.evaluate(() => window.sandrunMemberIdentity!.reads);
      const removals = () =>
        browser.evaluate(() => window.sandrunMemberIdentity!.removals);
      if (held) {
        await expect.poll(reads).toContain("next");
        await expect(
          screen.getByText(identity(peer), { exact: true }),
        ).toBeHidden();
      }
      const open = () =>
        (held
          ? targetRow.getByRole("button", "Remove", { exact: true })
          : remove(target)
        ).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Remove ${identity(target)}?`,
        { exact: true },
      );

      if (!held) {
        await expect(remove(peer)).toBeVisible();
        await expect(
          screen.getByText(identity(target), { exact: true }),
        ).toBeVisible();
      }
      await open();
      await expect(dialog).toBeVisible();
      expect(await removals()).toEqual([]);
      await dialog.getByRole("button", "Cancel", { exact: true }).tap();
      await waitForDialogExit(browser);
      expect(await removals()).toEqual([]);

      await open();
      if (held) {
        await expect(dialog).toBeVisible();
        await app.screenshot("member-removal-before-continuation");
        await browser.evaluate(() => {
          window.sandrunMemberIdentity!.releaseContinuation();
          return null;
        });
        await expect(
          screen.getByText(identity(peer), { exact: true }),
        ).toBeVisible();
        await expect(dialog).toBeVisible();
      }
      await app.screenshot(`member-removal-${target}`);

      const readsBeforeConfirm = (await reads()).length;
      await dialog.getByRole("button", "Remove member", { exact: true }).tap();
      await waitForDialogExit(browser);
      await expect(remove(target)).toBeHidden();
      await expect(
        screen.getByRole("combobox", `Role of ${SHARED_NAME}`, { exact: true }),
      ).toHaveText("Member");
      expect((await reads()).length).toBeGreaterThan(readsBeforeConfirm);
      expect(await removals()).toEqual([
        { organizationId: MOCK_IDS.acme, userId: target },
      ]);
    });
  }

  test("shows an unnamed account ID once per label", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "loaded");
      return null;
    }, MEMBER_IDENTITY_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${MOCK_IDS.acme}/members`);

    const row = screen
      .getByRole("listitem")
      .filter({ hasText: UNNAMED_MEMBER });
    await expect(row.getByText(UNNAMED_MEMBER, { exact: true })).toBeVisible();
    await expect(
      row.getByRole("combobox", `Role of ${UNNAMED_MEMBER}`, { exact: true }),
    ).toBeVisible();
    const caller = screen.getByRole("listitem").filter({ hasText: "Mina Kim" });
    await expect(caller.getByRole("button", "Remove")).toHaveCount(0);
    await row.getByRole("button", "Remove", { exact: true }).tap();
    await expect(
      screen.getByRole("alertdialog", `Remove ${UNNAMED_MEMBER}?`, {
        exact: true,
      }),
    ).toBeVisible();
  });
});
