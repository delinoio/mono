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

const ADA = "user-member-ada";
const JUN = "user-admin-jun";
const roleUpdateTest = test.extend<{
  roleUpdateTargets(): Promise<string[]>;
  roleRefreshCount(): Promise<number>;
  releaseRoleUpdate(userId: string, fail?: boolean): Promise<void>;
  releaseRoleRefresh(): Promise<void>;
}>({
  roleUpdateTargets: async ({ browser }, use) => {
    await use(() =>
      browser.evaluate(() =>
        JSON.parse(
          sessionStorage.getItem("ownsand-e2e-role-updates") ?? "[]",
        ).map(({ userId }: { userId: string }) => userId),
      ),
    );
  },
  roleRefreshCount: async ({ browser }, use) => {
    await use(() =>
      browser.evaluate(() =>
        Number(sessionStorage.getItem("ownsand-e2e-role-refreshes")),
      ),
    );
  },
  releaseRoleUpdate: async ({ browser }, use) => {
    await use(async (userId, fail = false) => {
      await browser.evaluate(
        (detail) => {
          window.dispatchEvent(
            new CustomEvent("ownsand-e2e-release-role-update", { detail }),
          );
          return null;
        },
        { userId, fail },
      );
    });
  },
  releaseRoleRefresh: async ({ browser }, use) => {
    await use(async () => {
      await browser.evaluate(() => {
        window.dispatchEvent(new Event("ownsand-e2e-release-role-refresh"));
        return null;
      });
    });
  },
});

describe("member role submissions", () => {
  roleUpdateTest(
    "guards one selector through overlapping roster refreshes",
    async ({
      app,
      browser,
      screen,
      roleUpdateTargets,
      roleRefreshCount,
      releaseRoleUpdate,
      releaseRoleRefresh,
    }) => {
      await app.open("/member-row-identity.html?owner&hold-role-updates");
      const ada = screen.getByRole("combobox", `Role of ${ADA}`);
      const jun = screen.getByRole("combobox", "Role of Jun Park");
      const success = screen.getByText("The role is changed.", { exact: true });
      await expect(ada).toHaveText("Member");
      await expect(jun).toHaveText("Admin");

      await ada.tap();
      await expect(screen.getByRole("option", "Admin")).toBeVisible();
      await browser.evaluate(() => {
        const admin = Array.from(
          document.querySelectorAll<HTMLElement>('[role="option"]'),
        ).find((option) => option.textContent?.trim() === "Admin")!;
        admin.click();
        admin.click();
        return null;
      });
      await expect(ada).toBeDisabled();
      await expect.poll(roleUpdateTargets).toEqual([ADA]);
      await expect(jun).toBeEnabled();

      await releaseRoleUpdate(ADA);
      await expect.poll(roleRefreshCount).toBe(1);
      await expect(ada).toBeDisabled();
      await expect(success).toHaveCount(0);
      await app.screenshot("member-role-awaiting-roster-refresh");

      await jun.tap();
      await screen.getByRole("option", "Member").tap();
      await expect.poll(roleUpdateTargets).toEqual([ADA, JUN]);
      await releaseRoleUpdate(JUN);
      await expect.poll(roleRefreshCount).toBe(2);
      await expect(jun).toBeDisabled();
      await expect(ada).toBeDisabled();
      await expect(success).toHaveCount(0);

      await releaseRoleRefresh();
      await expect(ada).toBeEnabled();
      await expect(ada).toHaveText("Admin");
      await expect(jun).toBeEnabled();
      await expect(jun).toHaveText("Member");
      await expect(success).toHaveCount(2);
      expect(await roleUpdateTargets()).toEqual([ADA, JUN]);
      await app.screenshot("member-roles-refreshed");
    },
  );

  roleUpdateTest(
    "allows a retry after a failed update and shows one success on retry",
    async ({
      app,
      screen,
      roleUpdateTargets,
      roleRefreshCount,
      releaseRoleUpdate,
      releaseRoleRefresh,
    }) => {
      await app.open("/member-row-identity.html?owner&hold-role-updates");
      const ada = screen.getByRole("combobox", `Role of ${ADA}`);
      const admin = screen.getByRole("option", "Admin");
      const success = screen.getByText("The role is changed.", { exact: true });

      await ada.tap();
      await admin.tap();
      await expect.poll(roleUpdateTargets).toEqual([ADA]);
      await expect(ada).toBeDisabled();
      await releaseRoleUpdate(ADA, true);
      await expect(
        screen.getByText(
          "OwnSand is not available right now. Try again in a moment.",
          {
            exact: true,
          },
        ),
      ).toBeVisible();
      await expect(ada).toBeEnabled();
      await expect(ada).toHaveText("Member");
      await expect(success).toHaveCount(0);
      expect(await roleRefreshCount()).toBe(0);
      await app.screenshot("member-role-failed-and-reenabled");

      await ada.tap();
      await admin.tap();
      await expect.poll(roleUpdateTargets).toEqual([ADA, ADA]);
      await releaseRoleUpdate(ADA);
      await expect.poll(roleRefreshCount).toBe(1);
      await expect(ada).toBeDisabled();
      await releaseRoleRefresh();
      await expect(ada).toBeEnabled();
      await expect(ada).toHaveText("Admin");
      await expect(success).toHaveCount(1);
      expect(await roleUpdateTargets()).toEqual([ADA, ADA]);
    },
  );
});

