// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { ACCOUNT_ID, VIEWER } from "../src/testing/fake-api.ts";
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
      await screen.getByRole("tab", "Members").click();
      const roster = screen.getByRole("list", "Members");
      const self = roster.getByRole("listitem").filter({ hasText: name });
      const viewer = roster
        .getByRole("listitem")
        .filter({ hasText: "Vera Viewer" });
      const leave = screen.getByRole("button", LEAVE);
      const remove = roster
        .getByRole("button", "Remove", { exact: true })
        .first();
      const transfer = roster.getByRole("button", "Make owner").first();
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
        await expect(viewer.getByRole("button", "Make owner")).toBeVisible();
        await expect(leave).toBeHidden();
      } else {
        await expect(leave).toBeVisible();
      }
      await app.screenshot(`${role.toLowerCase()}-identity-resolved`);

      if (role === "Admin") {
        await expect(otherRole).toBeVisible();
        await expect(transfer).toBeHidden();
        await viewer.getByRole("button", "Remove", { exact: true }).click();
        await screen
          .getByRole("alertdialog", "Remove Vera Viewer?")
          .getByRole("button", "Remove member")
          .click();
        await expect(viewer).toBeHidden();
        await expect(browser).toHaveURL(app.baseUrl + `/billing/${ACCOUNT_ID}`);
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
