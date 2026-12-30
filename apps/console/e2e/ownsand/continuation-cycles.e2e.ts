// SPDX-License-Identifier: Apache-2.0
import { mountModule } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const continuationTest = test.extend<{
  paging: {
    open: (
      method: "ListMembers" | "ListSnapshots",
      mode: "repeat" | "cycle" | "reject",
    ) => Promise<void>;
    tokens: () => Promise<string[]>;
    recover: () => Promise<void>;
  };
}>({
  paging: async ({ app, browser, screen }, use) => {
    await use({
      async open(method, mode) {
        const members = method === "ListMembers";
        if (members) await mountModule(browser, "ownsand");
        await app.open("/");
        if (members)
          await screen.getByRole("button", "Sign in with Delino").tap();
        await browser.evaluate(
          ({ method, mode }) => {
            sessionStorage.setItem("ownsand-e2e-paged-list", method);
            sessionStorage.setItem("ownsand-e2e-continuation", mode);
            return null;
          },
          { method, mode },
        );
        const page = method === "ListMembers" ? "members" : "snapshots";
        await app.open(
          members
            ? "/orgs/0193a000-0000-7000-8000-000000000001/members"
            : `/orgs/acme/ownsand/${page}`,
        );
      },
      tokens: () =>
        browser.evaluate(
          () =>
            JSON.parse(
              sessionStorage.getItem("ownsand-e2e-page-tokens") ?? "[]",
            ) as string[],
        ),
      async recover() {
        await browser.evaluate(() => {
          sessionStorage.setItem("ownsand-e2e-continuation", "advance");
          return null;
        });
      },
    });
  },
});

describe("repeated list continuations", () => {
  for (const mode of ["repeat", "cycle"] as const) {
    continuationTest(
      `keeps loaded members after a ${mode} and retries from the first page`,
      async ({ app, browser, paging, screen }) => {
        const seen =
          mode === "repeat" ? ["", "page-2"] : ["", "page-2", "page-3"];
        await paging.open("ListMembers", mode);
        const rows = screen.getByRole("list", "Members").getByRole("listitem");
        const incomplete = screen.getByText("Some members are not shown yet.");
        const retry = screen.getByRole("button", "Try again");
        await expect(incomplete).toBeVisible();
        await expect(rows).toHaveCount(seen.length);
        await expect(
          screen.getByRole("button", "Remove Jun Park"),
        ).toBeVisible();
        await browser.evaluate(async () => {
          const now = Date.now;
          Date.now = () => now() + 11_000;
          try {
            window.dispatchEvent(new Event("visibilitychange"));
            await new Promise<void>((resolve) => setTimeout(resolve, 0));
          } finally {
            Date.now = now;
          }
          return null;
        });
        expect(await paging.tokens()).toEqual(seen);
        await app.screenshot(`member-continuation-${mode}`);

        await paging.recover();
        await retry.tap();
        await expect(incomplete).toHaveCount(0);
        await expect
          .poll(() => paging.tokens())
          .toEqual([...seen, "", "page-2", "page-3", "empty"]);
        await expect(screen.getByText("Loading more members")).toHaveCount(0);
        await expect(rows).toHaveCount(3);
        await app.screenshot(`member-continuation-${mode}-recovered`);
      },
    );
  }

  continuationTest(
    "keeps loaded members after a rejected token and restarts from the first page",
    async ({ app, paging, screen }) => {
      await paging.open("ListMembers", "reject");
      const rows = screen.getByRole("list", "Members").getByRole("listitem");
      const incomplete = screen.getByText("Some members are not shown yet.");
      await expect(incomplete).toBeVisible();
      await expect(rows).toHaveCount(1);
      await expect(screen.getByRole("button", "Try again")).toBeVisible();
      expect(await paging.tokens()).toEqual(["", "page-2"]);
      await app.screenshot("member-continuation-reject");

      await paging.recover();
      await screen.getByRole("button", "Try again").tap();
      await expect(incomplete).toHaveCount(0);
      await expect
        .poll(() => paging.tokens())
        .toEqual(["", "page-2", "", "page-2", "page-3", "empty"]);
      await expect(screen.getByText("Loading more members")).toHaveCount(0);
      await expect(rows).toHaveCount(3);
      await app.screenshot("member-continuation-reject-recovered");
    },
  );

  continuationTest(
    "replaces Show more with retry when a snapshot continuation repeats",
    async ({ app, paging, screen }) => {
      await paging.open("ListSnapshots", "repeat");
      const rows = screen.getByRole("list", "Snapshots").getByRole("listitem");
      const showMore = screen.getByRole("button", "Show more snapshots");
      const incomplete = screen.getByText("Some snapshots are not shown yet.");
      await showMore.tap();
      await expect(incomplete).toBeVisible();
      await expect(showMore).toHaveCount(0);
      await expect(rows).toHaveCount(2);
      expect(await paging.tokens()).toEqual(["", "page-2"]);
      await app.screenshot("snapshot-continuation-repeat");

      await paging.recover();
      await screen.getByRole("button", "Try again").tap();
      await expect(showMore).toBeVisible();
      expect(await paging.tokens()).toEqual(["", "page-2", "", "page-2"]);
      await showMore.tap();
      await showMore.tap();
      await expect(showMore).toHaveCount(0);
      await expect(incomplete).toHaveCount(0);
      await expect(rows).toHaveCount(3);
      expect(await paging.tokens()).toEqual([
        "",
        "page-2",
        "",
        "page-2",
        "page-3",
        "empty",
      ]);
    },
  );
});
