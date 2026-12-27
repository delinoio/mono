// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-sandrun/src/mock/mock-api.ts";
import {
  MEMBER_PAGINATION_FIXTURE,
  MemberPaginationMode,
} from "../../../../packages/console-sandrun/e2e/member-pagination-fixture.ts";

useModuleFixture("sandrun");

describe("member roster token cycles", () => {
  for (const [mode, requests] of [
    [MemberPaginationMode.Repeat, ["next"]],
    [MemberPaginationMode.Cycle, ["next", "later"]],
  ] as const) {
    test(`stops at a token ${mode} and retries the rejected page`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ([key, value]) => {
          sessionStorage.setItem(key, value);
          return null;
        },
        [MEMBER_PAGINATION_FIXTURE, mode],
      );
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await app.open(`/orgs/${MOCK_IDS.acme}/members`);

      const partial = screen.getByText("Some members are not shown yet.");
      const retry = screen.getByRole("alert").getByRole("button", "Try again");
      const reads = () =>
        browser.evaluate(() => window.sandrunMemberPagination!.reads);
      const member = (name: string) => screen.getByText(name, { exact: true });

      await expect(retry).toBeVisible();
      await expect(partial).toBeVisible();
      await expect(member("First member")).toBeVisible();
      await expect(member("Rejected member")).toHaveCount(0);
      const stopped = await reads();
      // A development-mode StrictMode remount can repeat the initial read.
      expect(stopped[0]).toBe("");
      expect(stopped.filter(Boolean)).toEqual(requests);
      await app.screenshot(`member-roster-${mode}-partial`);

      if (mode === MemberPaginationMode.Cycle) {
        await expect(member("Second member")).toBeVisible();
        await screen.getByRole("link", "Settings", { exact: true }).tap();
        await expect(partial).toBeVisible();
        await expect(retry).toBeVisible();
        const picker = screen.getByRole("combobox", "New owner", {
          exact: true,
        });
        await picker.tap();
        const option = (name: string) =>
          screen.getByRole("option", name, { exact: true });
        await expect(option("First member (first)")).toBeVisible();
        await expect(option("Second member (second)")).toBeVisible();
        await expect(option("Rejected member (rejected)")).toHaveCount(0);
        await option("First member (first)").tap();
        expect(await reads()).toEqual(stopped);
        await app.screenshot("ownership-roster-cycle-partial");
      }

      await browser.evaluate(() => {
        window.sandrunMemberPagination!.repaired = true;
        return null;
      });
      await retry.tap();
      await expect.poll(reads).toEqual([...stopped, requests.at(-1), "end"]);
      await expect(partial).toBeHidden();
      await expect(retry).toBeHidden();

      if (mode === MemberPaginationMode.Cycle) {
        const picker = screen.getByRole("combobox", "New owner", {
          exact: true,
        });
        await expect(picker).toHaveText("First member (first)");
        await picker.tap();
        // The list form also checks the number and server order of the options.
        await expect(screen.getByRole("option")).toHaveText([
          "First member (first)",
          "Second member (second)",
          "Recovered member (repaired)",
          "Final member (final)",
        ]);
      } else {
        await expect(member("First member")).toBeVisible();
        await expect(member("Recovered member")).toBeVisible();
        await expect(member("Final member")).toBeVisible();
        await expect(member("Rejected member")).toHaveCount(0);
      }
      await app.screenshot(`member-roster-${mode}-recovered`);
    });
  }
});
