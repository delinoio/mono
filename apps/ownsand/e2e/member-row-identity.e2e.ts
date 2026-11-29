// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const roster = [
  ["Mina Kim", "Owner"],
  ["Jun Park", "Admin"],
  ["user-member-ada", "Member"],
] as const;

describe("member-row actions while caller identity resolves", () => {
  for (const caller of ["admin", "member"] as const) {
    test(`updates the Members page after the ${caller} ID resolves`, async ({
      app,
      browser,
      screen,
    }) => {
      const query = caller === "member" ? "?member" : "";
      await app.open(`/member-row-identity.html${query}`);
      const members = screen.getByRole("list", "Members");
      const rows = members.getByRole("listitem");
      const roleSelectors = members.getByRole("combobox");
      const removeButtons = members.getByRole("button", /^Remove /);

      await expect(rows).toHaveCount(3);
      await expect(roleSelectors).toHaveCount(0);
      await expect(removeButtons).toHaveCount(0);
      for (const [name, role] of roster) {
        const row = rows.filter({ hasText: name });
        await expect(row.getByText(role)).toBeVisible();
      }
      await expect(members.getByText("(you)")).toHaveCount(0);
      await app.screenshot(`members-${caller}-unresolved`);

      await browser.evaluate(() => {
        window.dispatchEvent(new Event("ownsand-e2e-resolve-member-caller"));
        return null;
      });

      const callerName = caller === "admin" ? "Jun Park" : "user-member-ada";
      await expect(
        rows.filter({ hasText: callerName }).getByText("(you)"),
      ).toBeVisible();
      await expect(rows).toHaveCount(3);
      if (caller === "admin") {
        await expect(
          rows.filter({ hasText: "Mina Kim" }).getByText("Owner"),
        ).toBeVisible();
        await expect(
          rows.filter({ hasText: "Jun Park" }).getByText("Admin"),
        ).toBeVisible();
        await expect(
          members.getByRole("combobox", "Role of user-member-ada"),
        ).toBeVisible();
        await expect(
          members.getByRole("button", "Remove user-member-ada"),
        ).toBeVisible();
        await expect(roleSelectors).toHaveCount(1);
        await expect(removeButtons).toHaveCount(1);
      } else {
        for (const [name, role] of roster) {
          const row = rows.filter({ hasText: name });
          await expect(row.getByText(role)).toBeVisible();
        }
        await expect(roleSelectors).toHaveCount(0);
        await expect(removeButtons).toHaveCount(0);
      }

      expect(
        await browser.evaluate(() =>
          sessionStorage.getItem("ownsand-e2e-member-mutations"),
        ),
      ).toBe("[]");
      await app.screenshot(`members-${caller}-resolved`);
    });
  }
});

const ACME = "0193a000-0000-7000-8000-000000000001";
const FIRST_ALEX = "user-alex-a";
const SECOND_ALEX = "user-alex-b";
const removeAlex = (id: string) => `Remove Alex Kim (${id})`;

const memberRemovalTest = test.extend<{
  removalRequests(): Promise<unknown>;
  screenshotConfirmation(name: string): Promise<void>;
}>({
  removalRequests: async ({ browser }, use) => {
    await use(() =>
      browser.evaluate(() =>
        JSON.parse(
          sessionStorage.getItem("ownsand-e2e-leave-requests") ?? "[]",
        ),
      ),
    );
  },
  screenshotConfirmation: async ({ app, browser }, use) => {
    await use(async (name) => {
      await expect(
        browser.locator(".dui-dialog-content[data-starting-style]"),
      ).toHaveCount(0);
      await browser.evaluate(async () => {
        const elements = document.querySelectorAll(
          ".dui-dialog-content, .dui-dialog-backdrop",
        );
        await Promise.allSettled(
          Array.from(elements).flatMap((element) =>
            element.getAnimations().map((animation) => animation.finished),
          ),
        );
        return null;
      });
      await app.screenshot(name);
    });
  },
});