describe("member row layout", () => {
  for (const width of [320, 1024]) {
    test(`keeps long-name member actions usable at ${width} CSS pixels`, async ({
      app,
      browser,
      screen,
    }) => {
      const name = "W".repeat(100);
      const roleLabel = `Role of ${name}`;
      await browser.setViewport({ width, height: 950 });
      await app.open("/member-row-identity.html?owner&long-name");
      const members = screen.getByRole("list", "Members");
      const role = members.getByRole("combobox", roleLabel, { exact: true });
      const remove = members.getByRole("button", `Remove ${name}`, {
        exact: true,
      });
      await expect(role).toBeVisible();
      await expect(remove).toBeVisible();

      const layout = await browser.evaluate((labelText) => {
        const list = document.querySelector('ul[aria-label="Members"]')!;
        const label = Array.from(list.querySelectorAll("label")).find(
          (element) => element.textContent === labelText,
        )!;
        const row = label.closest("li")!;
        const rowBox = row.getBoundingClientRect();
        const role = row.querySelector('[role="combobox"]')!;
        const remove = row.querySelector('button[aria-label^="Remove "]')!;
        const shortLabel = Array.from(list.querySelectorAll("label")).find(
          (element) => element.textContent === "Role of Jun Park",
        )!;
        const shortRow = shortLabel.closest("li")!;
        const shortDetails =
          shortRow.firstElementChild!.getBoundingClientRect();
        const shortActions = shortRow.lastElementChild!.getBoundingClientRect();
        const shortRole = shortRow
          .querySelector('[role="combobox"]')!
          .getBoundingClientRect();
        const shortRemove = shortRow
          .querySelector('button[aria-label^="Remove "]')!
          .getBoundingClientRect();
        const doc = document.documentElement;

        const isInsideRow = (box: DOMRect) =>
          box.width > 0 &&
          box.height > 0 &&
          box.left >= rowBox.left - 0.5 &&
          box.right <= rowBox.right + 0.5 &&
          box.top >= rowBox.top - 0.5 &&
          box.bottom <= rowBox.bottom + 0.5;

        const labelTextRange = document.createRange();
        labelTextRange.selectNodeContents(label);
        return {
          viewportWidth: doc.clientWidth,
          documentFits: doc.scrollWidth === doc.clientWidth,
          rowFits: rowBox.left >= 0 && rowBox.right <= doc.clientWidth,
          labelFits: Array.from(labelTextRange.getClientRects()).every(
            isInsideRow,
          ),
          roleFits: isInsideRow(role.getBoundingClientRect()),
          removeFits: isInsideRow(remove.getBoundingClientRect()),
          shortDetailsBesideActions:
            shortDetails.right <= shortActions.left &&
            shortDetails.top < shortActions.bottom &&
            shortActions.top < shortDetails.bottom,
          shortControlsBesideEachOther:
            shortRole.right <= shortRemove.left &&
            shortRole.top < shortRemove.bottom &&
            shortRemove.top < shortRole.bottom,
        };
      }, roleLabel);
      expect(layout).toEqual({
        viewportWidth: width,
        documentFits: true,
        rowFits: true,
        labelFits: true,
        roleFits: true,
        removeFits: true,
        shortDetailsBesideActions: true,
        shortControlsBesideEachOther: true,
      });

      await members
        .getByRole("button", "Remove Jun Park", { exact: true })
        .focus();
      await browser.keyboard.press("Tab");
      await expect(role).toBeFocused();
      await members
        .getByRole("listitem")
        .filter({ hasText: name })
        .scrollIntoView();
      await app.screenshot(`members-long-name-${width}`);
      await browser.keyboard.press("Enter");
      await expect(
        screen.getByRole("listbox").getByRole("option", "Admin"),
      ).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(role).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(remove).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(
        screen.getByRole("alertdialog", `Remove ${name}?`, {
          exact: true,
        }),
      ).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(remove).toBeFocused();
    });
  }
});
