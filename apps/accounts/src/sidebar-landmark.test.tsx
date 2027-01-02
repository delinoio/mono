// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
} from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

const NAVIGATION_LABEL = "Accounts navigation";
const PERSONAL_LINKS = [
  "Profile",
  "Security",
  "Sessions",
  "Connected accounts",
  "Preferences",
  "Danger zone",
];
const BILLING_LINKS = [
  "Overview",
  "Usage",
  "Organizations",
  "Members",
  "Invoices",
  "Settings",
];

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

function sidebarLinks(nav: HTMLElement) {
  return within(nav)
    .getAllByRole("link")
    .map((link) => link.textContent);
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("sidebar landmark", () => {
  test.each([1280, 320])(
    "covers Home and personal account pages alongside billing destinations at %i px",
    async (width) => {
      using _matchMedia = mockViewportWidth(width);
      const api = createFakeApi();
      addBillingAccounts(api, 1);
      renderApp(`/billing/${ACCOUNT_ID}/settings`, { api });
      expect(
        await screen.findByRole("heading", { name: "Settings", level: 1 }),
      ).toBeTruthy();

      expect(screen.getAllByRole("navigation")).toHaveLength(2);
      const sidebar = () =>
        screen.getByRole("navigation", { name: NAVIGATION_LABEL });
      expect(screen.getByRole("navigation", { name: "Main" })).toBeTruthy();
      expect(
        screen.queryByRole("navigation", {
          name: "Billing account sections",
        }),
      ).toBeNull();
      expect(
        screen.queryByRole("navigation", { name: "Account sections" }),
      ).toBeNull();
      expect(sidebarLinks(sidebar())).toEqual([
        "Home",
        ...PERSONAL_LINKS,
        "Billing accounts",
        ...BILLING_LINKS,
      ]);
      expect(
        within(sidebar())
          .getByRole("link", { name: "Settings" })
          .getAttribute("aria-current"),
      ).toBe("page");

      fireEvent.click(
        within(sidebar()).getByRole("link", { name: "Billing accounts" }),
      );
      expect(
        await screen.findByRole("heading", {
          name: "Billing accounts",
          level: 1,
        }),
      ).toBeTruthy();
      await settle();
      expect(screen.getAllByRole("navigation")).toHaveLength(2);
      expect(sidebarLinks(sidebar())).toEqual([
        "Home",
        ...PERSONAL_LINKS,
        "Billing accounts",
      ]);
      expect(
        within(sidebar())
          .getByRole("link", { name: "Billing accounts" })
          .getAttribute("aria-current"),
      ).toBe("page");

      fireEvent.click(within(sidebar()).getByRole("link", { name: "Home" }));
      expect(
        await screen.findByRole("heading", {
          name: "Delino Accounts",
          level: 1,
        }),
      ).toBeTruthy();
      await settle();
      expect(screen.getAllByRole("navigation")).toHaveLength(2);
      expect(sidebarLinks(sidebar())).toEqual([
        "Home",
        ...PERSONAL_LINKS,
        "Billing accounts",
      ]);
      expect(
        within(sidebar())
          .getByRole("link", { name: "Home" })
          .getAttribute("aria-current"),
      ).toBe("page");
      expect(screen.getByRole("navigation", { name: "Main" })).toBeTruthy();
    },
  );
});
