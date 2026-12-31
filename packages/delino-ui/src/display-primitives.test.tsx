// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { Badge, BadgeVariant } from "./badge.tsx";
import { Card, CardDescription, CardTitle } from "./card.tsx";
import { declaresAny, effectiveFlexShrink } from "./declaration-source.ts";
import { Meter } from "./meter.tsx";
import { Pagination } from "./pagination.tsx";
import { Skeleton } from "./skeleton.tsx";
import { block } from "./stylesheet-source.ts";
import { Toggle, ToggleGroup } from "./toggle.tsx";

afterEach(() => {
  cleanup();
});

describe("Toggle", () => {
  test("reports its pressed state", async () => {
    render(<Toggle aria-label="Bold">B</Toggle>);

    const toggle = screen.getByRole("button", { name: "Bold" });
    expect(toggle.className).toBe("dui-toggle");
    expect(toggle.getAttribute("aria-pressed")).toBe("false");

    await act(async () => {
      fireEvent.click(toggle);
    });
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
  });

  test("presses one toggle of a group at a time", async () => {
    const values: string[][] = [];
    render(
      <ToggleGroup
        aria-label="Alignment"
        onValueChange={(value) => values.push(value)}
      >
        <Toggle value="left">Left</Toggle>
        <Toggle value="center">Center</Toggle>
      </ToggleGroup>,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Left" }));
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Center" }));
    });
    expect(values).toEqual([["left"], ["center"]]);
  });
});

describe("Pagination", () => {
  test("is a named navigation with the current page marked", () => {
    render(<Pagination aria-label="Pages" pageCount={3} defaultPage={2} />);

    const navigation = screen.getByRole("navigation", { name: "Pages" });
    expect(navigation.className).toBe("dui-pagination");
    expect(
      screen.getByRole("button", { name: "2" }).getAttribute("aria-current"),
    ).toBe("page");
  });

  test("reports the chosen page", async () => {
    const pages: number[] = [];
    render(
      <Pagination
        aria-label="Pages"
        pageCount={3}
        onPageChange={(page) => pages.push(page)}
      />,
    );

    const previous = screen.getByRole("button", { name: "Previous page" });
    expect(previous.getAttribute("aria-disabled")).toBe("true");

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "3" }));
    });
    expect(pages).toEqual([2, 3]);
  });

  test("mirrors the step icons in right-to-left text", () => {
    // happy-dom cannot match :dir(), so the rule is checked as stylesheet text.
    // The chevron paths are fixed (left for Previous, right for Next) while the
    // flex list reverses under dir="rtl", so the icons must mirror with it.
    render(
      <div dir="rtl">
        <Pagination aria-label="Pages" pageCount={3} defaultPage={2} />
      </div>,
    );
    // Both rendered steps must carry the class that the stylesheet rule mirrors
    // and contain the chevron icon that the rule transforms.
    for (const name of ["Previous page", "Next page"]) {
      const step = screen.getByRole("button", { name });
      expect(step.classList.contains("dui-pagination-step")).toBe(true);
      expect(step.querySelector("svg")).not.toBeNull();
    }
    expect(block(".dui-pagination-step svg")).not.toContain("scale");
    expect(block(".dui-pagination-step:dir(rtl) svg")).toContain("scale: -1 1");
  });
});

describe("Meter", () => {
  test("is a named meter with its value", () => {
    render(<Meter label="Storage used" value={40} showValue />);

    const meter = screen.getByRole("meter", { name: "Storage used" });
    expect(meter.getAttribute("aria-valuenow")).toBe("40");
    expect(meter.className).toBe("dui-progress");
    expect(screen.getByText("40%")).toBeTruthy();
  });

  test("shows no value by default", () => {
    render(<Meter label="Storage used" value={40} />);

    const meter = screen.getByRole("meter", { name: "Storage used" });
    expect(meter.getAttribute("aria-valuenow")).toBe("40");
    expect(screen.queryByText("40%")).toBeNull();
  });
});

describe("Badge", () => {
  test("renders the variant", () => {
    render(<Badge variant={BadgeVariant.Danger}>Overdue</Badge>);

    const badge = screen.getByText("Overdue");
    expect(badge.className).toBe("dui-badge");
    expect(badge.getAttribute("data-variant")).toBe("danger");
  });
});

describe("Card", () => {
  test("is a region named by its title", () => {
    render(
      <Card aria-labelledby="plan-title">
        <CardTitle id="plan-title">Pro plan</CardTitle>
        <CardDescription>For growing teams.</CardDescription>
      </Card>,
    );

    const card = screen.getByRole("region", { name: "Pro plan" });
    expect(card.className).toBe("dui-card");
    expect(screen.getByRole("heading", { level: 3 }).textContent).toBe(
      "Pro plan",
    );
  });
});

