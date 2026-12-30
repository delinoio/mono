// SPDX-License-Identifier: Apache-2.0
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { ACCOUNT_ID, ADMIN, VIEWER } from "../src/testing/fake-api.ts";
import type {} from "./billing-confirmations.fixture.tsx";

const LEAVE = "Leave billing account";

describe("billing member actions during caller identity loading", () => {
  for (const { role, name } of [
    { role: "Admin", name: "Adam Admin" },
    { role: "Viewer", name: "Vera Viewer" },
    { role: "Owner", name: "Olivia Owner" },
  ]) {
    test(`shows the ${role} roster before enabling identity-dependent actions`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(
        `/billing-confirmations?defer-identity&${role.toLowerCase()}`,
      );
      await screen.getByRole("link", "Members").click();
      const roster = screen.getByRole("list", "Members");
      const self = roster.getByRole("listitem").filter({ hasText: name });
      const viewer = roster
        .getByRole("listitem")
        .filter({ hasText: "Vera Viewer" });
      const leave = screen.getByRole("button", LEAVE);
      const remove = roster
        .getByRole("button", "Remove Adam Admin", { exact: true })
        .first();
      const transfer = roster
        .getByRole("button", "Make owner Adam Admin", { exact: true })
        .first();
      const otherRole = viewer.getByRole("combobox", "Role of Vera Viewer");

      await expect(self.getByText(role, { exact: true })).toBeVisible();
      await expect(self.getByText("(you)", { exact: true })).toBeHidden();
      await expect(roster.getByRole("combobox").first()).toBeHidden();
      await expect(remove).toBeHidden();
      await expect(transfer).toBeHidden();
      await expect(leave).toBeHidden();
      expect(
        await browser.evaluate(() =>
          ["UpdateMemberRole", "RemoveMember", "TransferOwnership"].flatMap(
            (method) => window.billingConfirmations.actionRequests(method),
          ),
        ),
      ).toEqual([]);
      await app.screenshot(`${role.toLowerCase()}-identity-pending`);

      await browser.evaluate(() => {
        window.billingConfirmations.resolveCallerId();
        return null;
      });
      await expect(self.getByText("(you)", { exact: true })).toBeVisible();
      await expect(self.getByRole("combobox")).toBeHidden();
      await expect(self.getByRole("button")).toBeHidden();

      if (role === "Owner") {
        await expect(otherRole).toBeVisible();
        await expect(
          viewer.getByRole("button", "Make owner Vera Viewer", {
            exact: true,
          }),
        ).toBeVisible();
        await expect(leave).toBeHidden();
      } else {
        await expect(leave).toBeVisible();
      }
      await app.screenshot(`${role.toLowerCase()}-identity-resolved`);

      if (role === "Admin") {
        await expect(otherRole).toBeVisible();
        await expect(transfer).toBeHidden();
        await viewer
          .getByRole("button", "Remove Vera Viewer", { exact: true })
          .click();
        await screen
          .getByRole("alertdialog", "Remove Vera Viewer?")
          .getByRole("button", "Remove member")
          .click();
        await expect(viewer).toBeHidden();
        await expect(browser).toHaveURL(
          app.baseUrl + `/billing/${ACCOUNT_ID}/members`,
        );
      } else if (role === "Viewer") {
        await expect(roster.getByRole("combobox").first()).toBeHidden();
        await expect(remove).toBeHidden();
        await leave.click();
        await screen
          .getByRole("alertdialog", "Leave this billing account?")
          .getByRole("button", LEAVE)
          .click();
        await expect(browser).toHaveURL(app.baseUrl + "/billing");
        await expect(screen.getByText("No billing accounts yet")).toBeVisible();
      }
      if (role !== "Owner") {
        expect(
          await browser.evaluate(() =>
            window.billingConfirmations.actionRequests("RemoveMember"),
          ),
        ).toEqual([{ billingAccountId: ACCOUNT_ID, userId: VIEWER }]);
      }
    });
  }
});

