// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { renderToStaticMarkup } from "react-dom/server";
import { AppMainSkeleton } from "./app-shell.tsx";
import { Badge, BadgeVariant } from "./badge.tsx";
import {
  DelinoBrand,
  DelinoLogoMark,
  DelinoProduct,
  resolveDelinoProduct,
} from "./brand-logos.tsx";
import {
  Card,
  CardHeader,
  CardHeadingLevel,
  CardRow,
  CardVariant,
} from "./card.tsx";
import { DataTable, DataTableRegion } from "./data-table.tsx";
import {
  DetailItem,
  DetailList,
  DetailListLayout,
  DetailListVariant,
} from "./detail-list.tsx";
import { EmptyState, EmptyStateVariant } from "./empty-state.tsx";
import {
  BillingIcon,
  ChevronDownIcon,
  ExternalLinkIcon,
  HomeIcon,
  MembersIcon,
  MoreHorizontalIcon,
  SettingsIcon,
} from "./icons.tsx";
import { ShortId, shortIdText } from "./short-id.tsx";
import { ListSkeleton } from "./skeleton.tsx";
import { block, css, findAtRuleBlock } from "./stylesheet-source.ts";

afterEach(cleanup);

describe("Static shared primitives", () => {
  test("delino-ui/brand-logos exports marks and brand lockup independently", () => {
    expect(resolveDelinoProduct("gateway")).toBe(DelinoProduct.Gateway);
    expect(resolveDelinoProduct("constructor")).toBe(DelinoProduct.Delino);
    const { container } = render(
      <>
        <DelinoLogoMark product={DelinoProduct.Gateway} size={20} />
        <DelinoBrand product="Gateway" />
      </>,
    );
    const marks = container.querySelectorAll("svg.dui-brand-mark");
    expect(marks).toHaveLength(2);
    expect(marks[0]?.getAttribute("data-product")).toBe("gateway");
    expect(screen.getByText("Gateway")).toBeTruthy();
  });

  test("Badge renders an optional decorative dot", () => {
    const { container } = render(
      <>
        <Badge variant={BadgeVariant.Success} dot>
          Online
        </Badge>
        <Badge variant={BadgeVariant.Neutral}>Plain</Badge>
      </>,
    );
    const dots = container.querySelectorAll(".dui-badge-dot");
    expect(dots).toHaveLength(1);
    expect(dots[0]?.getAttribute("aria-hidden")).toBe("true");
  });

  test("Card supports danger variant, CardHeader with count, and CardRow", () => {
    const { container } = render(
      <Card variant={CardVariant.Danger} aria-labelledby="danger-title">
        <CardHeader
          title="Danger zone"
          titleId="danger-title"
          headingLevel={CardHeadingLevel.H2}
          count={2}
          description="Irreversible actions."
          action={<button type="button">Reset</button>}
        />
        <CardRow>
          <span>Delete organization</span>
          <button type="button">Delete</button>
        </CardRow>
      </Card>,
    );
    const section = container.querySelector("section.dui-card");
    expect(section?.getAttribute("data-variant")).toBe("danger");
    expect(
      screen.getByRole("heading", { level: 2, name: "Danger zone" }),
    ).toBeTruthy();
    expect(screen.getByText("2")).toBeTruthy();
    expect(screen.getByText("Irreversible actions.")).toBeTruthy();
    expect(container.querySelector(".dui-card-row")).toBeTruthy();
  });

  test("DataTable renders a styled table inside DataTableRegion", () => {
    const { container } = render(
      <DataTableRegion aria-label="Usage">
        <DataTable>
          <thead>
            <tr>
              <th>Item</th>
              <th className="dui-table-numeric">Total</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>Compute</td>
              <td className="dui-table-numeric">$1.00</td>
            </tr>
          </tbody>
        </DataTable>
      </DataTableRegion>,
    );
    expect(screen.getByRole("region", { name: "Usage" }).tabIndex).toBe(0);
    expect(container.querySelector("table.dui-table")).toBeTruthy();
  });

  test("DetailList and DetailItem support variants and layouts", () => {
    const { container } = render(
      <DetailList
        variant={DetailListVariant.Subtle}
        layout={DetailListLayout.Rows}
      >
        <DetailItem term="Region">us-east-1</DetailItem>
        <DetailItem term="Status">Active</DetailItem>
      </DetailList>,
    );
    const dl = container.querySelector("dl.dui-detail-list");
    expect(dl?.getAttribute("data-variant")).toBe("subtle");
    expect(dl?.getAttribute("data-layout")).toBe("rows");
    expect(container.querySelectorAll(".dui-detail-item")).toHaveLength(2);
    expect(screen.getByText("Region")).toBeTruthy();
    expect(screen.getByText("us-east-1")).toBeTruthy();
  });

  test("EmptyState supports inset variant", () => {
    const { container } = render(
      <EmptyState
        variant={EmptyStateVariant.Inset}
        title="No items"
        description="Create your first item."
      />,
    );
    expect(
      container.querySelector(".dui-empty-state")?.getAttribute("data-variant"),
    ).toBe("inset");
  });

  test("ListSkeleton and AppMainSkeleton render accessible loading regions", () => {
    const { container } = render(
      <>
        <ListSkeleton label="Loading devices" rows={4} rowHeight="48px" />
        <AppMainSkeleton label="Loading workspace" cards={2} />
      </>,
    );
    const list = screen.getByRole("status", { name: "Loading devices" });
    expect(list.getAttribute("aria-busy")).toBe("true");
    expect(list.querySelectorAll(".dui-skeleton")).toHaveLength(4);

    const main = screen.getByRole("status", { name: "Loading workspace" });
    expect(main.getAttribute("aria-busy")).toBe("true");
    expect(main.classList.contains("dui-shell-skeleton-main")).toBe(true);
    expect(
      container.querySelectorAll(".dui-shell-skeleton-grid .dui-skeleton"),
    ).toHaveLength(2);
  });

  test("ShortId truncates long identifiers and expands on toggle when expandable", () => {
    const short = "abc1234567890";
    const long = "0195f8b0-4c9d-7e2f-8a11-3c4d5e6f7a8b";
    expect(shortIdText(short)).toBe(short);
    expect(shortIdText(long)).toBe("0195f8b0…7a8b");

    const { container } = render(
      <>
        <ShortId id={short} expandable />
        <ShortId id={long} />
        <ShortId id={long} expandable />
      </>,
    );
    const details = container.querySelectorAll("details.dui-short-id");
    expect(details).toHaveLength(1);
    const detail = details[0] as HTMLDetailsElement;
    expect(detail.querySelector(".dui-short-id-full")).toBeNull();

    detail.open = true;
    fireEvent(detail, new Event("toggle"));
    expect(detail.querySelector(".dui-short-id-full")?.textContent).toBe(long);
  });

  test("Icons render accessible aria-hidden SVGs with consistent attributes", () => {
    const markup = renderToStaticMarkup(
      <>
        <HomeIcon />
        <BillingIcon size={20} />
        <MembersIcon />
        <SettingsIcon />
        <ChevronDownIcon />
        <ExternalLinkIcon />
        <MoreHorizontalIcon />
      </>,
    );
    expect(markup).toContain('aria-hidden="true"');
    expect(markup).toContain('width="20"');
    expect(markup).toContain('class="dui-icon"');
  });

  test("styles.css defines explicit light and dark data-theme overrides", () => {
    const lightOverride = block(':root[data-theme="light"]');
    const darkOverride = block(':root[data-theme="dark"]');
    expect(lightOverride).toContain("--dui-color-surface: #ffffff;");
    expect(lightOverride).toContain("--dui-color-danger-inverse: #ff6b78;");
    expect(darkOverride).toContain("--dui-color-surface: #1e1e24;");
    expect(darkOverride).toContain("--dui-color-danger-inverse: #d22030;");
    expect(darkOverride).toContain("--dui-color-backdrop: rgb(0 0 0 / 60%);");
    expect(block(':root[data-theme="dark"] .dui-toast')).toContain(
      "--dui-color-focus-ring: #3182f6;",
    );
    const forced = findAtRuleBlock(css, "@media (forced-colors: active)");
    expect(forced).toContain(".dui-badge-dot");
  });
});