describe("Skeleton", () => {
  test("is hidden from screen readers and takes its size", () => {
    const { container } = render(<Skeleton width="120px" circle />);

    const skeleton = container.firstElementChild as HTMLElement;
    expect(skeleton.getAttribute("aria-hidden")).toBe("true");
    expect(skeleton.hasAttribute("data-circle")).toBe(true);
    expect(skeleton.style.width).toBe("120px");
    expect(skeleton.style.height).toBe("auto");
    expect(skeleton.style.aspectRatio).toBe("1 / 1");
  });

  test("stays hidden from screen readers when a caller passes aria-hidden", () => {
    const { container } = render(
      <>
        <Skeleton aria-hidden="false" data-testid="false" />
        <Skeleton aria-hidden={undefined} data-testid="undefined" />
        <Skeleton aria-hidden={false} data-testid="boolean" />
      </>,
    );

    const skeletons = Array.from(container.children) as HTMLElement[];
    expect(skeletons).toHaveLength(3);
    for (const skeleton of skeletons) {
      expect(skeleton.getAttribute("aria-hidden")).toBe("true");
      expect(skeleton.getAttribute("data-testid")).not.toBeNull();
    }
  });

  test("stays out of the tab order when a caller passes tabIndex", () => {
    // The type rejects `tabIndex`; an untyped spread still reaches the render.
    const untypedProps: Record<string, unknown> = {
      tabIndex: 0,
      "data-testid": "loading",
    };
    const { container } = render(
      <Skeleton width="120px" circle {...untypedProps} />,
    );

    const skeleton = container.firstElementChild as HTMLElement;
    expect(skeleton.hasAttribute("tabindex")).toBe(false);
    expect(skeleton.getAttribute("aria-hidden")).toBe("true");
    expect(skeleton.getAttribute("data-testid")).toBe("loading");
    expect(skeleton.style.width).toBe("120px");
    expect(skeleton.hasAttribute("data-circle")).toBe(true);
  });

  test("draws a 1em circle when a circle has no dimension", () => {
    const { container } = render(<Skeleton circle />);

    const skeleton = container.firstElementChild as HTMLElement;
    expect(skeleton.style.width).toBe("1em");
    expect(skeleton.style.height).toBe("1em");
    expect(skeleton.style.aspectRatio).toBe("");
  });

  test("derives the other side of a circle from a square aspect ratio", () => {
    const { container } = render(
      <>
        <Skeleton circle height="32px" />
        <Skeleton circle width="48px" />
        <Skeleton circle width="60%" />
      </>,
    );

    const [byHeight, byWidth, byPercent] = Array.from(
      container.children,
    ) as HTMLElement[];
    // A copied percentage would resolve against the container height, which is
    // often `auto`, so the omitted side must not copy the given one.
    expect([byHeight.style.width, byHeight.style.height]).toEqual([
      "auto",
      "32px",
    ]);
    expect([byWidth.style.width, byWidth.style.height]).toEqual([
      "48px",
      "auto",
    ]);
    expect([byPercent.style.width, byPercent.style.height]).toEqual([
      "60%",
      "auto",
    ]);
    for (const skeleton of [byHeight, byWidth, byPercent]) {
      expect(skeleton.style.aspectRatio).toBe("1 / 1");
    }
  });

  test("uses both dimensions of a circle as given", () => {
    const { container } = render(
      <Skeleton circle width="40px" height="24px" />,
    );

    const skeleton = container.firstElementChild as HTMLElement;
    expect(skeleton.style.width).toBe("40px");
    expect(skeleton.style.height).toBe("24px");
    expect(skeleton.style.aspectRatio).toBe("");
  });

  test("leaves a non-circle with one dimension to the stylesheet", () => {
    const { container } = render(
      <>
        <Skeleton width="120px" />
        <Skeleton />
      </>,
    );

    const [widthOnly, bare] = Array.from(container.children) as HTMLElement[];
    expect(widthOnly.style.width).toBe("120px");
    expect(widthOnly.style.height).toBe("");
    expect(bare.getAttribute("style")).toBeNull();
  });

  test("keeps a circle from being stretched by a flex or grid container", () => {
    // happy-dom computes no layout, so the stylesheet text is checked. Without
    // `align-self`, the default `align-items: stretch` of a flex container
    // replaces the size that `aspect-ratio` derives for the auto side. Without
    // `justify-self`, `justify-items: stretch` or `place-items: stretch` on a
    // grid container does the same on the inline axis.
    const circle = block(".dui-skeleton[data-circle]");
    expect(circle).toContain("align-self: flex-start");
    expect(circle).toContain("justify-self: flex-start");
  });

  test("keeps a circle from shrinking in a constrained flex row", () => {
    // happy-dom computes no layout, so the stylesheet text is checked. A flex
    // item has `flex-shrink: 1` and a zero automatic minimum width, so a row
    // with less room than the diameter would narrow the circle below its size.
    // The effective factor is a numeric zero: `0.0` passes, `0.5` and a later
    // `flex-shrink` or `flex` declaration that raises it fail.
    expect(effectiveFlexShrink(block(".dui-skeleton[data-circle]"))).toBe(0);
    // A rectangular Skeleton keeps the default and can still shrink.
    expect(declaresAny(block(".dui-skeleton"), ["flex-shrink", "flex"])).toBe(
      false,
    );
  });

  test("lets the caller style win over the circle diameter", () => {
    const { container } = render(<Skeleton circle style={{ width: "24px" }} />);

    const skeleton = container.firstElementChild as HTMLElement;
    expect(skeleton.style.width).toBe("24px");
    expect(skeleton.style.height).toBe("1em");
  });
});
