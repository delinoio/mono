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
    "identifies both members and removes only the confirmed member without toReversed",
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
      expect(
        await browser.evaluate(() => {
          Reflect.deleteProperty(Array.prototype, "toReversed");
          return typeof Array.prototype.toReversed;
        }),
      ).toBe("undefined");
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
    "names each same-name member's selector and updates the matching user",
    async ({ app, screen, roleUpdateTargets }) => {
      await app.open("/member-row-identity.html?owner&collisions");
      const members = screen.getByRole("list", "Members");
      const first = members.getByRole(
        "combobox",
        `Role of Alex Kim (${FIRST_ALEX})`,
        {
          exact: true,
        },
      );
      const second = members.getByRole(
        "combobox",
        `Role of Alex Kim (${SECOND_ALEX})`,
        {
          exact: true,
        },
      );
      await expect(
        members.getByRole("combobox", "Role of Jun Park", { exact: true }),
      ).toBeVisible();
      await expect(
        members.getByText(SECOND_ALEX, { exact: true }),
      ).toBeVisible();
      await app.screenshot("members-same-name-role-selectors");
      await expect(first).toHaveText("Member");
      await expect(second).toHaveText("Member");

      const listbox = screen.getByRole("listbox");
      await second.tap();
      await listbox.getByRole("option", "Admin").tap();
      await expect(listbox).toHaveCount(0);
      await expect(second).toHaveText("Admin");
      await expect(first).toHaveText("Member");
      expect(await roleUpdateTargets()).toEqual([SECOND_ALEX]);

      await first.tap();
      await listbox.getByRole("option", "Admin").tap();
      await expect(listbox).toHaveCount(0);
      await expect(first).toHaveText("Admin");
      expect(await roleUpdateTargets()).toEqual([SECOND_ALEX, FIRST_ALEX]);
      await app.screenshot("members-same-name-roles-updated");
    },
  );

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
      const success = screen
        .getByRole("region", "Notifications")
        .getByText("The role is changed.", { exact: true });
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
      const success = screen
        .getByRole("region", "Notifications")
        .getByText("The role is changed.", { exact: true });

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
  for (const [width, duplicateNames] of [
    [320, false],
    [320, true],
    [1024, false],
    [1024, true],
  ] as const) {
    const names = duplicateNames ? "duplicate" : "unique";
    test(`keeps ${names} member names and actions usable at ${width} CSS pixels`, async ({
      app,
      browser,
      screen,
    }) => {
      const name = "W".repeat(100);
      const roleLabel = duplicateNames
        ? `Role of ${name} (${ADA})`
        : `Role of ${name}`;
      const removeLabel = duplicateNames
        ? `Remove ${name} (${ADA})`
        : `Remove ${name}`;
      const rows = [
        { removeLabel: "Remove Jun Park", id: null, short: true },
        { removeLabel, id: duplicateNames ? ADA : null, short: false },
      ];
      if (duplicateNames) {
        rows.push(
          { removeLabel: removeAlex(FIRST_ALEX), id: FIRST_ALEX, short: true },
          {
            removeLabel: removeAlex(SECOND_ALEX),
            id: SECOND_ALEX,
            short: true,
          },
          {
            removeLabel: `Remove ${name} (user-extra-003)`,
            id: "user-extra-003",
            short: false,
          },
        );
      }

      await browser.setViewport({ width, height: 950 });
      await app.open(
        `/member-row-identity.html?owner&long-name${duplicateNames ? "&collisions" : ""}`,
      );
      const members = screen.getByRole("list", "Members");
      const targetRow = members
        .getByRole("listitem")
        .filter({ hasText: duplicateNames ? ADA : name });
      const role = targetRow.getByRole("combobox", roleLabel, { exact: true });
      const remove = targetRow.getByRole("button", removeLabel, {
        exact: true,
      });
      await expect(role).toBeVisible();
      await expect(remove).toBeVisible();

      const layout = await browser.evaluate((rows) => {
        const list = document.querySelector('ul[aria-label="Members"]')!;
        const removeButtons = Array.from(
          list.querySelectorAll('button[aria-label^="Remove "]'),
        );
        const doc = document.documentElement;
        const isBeside = (left: DOMRect, right: DOMRect) =>
          left.right <= right.left &&
          left.top < right.bottom &&
          right.top < left.bottom;

        return {
          viewportWidth: window.innerWidth,
          documentFits: doc.scrollWidth === doc.clientWidth,
          rows: rows.map(({ removeLabel, short }) => {
            const remove = removeButtons.find(
              (button) => button.getAttribute("aria-label") === removeLabel,
            )!;
            const row = remove.closest("li")!;
            const rowBox = row.getBoundingClientRect();
            const role = row
              .querySelector('[role="combobox"]')!
              .getBoundingClientRect();
            const removeBox = remove.getBoundingClientRect();
            const id = row.querySelector("code");
            const label = row.querySelector("label")!;
            const visibleLabel =
              label.querySelector('[aria-hidden="true"]') ?? label;
            const isInsideRow = (box: DOMRect) =>
              box.width > 0 &&
              box.height > 0 &&
              box.left >= rowBox.left - 0.5 &&
              box.right <= rowBox.right + 0.5 &&
              box.top >= rowBox.top - 0.5 &&
              box.bottom <= rowBox.bottom + 0.5;

            const textFits = (element: Element) => {
              const range = document.createRange();
              range.selectNodeContents(element);
              const boxes = Array.from(range.getClientRects());
              return boxes.length > 0 && boxes.every(isInsideRow);
            };

            return {
              removeLabel,
              id: id?.textContent ?? null,
              rowFits: rowBox.left >= 0 && rowBox.right <= doc.clientWidth,
              nameFits: textFits(row.querySelector(".list-title")!),
              idFits: id === null || textFits(id),
              labelFits: textFits(visibleLabel),
              roleFits: isInsideRow(role),
              removeFits: isInsideRow(removeBox),
              ...(short
                ? {
                    detailsBesideActions: isBeside(
                      row.querySelector(".list-main")!.getBoundingClientRect(),
                      row
                        .querySelector(".member-actions")!
                        .getBoundingClientRect(),
                    ),
                    controlsBesideEachOther: isBeside(role, removeBox),
                  }
                : {}),
            };
          }),
        };
      }, rows);
      expect(layout).toEqual({
        viewportWidth: width,
        documentFits: true,
        rows: rows.map(({ removeLabel, id, short }) => ({
          removeLabel,
          id,
          rowFits: true,
          nameFits: true,
          idFits: true,
          labelFits: true,
          roleFits: true,
          removeFits: true,
          ...(short
            ? { detailsBesideActions: true, controlsBesideEachOther: true }
            : {}),
        })),
      });

      await members
        .getByRole("button", "Remove Jun Park", { exact: true })
        .focus();
      await browser.keyboard.press("Tab");
      await expect(role).toBeFocused();
      await targetRow.scrollIntoView();
      await app.screenshot(`members-long-name-${names}-${width}`);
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
        screen.getByRole("alertdialog", `${removeLabel}?`, { exact: true }),
      ).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(remove).toBeFocused();
    });
  }
});

