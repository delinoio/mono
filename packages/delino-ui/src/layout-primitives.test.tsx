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
} from "./app-shell.tsx";
import { Badge, BadgeVariant } from "./badge.tsx";
import { Banner, BannerVariant } from "./banner.tsx";
import { DataTableRegion } from "./data-table.tsx";
import { EmptyState } from "./empty-state.tsx";
import { PageHeader } from "./page-header.tsx";
import { StatCard, StatGrid, StatTone } from "./stat-card.tsx";
import { block, effectiveDeclaration } from "./stylesheet-source.ts";

afterEach(cleanup);

describe("Badge semantic variants", () => {
  test("renders success, warning, accent-subtle, and danger-subtle variants", () => {
    render(
      <>
        <Badge variant={BadgeVariant.Success}>Active</Badge>
        <Badge variant={BadgeVariant.Warning}>Needs limits</Badge>
        <Badge variant={BadgeVariant.AccentSubtle}>Owner</Badge>
        <Badge variant={BadgeVariant.DangerSubtle}>Blocked</Badge>
      </>,
    );
    expect(screen.getByText("Active").getAttribute("data-variant")).toBe(
      "success",
    );
    expect(screen.getByText("Needs limits").getAttribute("data-variant")).toBe(
      "warning",
    );
    expect(screen.getByText("Owner").getAttribute("data-variant")).toBe(
      "accent-subtle",
    );
    expect(screen.getByText("Blocked").getAttribute("data-variant")).toBe(
      "danger-subtle",
    );
  });
});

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

  test("styles every non-default StatTone variant", () => {
    const tones: ReadonlyArray<readonly [StatTone, string]> = [
      [StatTone.Accent, "var(--dui-color-accent-text)"],
      [StatTone.Success, "var(--dui-color-success-text)"],
      [StatTone.Warning, "var(--dui-color-warning-text)"],
      [StatTone.Danger, "var(--dui-color-danger-text)"],
    ];

    render(
      <StatGrid>
        {tones.map(([tone]) => (
          <StatCard
            key={tone}
            label={`Tone ${tone}`}
            value={tone}
            tone={tone}
          />
        ))}
      </StatGrid>,
    );

    for (const [tone, expectedColor] of tones) {
      const card = screen.getByText(`Tone ${tone}`).closest(".dui-stat-card");
      expect(card?.getAttribute("data-tone")).toBe(tone);
      expect(
        effectiveDeclaration(
          block(`.dui-stat-card[data-tone="${tone}"] .dui-stat-value`),
          "color",
        ),
      ).toBe(expectedColor);
    }
  });
});