describe("billing member actions for matching names", () => {
  for (const action of [
    {
      label: "Remove",
      title: (name: string) => `Remove ${name}?`,
      confirm: "Remove member",
      method: "RemoveMember",
      target: ADMIN,
    },
    {
      label: "Make owner",
      title: (name: string) => `Make ${name} the owner?`,
      confirm: "Transfer ownership",
      method: "TransferOwnership",
      target: VIEWER,
    },
  ]) {
    test(`identifies the selected member for ${action.method}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/billing-confirmations?owner&matching-members");
      await screen.getByRole("link", "Members").click();
      const roster = screen.getByRole("list", "Members");
      for (const userId of [ADMIN, VIEWER]) {
        const name = `Alex Taylor (${userId})`;
        const row = roster.getByRole("listitem").filter({ hasText: name });
        await expect(row.getByText(name, { exact: true })).toBeVisible();
        await expect(
          row.getByRole("combobox", `Role of ${name}`),
        ).toBeVisible();
        await expect(row.getByRole("button", `Remove ${name}`)).toBeVisible();
        await expect(
          row.getByRole("button", `Make owner ${name}`),
        ).toBeVisible();
      }
      await expect(
        roster.getByRole("combobox", "Role of Sam Rivera"),
      ).toBeVisible();
      await expect(
        roster.getByRole("button", `${action.label} Sam Rivera`, {
          exact: true,
        }),
      ).toBeVisible();
      await app.screenshot("matching-member-identities");

      const name = `Alex Taylor (${action.target})`;
      await roster.getByRole("button", `${action.label} ${name}`).click();
      const dialog = screen.getByRole("alertdialog", action.title(name));
      await expect(dialog).toBeVisible();
      await app.screenshot(`selected-member-${action.method}`);
      await dialog.getByRole("button", action.confirm).click();
      await expect(dialog).toBeHidden();
      expect(
        await browser.evaluate(
          (method) => window.billingConfirmations.actionRequests(method),
          action.method,
        ),
      ).toEqual([{ billingAccountId: ACCOUNT_ID, userId: action.target }]);
    });
  }

  test("fits the role picker and actions for a long name at narrow and wide widths", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 900 });
    await app.open("/billing-confirmations?owner&long-member-name");
    await screen.getByRole("link", "Members").click();
    const name = "LongMemberName".repeat(24);
    const roster = screen.getByRole("list", "Members");
    const role = roster.getByRole("combobox", `Role of ${name}`);
    const isContained = () =>
      browser.evaluate((name) => {
        const row = [...document.querySelectorAll(".list-row")].find(
          (item) => item.querySelector(".list-title")?.textContent === name,
        );
        if (!row) return false;
        const bounds = row.getBoundingClientRect();
        const controls = row.querySelectorAll(
          ".member-actions button, .dui-text-field-label",
        );
        return (
          controls.length === 4 &&
          [...controls].every((control) => {
            const rect = control.getBoundingClientRect();
            return rect.left >= bounds.left && rect.right <= bounds.right;
          }) &&
          document.documentElement.scrollWidth ===
            document.documentElement.clientWidth
        );
      }, name);

    await expect.poll(isContained).toBe(true);
    await role.click();
    await expect(screen.getByRole("option", "Admin")).toBeVisible();
    await app.screenshot("member-role-picker-320px");
    await screen.getByRole("option", "Admin").click();
    await expect(role).toHaveText("Admin");
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.memberRoleRequests(),
      ),
    ).toEqual([
      {
        billingAccountId: ACCOUNT_ID,
        userId: VIEWER,
        role: BillingAccountRole.ADMIN,
      },
    ]);

    await browser.setViewport({ width: 1250, height: 900 });
    await expect.poll(isContained).toBe(true);
    await expect(
      roster.getByRole("combobox", "Role of Adam Admin"),
    ).toBeVisible();
    await app.screenshot("member-role-picker-wide");
  });

  test("keeps only the pending member disabled through refresh and uses the new language", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-confirmations?owner");
    await screen.getByRole("link", "Members").click();
    const vera = screen.getByRole("combobox", "Role of Vera Viewer");
    const adam = screen.getByRole("combobox", "Role of Adam Admin");

    await browser.evaluate(() => window.billingConfirmations.holdRoleUpdate());
    await vera.click();
    await screen.getByRole("option", "Admin").click();
    await expect(vera).toBeDisabled();
    await expect(adam).toBeEnabled();
    await browser.evaluate(() => {
      document
        .querySelector<HTMLButtonElement>("button[role=combobox]:disabled")
        ?.click();
      return null;
    });

    const viewerOption = screen.getByRole("option", "Viewer", { exact: true });
    await expect(viewerOption).toHaveCount(0);
    await adam.click();
    await viewerOption.click();
    await expect(adam).toHaveText("Viewer");
    await expect(adam).toBeEnabled();
    await expect(screen.getByRole("listitem", "Role changed.")).toBeVisible();
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.memberRoleRequests(),
      ),
    ).toEqual([
      {
        billingAccountId: ACCOUNT_ID,
        userId: VIEWER,
        role: BillingAccountRole.ADMIN,
      },
      {
        billingAccountId: ACCOUNT_ID,
        userId: ADMIN,
        role: BillingAccountRole.VIEWER,
      },
    ]);
    await app.screenshot("member-role-update-pending");

    await screen.getByRole("combobox", "Language").click();
    await screen.getByRole("option", "Español").click();
    await expect(browser.locator("html")).toHaveAttribute("lang", "es");
    const readsBeforeSave = await browser.evaluate(() => {
      window.billingConfirmations.holdMemberRead();
      window.billingConfirmations.settleRoleUpdate();
      return window.billingConfirmations.memberReadCount();
    });
    await expect
      .poll(() =>
        browser.evaluate(() => window.billingConfirmations.memberReadCount()),
      )
      .toBe(readsBeforeSave + 1);
    const spanishRole = screen.getByRole("combobox", "Rol de Vera Viewer");
    const spanishToast = screen.getByRole("listitem", "Se ha cambiado el rol.");
    await expect(spanishRole).toBeDisabled();
    await expect(spanishToast).toBeHidden();
    await browser.evaluate(() =>
      window.billingConfirmations.releaseMemberRead(),
    );
    await expect(spanishRole).toHaveText("Administrador");
    await expect(spanishRole).toBeEnabled();
    await expect(spanishToast).toHaveCount(1);
    await app.screenshot("member-role-success-spanish");
  });

  test("restores the member's role picker after a rejected change", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-confirmations?owner");
    await screen.getByRole("link", "Members").click();
    const role = screen.getByRole("combobox", "Role of Vera Viewer");
    await browser.evaluate(() => window.billingConfirmations.holdRoleUpdate());
    await role.click();
    await screen.getByRole("option", "Admin").click();
    await expect(role).toBeDisabled();

    await browser.evaluate(() =>
      window.billingConfirmations.settleRoleUpdate(true),
    );
    await expect(
      screen.getByRole("listitem", "Role update failed"),
    ).toBeVisible();
    await expect(role).toBeEnabled();
    await expect(role).toHaveText("Viewer");
    await role.click();
    await screen.getByRole("option", "Admin").click();
    await expect(role).toHaveText("Admin");
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.memberRoleRequests(),
      ),
    ).toHaveLength(2);
  });
});