const unnamedActionTest = test.extend<{
  storage(key: string): Promise<unknown>;
}>({
  storage: async ({ browser }, use) => {
    await use((key) =>
      browser.evaluate(
        (name) => JSON.parse(sessionStorage.getItem(name) ?? "null"),
        key,
      ),
    );
  },
});

describe("unnamed member alias actions", () => {
  unnamedActionTest(
    "changes the unnamed member's role through the stored ID",
    async ({ app, screen, storage }) => {
      await app.open("/member-row-identity.html?owner&collisions");
      const members = screen.getByRole("list", "Members");
      const selector = members.getByRole("combobox", "Role of user-unnamed", {
        exact: true,
      });
      await expect(selector).toHaveText("Member");
      await selector.tap();
      await screen.getByRole("option", "Admin").tap();
      await expect(selector).toHaveText("Admin");
      expect(await storage("ownsand-e2e-role-updates")).toMatchObject([
        { userId: "user-unnamed" },
      ]);
    },
  );

  unnamedActionTest(
    "removes the unnamed member through the stored ID",
    async ({ app, screen, storage }) => {
      await app.open("/member-row-identity.html?owner&collisions");
      const members = screen.getByRole("list", "Members");
      await members
        .getByRole("button", "Remove user-unnamed", { exact: true })
        .tap();
      await screen
        .getByRole("alertdialog", "Remove user-unnamed?", { exact: true })
        .getByRole("button", "Remove member")
        .tap();
      await expect(members.getByText("user-unnamed")).toHaveCount(0);
      await expect(
        members.getByText(FIRST_ALEX, { exact: true }),
      ).toBeVisible();
      expect(await storage("ownsand-e2e-leave-requests")).toEqual([
        { organizationId: ACME, userId: "user-unnamed" },
      ]);
    },
  );

  unnamedActionTest(
    "transfers ownership to the unnamed member and makes the former owner an admin",
    async ({ app, screen, storage }) => {
      await app.open("/member-row-identity.html?owner&collisions&transfer");
      await screen.getByRole("combobox", "New owner").tap();
      await screen.getByRole("option", "user-unnamed", { exact: true }).tap();
      await screen.getByRole("button", "Transfer", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        "Make user-unnamed the owner?",
        { exact: true },
      );
      await expect(dialog).toBeVisible();
      await dialog.getByRole("button", "Transfer ownership").tap();
      await expect(dialog).toHaveCount(0);
      expect(await storage("ownsand-e2e-transfer-request")).toEqual({
        organizationId: ACME,
        userId: "user-unnamed",
      });
      await screen.getByRole("link", "Members").tap();
      const members = screen.getByRole("list", "Members");
      const former = members
        .getByRole("listitem")
        .filter({ hasText: "Mina Kim" });
      await expect(former.getByText("Admin", { exact: true })).toBeVisible();
      const unnamed = members
        .getByRole("listitem")
        .filter({ hasText: "user-unnamed" });
      await expect(unnamed.getByText("Owner", { exact: true })).toBeVisible();
    },
  );

  unnamedActionTest(
    "still removes an Alex alias through the stored ID",
    async ({ app, screen, storage }) => {
      await app.open("/member-row-identity.html?owner&collisions");
      const members = screen.getByRole("list", "Members");
      await members.getByRole("button", removeAlex(FIRST_ALEX)).tap();
      await screen
        .getByRole("alertdialog", `${removeAlex(FIRST_ALEX)}?`)
        .getByRole("button", "Remove member")
        .tap();
      await expect(members.getByText(FIRST_ALEX)).toHaveCount(0);
      await expect(members.getByText("user-unnamed")).toBeVisible();
      expect(await storage("ownsand-e2e-leave-requests")).toEqual([
        { organizationId: ACME, userId: FIRST_ALEX },
      ]);
    },
  );

  unnamedActionTest(
    "removes a named member without aliases in the plain fixture",
    async ({ app, screen, storage }) => {
      await app.open("/member-row-identity.html?owner");
      const members = screen.getByRole("list", "Members");
      await members
        .getByRole("button", "Remove user-member-ada", { exact: true })
        .tap();
      await screen
        .getByRole("alertdialog", "Remove user-member-ada?", { exact: true })
        .getByRole("button", "Remove member")
        .tap();
      await expect(members.getByText("user-member-ada")).toHaveCount(0);
      expect(await storage("ownsand-e2e-leave-requests")).toEqual([
        { organizationId: ACME, userId: "user-member-ada" },
      ]);
    },
  );
});