describe("member removal identity", () => {
  memberRemovalTest(
    "identifies both members and removes only the confirmed second member",
    async ({
      app,
      browser,
      screen,
      removalRequests,
      screenshotConfirmation,
    }) => {
      await app.open("/member-row-identity.html?owner&collisions");
      const members = screen.getByRole("list", "Members");
      for (const id of [FIRST_ALEX, SECOND_ALEX]) {
        const row = members.getByRole("listitem").filter({ hasText: id });
        await expect(row.getByText(id, { exact: true })).toBeVisible();
        await expect(row.getByText("Remove", { exact: true })).toBeVisible();
        await expect(row.getByRole("button", removeAlex(id))).toBeVisible();
      }
      const self = members.getByRole("listitem").filter({ hasText: "(you)" });
      await expect(self.getByText("Owner", { exact: true })).toBeVisible();
      await expect(self.getByRole("button", /^Remove/)).toHaveCount(0);

      for (const name of [
        "Jun Park",
        "user-unnamed",
        `Alex Kim (${FIRST_ALEX})`,
      ]) {
        await members
          .getByRole("button", `Remove ${name}`, { exact: true })
          .tap();
        const dialog = screen.getByRole("alertdialog", `Remove ${name}?`, {
          exact: true,
        });
        await expect(dialog).toBeVisible();
        expect(await removalRequests()).toEqual([]);
        await dialog.getByRole("button", "Cancel").tap();
        await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
        expect(await removalRequests()).toEqual([]);
      }

      await members.getByRole("button", removeAlex(SECOND_ALEX)).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `${removeAlex(SECOND_ALEX)}?`,
      );
      await expect(dialog).toBeVisible();
      expect(await removalRequests()).toEqual([]);
      await screenshotConfirmation("members-collision-second-confirmation");
      await dialog.getByRole("button", "Remove member").tap();
      await expect(
        members.getByRole("button", "Remove Alex Kim", { exact: true }),
      ).toBeVisible();
      await expect(members.getByText("Alex Kim", { exact: true })).toHaveCount(
        1,
      );
      await expect(members.getByText(SECOND_ALEX)).toHaveCount(0);
      expect(await removalRequests()).toEqual([
        { organizationId: ACME, userId: SECOND_ALEX },
      ]);
    },
  );

  memberRemovalTest(
    "updates the open first confirmation when the next page adds a same-name member",
    async ({
      app,
      browser,
      screen,
      removalRequests,
      screenshotConfirmation,
    }) => {
      await app.open(
        "/member-row-identity.html?owner&collisions&hold-continuation",
      );
      const members = screen.getByRole("list", "Members");
      await members
        .getByRole("button", "Remove Alex Kim", { exact: true })
        .tap();
      await expect(
        screen.getByRole("alertdialog", "Remove Alex Kim?"),
      ).toBeVisible();
      expect(await removalRequests()).toEqual([]);

      await browser.evaluate(() => {
        window.dispatchEvent(
          new Event("ownsand-e2e-release-member-continuation"),
        );
        return null;
      });
      const dialog = screen.getByRole(
        "alertdialog",
        `${removeAlex(FIRST_ALEX)}?`,
      );
      await expect(dialog).toBeVisible();
      expect(await removalRequests()).toEqual([]);
      await screenshotConfirmation("members-collision-first-confirmation");
      await dialog.getByRole("button", "Remove member").tap();
      await expect(
        members.getByRole("button", "Remove Alex Kim", { exact: true }),
      ).toBeVisible();
      await expect(members.getByText("Alex Kim", { exact: true })).toHaveCount(
        1,
      );
      await expect(members.getByText(FIRST_ALEX)).toHaveCount(0);
      expect(await removalRequests()).toEqual([
        { organizationId: ACME, userId: FIRST_ALEX },
      ]);
    },
  );

  memberRemovalTest(
    "wraps long member IDs in a narrow roster and confirmation",
    async ({ app, browser, screen, screenshotConfirmation }) => {
      const longId = `alex-${"a".repeat(100)}`;
      await browser.setViewport({ width: 320, height: 950 });
      await app.open("/member-row-identity.html?owner&collisions&long-id");
      await expect(screen.getByText(longId, { exact: true })).toBeVisible();
      const dimensions = await browser.evaluate((id) => {
        const code = Array.from(document.querySelectorAll("li code")).find(
          (element) => element.textContent === id,
        )!;
        const line = code.parentElement!;
        const range = document.createRange();
        range.selectNodeContents(code);
        return {
          lineCount: range.getClientRects().length,
          idFits: line.scrollWidth <= line.clientWidth,
          pageFits:
            document.documentElement.scrollWidth <=
            document.documentElement.clientWidth,
        };
      }, longId);
      expect(dimensions.lineCount).toBeGreaterThan(1);
      expect(dimensions.idFits).toBe(true);
      expect(dimensions.pageFits).toBe(true);
      await screen.getByText(longId, { exact: true }).scrollIntoView();
      await app.screenshot("members-collision-narrow-roster");
      await screen.getByRole("button", removeAlex(longId)).tap();
      const title = `${removeAlex(longId)}?`;
      await expect(screen.getByRole("alertdialog", title)).toBeVisible();
      await screenshotConfirmation("members-collision-narrow-confirmation");
    },
  );
});
