// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { LogtoCallbackPage } from "./pages/callback.tsx";
import { RouterProvider } from "./router.tsx";
import {
  TEST_SETUP_MS,
  USAGE_TABLE_NAME,
  renderConsole,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

beforeEach(() => {
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("mobile layout CSS rules", () => {
  test("defines standalone scroll padding and embedded shell height reset", () => {
    expect(css).toMatch(
      /html\s*\{[^}]*scroll-padding-top:\s*calc\(var\(--topbar-height,\s*56px\)\s*\+\s*8px\);/,
    );
    expect(css).toMatch(
      /\.console-product-shell\s+\.dui-app-shell\s*\{[^}]*min-height:\s*0;/,
    );
  });

  test("aligns compact breakpoints, responsive details, sign-in, rows, filters, and card tables", () => {
    expect(css).toContain(
      "grid-template-columns: repeat(auto-fill, minmax(min(220px, 100%), 1fr));",
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*900px\)\s*\{[\s\S]*?\.field-grid-2[\s\S]*?grid-template-columns:\s*minmax\(0,\s*1fr\);/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.dui-app-body\s*>\s*\.sidenav\s+\.sidenav-org\s*\{[^}]*display:\s*none;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.sign-in\s*\{[^}]*margin:\s*40px 16px 0;[^}]*padding:\s*24px 20px;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.list-row\s*\{[^}]*gap:\s*12px;[^}]*padding:\s*12px 16px;/,
    );
    expect(css).not.toMatch(/\.list-row\s*\{[^}]*flex-wrap:\s*wrap;/);
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.list-actions\s*\{[^}]*flex-wrap:\s*wrap;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.snapshot-row\s*\{[^}]*flex-direction:\s*column;[^}]*align-items:\s*stretch;/,
    );
    expect(css).not.toMatch(/\.member-row\s*\{[^}]*padding-inline:\s*12px;/);
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.inline-form\s*>\s*:first-child\s*\{[^}]*min-width:\s*0;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.table-responsive-cards\s+tbody\s+tr\s*\{/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.table-responsive-cards\s+\.labels,\s*\.table-responsive-cards\s+\.labels\s*>\s*li,\s*\.table-responsive-cards\s+\.dui-badge,\s*\.table-responsive-cards\s+td\[data-card-slot="status"\]\s*\{[^}]*max-inline-size:\s*100%;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.table-responsive-cards\s+\.dui-badge\s*\{[^}]*padding-block:\s*4px;[^}]*line-height:\s*1\.25;[^}]*white-space:\s*normal;[^}]*overflow-wrap:\s*anywhere;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.table-responsive-cards\s+td\[data-card-slot="title"\]\s*\{[^}]*grid-column:\s*1\s*\/\s*4;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.table-responsive-cards\s+td\[data-card-slot="status"\]\s*\{[^}]*grid-column:\s*4\s*\/\s*7;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*600px\)\s*\{[\s\S]*?\.filters\s*\{[^}]*display:\s*grid;[^}]*grid-template-columns:\s*repeat\(2,\s*minmax\(0,\s*1fr\)\);/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*600px\)\s*\{[\s\S]*?\.detail-kv-row\s+dd\s*\{[^}]*text-align:\s*start;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*600px\)\s*\{[\s\S]*?\.table-responsive-cards\s+td\[data-card-slot="title"\],\s*\.table-responsive-cards\s+td\[data-card-slot="status"\]\s*\{[^}]*grid-column:\s*1\s*\/\s*-1;/,
    );
    expect(css).toMatch(
      /@media\s*\(max-width:\s*600px\)\s*\{[\s\S]*?\.table-responsive-cards\s+td\[data-card-slot="status"\]\s*\{[^}]*justify-self:\s*start;/,
    );
    expect(css).toMatch(/\.pagination-actions\s*\{[^}]*margin-top:\s*16px;/);
  });

  test("wraps the sandbox detail header status badge inside its header", () => {
    expect(css).toMatch(
      /\.header-meta-row \.dui-badge \{[^}]*max-inline-size:\s*100%;[^}]*padding-block:\s*4px;[^}]*line-height:\s*1\.25;[^}]*white-space:\s*normal;[^}]*overflow-wrap:\s*anywhere;/,
    );
  });

  test("wraps the page header description inside compact viewports", () => {
    expect(css).toMatch(/\.page-header p \{[^}]*overflow-wrap:\s*anywhere;/);
  });

  test("stacks the filter selects across the narrow grid so their selected labels fit", () => {
    expect(css).toMatch(
      /@media\s*\(max-width:\s*600px\)\s*\{[\s\S]*?\.filters-search,\s*\.filters\s*>\s*\.dui-text-field,\s*\.filters\s*>\s*\.dui-checkbox-field,\s*\.filters\s*>\s*button,\s*\.filters\s*>\s*\.dui-button\s*\{\s*grid-column:\s*1\s*\/\s*-1;/,
    );
  });
});

