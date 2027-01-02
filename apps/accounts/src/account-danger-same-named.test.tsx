// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import { addBillingAccounts, createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

const SHARED_NAME = "Workspace";

function mockViewportWidth(width: number) {
  return rs.spyOn(window, "matchMedia").mockImplementation((query: string) => {
    const max = /^\(max-width: (\d+)px\)$/u.exec(query);
    return {
      matches: max !== null && width <= Number(max[1]),
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    };
  });
}

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

describe("account danger zone same-named billing accounts", () => {
  test.each([1280, 320])(
    "identifies each same-named deletion blocker and its settings link at %i px",
    async (width) => {
      using _matchMedia = mockViewportWidth(width);
      const api = createFakeApi();
      // The seeded account and the added account are live and owned by the caller.
      addBillingAccounts(api, 1);
      const blockers = [...api.accounts.values()];
      expect(blockers).toHaveLength(2);
      for (const account of blockers) {
        account.name = SHARED_NAME;
      }

      renderApp("/account/danger", { api });
      const list = await screen.findByRole("list", {
        name: "Account deletion preconditions",
      });
      const rows = within(list).getAllByRole("listitem");
      const blockedRows = rows.filter((row) =>
        row.classList.contains("checklist-row-blocked"),
      );
      expect(blockedRows).toHaveLength(2);

      const names = new Set<string>();
      const destinations = new Set<string>();
      for (const { id } of blockers) {
        const row = blockedRows.find((item) =>
          item.textContent?.includes(`Account ID: ${id}`),
        );
        expect(row).toBeTruthy();
        const idLabel = `Account ID: ${id}`;
        expect(
          within(row!).getByText(
            `You are the owner of ${SHARED_NAME} (${idLabel}). Transfer ownership or delete the billing account first.`,
          ),
        ).toBeTruthy();
        const link = within(row!).getByRole("link", {
          name: `Open ${SHARED_NAME} (${idLabel}) →`,
        });
        names.add(link.textContent?.trim() ?? "");
        destinations.add(link.getAttribute("href") ?? "");
        expect(link.getAttribute("href")).toBe(`/billing/${id}/settings`);
      }
      expect(names.size).toBe(2);
      expect(destinations.size).toBe(2);
      expect(window.location.pathname).toBe("/account/danger");
    },
  );
});
