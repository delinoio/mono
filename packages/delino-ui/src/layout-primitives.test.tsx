// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import {
  AppShell,
  AppSidebar,
  AppSidebarGroup,
  AppSwitcher,
  AppTopBar,
  DelinoBrand,
  DelinoLogoMark,
  DelinoProduct,
} from "./app-shell.tsx";
import { Banner, BannerVariant } from "./banner.tsx";
import { DataTableRegion } from "./data-table.tsx";
import { EmptyState } from "./empty-state.tsx";
import { PageHeader } from "./page-header.tsx";
import { StatCard, StatGrid, StatTone } from "./stat-card.tsx";
import { block, effectiveDeclaration } from "./stylesheet-source.ts";

afterEach(cleanup);

describe("AppShell and suite primitives", () => {
  test("renders AppShell with DelinoBrand, AppSwitcher, and grouped AppSidebar", () => {
    const selected: string[] = [];
    render(
      <AppShell
        topBar={
          <AppTopBar
            left={
              <>
                <AppSwitcher
                  label="Switch Delino app"
                  groupLabel="Delino apps"
                  apps={[
                    {
                      id: "accounts",
                      name: "Accounts",
                      href: "https://accounts.delino.io",
                      current: true,
                    },
                    {
                      id: "ownsand",
                      name: "OwnSand",
                      description: "Devices and sandboxes",
                      href: "https://ownsand.delino.io",
                    },
                  ]}
                  onSelectApp={(app) => selected.push(app.id)}
                />
                <DelinoBrand product="Accounts" />
              </>
            }
            right={<span>Right actions</span>}
          />
        }
        sidebar={
          <AppSidebar aria-label="Navigation">
            <AppSidebarGroup label="Account">
              <li>
                <a href="/" aria-current="page">
                  Home
                </a>
              </li>
            </AppSidebarGroup>
          </AppSidebar>
        }
      >
        <PageHeader
          title="Delino Accounts"
          description="Shared billing accounts"
          action={<button type="button">Create</button>}
        />
        <StatGrid>
          <StatCard label="Balance" value="$412.80" tone={StatTone.Success} />
        </StatGrid>
        <Banner
          variant={BannerVariant.Danger}
          role="alert"
          title="Action required"
        >
          Link a billing account.
        </Banner>
        <DataTableRegion aria-label="Usage table">
          <table>
            <tbody>
              <tr>
                <td>OwnSand</td>
              </tr>
            </tbody>
          </table>
        </DataTableRegion>
        <EmptyState title="Nothing here" description="Try another filter." />
      </AppShell>,
    );

    expect(
      screen.getByRole("heading", { level: 1, name: "Delino Accounts" }),
    ).toBeDefined();
    expect(
      screen.getByRole("navigation", { name: "Navigation" }),
    ).toBeDefined();
    expect(screen.getByRole("region", { name: "Usage table" })).toBeDefined();
    expect(screen.getByRole("alert")).toBeDefined();
    expect(screen.getByText("Nothing here")).toBeDefined();

    fireEvent.click(screen.getByRole("button", { name: "Switch Delino app" }));
    const currentAppItem = screen.getByRole("menuitem", { name: /Accounts/ });
    const otherAppItem = screen.getByRole("menuitem", { name: /OwnSand/ });
    expect(currentAppItem.getAttribute("aria-current")).toBe("true");
    expect(
      currentAppItem
        .querySelector(".dui-app-switcher-dot")
        ?.getAttribute("aria-hidden"),
    ).toBe("true");
    expect(otherAppItem.getAttribute("aria-current")).toBeNull();
    fireEvent.click(otherAppItem);
    expect(selected).toEqual(["ownsand"]);
  });

  test("includes standalone AppShell main padding within its declared width", () => {
    render(
      <AppShell topBar={<AppTopBar left={<DelinoBrand />} />}>
        <p>Standalone content</p>
      </AppShell>,
    );

    const main = screen.getByRole("main");
    expect(main.classList.contains("dui-app-main")).toBe(true);
    expect(main.classList.contains("dui-app-main-standalone")).toBe(true);
    expect(
      effectiveDeclaration(block(".dui-app-main-standalone"), "box-sizing"),
    ).toBe("border-box");
  });

  test("renders service-specific vector marks with unique SVG defs across all products", () => {
    const products = Object.values(DelinoProduct);
    const { container } = render(
      <div>
        {products.map((product) => (
          <DelinoLogoMark key={product} product={product} />
        ))}
        <DelinoBrand product="OwnSand" />
        <DelinoBrand product="Console" />
      </div>,
    );

    const marks = [...container.querySelectorAll("svg.dui-brand-mark")];
    expect(marks.length).toBe(products.length + 2);
    expect(marks.map((node) => node.getAttribute("data-product"))).toEqual([
      ...products,
      DelinoProduct.OwnSand,
      DelinoProduct.Console,
    ]);

    const defsIds = [...container.querySelectorAll("defs [id]")].map((node) =>
      node.getAttribute("id"),
    );
    expect(defsIds.length).toBeGreaterThan(0);
    expect(new Set(defsIds).size).toBe(defsIds.length);
  });
});
