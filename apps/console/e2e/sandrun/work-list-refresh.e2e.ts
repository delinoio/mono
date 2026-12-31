// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { useModuleFixture } from "../mock/module.ts";
import { MOCK_IDS } from "../../products/sandrun/src/mock/mock-api.ts";

useModuleFixture("sandrun");

describe("work lists after confirmed mutations and live Overview changes", () => {
  for (const { page, row, opener, title, confirm, after } of [
    {
      page: "runners",
      row: "0193b000…00f2",
      opener: "Delete",
      title: `Delete runner ${MOCK_IDS.warmRunner}?`,
      confirm: "Delete runner",
      after: "Deleted",
    },
    {
      page: "requests",
      row: "acme-robotics/firmware · test (ubuntu)",
      opener: "Cancel",
      title: `Cancel request acme-robotics/firmware · test (ubuntu) (${MOCK_IDS.queuedJob})?`,
      confirm: "Cancel request",
      after: "Canceled",
    },
  ] as const) {
    test(`shows the confirmed ${page} mutation while the list refresh fails`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
      await app.open(`/cached-list-actions-fixture.html?page=${page}`);
      const target = screen.getByRole("row").filter({ hasText: row });
      await expect(target.getByRole("button", opener)).toBeVisible();

      // Every list read fails from now on, so only the response of the
      // mutation can update the row.
      await browser.evaluate(
        (code) => window.sandrunCachedListActions.refresh(code),
        Code.Unavailable,
      );
      await expect(screen.getByText(/The last refresh failed/)).toBeVisible();
      await target.getByRole("button", opener).tap();
      await screen
        .getByRole("alertdialog", title)
        .getByRole("button", confirm, { exact: true })
        .tap();

      await expect(target.getByRole("button", opener)).toHaveCount(0);
      await expect(target).toContainText(after);
      await expect(screen.getByText(/The last refresh failed/)).toBeVisible();
      await app.screenshot(`work-list-${page}-after-failed-refresh`);
    });
  }

  test("discards cached Requests rows after the live Overview changed", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
    await app.open("/cached-list-actions-fixture.html?page=requests");
    const row = screen
      .getByRole("row")
      .filter({ hasText: "acme-robotics/firmware · test (ubuntu)" });
    await expect(row.getByRole("button", "Cancel")).toBeVisible();

    await screen.getByRole("link", "Overview").tap();
    await expect(screen.getByText("Live", { exact: true })).toBeVisible();
    await browser.evaluate(
      (code) => window.sandrunCachedListActions.refresh(code),
      Code.Unavailable,
    );
    await screen
      .getByRole("button", "Waiting in queue", { exact: false })
      .tap();

    // The reset removed the cached rows, so the failed read shows no row and
    // no Cancel action.
    await expect(screen.getByRole("heading", "Requests")).toBeVisible();
    await expect(row.getByRole("button", "Cancel")).toHaveCount(0);
    await app.screenshot("work-list-requests-after-live-overview");
  });
});