describe("ApiKeysPage heading hierarchy", () => {
  test(
    "renders the page h1 above the Scope segmented control in embedded mode",
    async () => {
      renderConsole("/orgs/studio/ownsand/api-keys", {
        mount: {
          organizationPath: "/orgs/studio",
          organizationId: MOCK_IDS.acme,
        },
        transport: createMockTransport(),
      });
      const heading = await screen.findByRole(
        "heading",
        { name: "API keys", level: 1 },
        WAIT,
      );
      const scopeControl = await screen.findByRole(
        "radiogroup",
        { name: "API keys" },
        WAIT,
      );
      expect(
        heading.compareDocumentPosition(scopeControl) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();

      fireEvent.click(screen.getByRole("radio", { name: "Personal API keys" }));
      const personalHeading = await screen.findByRole(
        "heading",
        { name: "Personal API keys", level: 1 },
        WAIT,
      );
      expect(
        personalHeading.compareDocumentPosition(scopeControl) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("BillingSection TableRegion", () => {
  test(
    "wraps the usage table in a named focusable region",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
      const region = await screen.findByRole(
        "region",
        { name: USAGE_TABLE_NAME },
        WAIT,
      );
      const table = await screen.findByRole(
        "table",
        { name: USAGE_TABLE_NAME },
        WAIT,
      );
      expect(region.getAttribute("tabindex")).toBe("0");
      expect(region.contains(table)).toBe(true);
    },
    WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("LogtoCallbackPage layout", () => {
  test("wraps an unreadable-session error notice in a narrow main container", async () => {
    window.history.replaceState(null, "", "/callback");
    window.sessionStorage.setItem("logto:app:signInSession", "not-json");
    const { container } = render(
      <RouterProvider>
        <LogtoCallbackPage appId="app" />
      </RouterProvider>,
    );
    const alert = container.querySelector('.notice.notice-error[role="alert"]');
    expect(alert).not.toBeNull();
    const main = alert?.closest("main");
    expect(main).not.toBeNull();
    expect(main?.classList.contains("content")).toBe(true);
    expect(main?.classList.contains("content-narrow")).toBe(true);
  });
});

describe("responsive resource card tables", () => {
  test(
    "annotates sandbox rows with mobile card slots and data labels",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`);
      const region = await screen.findByRole(
        "region",
        { name: "Sandbox list" },
        WAIT,
      );
      const table = region.querySelector("table.table-responsive-cards");
      expect(table).not.toBeNull();
      const firstRow = table?.querySelector("tbody tr");
      expect(firstRow).not.toBeNull();
      expect(
        firstRow?.querySelector('td[data-card-slot="title"] a'),
      ).not.toBeNull();
      expect(
        firstRow?.querySelector('td[data-card-slot="status"]'),
      ).not.toBeNull();
      const labels = Array.from(
        firstRow?.querySelectorAll("td[data-label]") ?? [],
      ).map((cell) => cell.getAttribute("data-label"));
      expect(labels).toEqual([
        "Device",
        "Resources",
        "Idle deadline",
        "Max deadline",
        "Labels",
      ]);
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "annotates device rows with mobile card slots, meters, and data labels",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/devices`);
      const region = await screen.findByRole(
        "region",
        { name: "Device list" },
        WAIT,
      );
      const table = region.querySelector("table.table-responsive-cards");
      expect(table).not.toBeNull();
      const firstRow = table?.querySelector("tbody tr");
      expect(firstRow).not.toBeNull();
      expect(
        firstRow?.querySelector('td[data-card-slot="title"] a'),
      ).not.toBeNull();
      expect(
        firstRow?.querySelector('td[data-card-slot="status"]'),
      ).not.toBeNull();
      expect(
        firstRow?.querySelectorAll('td[data-card-slot="meter"]'),
      ).toHaveLength(3);
      const labels = Array.from(
        firstRow?.querySelectorAll("td[data-label]") ?? [],
      ).map((cell) => cell.getAttribute("data-label"));
      expect(labels).toEqual([
        "Platform",
        "vCPUs allocated",
        "Memory allocated",
        "Disk allocated",
        "Agent",
      ]);
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test("caps fixed-width OrgShell loading placeholders to their container width", () => {
    const pendingTransport: Transport = {
      ...createMockTransport(),
      unary: (_method, signal) =>
        new Promise((_resolve, reject) => {
          signal?.addEventListener(
            "abort",
            () => reject(new ConnectError("aborted", Code.Canceled)),
            { once: true },
          );
        }),
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: pendingTransport,
    });
    const main = document.querySelector(".dui-shell-skeleton-main");
    expect(main).not.toBeNull();
    const fixedWidthPlaceholders = [...(main?.children ?? [])].filter(
      (el): el is HTMLElement =>
        el.classList.contains("dui-skeleton") &&
        (el as HTMLElement).style.width !== "",
    );
    expect(fixedWidthPlaceholders.map((el) => el.style.width)).toEqual([
      "220px",
      "320px",
    ]);
    expect(fixedWidthPlaceholders.map((el) => el.style.maxWidth)).toEqual([
      "100%",
      "100%",
    ]);
  });
});
