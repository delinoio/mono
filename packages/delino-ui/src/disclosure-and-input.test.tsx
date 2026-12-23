// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createSliderController } from "@ui-sdk/react/slider";
import { createRef } from "react";
import type * as React from "react";
import { hydrateRoot } from "react-dom/client";
import { renderToStaticMarkup, renderToString } from "react-dom/server";
import {
  Accordion,
  AccordionHeadingLevel,
  AccordionItem,
} from "./accordion.tsx";
import { Badge, BadgeVariant } from "./badge.tsx";
import { Card, CardDescription, CardTitle } from "./card.tsx";
import {
  Collapsible,
  CollapsiblePanel,
  CollapsibleTrigger,
} from "./collapsible.tsx";
import {
  Drawer,
  DrawerActions,
  DrawerClose,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
  DrawerTrigger,
} from "./drawer.tsx";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "./menu.tsx";
import { Meter } from "./meter.tsx";
import {
  NumberInput,
  type NumberInputDraft,
  type NumberInputIntegerBoundsDraft,
} from "./number-input.tsx";
import { Pagination } from "./pagination.tsx";
import { PasswordInput } from "./password-input.tsx";
import {
  Popover,
  PopoverClose,
  PopoverContent,
  PopoverDescription,
  PopoverTitle,
  PopoverTrigger,
} from "./popover.tsx";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "./segmented-control.tsx";
import { Skeleton } from "./skeleton.tsx";
import { Slider } from "./slider.tsx";
import {
  BACKGROUND_PARTS,
  BORDER_COLOR_PARTS,
  BORDER_PARTS,
  OUTLINE_PARTS,
  PADDING_PARTS,
  declaresAny,
  effectiveFlexShrink,
  effectiveValue,
  parseDeclarations,
} from "./declaration-source.ts";
import {
  beforeAfterSelectors,
  block,
  css,
  effectiveDeclaration,
  findAtRuleBlock,
  findRuleBlock,
  topLevelPreludes,
} from "./stylesheet-source.ts";
import { Toggle, ToggleGroup } from "./toggle.tsx";

afterEach(() => {
  cleanup();
});

const forcedColorsMedia = "@media (forced-colors: active)";

function forcedColorsStyles(): string {
  const body = findAtRuleBlock(css, forcedColorsMedia);
  expect(body).not.toBeNull();
  return body ?? "";
}

const EMPTY_DESCRIPTIONS: [string, React.ReactNode][] = [
  ["undefined", undefined],
  ["null", null],
  ["false", false],
  ["an empty string", ""],
];

/** Every id that an `aria-describedby` attribute in the container references. */
function describedByIds(container: HTMLElement) {
  return Array.from(container.querySelectorAll("[aria-describedby]")).flatMap(
    (element) => element.getAttribute("aria-describedby")?.split(" ") ?? [],
  );
}

/**
 * Asserts that the control itself references the description. A reference on
 * a wrapper element names the same id and does not describe the control.
 */
function expectInputReferencesDescription(
  input: Element | null,
  description: Element | null,
) {
  expect(input).not.toBeNull();
  expect(description?.id).toBeTruthy();
  expect(input?.getAttribute("aria-describedby")?.split(" ")).toContain(
    description?.id,
  );
}

/**
 * Asserts that an empty description leaves one empty, hidden description
 * element and no `aria-describedby` id without a matching element.
 */
function expectHiddenEmptyDescription(container: HTMLElement) {
  const nodes = container.querySelectorAll(".dui-text-field-description");
  expect(nodes.length).toBe(1);
  expect(nodes[0]?.hasAttribute("hidden")).toBe(true);
  expect(nodes[0]?.textContent).toBe("");
  for (const id of describedByIds(container)) {
    expect(container.querySelector(`[id="${id}"]`)).not.toBeNull();
  }
}

describe("Accordion", () => {
  function Example() {
    return (
      <Accordion defaultValue={["shipping"]}>
        <AccordionItem value="shipping" title="Shipping">
          Orders arrive in five days.
        </AccordionItem>
        <AccordionItem
          value="returns"
          title="Returns"
          headingLevel={AccordionHeadingLevel.H2}
        >
          Return items within 30 days.
        </AccordionItem>
      </Accordion>
    );
  }

  test("puts each trigger in a heading of the chosen level", () => {
    render(<Example />);

    const shipping = screen.getByRole("heading", {
      level: 3,
      name: "Shipping",
    });
    const returns = screen.getByRole("heading", { level: 2, name: "Returns" });
    // Scope each trigger query to its heading so a trigger outside its heading
    // fails independently.
    expect(
      within(shipping).getByRole("button", { name: "Shipping" }),
    ).toBeTruthy();
    expect(
      within(returns).getByRole("button", { name: "Returns" }),
    ).toBeTruthy();
  });

  test("opens one item at a time", async () => {
    render(<Example />);

    const shipping = screen.getByRole("button", { name: "Shipping" });
    const returns = screen.getByRole("button", { name: "Returns" });
    expect(shipping.getAttribute("aria-expanded")).toBe("true");
    expect(returns.getAttribute("aria-expanded")).toBe("false");

    await act(async () => {
      fireEvent.click(returns);
    });
    expect(returns.getAttribute("aria-expanded")).toBe("true");
    expect(shipping.getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByText("Return items within 30 days.")).toBeTruthy();
  });

  /** An accordion with the two items of `Example`, for the open-value tests. */
  function TwoItems(props: React.ComponentProps<typeof Accordion>) {
    return (
      <Accordion {...props}>
        <AccordionItem value="shipping" title="Shipping">
          Orders arrive in five days.
        </AccordionItem>
        <AccordionItem value="returns" title="Returns">
          Return items within 30 days.
        </AccordionItem>
      </Accordion>
    );
  }

  const SHIPPING_PANEL = "Orders arrive in five days.";
  const RETURNS_PANEL = "Return items within 30 days.";
  const singleModeCases: Array<
    [string, "value" | "defaultValue", { multiple?: false }]
  > = [
    ["defaultValue with multiple omitted", "defaultValue", {}],
    ["defaultValue with multiple false", "defaultValue", { multiple: false }],
    ["value with multiple omitted", "value", {}],
    ["value with multiple false", "value", { multiple: false }],
  ];

  describe.each(singleModeCases)(
    "single mode with %s and two open values",
    (_name, prop, extra) => {
      const props = { ...extra, [prop]: ["shipping", "returns"] };

      test("opens only the first item when mounted", () => {
        render(<TwoItems {...props} />);

        expect(
          screen
            .getByRole("button", { name: "Shipping" })
            .getAttribute("aria-expanded"),
        ).toBe("true");
        expect(
          screen
            .getByRole("button", { name: "Returns" })
            .getAttribute("aria-expanded"),
        ).toBe("false");
        expect(screen.getByText(SHIPPING_PANEL)).toBeTruthy();
        expect(screen.queryByText(RETURNS_PANEL)).toBeNull();
      });

      test("opens only the first item in server markup", () => {
        const markup = renderToStaticMarkup(<TwoItems {...props} />);

        expect(markup.match(/aria-expanded="true"/g)?.length).toBe(1);
        expect(markup).toContain(SHIPPING_PANEL);
        expect(markup).not.toContain(RETURNS_PANEL);
      });
    },
  );

  test("opens both items in multiple mode", () => {
    render(<TwoItems multiple defaultValue={["shipping", "returns"]} />);

    expect(
      screen
        .getByRole("button", { name: "Shipping" })
        .getAttribute("aria-expanded"),
    ).toBe("true");
    expect(
      screen
        .getByRole("button", { name: "Returns" })
        .getAttribute("aria-expanded"),
    ).toBe("true");
    expect(screen.getByText(SHIPPING_PANEL)).toBeTruthy();
    expect(screen.getByText(RETURNS_PANEL)).toBeTruthy();

    const markup = renderToStaticMarkup(
      <TwoItems multiple value={["shipping", "returns"]} />,
    );
    expect(markup.match(/aria-expanded="true"/g)?.length).toBe(2);
  });

  test("keeps the first value of a controlled update in single mode", () => {
    const onValueChange = rs.fn();
    const { rerender } = render(
      <TwoItems value={["shipping"]} onValueChange={onValueChange} />,
    );
    const shipping = screen.getByRole("button", { name: "Shipping" });
    const returns = screen.getByRole("button", { name: "Returns" });
    expect(shipping.getAttribute("aria-expanded")).toBe("true");
    expect(returns.getAttribute("aria-expanded")).toBe("false");

    rerender(
      <TwoItems
        value={["returns", "shipping"]}
        onValueChange={onValueChange}
      />,
    );
    expect(returns.getAttribute("aria-expanded")).toBe("true");
    expect(shipping.getAttribute("aria-expanded")).toBe("false");

    rerender(<TwoItems value={[]} onValueChange={onValueChange} />);
    expect(returns.getAttribute("aria-expanded")).toBe("false");
    expect(shipping.getAttribute("aria-expanded")).toBe("false");
    // Normalizing a prop is not a user change, so it reports nothing.
    expect(onValueChange).not.toHaveBeenCalled();
  });

  test("reports the clicked item after a normalized default", async () => {
    const onValueChange = rs.fn();
    render(
      <TwoItems
        defaultValue={["shipping", "returns"]}
        onValueChange={onValueChange}
      />,
    );
    expect(onValueChange).not.toHaveBeenCalled();

    const shipping = screen.getByRole("button", { name: "Shipping" });
    const returns = screen.getByRole("button", { name: "Returns" });
    await act(async () => {
      fireEvent.click(returns);
    });
    expect(returns.getAttribute("aria-expanded")).toBe("true");
    expect(shipping.getAttribute("aria-expanded")).toBe("false");
    expect(onValueChange).toHaveBeenCalledTimes(1);
    expect(onValueChange.mock.calls[0]?.[0]).toEqual(["returns"]);
  });

  /** What one trigger and its panel report in the page. */
  type TriggerLink = {
    controls: string | null;
    expanded: string | null;
    panelId: string | null;
    labelledBy: string | null;
  };

  /**
   * Reads, for each trigger, its `aria-controls` and `aria-expanded` values and
   * the ID and `aria-labelledby` value of the panel that names it as its label.
   */
  function readLinks(container: Element) {
    const links: Record<string, TriggerLink> = {};
    for (const trigger of container.querySelectorAll("button")) {
      const panel = container.querySelector(
        `[aria-labelledby="${trigger.id}"]`,
      );
      links[trigger.textContent ?? ""] = {
        controls: trigger.getAttribute("aria-controls"),
        expanded: trigger.getAttribute("aria-expanded"),
        panelId: panel?.getAttribute("id") ?? null,
        labelledBy: panel?.getAttribute("aria-labelledby") ?? null,
      };
    }
    return links;
  }

  /** Renders the server markup into a container and hydrates it. */
  async function hydrateServerMarkup(
    props: React.ComponentProps<typeof Accordion>,
  ) {
    const container = document.createElement("div");
    document.body.appendChild(container);
    container.innerHTML = renderToString(<TwoItems {...props} />);
    const before = readLinks(container);
    const onRecoverableError = rs.fn();
    let root!: ReturnType<typeof hydrateRoot>;
    await act(async () => {
      root = hydrateRoot(container, <TwoItems {...props} />, {
        onRecoverableError,
      });
    });
    return {
      container,
      before,
      onRecoverableError,
      unmount: () => {
        act(() => root.unmount());
        container.remove();
      },
    };
  }

  const serverLinkCases: Array<
    [
      string,
      React.ComponentProps<typeof Accordion>,
      { shipping: boolean; returns: boolean },
    ]
  > = [
    [
      "an open item",
      { defaultValue: ["shipping"] },
      { shipping: true, returns: false },
    ],
    ["keepMounted", { keepMounted: true }, { shipping: true, returns: true }],
    [
      "hiddenUntilFound",
      { hiddenUntilFound: true },
      { shipping: true, returns: true },
    ],
  ];

  describe.each(serverLinkCases)(
    "server markup with %s",
    (_name, props, present) => {
      test("links each trigger to its present panel", () => {
        const container = document.createElement("div");
        container.innerHTML = renderToString(<TwoItems {...props} />);
        const links = readLinks(container);

        for (const [title, hasPanel] of Object.entries({
          Shipping: present.shipping,
          Returns: present.returns,
        })) {
          const link = links[title];
          if (hasPanel) {
            expect(link?.panelId).toBeTruthy();
            expect(link?.controls).toBe(link?.panelId);
          } else {
            expect(link?.panelId).toBeNull();
            expect(link?.controls).toBeNull();
          }
        }
      });

      test("keeps the links and the expanded state through hydration", async () => {
        const hydrated = await hydrateServerMarkup(props);
        try {
          expect(hydrated.onRecoverableError).not.toHaveBeenCalled();
          expect(readLinks(hydrated.container)).toEqual(hydrated.before);
        } finally {
          hydrated.unmount();
        }
      });
    },
  );

  test("follows the panel after hydration when nothing is kept mounted", async () => {
    const hydrated = await hydrateServerMarkup({});
    try {
      expect(hydrated.onRecoverableError).not.toHaveBeenCalled();
      for (const link of Object.values(hydrated.before)) {
        expect(link.panelId).toBeNull();
        expect(link.controls).toBeNull();
      }

      const shipping = hydrated.container.querySelector("button");
      expect(shipping?.textContent).toBe("Shipping");
      await act(async () => {
        fireEvent.click(shipping!);
      });
      const opened = readLinks(hydrated.container).Shipping;
      expect(opened?.expanded).toBe("true");
      expect(opened?.panelId).toBeTruthy();
      expect(opened?.controls).toBe(opened?.panelId);
      expect(readLinks(hydrated.container).Returns?.controls).toBeNull();

      await act(async () => {
        fireEvent.click(shipping!);
      });
      // The panel stays until its exit ends, then the reference goes with it.
      await waitFor(() => {
        const closed = readLinks(hydrated.container).Shipping;
        expect(closed?.panelId).toBeNull();
        expect(closed?.controls).toBeNull();
      });
      expect(shipping?.getAttribute("aria-expanded")).toBe("false");
    } finally {
      hydrated.unmount();
    }
  });
});

describe("Collapsible", () => {
  test("shows and hides its panel from the trigger", async () => {
    render(
      <Collapsible>
        <CollapsibleTrigger>Show details</CollapsibleTrigger>
        <CollapsiblePanel>Two seats left.</CollapsiblePanel>
      </Collapsible>,
    );

    const trigger = screen.getByRole("button", { name: "Show details" });
    expect(trigger.getAttribute("data-variant")).toBe("secondary");
    expect(trigger.getAttribute("aria-expanded")).toBe("false");

    await act(async () => {
      fireEvent.click(trigger);
    });
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    const panel = screen.getByText("Two seats left.");
    expect(panel.className).toBe("dui-collapsible-panel");

    await act(async () => {
      fireEvent.click(trigger);
    });
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    // Wait for any closing transition before asserting the panel is hidden.
    await waitFor(() => {
      expect(screen.queryByText("Two seats left.")).toBeNull();
    });
  });
});

describe("Popover", () => {
  function Example() {
    return (
      <Popover>
        <PopoverTrigger>Share</PopoverTrigger>
        <PopoverContent>
          <PopoverTitle>Share this page</PopoverTitle>
          <PopoverDescription>
            Anyone with the link can view.
          </PopoverDescription>
          <PopoverClose>Done</PopoverClose>
        </PopoverContent>
      </Popover>
    );
  }

  test("opens a dialog named by its title", async () => {
    render(<Example />);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Share" }));
    });
    const popover = screen.getByRole("dialog", { name: "Share this page" });
    expect(popover.className).toBe("dui-popover");
  });

  // happy-dom computes no layout, so this checks the stylesheet source: a popover
  // taller than the space left in the viewport must stop at that height and
  // scroll inside, as the menu and select popups do.
  test("is bounded by the available height and scrolls inside", () => {
    const rule = block(".dui-popover");
    // The last declaration of the exact property is the effective one, so a
    // custom property such as `--max-height` or a later override cannot pass.
    expect(effectiveDeclaration(rule, "max-height")).toBe(
      "var(--available-height)",
    );
    expect(effectiveDeclaration(rule, "overflow-y")).toBe("auto");
  });

  test("closes with the Escape key", async () => {
    render(<Example />);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Share" }));
    });
    const popover = screen.getByRole("dialog");

    await act(async () => {
      fireEvent.keyDown(popover, { key: "Escape" });
    });
    expect(popover.hasAttribute("data-closed")).toBe(true);
  });

  test("closes with the Escape key even when dismissible is spread in", async () => {
    // `dismissible` is omitted from the types; a JS caller or an untyped spread
    // must still not be able to disable Escape at runtime.
    const untyped = { dismissible: false } as object;
    render(
      <Popover {...untyped}>
        <PopoverTrigger>Share</PopoverTrigger>
        <PopoverContent>
          <PopoverTitle>Share this page</PopoverTitle>
          <PopoverClose>Done</PopoverClose>
        </PopoverContent>
      </Popover>,
    );
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Share" }));
    });
    const popover = screen.getByRole("dialog");

    await act(async () => {
      fireEvent.keyDown(popover, { key: "Escape" });
    });
    expect(popover.hasAttribute("data-closed")).toBe(true);
  });
});

describe("Menu", () => {
  test("runs the chosen command", async () => {
    const actions: string[] = [];
    render(
      <Menu onAction={(value) => actions.push(value)}>
        <MenuTrigger>Options</MenuTrigger>
        <MenuContent>
          <MenuItem value="rename">Rename</MenuItem>
          <MenuSeparator />
          <MenuItem value="delete" destructive>
            Delete
          </MenuItem>
        </MenuContent>
      </Menu>,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Options" }));
    });
    expect(screen.getByRole("menu").className).toBe("dui-menu");
    const remove = screen.getByRole("menuitem", { name: "Delete" });
    expect(remove.hasAttribute("data-destructive")).toBe(true);

    await act(async () => {
      fireEvent.click(remove);
    });
    expect(actions).toEqual(["delete"]);
  });

  test("runs the focused command from the keyboard", async () => {
    const actions: string[] = [];
    render(
      <Menu onAction={(value) => actions.push(value)}>
        <MenuTrigger>Options</MenuTrigger>
        <MenuContent>
          <MenuItem value="rename">Rename</MenuItem>
          <MenuItem value="delete">Delete</MenuItem>
        </MenuContent>
      </Menu>,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Options" }));
    });
    const menu = screen.getByRole("menu");
    await act(async () => {
      fireEvent.keyDown(menu, { key: "ArrowDown" });
    });
    await act(async () => {
      fireEvent.keyDown(menu, { key: "Enter" });
    });
    expect(actions).toHaveLength(1);
  });
});

describe("Drawer", () => {
  function Example() {
    return (
      <Drawer>
        <DrawerTrigger>Filters</DrawerTrigger>
        <DrawerContent>
          <DrawerTitle>Filter results</DrawerTitle>
          <DrawerDescription>Narrow the list.</DrawerDescription>
          <DrawerActions>
            <DrawerClose>Cancel</DrawerClose>
          </DrawerActions>
        </DrawerContent>
      </Drawer>
    );
  }

  test("opens a dialog named by its title", async () => {
    render(<Example />);
    expect(screen.queryByRole("dialog")).toBeNull();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    });
    const drawer = screen.getByRole("dialog", { name: "Filter results" });
    expect(drawer.className).toBe("dui-drawer-content");
  });

  test("closes with the Escape key", async () => {
    render(<Example />);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    });
    const drawer = screen.getByRole("dialog");

    await act(async () => {
      fireEvent.keyDown(drawer, { key: "Escape" });
    });
    expect(drawer.hasAttribute("data-closed")).toBe(true);
  });

  test("closes with the Escape key even when dismissible is spread in", async () => {
    // `dismissible` is omitted from the types; a JS caller or an untyped spread
    // must still not be able to disable Escape at runtime.
    const untyped = { dismissible: false } as object;
    render(
      <Drawer {...untyped}>
        <DrawerTrigger>Filters</DrawerTrigger>
        <DrawerContent>
          <DrawerTitle>Filter results</DrawerTitle>
          <DrawerActions>
            <DrawerClose>Cancel</DrawerClose>
          </DrawerActions>
        </DrawerContent>
      </Drawer>,
    );
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    });
    const drawer = screen.getByRole("dialog");

    await act(async () => {
      fireEvent.keyDown(drawer, { key: "Escape" });
    });
    expect(drawer.hasAttribute("data-closed")).toBe(true);
  });

  test.each([
    { modal: undefined, backdrop: true, ariaModal: "true" },
    { modal: true, backdrop: true, ariaModal: "true" },
    { modal: false, backdrop: false, ariaModal: null },
    { modal: "trap-focus" as const, backdrop: false, ariaModal: null },
  ])(
    "renders the backdrop only for a modal drawer (modal=$modal)",
    async ({ modal, backdrop, ariaModal }) => {
      render(
        <Drawer modal={modal}>
          <DrawerTrigger>Filters</DrawerTrigger>
          <DrawerContent>
            <DrawerTitle>Filter results</DrawerTitle>
          </DrawerContent>
        </Drawer>,
      );
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Filters" }));
      });
      const dialog = screen.getByRole("dialog", { name: "Filter results" });
      // SDK popups can portal, so query the document.
      expect(document.querySelector(".dui-drawer-backdrop") !== null).toBe(
        backdrop,
      );
      // The wrapper must also forward `modal` to the SDK root, which sets
      // `aria-modal` on a modal dialog only.
      expect(dialog.getAttribute("aria-modal")).toBe(ariaModal);
    },
  );

  describe("backdrop container", () => {
    // The fixtures append their portal hosts to the body by hand, outside the
    // render container that `cleanup` removes.
    const hosts: HTMLElement[] = [];

    function removeHosts() {
      // Unmount first, so that the portals leave their hosts before removal.
      cleanup();
      for (const host of hosts.splice(0)) {
        host.remove();
      }
    }

    afterEach(removeHosts);

    type Placement = { root?: boolean; content?: boolean };

    async function openDrawer(
      { root, content }: Placement,
      modal?: React.ComponentProps<typeof Drawer>["modal"],
    ) {
      const rootTarget = document.createElement("div");
      const contentHost = document.createElement("div");
      document.body.append(rootTarget, contentHost);
      hosts.push(rootTarget, contentHost);
      const contentTarget = contentHost.attachShadow({ mode: "open" });
      render(
        <Drawer modal={modal} container={root ? rootTarget : undefined}>
          <DrawerTrigger>Filters</DrawerTrigger>
          <DrawerContent container={content ? contentTarget : undefined}>
            <DrawerTitle>Filter results</DrawerTitle>
          </DrawerContent>
        </Drawer>,
      );
      // happy-dom does not focus on click, so focus the opener by hand to let
      // the SDK record it for focus restoration.
      const trigger = screen.getByRole("button", { name: "Filters" });
      trigger.focus();
      await act(async () => {
        fireEvent.click(trigger);
      });
      return { rootTarget, contentTarget };
    }

    const BACKDROP = ".dui-drawer-backdrop";
    const SHEET = "[role='dialog']";

    test("removes the fixture hosts at teardown", async () => {
      const { rootTarget, contentTarget } = await openDrawer({ content: true });
      removeHosts();
      expect(rootTarget.isConnected).toBe(false);
      expect(contentTarget.host.isConnected).toBe(false);
    });

    test("places the backdrop and sheet in the content container", async () => {
      const { rootTarget, contentTarget } = await openDrawer({ content: true });
      expect(contentTarget.querySelectorAll(BACKDROP).length).toBe(1);
      expect(contentTarget.querySelector(SHEET)).not.toBeNull();
      expect(rootTarget.querySelector(BACKDROP)).toBeNull();
      expect(document.querySelectorAll(BACKDROP).length).toBe(0);
    });

    test("prefers the content container over the root container", async () => {
      const { rootTarget, contentTarget } = await openDrawer({
        root: true,
        content: true,
      });
      expect(contentTarget.querySelectorAll(BACKDROP).length).toBe(1);
      expect(contentTarget.querySelector(SHEET)).not.toBeNull();
      expect(rootTarget.querySelector(BACKDROP)).toBeNull();
      expect(rootTarget.querySelector(SHEET)).toBeNull();
    });

    test("inherits the root container without a content container", async () => {
      const { rootTarget, contentTarget } = await openDrawer({ root: true });
      expect(rootTarget.querySelectorAll(BACKDROP).length).toBe(1);
      expect(rootTarget.querySelector(SHEET)).not.toBeNull();
      expect(contentTarget.querySelector(BACKDROP)).toBeNull();
    });

    test("keeps the default placement without any container", async () => {
      const { rootTarget, contentTarget } = await openDrawer({});
      expect(document.querySelectorAll(BACKDROP).length).toBe(1);
      expect(rootTarget.querySelector(BACKDROP)).toBeNull();
      expect(contentTarget.querySelector(BACKDROP)).toBeNull();
    });

    test.each([false, "trap-focus" as const])(
      "renders no backdrop for a nonmodal drawer (modal=%s)",
      async (modal) => {
        const { contentTarget } = await openDrawer({ content: true }, modal);
        expect(contentTarget.querySelector(SHEET)).not.toBeNull();
        expect(contentTarget.querySelector(BACKDROP)).toBeNull();
        expect(document.querySelector(BACKDROP)).toBeNull();
      },
    );

    test("closes on Escape and returns focus to the trigger", async () => {
      const { contentTarget } = await openDrawer({ content: true });
      const trigger = screen.getByRole("button", { name: "Filters" });
      const sheet = contentTarget.querySelector(SHEET) as HTMLElement;
      await act(async () => {
        fireEvent.keyDown(sheet, { key: "Escape" });
      });
      expect(sheet.hasAttribute("data-closed")).toBe(true);
      await waitFor(() => expect(document.activeElement).toBe(trigger));
    });
  });

  describe("gap cover", () => {
    // happy-dom computes neither layout nor the cascade, so the scrollable
    // overflow is checked on the stylesheet text. A real-browser measurement
    // belongs to the pull request validation record.
    const sides = [
      ["bottom", "0 96px 0 0"],
      ["top", "0 -96px 0 0"],
      ["left", "-96px 0 0 0"],
      ["right", "96px 0 0 0"],
    ];

    function expectGapShadow(source: string, side: string, offset: string) {
      const rule = findRuleBlock(
        source,
        `.dui-drawer-content[data-side="${side}"]`,
      );
      expect(rule).not.toBeNull();
      expect(effectiveValue(rule ?? "", "box-shadow")).toBe(
        `${offset} var(--dui-color-surface)`,
      );
    }

    test("has no pseudo-element that adds scrollable overflow", () => {
      expect(beforeAfterSelectors(css, "dui-drawer-content")).toEqual([]);
    });

    test.each(sides)(
      "paints the %s gap with a surface-colored shadow",
      (side, offset) => {
        expectGapShadow(css, side, offset);
      },
    );

    test.each([
      ["a commented shadow", "/* SHADOW */"],
      ["a later override", "SHADOW box-shadow: none;"],
      ["an earlier important override", "box-shadow: none !important; SHADOW"],
    ])("rejects %s", (_name, body) => {
      const shadow = "box-shadow: 0 96px 0 0 var(--dui-color-surface);";
      const source = `.dui-drawer-content[data-side="bottom"] { ${body.replace("SHADOW", shadow)} }`;
      expect(() => expectGapShadow(source, "bottom", "0 96px 0 0")).toThrow();
    });
  });
});

describe("Slider", () => {
  test("names a single thumb with the label", () => {
    render(<Slider label="Volume" defaultValue={40} showValue />);

    const thumb = screen.getByRole("slider", { name: "Volume" });
    expect((thumb as HTMLInputElement).value).toBe("40");
    expect(screen.getByText("40")).toBeTruthy();
  });

  test("renders one named thumb per range value", () => {
    render(
      <Slider
        label="Price"
        defaultValue={[20, 80]}
        thumbLabels={["Minimum price", "Maximum price"]}
      />,
    );

    const minimum = screen.getByRole("slider", { name: "Minimum price" });
    const maximum = screen.getByRole("slider", { name: "Maximum price" });
    expect((minimum as HTMLInputElement).value).toBe("20");
    expect((maximum as HTMLInputElement).value).toBe("80");
    expect(screen.getAllByRole("slider").length).toBe(2);
  });

  test("names each range thumb by the label and its position without thumbLabels", () => {
    render(<Slider label="Price" defaultValue={[20, 80]} />);

    const first = screen.getByRole("slider", { name: "Price 1 of 2" });
    const second = screen.getByRole("slider", { name: "Price 2 of 2" });
    expect((first as HTMLInputElement).value).toBe("20");
    expect((second as HTMLInputElement).value).toBe("80");
    expect(first.hasAttribute("aria-label")).toBe(false);
    expect(screen.getAllByRole("slider").length).toBe(2);
  });

  test("numbers the fallback names of a range of three thumbs", () => {
    render(<Slider label="Price" defaultValue={[10, 50, 90]} />);

    // Pair each positional name with its own value so that swapped label
    // references cannot pass.
    const valuesByName = {
      "Price 1 of 3": "10",
      "Price 2 of 3": "50",
      "Price 3 of 3": "90",
    };
    for (const [name, value] of Object.entries(valuesByName)) {
      const thumb = screen.getByRole("slider", { name });
      expect((thumb as HTMLInputElement).value).toBe(value);
    }
    expect(screen.getAllByRole("slider").length).toBe(3);
  });

  test("keeps an explicit thumb name and names the other thumb by position", () => {
    render(
      <Slider label="Price" defaultValue={[20, 80]} thumbLabels={["Min"]} />,
    );

    const first = screen.getByRole("slider", { name: "Min" });
    const second = screen.getByRole("slider", { name: "Price 2 of 2" });
    expect((first as HTMLInputElement).value).toBe("20");
    expect((second as HTMLInputElement).value).toBe("80");
    expect(first.getAttribute("aria-label")).toBe("Min");
    expect(first.hasAttribute("aria-labelledby")).toBe(false);
  });

  test("treats an empty thumb name as missing", () => {
    render(
      <Slider
        label="Price"
        defaultValue={[20, 80]}
        thumbLabels={["", "Max"]}
      />,
    );

    expect(screen.getByRole("slider", { name: "Price 1 of 2" })).toBeTruthy();
    expect(screen.getByRole("slider", { name: "Max" })).toBeTruthy();
  });

  test("names fallback thumbs by a React node label", () => {
    render(
      <Slider
        label={
          <>
            Nightly <em>price</em>
          </>
        }
        defaultValue={[20, 80]}
      />,
    );

    expect(
      screen.getByRole("slider", { name: "Nightly price 1 of 2" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("slider", { name: "Nightly price 2 of 2" }),
    ).toBeTruthy();
  });

  test("names a controlled range thumb by position", () => {
    render(<Slider label="Price" value={[20, 80]} onValueChange={() => {}} />);

    expect(screen.getByRole("slider", { name: "Price 1 of 2" })).toBeTruthy();
    expect(screen.getByRole("slider", { name: "Price 2 of 2" })).toBeTruthy();
  });

  test("names a scalar thumb with the label alone", () => {
    render(<Slider label="Volume" defaultValue={40} />);

    const thumb = screen.getByRole("slider", { name: "Volume" });
    expect(thumb.hasAttribute("aria-label")).toBe(false);
    expect(screen.queryByRole("slider", { name: /of/ })).toBeNull();
  });

  test("moves with the arrow keys", async () => {
    const values: (number | number[])[] = [];
    render(
      <Slider
        label="Volume"
        defaultValue={40}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const thumb = screen.getByRole("slider", { name: "Volume" });
    await act(async () => {
      fireEvent.keyDown(thumb, { key: "ArrowRight" });
    });
    expect(values).toEqual([41]);
    expect((thumb as HTMLInputElement).value).toBe("41");
  });

  test("keeps the step grid for 16-digit values with a step above one", async () => {
    const values: (number | number[])[] = [];
    render(
      <Slider
        label="Volume"
        min={0}
        max={2000000000000018}
        step={2}
        defaultValue={2000000000000008}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const thumb = screen.getByRole("slider", { name: "Volume" });
    await act(async () => {
      fireEvent.keyDown(thumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(thumb, { key: "End" });
    });
    expect(values).toEqual([2000000000000010, 2000000000000018]);
  });

  describe("on a wide safe-integer range with a step above one", () => {
    // The last grid point at or below MAX_SAFE_INTEGER for step 13 that starts
    // at MIN_SAFE_INTEGER. The next grid point, 9007199254740994, is outside
    // the safe-integer range.
    const lastPoint = 9007199254740981;

    function wide(
      onValueChange: (value: number | number[]) => void,
      props: Partial<React.ComponentProps<typeof Slider>> = {},
    ) {
      return (
        <Slider
          label="Volume"
          min={Number.MIN_SAFE_INTEGER}
          max={Number.MAX_SAFE_INTEGER}
          step={13}
          defaultValue={Number.MIN_SAFE_INTEGER}
          onValueChange={onValueChange}
          {...props}
        />
      );
    }

    test("keeps the last grid point when ArrowRight follows End", async () => {
      const values: (number | number[])[] = [];
      render(wide((value) => values.push(value)));

      const thumb = screen.getByRole("slider", { name: "Volume" });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "End" });
      });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowRight" });
      });
      expect(values).toEqual([lastPoint]);
      expect((thumb as HTMLInputElement).value).toBe(String(lastPoint));
    });

    test("steps one grid tick at the end and in the interior", async () => {
      const values: (number | number[])[] = [];
      render(wide((value) => values.push(value)));

      const thumb = screen.getByRole("slider", { name: "Volume" });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowRight" });
      });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "End" });
      });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowLeft" });
      });
      expect(values).toEqual([
        Number.MIN_SAFE_INTEGER + 13,
        lastPoint,
        lastPoint - 13,
      ]);
    });

    test("selects the last grid point for a press at the right edge", async () => {
      const values: (number | number[])[] = [];
      const { container } = render(wide((value) => values.push(value)));

      const track = container.querySelector<HTMLElement>(
        '[data-slot="slider-track"]',
      );
      expect(track).not.toBeNull();
      track!.getBoundingClientRect = () => new DOMRect(0, 0, 200, 8);
      await act(async () => {
        fireEvent.pointerDown(track!, {
          button: 0,
          clientX: 200,
          clientY: 4,
          pointerId: 1,
          pointerType: "mouse",
        });
        fireEvent.pointerUp(track!, { pointerId: 1, pointerType: "mouse" });
      });
      expect(values).toEqual([lastPoint]);
    });

    test("selects the first grid point for a press at the left edge", async () => {
      const values: (number | number[])[] = [];
      const { container } = render(
        wide((value) => values.push(value), { defaultValue: lastPoint }),
      );

      const track = container.querySelector<HTMLElement>(
        '[data-slot="slider-track"]',
      );
      expect(track).not.toBeNull();
      track!.getBoundingClientRect = () => new DOMRect(0, 0, 200, 8);
      await act(async () => {
        fireEvent.pointerDown(track!, {
          button: 0,
          clientX: 0,
          clientY: 4,
          pointerId: 1,
          pointerType: "mouse",
        });
        fireEvent.pointerUp(track!, { pointerId: 1, pointerType: "mouse" });
      });
      expect(values).toEqual([Number.MIN_SAFE_INTEGER]);
    });
  });

  test("steps a small range and a fractional step as before", async () => {
    const small: (number | number[])[] = [];
    const { unmount } = render(
      <Slider
        label="Small"
        min={0}
        max={100}
        step={7}
        defaultValue={0}
        onValueChange={(value) => small.push(value)}
      />,
    );
    const smallThumb = screen.getByRole("slider", { name: "Small" });
    await act(async () => {
      fireEvent.keyDown(smallThumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(smallThumb, { key: "End" });
    });
    await act(async () => {
      fireEvent.keyDown(smallThumb, { key: "ArrowRight" });
    });
    expect(small).toEqual([7, 98]);
    unmount();

    const fractional: (number | number[])[] = [];
    render(
      <Slider
        label="Fractional"
        min={0}
        max={1}
        step={0.1}
        defaultValue={0}
        onValueChange={(value) => fractional.push(value)}
      />,
    );
    const fractionalThumb = screen.getByRole("slider", { name: "Fractional" });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "End" });
    });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "ArrowRight" });
    });
    expect(fractional).toEqual([0.1, 0.2, 1]);
  });

  test("names a one-value array thumb with the label, not thumbLabels", () => {
    const { rerender } = render(
      <Slider label="Price" defaultValue={[20]} thumbLabels={["Min"]} />,
    );

    const thumb = screen.getByRole("slider", { name: "Price" });
    expect((thumb as HTMLInputElement).value).toBe("20");
    expect(thumb.hasAttribute("aria-label")).toBe(false);
    expect(screen.queryByRole("slider", { name: "Min" })).toBeNull();
    expect(screen.getAllByRole("slider").length).toBe(1);

    rerender(
      <Slider
        label="Price"
        value={[30]}
        onValueChange={() => {}}
        thumbLabels={["Min"]}
      />,
    );
    const controlled = screen.getByRole("slider", { name: "Price" });
    expect((controlled as HTMLInputElement).value).toBe("30");
    expect(controlled.hasAttribute("aria-label")).toBe(false);
    expect(screen.queryByRole("slider", { name: "Min" })).toBeNull();
  });

  test("moves a one-value array thumb and reports an array", async () => {
    const values: (number | number[])[] = [];
    render(
      <Slider
        label="Price"
        defaultValue={[20]}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () => {
      fireEvent.keyDown(screen.getByRole("slider", { name: "Price" }), {
        key: "ArrowRight",
      });
    });
    expect(values).toEqual([[21]]);
  });

  describe("when a controlled Slider changes props", () => {
    function price(props: Partial<React.ComponentProps<typeof Slider>>) {
      return (
        <form>
          <Slider
            label="Price"
            name="price"
            locale="en-US"
            showValue
            {...props}
          />
        </form>
      );
    }

    const thumbs = () => screen.getAllByRole<HTMLInputElement>("slider");
    const formValue = () => new FormData(thumbs()[0].form!).getAll("price");

    test.each([
      { scenario: "a controlled NaN", props: { value: NaN }, expected: "0" },
      {
        scenario: "a controlled NaN with a custom minimum",
        props: { value: NaN, min: 10 },
        expected: "10",
      },
      {
        scenario: "a NaN default",
        props: { defaultValue: NaN },
        expected: "0",
      },
      {
        scenario: "a NaN default with a custom minimum",
        props: { defaultValue: NaN, min: 10 },
        expected: "10",
      },
      {
        scenario: "a finite controlled value and a NaN default",
        props: { value: 40, defaultValue: NaN },
        expected: "40",
      },
    ])("renders $scenario on the server", ({ props, expected }) => {
      const container = document.createElement("div");
      container.innerHTML = renderToStaticMarkup(price(props));
      expect(
        container.querySelector("input[type=range]")?.getAttribute("value"),
      ).toBe(expected);
      expect(container.querySelector("output")?.textContent).toBe(expected);
    });

    test("uses the current minimum for a controlled scalar NaN", () => {
      const { rerender } = render(price({ value: NaN, min: 10 }));
      const thumb = thumbs()[0];
      expect(thumb.value).toBe("10");
      expect(formValue()).toEqual(["10"]);

      rerender(price({ value: 40, min: 10 }));
      expect(thumb.value).toBe("40");

      rerender(price({ value: NaN, min: 15 }));
      expect(thumbs()).toEqual([thumb]);
      expect(thumb.value).toBe("15");
      expect(formValue()).toEqual(["15"]);
      expect(screen.getByText("15")).toBeTruthy();

      rerender(price({ value: [], defaultValue: NaN, min: 15 }));
      expect(thumbs()[0].value).toBe("15");
      expect(formValue()).toEqual(["15"]);
    });

    test("preserves the native reset target when a scalar default becomes NaN", async () => {
      const { rerender } = render(price({ defaultValue: 40 }));
      const thumb = thumbs()[0];
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowRight" });
      });
      expect(formValue()).toEqual(["41"]);

      rerender(price({ defaultValue: NaN }));
      expect(thumb.value).toBe("41");
      await act(async () => {
        thumb.form!.reset();
      });
      await waitFor(() => expect(formValue()).toEqual(["40"]));
      expect(thumb.value).toBe("40");
      expect(screen.getByText("40")).toBeTruthy();
    });

    test("keeps the focused single thumb when a range is supplied", () => {
      const { rerender } = render(price({ value: 40 }));
      const thumb = screen.getByRole<HTMLInputElement>("slider", {
        name: "Price",
      });
      thumb.focus();

      rerender(price({ value: [20, 80] }));
      expect(thumbs()).toEqual([thumb]);
      expect(thumb.value).toBe("40");
      expect(document.activeElement).toBe(thumb);
      expect(formValue()).toEqual(["40"]);

      rerender(price({ value: [50] }));
      expect(thumb.value).toBe("50");
      rerender(price({ value: 60 }));
      expect(thumb.value).toBe("60");
      expect(document.activeElement).toBe(thumb);
    });

    test("keeps the last compatible controlled range until a range or empty array arrives", () => {
      const { rerender } = render(price({ value: [20, 80] }));
      rerender(price({ value: [20, 50, 80] }));
      const upper = screen.getByRole("slider", { name: "Price 3 of 3" });
      upper.focus();

      for (const value of [40, [40], NaN]) {
        rerender(price({ value }));
        expect(thumbs().map((thumb) => thumb.value)).toEqual([
          "20",
          "50",
          "80",
        ]);
        expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBe(
          upper,
        );
        expect(document.activeElement).toBe(upper);
        expect(formValue()).toEqual(["20/50/80"]);
      }

      rerender(price({ value: [25, 75] }));
      expect(thumbs().map((thumb) => thumb.value)).toEqual(["25", "75"]);
      expect(screen.getByRole("slider", { name: "Price 2 of 2" })).toBeTruthy();

      rerender(price({ value: [] }));
      expect(thumbs().map((thumb) => thumb.value)).toEqual(["0"]);
      rerender(price({ value: 30 }));
      expect(screen.getByRole("slider", { name: "Price" })).toBeTruthy();
      expect(formValue()).toEqual(["30"]);
    });

    test.each([
      {
        value: [20, 80],
        uncontrolled: {},
        thumbLabels: undefined,
        upperName: "Price 2 of 2",
      },
      {
        value: [20, 50, 80],
        uncontrolled: { value: undefined },
        thumbLabels: ["Low", "Middle", "High"],
        upperName: "High",
      },
    ])(
      "releases control while keeping the $upperName thumb interactive",
      async ({ value, uncontrolled, thumbLabels, upperName }) => {
        const { rerender } = render(price({ value, thumbLabels }));
        const upper = screen.getByRole("slider", { name: upperName });
        upper.focus();
        const ids = thumbs().map((thumb) => thumb.id);

        rerender(price({ ...uncontrolled, thumbLabels }));
        expect(screen.getByRole("group", { name: "Price" })).toBeTruthy();
        expect(thumbs().map((thumb) => thumb.id)).toEqual(ids);
        expect(new Set(ids).size).toBe(value.length);
        expect(screen.getByRole("slider", { name: upperName })).toBe(upper);
        expect(document.activeElement).toBe(upper);
        expect(screen.getByText(value.join(" – "))).toBeTruthy();
        expect(formValue()).toEqual([value.join("/")]);

        await act(async () => {
          fireEvent.keyDown(upper, { key: "ArrowRight" });
        });
        const edited = [...value.slice(0, -1), 81];
        expect(thumbs().map((thumb) => thumb.value)).toEqual(
          edited.map(String),
        );
        expect(screen.getByText(edited.join(" – "))).toBeTruthy();
        expect(formValue()).toEqual([edited.join("/")]);
      },
    );

    test.each([
      {
        mode: "single-thumb",
        value: 20,
        incompatible: [30, 70],
        suffix: [] as number[],
      },
      {
        mode: "range",
        value: [20, 80],
        incompatible: 30,
        suffix: [80],
      },
    ])(
      "ignores incompatible $mode values without taking control after release",
      async ({ value, incompatible, suffix }) => {
        const onValueChange = rs.fn();
        const { rerender, container } = render(price({ value, onValueChange }));
        const originalThumbs = thumbs();
        const first = originalThumbs[0];
        first.focus();

        const expectValue = (firstValue: number, changes: number) => {
          const values = [firstValue, ...suffix];
          const currentThumbs = thumbs();
          expect(currentThumbs).toHaveLength(originalThumbs.length);
          for (const [index, thumb] of currentThumbs.entries()) {
            expect(thumb).toBe(originalThumbs[index]);
          }
          expect(document.activeElement).toBe(first);
          expect(currentThumbs.map((thumb) => thumb.value)).toEqual(
            values.map(String),
          );
          expect(container.querySelector("output")?.textContent).toBe(
            values.join(" – "),
          );
          expect(formValue()).toEqual([values.join("/")]);
          expect(onValueChange).toHaveBeenCalledTimes(changes);
        };
        const pressRight = async () => {
          await act(async () => {
            fireEvent.keyDown(first, { key: "ArrowRight" });
          });
        };

        rerender(price({ value: incompatible, onValueChange }));
        expectValue(20, 0);
        await pressRight();
        expectValue(20, 1);

        rerender(price({ onValueChange }));
        await pressRight();
        expectValue(21, 2);

        rerender(price({ value: incompatible, onValueChange }));
        expectValue(21, 2);
        await pressRight();
        expectValue(22, 3);

        rerender(price({ value, onValueChange }));
        expectValue(20, 3);
        await pressRight();
        expectValue(20, 4);

        rerender(price({ onValueChange }));
        await pressRight();
        rerender(price({ value: incompatible, onValueChange }));
        expectValue(21, 5);

        rerender(price({ value: [], onValueChange }));
        expect(thumbs()).toHaveLength(1);
        expect(thumbs()[0]).not.toBe(first);
        expect(document.activeElement).not.toBe(first);
        expect(formValue()).toEqual(["0"]);
        expect(container.querySelector("output")?.textContent).toBe("0");
        expect(onValueChange).toHaveBeenCalledTimes(5);
      },
    );

    test("keeps the original range default as the native reset target on control release", async () => {
      const defaultValue = [10, 90];
      const { rerender } = render(price({ value: [20, 80], defaultValue }));
      rerender(price({ defaultValue }));
      const lower = screen.getByRole<HTMLInputElement>("slider", {
        name: "Price 1 of 2",
      });

      await act(async () => {
        fireEvent.keyDown(lower, { key: "ArrowRight" });
      });
      expect(formValue()).toEqual(["21/80"]);

      await act(async () => {
        lower.form!.reset();
      });
      await waitFor(() =>
        expect(thumbs().map((thumb) => thumb.value)).toEqual(["10", "90"]),
      );
      expect(formValue()).toEqual(["10/90"]);
    });
  });

  test.each<{
    defaultValue: number | number[];
    rejected: number[][];
    expected: [number | number[], number | number[]];
  }>([
    { defaultValue: [40], rejected: [[25, 75], []], expected: [[50], [60]] },
    { defaultValue: 40, rejected: [[25, 75], []], expected: [50, 60] },
  ])(
    "keeps controller writes and form data aligned for a single thumb starting at $defaultValue",
    async ({ defaultValue, rejected, expected }) => {
      const controller = createSliderController();
      const changes: (number | number[])[] = [];
      render(
        <form>
          <Slider
            label="Price"
            name="price"
            defaultValue={defaultValue}
            controller={controller}
            onValueChange={(value) => changes.push(value)}
            showValue
            locale="en-US"
          />
        </form>,
      );
      const thumb = screen.getByRole<HTMLInputElement>("slider", {
        name: "Price",
      });
      const form = thumb.form!;
      thumb.focus();

      function expectValue(liveValue: number | number[], displayed: string) {
        expect(controller.getValue()).toEqual(liveValue);
        expect(screen.getAllByRole("slider")).toEqual([thumb]);
        expect(document.activeElement).toBe(thumb);
        expect(thumb.value).toBe(displayed);
        expect(screen.getByText(displayed)).toBeTruthy();
        expect(new FormData(form).getAll("price")).toEqual([displayed]);
      }

      for (const value of rejected) {
        await act(async () => {
          expect(controller.setValue(value)).toBe(false);
        });
        expect(changes).toEqual([]);
        expectValue(defaultValue, "40");
      }

      await act(async () => {
        expect(controller.setValue(50)).toBe(true);
      });
      expectValue(expected[0], "50");

      await act(async () => {
        expect(controller.setValue([60])).toBe(true);
      });
      expectValue(expected[1], "60");
      expect(changes).toEqual(expected);
    },
  );

  describe("when a controller changes the range values", () => {
    const thumbs = () =>
      screen.getAllByRole("slider") as unknown as HTMLInputElement[];
    const thumbValues = () => thumbs().map((thumb) => thumb.value);

    test("adds a thumb for an accepted update and removes it again", async () => {
      const controller = createSliderController();
      render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          controller={controller}
          showValue
        />,
      );
      expect(thumbValues()).toEqual(["20", "80"]);

      let accepted = false;
      await act(async () => {
        accepted = controller.setValue([20, 50, 80]);
      });

      expect(accepted).toBe(true);
      expect(thumbValues()).toEqual(["20", "50", "80"]);
      for (const position of [1, 2, 3]) {
        expect(
          screen.getByRole("slider", { name: `Price ${position} of 3` }),
        ).toBeTruthy();
      }
      expect(screen.queryByRole("slider", { name: /of 2/ })).toBeNull();

      await act(async () => {
        controller.focus(2);
      });
      expect(document.activeElement).toBe(
        screen.getByRole("slider", { name: "Price 3 of 3" }),
      );

      await act(async () => {
        accepted = controller.setValue([25, 75]);
      });

      expect(accepted).toBe(true);
      expect(thumbValues()).toEqual(["25", "75"]);
      expect(screen.getByRole("slider", { name: "Price 1 of 2" })).toBeTruthy();
      expect(screen.getByRole("slider", { name: "Price 2 of 2" })).toBeTruthy();
      expect(screen.queryByRole("slider", { name: /of 3/ })).toBeNull();
    });

    test("rejects incompatible writes after the range grows", async () => {
      const controller = createSliderController();
      const { container } = render(
        <form>
          <Slider
            label="Price"
            name="price"
            defaultValue={[20, 80]}
            controller={controller}
            showValue
            locale="en-US"
          />
        </form>,
      );
      const form = container.querySelector("form")!;
      const indicator = container.querySelector<HTMLElement>(
        ".dui-slider-indicator",
      )!;

      await act(async () => {
        expect(controller.setValue([20, 50, 80])).toBe(true);
      });
      const upper = screen.getByRole("slider", { name: "Price 3 of 3" });
      upper.focus();

      for (const value of [40, [], [40]]) {
        await act(async () => {
          expect(controller.setValue(value)).toBe(false);
        });
        expect(controller.getValue()).toEqual([20, 50, 80]);
        expect(thumbValues()).toEqual(["20", "50", "80"]);
        expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBe(
          upper,
        );
        expect(document.activeElement).toBe(upper);
        expect(screen.getByText("20 – 50 – 80")).toBeTruthy();
        expect(
          indicator.style.getPropertyValue("--slider-indicator-size"),
        ).toBe("60%");
        expect(new FormData(form).getAll("price")).toEqual(["20/50/80"]);
      }

      await act(async () => {
        expect(controller.setValue([25, 75])).toBe(true);
      });
      expect(thumbValues()).toEqual(["25", "75"]);
      expect(new FormData(form).getAll("price")).toEqual(["25/75"]);
    });

    test("keeps explicit thumb names and numbers the other thumbs by the new total", async () => {
      const controller = createSliderController();
      render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          thumbLabels={["Min"]}
          controller={controller}
        />,
      );

      await act(async () => {
        controller.setValue([20, 50, 80]);
      });

      expect(thumbValues()).toEqual(["20", "50", "80"]);
      const first = screen.getByRole("slider", { name: "Min" });
      expect(first.getAttribute("aria-label")).toBe("Min");
      expect(first.hasAttribute("aria-labelledby")).toBe(false);
      expect(screen.getByRole("slider", { name: "Price 2 of 3" })).toBeTruthy();
      expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBeTruthy();
    });

    test("follows an accepted update of a controlled range", async () => {
      const controller = createSliderController();
      const values: (number | number[])[] = [];
      const { rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          controller={controller}
          onValueChange={(value) => values.push(value)}
        />,
      );

      let accepted = false;
      await act(async () => {
        accepted = controller.setValue([20, 50, 80]);
      });
      expect(accepted).toBe(true);
      expect(values).toEqual([[20, 50, 80]]);

      rerender(
        <Slider
          label="Price"
          value={[20, 50, 80]}
          controller={controller}
          onValueChange={(value) => values.push(value)}
        />,
      );

      expect(thumbValues()).toEqual(["20", "50", "80"]);
      expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBeTruthy();
    });

    test("keeps the thumbs, names and values when the update is canceled", async () => {
      const controller = createSliderController();
      const changes: unknown[] = [];
      render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          controller={controller}
          onValueChange={(value, details) => {
            changes.push([value, details.reason]);
            details.cancel();
          }}
        />,
      );

      let accepted = true;
      await act(async () => {
        accepted = controller.setValue([20, 50, 80]);
      });

      expect(accepted).toBe(false);
      expect(changes).toEqual([[[20, 50, 80], "imperative"]]);
      expect(thumbValues()).toEqual(["20", "80"]);
      expect(screen.getByRole("slider", { name: "Price 1 of 2" })).toBeTruthy();
      expect(screen.getByRole("slider", { name: "Price 2 of 2" })).toBeTruthy();
      expect(screen.queryByRole("slider", { name: /of 3/ })).toBeNull();
    });

    test("still ignores a later defaultValue and keeps the committed values", async () => {
      const controller = createSliderController();
      const { rerender } = render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          controller={controller}
        />,
      );
      await act(async () => {
        controller.setValue([20, 50, 80]);
      });

      rerender(
        <Slider label="Price" defaultValue={[1, 2]} controller={controller} />,
      );

      expect(thumbValues()).toEqual(["20", "50", "80"]);
    });

    test("resets to one thumb when an empty array replaces the controlled range", async () => {
      const controller = createSliderController();
      const { rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          controller={controller}
          onValueChange={() => {}}
        />,
      );

      rerender(
        <Slider
          label="Price"
          value={[]}
          controller={controller}
          onValueChange={() => {}}
        />,
      );

      expect(thumbValues()).toEqual(["0"]);
      expect(screen.getByRole("slider", { name: "Price" })).toBeTruthy();
    });
  });

  function expectOneDefaultThumb(container: HTMLElement) {
    const thumbs = screen.getAllByRole("slider");
    expect(thumbs.length).toBe(1);
    const thumb = screen.getByRole("slider", { name: "Price" });
    expect(thumb.getAttribute("value")).toBe("0");
    expect((thumb as HTMLInputElement).value).toBe("0");

    const hidden = container.querySelector('input[type="hidden"]');
    expect((hidden as HTMLInputElement | null)?.value).toBe("0");

    const indicator = container.querySelector(".dui-slider-indicator");
    const style = indicator?.getAttribute("style") ?? "";
    expect(style).not.toContain("NaN");
    expect(style).toContain("--slider-indicator-size: 0%");

    const label = container.querySelector("label");
    const labelFor = label?.getAttribute("for");
    expect(labelFor).toBeTruthy();
    expect(container.querySelector(`[id="${labelFor}"]`)).not.toBeNull();
  }

  test("renders one thumb for a controlled empty array value", () => {
    const { container } = render(
      <Slider label="Price" value={[]} onValueChange={() => {}} showValue />,
    );

    expectOneDefaultThumb(container);
    expect(container.querySelector(".dui-slider-value")?.textContent).toBe("0");
  });

  test("renders one thumb for an uncontrolled empty array defaultValue", () => {
    const { container } = render(<Slider label="Price" defaultValue={[]} />);

    expectOneDefaultThumb(container);
  });

  test("shows one thumb with the new value after an empty array value is replaced", () => {
    const { rerender } = render(
      <Slider label="Price" value={[]} onValueChange={() => {}} />,
    );
    expect(screen.getAllByRole("slider").length).toBe(1);

    rerender(<Slider label="Price" value={[20]} onValueChange={() => {}} />);

    expect(screen.getAllByRole("slider").length).toBe(1);
    expect(
      (screen.getByRole("slider", { name: "Price" }) as HTMLInputElement).value,
    ).toBe("20");
  });

  describe("when an uncontrolled defaultValue changes after mount", () => {
    const sliderValues = () =>
      screen
        .getAllByRole("slider")
        .map((thumb) => (thumb as HTMLInputElement).value);

    test.each([
      ["a number", 40],
      ["an empty array", []],
    ])("keeps two thumbs when the default becomes %s", (_name, next) => {
      const { rerender } = render(
        <Slider label="Price" defaultValue={[20, 80]} />,
      );

      rerender(<Slider label="Price" defaultValue={next} />);

      expect(sliderValues()).toEqual(["20", "80"]);
      for (const thumb of screen.getAllByRole("slider")) {
        expect(thumb.getAttribute("aria-labelledby")).toMatch(/\S+ \S+-\d/);
      }
    });

    test("keeps one thumb when the default becomes an array", () => {
      const { rerender } = render(<Slider label="Price" defaultValue={40} />);

      rerender(<Slider label="Price" defaultValue={[20, 80]} />);

      expect(sliderValues()).toEqual(["40"]);
    });

    test.each([
      {
        initial: 20,
        nextDefault: 40,
        incompatible: [20, 80],
        firstName: "Price",
        edited: ["21"],
        reset: ["40"],
      },
      {
        initial: [20, 80],
        nextDefault: [30, 70],
        incompatible: [20, 50, 80],
        firstName: "Price 1 of 2",
        edited: ["21", "80"],
        reset: ["30", "70"],
      },
    ])(
      "uses the last compatible default when a form resets $firstName",
      async ({
        initial,
        nextDefault,
        incompatible,
        firstName,
        edited,
        reset,
      }) => {
        const changes: unknown[] = [];
        const price = (defaultValue?: number | number[]) => (
          <form>
            <Slider
              label="Price"
              name="price"
              defaultValue={defaultValue}
              onValueChange={(value, details) =>
                changes.push([value, details.reason])
              }
            />
          </form>
        );
        const { rerender } = render(price(initial));
        const first = screen.getByRole<HTMLInputElement>("slider", {
          name: firstName,
        });
        const form = first.form!;
        first.focus();
        await act(async () => {
          fireEvent.keyDown(first, { key: "ArrowRight" });
        });

        for (const next of [nextDefault, undefined, [], incompatible]) {
          rerender(price(next));
          expect(screen.getByRole("slider", { name: firstName })).toBe(first);
          expect(document.activeElement).toBe(first);
          expect(sliderValues()).toEqual(edited);
          expect(new FormData(form).getAll("price")).toEqual([
            edited.join("/"),
          ]);
        }

        await act(async () => {
          form.reset();
        });
        await waitFor(() => expect(sliderValues()).toEqual(reset));
        expect(new FormData(form).getAll("price")).toEqual([reset.join("/")]);
        expect(changes.at(-1)).toEqual([nextDefault, "reset"]);
      },
    );

    test("uses the new default after an empty array value resets the slider", () => {
      const { rerender } = render(
        <Slider label="Price" value={[20, 80]} onValueChange={() => {}} />,
      );

      rerender(
        <Slider
          label="Price"
          value={[]}
          defaultValue={[10, 50]}
          onValueChange={() => {}}
        />,
      );

      expect(sliderValues()).toEqual(["10", "50"]);
    });
  });

  describe("when an empty array replaces a value", () => {
    function thumbValues() {
      return screen
        .getAllByRole("slider")
        .map((thumb) => (thumb as HTMLInputElement).value);
    }

    test("resets a range to one default thumb", async () => {
      const values: (number | number[])[] = [];
      const onValueChange = (value: number | number[]) => values.push(value);
      const { container, rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          onValueChange={onValueChange}
          showValue
        />,
      );
      expect(thumbValues()).toEqual(["20", "80"]);

      rerender(
        <Slider
          label="Price"
          value={[]}
          onValueChange={onValueChange}
          showValue
        />,
      );

      expectOneDefaultThumb(container);
      expect(container.querySelector(".dui-slider-value")?.textContent).toBe(
        "0",
      );

      await act(async () => {
        fireEvent.keyDown(screen.getByRole("slider", { name: "Price" }), {
          key: "ArrowRight",
        });
      });
      expect(values).toEqual([1]);
    });

    test("resets to min", () => {
      const { rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          min={10}
          onValueChange={() => {}}
        />,
      );

      rerender(
        <Slider label="Price" value={[]} min={10} onValueChange={() => {}} />,
      );

      expect(thumbValues()).toEqual(["10"]);
    });

    test("resets to defaultValue", () => {
      const { rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          defaultValue={40}
          onValueChange={() => {}}
        />,
      );

      rerender(
        <Slider
          label="Price"
          value={[]}
          defaultValue={40}
          onValueChange={() => {}}
        />,
      );

      expect(thumbValues()).toEqual(["40"]);
    });

    test("resets a number value to 0", () => {
      const { rerender } = render(
        <Slider label="Price" value={40} onValueChange={() => {}} />,
      );
      expect(thumbValues()).toEqual(["40"]);

      rerender(<Slider label="Price" value={[]} onValueChange={() => {}} />);

      expect(thumbValues()).toEqual(["0"]);
    });

    test("shows a range again after the empty array", () => {
      const { rerender } = render(
        <Slider label="Price" value={[20, 80]} onValueChange={() => {}} />,
      );
      rerender(<Slider label="Price" value={[]} onValueChange={() => {}} />);
      expect(thumbValues()).toEqual(["0"]);

      rerender(
        <Slider label="Price" value={[20, 80]} onValueChange={() => {}} />,
      );

      expect(thumbValues()).toEqual(["20", "80"]);
    });

    test("shows one thumb again after a one-value array", () => {
      const { rerender } = render(
        <Slider label="Price" value={[20, 80]} onValueChange={() => {}} />,
      );
      rerender(<Slider label="Price" value={[]} onValueChange={() => {}} />);

      rerender(<Slider label="Price" value={[20]} onValueChange={() => {}} />);

      expect(thumbValues()).toEqual(["20"]);
    });

    test("keeps an uncontrolled slider position across an empty array defaultValue", async () => {
      const { rerender } = render(<Slider label="Price" defaultValue={40} />);
      await act(async () => {
        fireEvent.keyDown(screen.getByRole("slider", { name: "Price" }), {
          key: "ArrowRight",
        });
      });
      expect(thumbValues()).toEqual(["41"]);

      rerender(<Slider label="Price" defaultValue={[]} />);

      expect(thumbValues()).toEqual(["41"]);
    });
  });

  test.each([
    {
      scenario: "a lower space",
      thumbLabels: [" ", " Maximum price "],
      fallbackName: "Price 1 of 2",
      explicitName: "Maximum price",
    },
    {
      scenario: "an upper tab and newline",
      thumbLabels: [" Minimum price ", "\t\n"],
      fallbackName: "Price 2 of 2",
      explicitName: "Minimum price",
    },
    {
      scenario: "an empty upper label",
      thumbLabels: [" Minimum price ", ""],
      fallbackName: "Price 2 of 2",
      explicitName: "Minimum price",
    },
    {
      scenario: "an omitted upper label",
      thumbLabels: [" Minimum price "],
      fallbackName: "Price 2 of 2",
      explicitName: "Minimum price",
    },
  ])(
    "names a range thumb with the positional fallback for $scenario",
    ({ thumbLabels, fallbackName, explicitName }) => {
      const { container } = render(
        <Slider
          label={<span>Price</span>}
          defaultValue={[20, 80]}
          thumbLabels={thumbLabels}
        />,
      );

      const group = screen.getByRole("group", { name: "Price" });
      const fallback = screen.getByRole("slider", { name: fallbackName });
      expect(fallback.hasAttribute("aria-label")).toBe(false);
      expect(
        fallback
          .getAttribute("aria-labelledby")
          ?.split(" ")
          .map((id) => document.getElementById(id)),
      ).toEqual([
        container.querySelector("label"),
        screen.getByText(fallbackName.slice("Price ".length)),
      ]);

      const explicit = screen.getByRole("slider", { name: explicitName });
      expect(explicit.getAttribute("aria-label")).toBe(` ${explicitName} `);
      expect(explicit.hasAttribute("aria-labelledby")).toBe(false);
      expect(group.contains(fallback)).toBe(true);
      expect(group.contains(explicit)).toBe(true);
    },
  );

  test("keeps naming each thumb of a range by thumbLabels", () => {
    render(
      <Slider
        label="Price"
        value={[20, 80]}
        onValueChange={() => {}}
        thumbLabels={["Minimum price", "Maximum price"]}
      />,
    );

    expect(screen.getAllByRole("slider").length).toBe(2);
    expect(screen.getByRole("slider", { name: "Minimum price" })).toBeTruthy();
    expect(screen.getByRole("slider", { name: "Maximum price" })).toBeTruthy();
  });

  test.each(EMPTY_DESCRIPTIONS)(
    "renders a hidden empty description element for %s",
    async (_name, description) => {
      const { container } = render(
        <Slider label="Volume" defaultValue={40} description={description} />,
      );
      await act(async () => {});

      expectHiddenEmptyDescription(container);
    },
  );

  test("references a description that is the number 0 or non-empty", async () => {
    for (const description of [0, "Help text"]) {
      const { container, unmount } = render(
        <Slider label="Volume" defaultValue={40} description={description} />,
      );
      await act(async () => {});

      const element = container.querySelector(".dui-text-field-description");
      expect(element?.hasAttribute("hidden")).toBe(false);
      expect(element?.textContent).toBe(String(description));
      expectInputReferencesDescription(screen.getByRole("slider"), element);
      unmount();
    }
  });

  test("references a range description from the group and hides empty ones", async () => {
    const empty = render(
      <Slider label="Price" defaultValue={[20, 80]} description="" />,
    );
    await act(async () => {});
    expectHiddenEmptyDescription(empty.container);
    empty.unmount();

    render(
      <Slider label="Price" defaultValue={[20, 80]} description="Per night" />,
    );
    await act(async () => {});

    const group = screen.getByRole("group", { name: "Price" });
    const description = screen.getByText("Per night");
    expect(description.id).toBeTruthy();
    expect(group.getAttribute("aria-describedby")).toBe(description.id);
  });
});

describe("NumberInput", () => {
  test("sizes the control and buttons from the group, not the SDK", () => {
    // The SDK stylesheet fixes these parts at 32px; they must follow the
    // 44px group instead.
    const control = block(".dui-number-input-control");
    expect(control).toMatch(/height: auto;/);
    expect(control).toContain("margin-inline: 0;");
    expect(block(".dui-number-input-button")).toMatch(/height: auto;/);
    // height: auto only fills the 44px group when the group stretches its
    // parts across the cross axis.
    expect(block(".dui-number-input-group")).toContain("align-items: stretch;");
  });

  test("keeps the group as wide as its parts inside a flex root", () => {
    // The SDK stylesheet makes the root a column flex container, which
    // stretches a group without align-self across the whole field.
    expect(block(".dui-number-input-group")).toContain(
      "align-self: flex-start;",
    );
  });

  test("steps the value with its buttons", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={1}
        min={1}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Tickets" });
    expect((input as HTMLInputElement).value).toBe("1");
    const increase = screen.getByRole("button", { name: "Increase" });
    const decrease = screen.getByRole("button", { name: "Decrease" });
    expect(decrease.hasAttribute("data-disabled")).toBe(true);

    await act(async () => {
      fireEvent.click(increase);
    });
    expect(values).toEqual([2]);
  });

  test("steps back to the minimum with a zero-detail Decrease click", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={1}
        min={1}
        max={3}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Tickets" });
    const increase = screen.getByRole("button", { name: "Increase" });
    const decrease = screen.getByRole("button", { name: "Decrease" });
    expect(decrease.hasAttribute("data-disabled")).toBe(true);

    await act(async () => {
      fireEvent.click(increase);
    });
    expect(values).toEqual([2]);
    expect(decrease.hasAttribute("data-disabled")).toBe(false);

    // fireEvent.click dispatches a click event whose detail is 0, the shape of
    // a keyboard-activated or assistive-technology click.
    await act(async () => {
      fireEvent.click(decrease);
    });
    expect(values).toEqual([2, 1]);
    expect((input as HTMLInputElement).value).toBe("1");
    expect(decrease.hasAttribute("data-disabled")).toBe(true);
  });

  test("keeps exact step offsets for 16-digit values with a step above one", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={2000000000000004}
        min={0}
        max={2000000000000040}
        step={2}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Increase" }));
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Decrease" }));
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Decrease" }));
    });
    expect(values).toEqual([
      2000000000000006, 2000000000000004, 2000000000000002,
    ]);
  });

  test("steps by one across the full signed safe-integer range", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const increase = screen.getByRole("button", { name: "Increase" });
    const decrease = screen.getByRole("button", { name: "Decrease" });
    await act(async () => fireEvent.click(increase));
    await act(async () => fireEvent.click(increase));
    await act(async () => fireEvent.click(decrease));
    await act(async () => fireEvent.click(decrease));
    await act(async () => fireEvent.click(decrease));
    expect(values).toEqual([1, 2, 1, 0, -1]);
  });

  test("steps with the arrow keys across the full signed safe-integer range", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Tickets" });
    await act(async () => fireEvent.keyDown(input, { key: "ArrowUp" }));
    await act(async () => fireEvent.keyDown(input, { key: "ArrowUp" }));
    await act(async () => fireEvent.keyDown(input, { key: "ArrowDown" }));
    expect(values).toEqual([1, 2, 1]);
  });

  test("reaches the safe-integer maximum without overshooting it", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={Number.MAX_SAFE_INTEGER - 1}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const increase = screen.getByRole("button", { name: "Increase" });
    await act(async () => fireEvent.click(increase));
    expect(values).toEqual([Number.MAX_SAFE_INTEGER]);
    expect(increase.hasAttribute("data-disabled")).toBe(true);
  });

  test("steps to an exact maximum beyond the safe-integer range", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={9007199254740990}
        min={0}
        max={9007199254740992}
        step={2}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Increase" })),
    );
    expect(values).toEqual([9007199254740992]);
  });

  test("does not step backward past the safe-integer limit without a maximum", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={9007199254740981}
        min={Number.MIN_SAFE_INTEGER}
        step={13}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Increase" })),
    );
    expect(values.length).toBe(1);
    expect(values[0]).toBeGreaterThanOrEqual(9007199254740981);
  });

  test("keeps Increase available at zero when the maximum is one", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={1}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const increase = screen.getByRole("button", { name: "Increase" });
    expect(increase.hasAttribute("data-disabled")).toBe(false);
    await act(async () => fireEvent.click(increase));
    expect(values).toEqual([1]);
  });

  test("keeps a typed safe integer on the unit grid after Enter and blur", async () => {
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        locale="en-US"
      />,
    );

    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () =>
      fireEvent.input(input, { target: { value: "9007199254740990" } }),
    );
    await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe("9,007,199,254,740,990");
  });

  test("still cleans up fractional step offsets", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0.2}
        min={0}
        step={0.1}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Increase" }));
    });
    expect(values).toEqual([0.3]);
  });

  test("marks the field invalid and shows the error message", () => {
    render(<NumberInput label="Tickets" error="Choose at least one." />);

    expect(screen.getByText("Choose at least one.")).toBeTruthy();
    expect(
      screen
        .getByRole("textbox", { name: "Tickets" })
        .getAttribute("aria-invalid"),
    ).toBe("true");
  });

  test.each([
    { lang: "x-project", browser: "en-US", locale: undefined, value: "1.5" },
    { lang: "i-default", browser: "en-US", locale: undefined, value: "1.5" },
    { lang: "x-project", browser: "de-DE", locale: undefined, value: "1,5" },
    {
      lang: "i-default",
      browser: "i-default",
      locale: undefined,
      value: "1.5",
    },
    { lang: "de-DE", browser: "en-US", locale: undefined, value: "1,5" },
    { lang: "en-US", browser: "de-DE", locale: undefined, value: "1.5" },
    { lang: "x-project", browser: "en-US", locale: "de-DE", value: "1,5" },
    { lang: "en-US", browser: "en-US", locale: "de-DE", value: "1,5" },
  ])(
    "preserves $value through Enter and blur with lang=$lang, browser=$browser and locale=$locale",
    async ({ lang, browser, locale, value }) => {
      using languages = rs.spyOn(navigator, "languages", "get");
      languages.mockReturnValue([browser]);
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <div lang={lang}>
          <NumberInput
            label="Amount"
            defaultValue={4}
            locale={locale}
            draftRef={draftRef}
            onValueCommit={onValueCommit}
          />
        </div>,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      const windowError = rs.fn();
      window.addEventListener("error", windowError);
      try {
        await act(async () => fireEvent.input(input, { target: { value } }));
        expect(draftRef.current?.hasFraction()).toBe(true);

        await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
        expect(input.value).toBe(value);

        await act(async () => fireEvent.blur(input));
        expect(input.value).toBe(value);
        expect(onValueCommit).not.toHaveBeenCalled();
        expect(windowError).not.toHaveBeenCalled();
      } finally {
        window.removeEventListener("error", windowError);
      }
    },
  );

  test.each([
    { value: "\u0663", invalid: false },
    { value: "\u0663.\u0665", invalid: true },
    { value: "\u0661\u0661", invalid: true },
    { value: "\u0660", invalid: true },
  ])(
    "validates the draft $value with the Arabic-Indic numbering system (invalid: $invalid)",
    async ({ value, invalid }) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          locale="en"
          format={{ numberingSystem: "arab" }}
          min={1}
          max={10}
          defaultValue={5}
          draftRef={draftRef}
          validateDraftBounds
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.isInvalid()).toBe(invalid);

      await act(async () => fireEvent.blur(input));
      if (invalid) {
        expect(input.value).toBe(value);
        expect(onValueCommit).not.toHaveBeenCalled();
      } else {
        expect(onValueCommit).toHaveBeenCalledTimes(1);
        expect(onValueCommit.mock.calls[0]?.[0]).toBe(3);
        expect(input.value).toBe(value);
      }
    },
  );

  test.each([
    { value: `1.${"9".repeat(309)}`, fraction: true },
    { value: `1.${"0".repeat(309)}`, fraction: false },
    { value: `1.${"0".repeat(309)}1`, fraction: true },
    { value: "12", fraction: false },
  ])(
    "reports fraction=$fraction for a long draft",
    async ({ value, fraction }) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          locale="en-US"
          defaultValue={4}
          draftRef={draftRef}
          validateDraftBounds
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(fraction);
      expect(draftRef.current?.isInvalid()).toBe(fraction);

      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      await act(async () => fireEvent.blur(input));
      if (fraction) {
        expect(input.value).toBe(value);
        expect(onValueCommit).not.toHaveBeenCalled();
      }
    },
  );

  test.each([
    { action: "Enter", value: "2", committed: 2 },
    { action: "blur", value: "2", committed: 2 },
    { action: "Enter", value: "", committed: null },
    { action: "blur", value: "", committed: null },
  ])(
    "commits $value as $committed on $action under an unusable language tag",
    async ({ action, value, committed }) => {
      using languages = rs.spyOn(navigator, "languages", "get");
      languages.mockReturnValue(["en-US"]);
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <div lang="i-default">
          <NumberInput
            label="Amount"
            defaultValue={4}
            draftRef={draftRef}
            onValueCommit={onValueCommit}
          />
        </div>,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(false);

      await act(async () => {
        if (action === "Enter") {
          fireEvent.keyDown(input, { key: "Enter" });
        } else {
          fireEvent.blur(input);
        }
      });

      expect(input.value).toBe(value);
      expect(onValueCommit).toHaveBeenCalledExactlyOnceWith(
        committed,
        expect.anything(),
      );
    },
  );

  test.each(
    [
      { locale: "fr-FR", value: "1024.0000000000000001" },
      { locale: "ar-EG", value: "1024.0000000000000001" },
      { locale: "fr-FR", value: "1024,0000000000000001" },
      { locale: "fr-FR", value: `${"9".repeat(309)}.5` },
      { locale: "fr-FR", value: `${"9".repeat(309)},5` },
      { locale: "ar-EG", value: "١٠٢٤٫٠٠٠٠٠٠٠٠٠٠٠٠٠٠٠١" },
      { locale: "fr-FR", value: "1024.000", committed: 1024 },
      { locale: "de-DE", value: "1.024", committed: 1024 },
    ].flatMap((draft) =>
      (["Enter", "blur"] as const).map((action) => ({ ...draft, action })),
    ),
  )(
    "handles $value in $locale on $action",
    async ({ action, locale, value, committed }) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          defaultValue={1}
          step={1}
          locale={locale}
          draftRef={draftRef}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(committed === undefined);

      await act(async () => {
        if (action === "Enter") {
          fireEvent.keyDown(input, { key: "Enter" });
        } else {
          fireEvent.blur(input);
        }
      });

      if (committed === undefined) {
        expect(input.value).toBe(value);
        expect(draftRef.current?.hasFraction()).toBe(true);
        expect(draftRef.current?.isInvalid()).toBe(true);
        expect(onValueCommit).not.toHaveBeenCalled();
      } else {
        expect(input.value).toBe(
          new Intl.NumberFormat(locale).format(committed),
        );
        expect(draftRef.current?.hasFraction()).toBe(false);
        expect(onValueCommit).toHaveBeenCalledExactlyOnceWith(
          committed,
          expect.anything(),
        );
      }
    },
  );

  test.each(["Enter", "blur"] as const)(
    "reports no fraction for a long draft with several dots on %s",
    async (action) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          defaultValue={1}
          step={1}
          locale="fr-FR"
          draftRef={draftRef}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      const value = `${"9".repeat(309)}.5.5`;
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(false);
      expect(draftRef.current?.isInvalid()).toBe(false);

      await act(async () => {
        if (action === "Enter") {
          fireEvent.keyDown(input, { key: "Enter" });
        } else {
          fireEvent.blur(input);
        }
      });
      expect(draftRef.current?.hasFraction()).toBe(false);
    },
  );

  test("checks drafts against the current maximum without replacing the input", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const onDraftChange = rs.fn();
    const field = (max: number) => (
      <NumberInput
        label="Tickets"
        defaultValue={3}
        min={1}
        max={max}
        draftRef={draftRef}
        validateDraftBounds
        onDraftChange={onDraftChange}
      />
    );
    const { rerender } = render(field(10));
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () => input.focus());
    rerender(field(5));
    expect(screen.getByRole("textbox", { name: "Tickets" })).toBe(input);
    expect(document.activeElement).toBe(input);
    expect(onDraftChange).not.toHaveBeenCalled();

    await act(async () => fireEvent.input(input, { target: { value: "7" } }));
    expect(onDraftChange).toHaveBeenLastCalledWith(true);
    expect(draftRef.current?.isInvalid()).toBe(true);
    await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
    expect(input.value).toBe("7");
    // Still focused, so the explicit blur below runs the blur handler.
    expect(document.activeElement).toBe(input);
    const onBlur = rs.fn();
    input.addEventListener("blur", onBlur);
    await act(async () => input.blur());
    expect(onBlur).toHaveBeenCalledTimes(1);
    expect(input.value).toBe("7");

    for (const value of ["5", ""]) {
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(onDraftChange).toHaveBeenLastCalledWith(false);
      expect(draftRef.current?.isInvalid()).toBe(false);
    }
    expect(onDraftChange.mock.calls).toEqual([[true], [false], [false]]);
  });

  test("updates bounds validation independently of below-minimum preservation", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const onDraftChange = rs.fn();
    const field = (validateDraftBounds: boolean, min = 2, locale = "en-US") => (
      <NumberInput
        label="Tickets"
        defaultValue={3}
        min={min}
        max={5}
        locale={locale}
        draftRef={draftRef}
        preserveBelowMin
        validateDraftBounds={validateDraftBounds}
        onDraftChange={onDraftChange}
      />
    );
    const { rerender } = render(field(false));
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () => input.focus());

    const check = async (value: string, invalid: boolean) => {
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(onDraftChange).toHaveBeenLastCalledWith(invalid);
      expect(draftRef.current?.isInvalid()).toBe(invalid);
    };

    await check("7", false);
    rerender(field(true));
    expect(document.activeElement).toBe(input);
    expect(onDraftChange).toHaveBeenCalledTimes(1);
    expect(draftRef.current?.isInvalid()).toBe(true);
    await check("1", true);
    rerender(field(true, 1));
    expect(draftRef.current?.isInvalid()).toBe(false);
    await check("2", false);
    rerender(field(false, 2, "de-DE"));
    await check("2,5", true);
    expect(draftRef.current?.hasFraction()).toBe(true);
    await check("7", false);
    await check("1", false);
    expect(draftRef.current?.valueBelowMin()).toBe(1);
    await act(async () => input.blur());
    expect(input.value).toBe("1");
    expect(onDraftChange.mock.calls).toEqual([
      [false],
      [true],
      [false],
      [true],
      [false],
      [false],
    ]);
  });

  test("keeps zero and negative drafts below the minimum in zero mode", async () => {
    const draftRef = createRef<NumberInputDraft>();
    render(
      <NumberInput
        label="Memory"
        defaultValue={512}
        min={256}
        draftRef={draftRef}
        preserveBelowMin="zero"
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Memory",
    });
    for (const [draft, kept] of [
      ["0", 0],
      ["-300", -300],
      ["-1", -1],
      ["100", null],
      ["300", null],
    ] as const) {
      await act(async () =>
        fireEvent.input(input, { target: { value: draft } }),
      );
      expect(draftRef.current?.valueBelowMin(), draft).toBe(kept);
      await act(async () => fireEvent.blur(input));
      expect(input.value, draft).toBe(
        kept === null ? (draft === "100" ? "256" : "300") : draft,
      );
    }
  });

  test("lets a typed minus sign reach a zero-mode field with a nonnegative minimum", async () => {
    const draftRef = createRef<NumberInputDraft>();
    render(
      <NumberInput
        label="Memory"
        defaultValue={512}
        min={256}
        draftRef={draftRef}
        preserveBelowMin="zero"
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Memory",
    });
    await act(async () => {
      input.focus();
      input.setSelectionRange(0, input.value.length);
    });
    for (const char of ["-", "3", "0", "0"]) {
      const event = new InputEvent("beforeinput", {
        data: char,
        inputType: "insertText",
        bubbles: true,
        cancelable: true,
      });
      await act(async () => {
        // A canceled beforeinput means the browser would not insert the
        // character, so the fixture must not synthesize the insertion.
        if (!input.dispatchEvent(event)) {
          return;
        }
        const start = input.selectionStart ?? input.value.length;
        const end = input.selectionEnd ?? start;
        const next =
          input.value.slice(0, start) + char + input.value.slice(end);
        fireEvent.input(input, { target: { value: next } });
        input.setSelectionRange(next.length, next.length);
      });
    }
    expect(input.value).toBe("-300");
    expect(draftRef.current?.valueBelowMin()).toBe(-300);
  });

  test("preserves drafts outside the bounds only when bounds validation is enabled", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const { rerender } = render(
      <NumberInput
        label="Tickets"
        defaultValue={5}
        min={1}
        draftRef={draftRef}
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () => fireEvent.input(input, { target: { value: "0" } }));
    expect(draftRef.current?.isInvalid()).toBe(false);
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe("1");

    rerender(
      <NumberInput
        label="Tickets"
        defaultValue={5}
        min={1}
        draftRef={draftRef}
        validateDraftBounds
      />,
    );
    await act(async () => fireEvent.input(input, { target: { value: "0" } }));
    expect(draftRef.current?.isInvalid()).toBe(true);
    await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe("0");
    await act(async () => fireEvent.input(input, { target: { value: "" } }));
    expect(draftRef.current?.isInvalid()).toBe(false);
  });

  describe("typed minus sign at a nonnegative minimum with bounds validation", () => {
    // Type each character the way a browser does: a cancelable `beforeinput`
    // first, then the input event only when nothing canceled the insertion.
    const typeText = async (input: HTMLInputElement, text: string) => {
      await act(async () => {
        input.focus();
        input.setSelectionRange(0, input.value.length);
      });
      for (const char of text) {
        await act(async () => {
          const event = new InputEvent("beforeinput", {
            data: char,
            inputType: "insertText",
            bubbles: true,
            cancelable: true,
          });
          input.dispatchEvent(event);
          if (event.defaultPrevented) return;
          const start = input.selectionStart ?? input.value.length;
          const end = input.selectionEnd ?? start;
          const next =
            input.value.slice(0, start) + char + input.value.slice(end);
          fireEvent.input(input, { target: { value: next } });
          input.setSelectionRange(next.length, next.length);
        });
      }
    };

    test("keeps a negative draft without a draft ref and reports it invalid", async () => {
      const onDraftChange = rs.fn();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Tickets"
          min={0}
          locale="en-US"
          validateDraftBounds
          onDraftChange={onDraftChange}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Tickets",
      });
      await typeText(input, "-1");
      expect(input.value).toBe("-1");
      expect(onDraftChange).toHaveBeenLastCalledWith(true);
      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      expect(input.value).toBe("-1");
      await act(async () => input.blur());
      expect(input.value).toBe("-1");
      expect(onDraftChange).toHaveBeenLastCalledWith(true);
      expect(onValueCommit).not.toHaveBeenCalled();
    });

    test("still commits a valid positive draft without a draft ref", async () => {
      const onDraftChange = rs.fn();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Tickets"
          min={0}
          locale="en-US"
          validateDraftBounds
          onDraftChange={onDraftChange}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Tickets",
      });
      await typeText(input, "12");
      expect(input.value).toBe("12");
      expect(onDraftChange).toHaveBeenLastCalledWith(false);
      await act(async () => input.blur());
      expect(input.value).toBe("12");
      expect(onValueCommit).toHaveBeenLastCalledWith(12, expect.anything());
    });

    test("keeps the negative draft with a draft ref as before", async () => {
      const draftRef = createRef<NumberInputDraft>();
      render(
        <NumberInput
          label="Tickets"
          min={0}
          locale="en-US"
          validateDraftBounds
          draftRef={draftRef}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Tickets",
      });
      await typeText(input, "-1");
      expect(input.value).toBe("-1");
      expect(draftRef.current?.isInvalid()).toBe(true);
      await act(async () => input.blur());
      expect(input.value).toBe("-1");
    });

    test.each([
      { name: "max-only validation", props: { validateDraftBounds: "max" } },
      { name: "an ordinary input", props: {} },
    ] as const)(
      "drops the minus sign for $name without a draft ref",
      async ({ props }) => {
        render(
          <NumberInput
            label="Tickets"
            min={0}
            locale="en-US"
            onDraftChange={rs.fn()}
            {...props}
          />,
        );
        const input = screen.getByRole<HTMLInputElement>("textbox", {
          name: "Tickets",
        });
        await typeText(input, "-1");
        expect(input.value).toBe("1");
      },
    );
  });

  test.each([
    { text: "0", outside: 0, displayed: "0" },
    { text: "169", outside: 169, displayed: "169" },
    { text: "168.5", outside: null, displayed: "168" },
    { text: "9".repeat(309), outside: Infinity, displayed: "9".repeat(309) },
    {
      text: "-" + "9".repeat(309),
      outside: -Infinity,
      displayed: "-" + "9".repeat(309),
    },
  ])(
    "reads $text as $outside and displays $displayed after Enter and blur",
    async ({ text, outside, displayed }) => {
      const boundsDraft = createRef<NumberInputIntegerBoundsDraft>();
      render(
        <NumberInput
          label="Hours"
          defaultValue={24}
          min={1}
          max={168}
          integerBoundsDraftRef={boundsDraft}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Hours",
      });
      await act(async () =>
        fireEvent.input(input, { target: { value: text } }),
      );
      expect(boundsDraft.current?.valueOutsideBounds()).toBe(outside);
      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      await act(async () => fireEvent.blur(input));
      expect(input.value).toBe(displayed);
    },
  );

  test.each(["help", "a b"])(
    "puts a caller aria-describedby %j before the description id on the input",
    async (callerIds) => {
      const { container } = render(
        <NumberInput
          label="Tickets"
          description="Help text"
          aria-describedby={callerIds}
        />,
      );
      await act(async () => {});

      const description = container.querySelector(
        ".dui-text-field-description",
      );
      expect(description?.id).toBeTruthy();
      expect(
        container.querySelector("input")?.getAttribute("aria-describedby"),
      ).toBe(`${callerIds} ${description?.id}`);
      expect(
        container
          .querySelector("[data-slot=number-input]")
          ?.hasAttribute("aria-describedby"),
      ).toBe(false);
    },
  );

  test("keeps a caller aria-describedby first when there is no description", async () => {
    const { container } = render(
      <NumberInput label="Tickets" aria-describedby="help" />,
    );
    await act(async () => {});

    // An empty hidden description element is always rendered and registered.
    const hidden = container.querySelector(".dui-text-field-description");
    expect(hidden?.id).toBeTruthy();
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(`help ${hidden?.id}`);
  });

  test("adds no empty token for an empty caller aria-describedby", async () => {
    const { container } = render(
      <NumberInput
        label="Tickets"
        description="Help text"
        aria-describedby=""
      />,
    );
    await act(async () => {});

    const description = container.querySelector(".dui-text-field-description");
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(description?.id);
  });

  test("puts a caller aria-label and aria-labelledby on the input, not the root", async () => {
    const { container } = render(
      <>
        <span id="x">Caller label target</span>
        <NumberInput
          label="Tickets"
          aria-label="Pass code"
          aria-labelledby="x"
        />
      </>,
    );
    await act(async () => {});

    const input = container.querySelector("input");
    expect(input?.getAttribute("aria-label")).toBe("Pass code");
    // The SDK may append its own label ID, so require "x" as a whole
    // whitespace-delimited token instead of a substring such as "x-other".
    expect(input?.getAttribute("aria-labelledby")?.split(/\s+/)).toContain("x");
    expect(screen.getByRole("textbox", { name: /Caller label target/ })).toBe(
      input,
    );
    const root = container.querySelector("[data-slot=number-input]");
    expect(root?.hasAttribute("aria-label")).toBe(false);
    expect(root?.hasAttribute("aria-labelledby")).toBe(false);
    expect(root?.hasAttribute("aria-describedby")).toBe(false);
  });

  describe("form association", () => {
    // The visible control enforces `required`, so it must have the form owner
    // too. The hidden input of the SDK serializes the value under `name`.
    const submitted = (form: HTMLFormElement) => {
      const submits: string[] = [];
      form.addEventListener("submit", (event) => {
        event.preventDefault();
        submits.push(String(new FormData(form).get("amount")));
      });
      return submits;
    };

    test.each([
      ["empty", null, false],
      ["filled", 5, true],
    ])(
      "validates a required field with an external form: %s",
      async (_name, defaultValue, valid) => {
        const { container } = render(
          <>
            <form id="external-form" />
            <NumberInput
              label="Amount"
              name="amount"
              form="external-form"
              required
              defaultValue={defaultValue}
            />
          </>,
        );
        await act(async () => {});

        const form = container.querySelector("form") as HTMLFormElement;
        const input = screen.getByRole("textbox", {
          name: "Amount",
        }) as HTMLInputElement;
        expect(input.form).toBe(form);
        expect(input.getAttribute("form")).toBe("external-form");
        expect(input.hasAttribute("name")).toBe(false);
        expect(form.checkValidity()).toBe(valid);

        const submits = submitted(form);
        form.requestSubmit();
        expect(submits).toEqual(valid ? ["5"] : []);

        // The hidden input keeps the association and is the only entry.
        const hidden = container.querySelector(
          "input[type=hidden]",
        ) as HTMLInputElement;
        expect(hidden.form).toBe(form);
        expect(Array.from(new FormData(form).keys())).toEqual(["amount"]);
      },
    );

    test.each([
      ["empty", null, false],
      ["filled", 5, true],
    ])(
      "validates a required field inside its form: %s",
      async (_name, defaultValue, valid) => {
        const { container } = render(
          <form>
            <NumberInput
              label="Amount"
              name="amount"
              required
              defaultValue={defaultValue}
            />
          </form>,
        );
        await act(async () => {});

        const form = container.querySelector("form") as HTMLFormElement;
        const input = screen.getByRole("textbox", { name: "Amount" });
        expect(input.hasAttribute("form")).toBe(false);
        expect(form.checkValidity()).toBe(valid);

        const submits = submitted(form);
        form.requestSubmit();
        expect(submits).toEqual(valid ? ["5"] : []);
      },
    );

    test("renders the form attribute on the control in server markup", () => {
      const html = renderToString(
        <NumberInput label="Amount" name="amount" form="external-form" />,
      );
      const document = new DOMParser().parseFromString(html, "text/html");
      expect(
        document.querySelector("input[type=text]")?.getAttribute("form"),
      ).toBe("external-form");
      expect(
        document.querySelector("input[type=hidden]")?.getAttribute("form"),
      ).toBe("external-form");
    });
  });

  describe("inputMode", () => {
    const parse = (html: string) =>
      new DOMParser().parseFromString(html, "text/html");

    test("puts a caller inputMode on the input, not the root, in server markup", () => {
      const document = parse(
        renderToString(<NumberInput label="Amount" inputMode="text" />),
      );
      expect(
        document.querySelector("input[type=text]")?.getAttribute("inputmode"),
      ).toBe("text");
      expect(
        document
          .querySelector("[data-slot=number-input]")
          ?.hasAttribute("inputmode"),
      ).toBe(false);
    });

    test("puts a caller inputMode on the input, not the root, after mount", async () => {
      const { container } = render(
        <NumberInput label="Amount" inputMode="text" min={0} />,
      );
      await act(async () => {});

      expect(container.querySelector("input")?.getAttribute("inputmode")).toBe(
        "text",
      );
      expect(
        container
          .querySelector("[data-slot=number-input]")
          ?.hasAttribute("inputmode"),
      ).toBe(false);
    });

    test("keeps the generated inputmode without a caller inputMode", async () => {
      const server = parse(renderToString(<NumberInput label="Amount" />));
      expect(
        server.querySelector("input[type=text]")?.getAttribute("inputmode"),
      ).toBe("numeric");

      const { container } = render(<NumberInput label="Amount" />);
      await act(async () => {});
      expect(container.querySelector("input")?.getAttribute("inputmode")).toBe(
        "numeric",
      );
    });

    test("keeps draft validation with a caller inputMode", async () => {
      const draftRef = createRef<NumberInputDraft>();
      render(
        <NumberInput
          label="Amount"
          inputMode="text"
          min={1}
          validateDraftBounds
          draftRef={draftRef}
        />,
      );
      await act(async () => {});

      const input = screen.getByRole("textbox", {
        name: "Amount",
      }) as HTMLInputElement;
      expect(input.getAttribute("inputmode")).toBe("text");
      await act(async () => {
        fireEvent.input(input, { target: { value: "-1" } });
      });
      expect(draftRef.current?.isInvalid()).toBe(true);
    });
  });

  test.each(EMPTY_DESCRIPTIONS)(
    "renders a hidden empty description element for %s",
    async (_name, description) => {
      const { container } = render(
        <NumberInput label="Tickets" description={description} />,
      );
      await act(async () => {});

      expectHiddenEmptyDescription(container);
    },
  );

  test("references a description that is the number 0 or non-empty", async () => {
    for (const description of [0, "Help text"]) {
      const { container, unmount } = render(
        <NumberInput label="Tickets" description={description} />,
      );
      await act(async () => {});

      const element = container.querySelector(".dui-text-field-description");
      expect(element?.textContent).toBe(String(description));
      expect(element?.hasAttribute("hidden")).toBe(false);
      expectInputReferencesDescription(screen.getByRole("textbox"), element);
      unmount();
    }
  });
});

describe("PasswordInput", () => {
  // happy-dom computes no layout, so this checks the stylesheet source. The row
  // is a flex box that mirrors in right-to-left text, so its padding must be
  // logical: 14px on the input side and 4px on the toggle side.
  // Every padding declaration of the rule, so a competing one fails.
  function expectLogicalPadding(rule: string) {
    expect(
      parseDeclarations(rule)
        .filter(({ property }) => PADDING_PARTS.test(property))
        .map(({ property, value }) => `${property}: ${value}`)
        .sort(),
    ).toEqual(["padding-block: 0", "padding-inline: 14px 4px"]);
  }

  test("pads the row with logical properties", () => {
    expectLogicalPadding(block(".dui-password-input"));
    expectLogicalPadding("padding-block : 0; padding-inline :14px 4px;");
  });

  test.each([
    "padding-block: 0; padding-inline: 14px 4px; padding : 0 4px 0 14px;",
    "padding-block: 0 8px; padding-inline: 14px 4px;",
    "padding-block: 0; --padding-inline: 14px 4px;",
  ])("rejects the padding rule %j", (rule) => {
    expect(() => expectLogicalPadding(rule)).toThrow();
  });

  test.each(["help", "a b"])(
    "puts a caller aria-describedby %j before the description id on the input",
    async (callerIds) => {
      const { container } = render(
        <PasswordInput
          label="Password"
          description="Help text"
          aria-describedby={callerIds}
        />,
      );
      await act(async () => {});

      const description = container.querySelector(
        ".dui-text-field-description",
      );
      expect(description?.id).toBeTruthy();
      expect(
        container.querySelector("input")?.getAttribute("aria-describedby"),
      ).toBe(`${callerIds} ${description?.id}`);
      expect(
        container
          .querySelector("[data-slot=password-input]")
          ?.hasAttribute("aria-describedby"),
      ).toBe(false);
    },
  );

  test("keeps a caller aria-describedby first when there is no description", async () => {
    const { container } = render(
      <PasswordInput label="Password" aria-describedby="help" />,
    );
    await act(async () => {});

    // An empty hidden description element is always rendered and registered.
    const hidden = container.querySelector(".dui-text-field-description");
    expect(hidden?.id).toBeTruthy();
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(`help ${hidden?.id}`);
  });

  test("adds no empty token for an empty caller aria-describedby", async () => {
    const { container } = render(
      <PasswordInput
        label="Password"
        description="Help text"
        aria-describedby=""
      />,
    );
    await act(async () => {});

    const description = container.querySelector(".dui-text-field-description");
    expect(description?.id).toBeTruthy();
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(description?.id);
  });

  test("puts a caller aria-label and aria-labelledby on the input, not the root", async () => {
    const { container } = render(
      <>
        <span id="x">Caller label target</span>
        <PasswordInput
          label="Password"
          aria-label="Pass code"
          aria-labelledby="x"
        />
      </>,
    );
    await act(async () => {});

    const input = container.querySelector("input");
    expect(input?.getAttribute("aria-label")).toBe("Pass code");
    // The SDK may append its own label ID, so require "x" as a whole
    // whitespace-delimited token instead of a substring such as "x-other".
    expect(input?.getAttribute("aria-labelledby")?.split(/\s+/)).toContain("x");
    // A password input has no textbox role, so resolve it by its label text.
    expect(screen.getByLabelText(/Caller label target/)).toBe(input);
    const root = container.querySelector("[data-slot=password-input]");
    expect(root?.hasAttribute("aria-label")).toBe(false);
    expect(root?.hasAttribute("aria-labelledby")).toBe(false);
    expect(root?.hasAttribute("aria-describedby")).toBe(false);
  });

  test("shows and hides the password from its toggle", async () => {
    const { container } = render(
      <PasswordInput label="Password" autoComplete="current-password" />,
    );

    const input = container.querySelector("input");
    expect(input?.getAttribute("type")).toBe("password");
    const toggle = screen.getByRole("button", { name: "Show password" });
    expect(toggle.getAttribute("aria-pressed")).toBe("false");

    await act(async () => {
      fireEvent.click(toggle);
    });
    expect(input?.getAttribute("type")).toBe("text");
    // Queried again by computed name, which must not change with the state.
    const shown = screen.getByRole("button", { name: "Show password" });
    expect(shown.getAttribute("aria-pressed")).toBe("true");

    await act(async () => {
      fireEvent.click(shown);
    });
    expect(input?.getAttribute("type")).toBe("password");
    expect(
      screen
        .getByRole("button", { name: "Show password" })
        .getAttribute("aria-pressed"),
    ).toBe("false");
  });

  test("names the input with the label", () => {
    const { container } = render(<PasswordInput label="Password" />);

    expect(screen.getByLabelText("Password")).toBe(
      container.querySelector("input"),
    );
  });

  test.each(EMPTY_DESCRIPTIONS)(
    "renders a hidden empty description element for %s",
    async (_name, description) => {
      const { container } = render(
        <PasswordInput label="Password" description={description} />,
      );
      await act(async () => {});

      expectHiddenEmptyDescription(container);
    },
  );

  test("references a description that is the number 0 or non-empty", async () => {
    for (const description of [0, "Help text"]) {
      const { container, unmount } = render(
        <PasswordInput label="Password" description={description} />,
      );
      await act(async () => {});

      const element = container.querySelector(".dui-text-field-description");
      expect(element?.textContent).toBe(String(description));
      expect(element?.hasAttribute("hidden")).toBe(false);
      expectInputReferencesDescription(
        container.querySelector("input.dui-password-input-control"),
        element,
      );
      unmount();
    }
  });
});

describe("SegmentedControl", () => {
  test("checks one item at a time", async () => {
    render(
      <SegmentedControl aria-label="View" defaultValue="list">
        <SegmentedControlItem value="list">List</SegmentedControlItem>
        <SegmentedControlItem value="grid">Grid</SegmentedControlItem>
      </SegmentedControl>,
    );

    const group = screen.getByRole("radiogroup", { name: "View" });
    expect(
      group.querySelectorAll(".dui-segmented-control-indicator").length,
    ).toBe(1);
    const list = screen.getByRole("radio", { name: "List" });
    const grid = screen.getByRole("radio", { name: "Grid" });
    expect(list.getAttribute("aria-checked")).toBe("true");

    await act(async () => {
      fireEvent.click(grid);
    });
    expect(grid.getAttribute("aria-checked")).toBe("true");
    expect(list.getAttribute("aria-checked")).toBe("false");
  });

  // The patched UI SDK radio handler must not run implicit form submission
  // from a focused item once its group is disabled.
  describe("Enter in a form", () => {
    function Fixture({
      disabled,
      onSubmit,
    }: {
      disabled: boolean;
      onSubmit: () => void;
    }) {
      return (
        <form
          aria-label="View form"
          onSubmit={(event) => {
            event.preventDefault();
            onSubmit();
          }}
        >
          <SegmentedControl
            aria-label="View"
            name="view"
            defaultValue="list"
            disabled={disabled}
          >
            <SegmentedControlItem value="list">List</SegmentedControlItem>
            <SegmentedControlItem value="grid">Grid</SegmentedControlItem>
          </SegmentedControl>
          <button type="submit">Save</button>
        </form>
      );
    }

    const pressEnter = async (target: HTMLElement) => {
      await act(async () => {
        fireEvent.keyDown(target, { key: "Enter" });
      });
    };

    test("submits once when enabled and never when the group is disabled", async () => {
      const onSubmit = rs.fn();
      const { rerender } = render(
        <Fixture disabled={false} onSubmit={onSubmit} />,
      );
      const form = screen.getByRole("form", { name: "View form" });
      const list = screen.getByRole("radio", { name: "List" });
      const grid = screen.getByRole("radio", { name: "Grid" });

      list.focus();
      await act(async () => {
        fireEvent.keyDown(list, { key: "ArrowRight" });
      });
      expect(grid.getAttribute("aria-checked")).toBe("true");
      expect(new FormData(form as HTMLFormElement).getAll("view")).toEqual([
        "grid",
      ]);
      await pressEnter(screen.getByRole("radio", { name: "Grid" }));
      expect(onSubmit).toHaveBeenCalledTimes(1);

      // Return the selection and focus to List, then disable the group while
      // List keeps focus.
      onSubmit.mockClear();
      await act(async () => {
        fireEvent.keyDown(grid, { key: "ArrowLeft" });
      });
      const focused = screen.getByRole("radio", { name: "List" });
      focused.focus();
      rerender(<Fixture disabled={true} onSubmit={onSubmit} />);
      await act(async () => {});
      const disabledList = screen.getByRole("radio", { name: "List" });
      expect(document.activeElement).toBe(disabledList);
      expect(disabledList.getAttribute("aria-disabled")).toBe("true");
      expect(disabledList.getAttribute("tabindex")).toBe("-1");
      expect(Array.from(new FormData(form as HTMLFormElement))).toEqual([]);
      await pressEnter(disabledList);
      expect(onSubmit).not.toHaveBeenCalled();

      // Enabling the group again restores Enter submission.
      rerender(<Fixture disabled={false} onSubmit={onSubmit} />);
      await act(async () => {});
      const reenabled = screen.getByRole("radio", { name: "List" });
      reenabled.focus();
      await pressEnter(reenabled);
      expect(onSubmit).toHaveBeenCalledTimes(1);
      expect(new FormData(form as HTMLFormElement).getAll("view")).toEqual([
        "list",
      ]);
    });
  });

  // happy-dom does not compute the cascade, so this checks the stylesheet
  // text. Reset the optional UI SDK borders to keep the track and indicator
  // sizes when the selection uses an inset shadow.
  test("resets the UI SDK border on the track and the indicator", () => {
    expect(block(".dui-segmented-control")).toContain("border: 0;");
    expect(block(".dui-segmented-control-indicator")).toContain("border: 0;");
  });

  // The forced-colors rules come after the default ones, so extract the media
  // block and search inside it.
  test("keeps the checked item visible in forced colors", () => {
    const forced = forcedColorsStyles();
    const indicator = findRuleBlock(forced, ".dui-segmented-control-indicator");
    expect(indicator).toContain("border: 2px solid Highlight;");
    expect(indicator).toContain("background: Canvas;");
    expect(
      findRuleBlock(forced, ".dui-segmented-control-item[data-checked]"),
    ).toContain("color: CanvasText;");
    const focus = findRuleBlock(
      forced,
      ".dui-segmented-control-item:focus-visible",
    );
    expect(focus).toContain("outline: 2px solid CanvasText;");
    expect(focus).toContain("outline-offset: 2px;");
  });
});

// happy-dom does not compute the cascade or forced colors, so these check the
// stylesheet text of the single forced-colors block. The block comes after
// the component rules, because it has the same specificity and wins by order.
describe("Forced colors", () => {
  function expectForcedColorsLast(source: string) {
    const layer = findAtRuleBlock(source, "@layer delino-ui");
    expect(layer).not.toBeNull();
    expect(topLevelPreludes(layer ?? "").at(-1)).toBe(forcedColorsMedia);
  }

  test("keeps one forced-colors block at the end of the layer", () => {
    expect(css.split(forcedColorsMedia)).toHaveLength(2);
    expectForcedColorsLast(css);
  });

  test("rejects a component rule after the forced-colors block", () => {
    const source = `@layer delino-ui { ${forcedColorsMedia} { .a { top: 0; } } .dui-switch[data-checked] { top: 0; } }`;
    expect(() => expectForcedColorsLast(source)).toThrow();
  });

  test("draws the selected tab with Highlight and hides the idle ones", () => {
    const forced = forcedColorsStyles();
    expect(findRuleBlock(forced, ".dui-tabs-tab")).toContain(
      "border-bottom-color: Canvas;",
    );
    expect(findRuleBlock(forced, ".dui-tabs-tab[data-selected]")).toContain(
      "border-bottom-color: Highlight;",
    );
    expect(
      findRuleBlock(forced, '.dui-tabs-tab[data-orientation="vertical"]'),
    ).toContain("border-inline-end-color: Canvas;");
    expect(
      findRuleBlock(
        forced,
        '.dui-tabs-tab[data-orientation="vertical"][data-selected]',
      ),
    ).toContain("border-inline-end-color: Highlight;");
    // The default selected cue and the 2px border that keeps the size stay.
    expect(block(".dui-tabs-tab[data-selected]")).toContain(
      "border-bottom-color: var(--dui-color-text);",
    );
    expect(block(".dui-tabs-tab")).toContain("border-bottom: 2px solid");
  });

  test("outlines the Progress, Meter and Slider tracks and fills them", () => {
    const forced = forcedColorsStyles();
    const track = findRuleBlock(
      forced,
      ".dui-progress-track, .dui-slider-track",
    );
    expect(track).toContain("box-sizing: border-box;");
    expect(track).toContain("border: 1px solid CanvasText;");
    // A direct child, so no further media condition restricts the fill.
    expect(
      findRuleBlock(
        forced,
        ".dui-progress-indicator, .dui-slider-indicator, .dui-radio-indicator",
        { directChild: true },
      ),
    ).toContain("background: Highlight;");
    // The default tracks draw the token border; forced colors swap it.
    expect(block(".dui-progress-track")).toContain(
      "border: 1px solid var(--dui-color-border);",
    );
    expect(block(".dui-slider-track")).toContain(
      "border: 1px solid var(--dui-color-border);",
    );
  });

  test("tells the on Switch from the off Switch", () => {
    const forced = forcedColorsStyles();
    // The effective declaration of the exact property is checked, so neither a
    // custom property that carries the text nor a later declaration of the
    // same rule (`border: 0`, `border-width: 0`) can satisfy a check.
    const track = findRuleBlock(forced, ".dui-switch") ?? "";
    expect(effectiveValue(track, "border", BORDER_PARTS)).toBe(
      "2px solid CanvasText",
    );
    // The 2px border plus 1px padding keeps the 3px inset of the default.
    expect(effectiveValue(track, "padding", PADDING_PARTS)).toBe("1px");
    const on = findRuleBlock(forced, ".dui-switch[data-checked]") ?? "";
    expect(effectiveValue(on, "border-color", BORDER_COLOR_PARTS)).toBe(
      "Highlight",
    );
    expect(effectiveValue(on, "background", BACKGROUND_PARTS)).toBe(
      "Highlight",
    );
    expect(
      effectiveValue(
        findRuleBlock(forced, ".dui-switch-thumb") ?? "",
        "background",
        BACKGROUND_PARTS,
      ),
    ).toBe("CanvasText");
    expect(effectiveValue(block(".dui-switch"), "border", BORDER_PARTS)).toBe(
      "0",
    );
  });

  // Any border declaration other than a reset would widen the control.
  function expectNoVisibleBorder(rule: string) {
    expect(
      parseDeclarations(rule).filter(
        ({ property, value }) =>
          BORDER_PARTS.test(property) && !/^(?:0|none)$/.test(value),
      ),
    ).toEqual([]);
  }

  test("rejects a visible border in an active-state rule", () => {
    expect(() =>
      expectNoVisibleBorder("border: 2px solid CanvasText;"),
    ).toThrow();
  });

  test("fills the pressed Toggle and the current page without a border", () => {
    const forced = forcedColorsStyles();
    const filled = findRuleBlock(
      forced,
      ".dui-toggle[data-pressed], .dui-pagination-link[data-current]",
    );
    expect(filled).toContain("forced-color-adjust: none;");
    expect(filled).toContain("background: Highlight;");
    expect(filled).toContain("color: HighlightText;");
    expectNoVisibleBorder(filled ?? "");
    expect(findRuleBlock(forced, ".dui-toggle[data-pressed]")).toContain(
      "box-shadow: none;",
    );
    // A border would widen both controls, so neither gets one.
    expect(findRuleBlock(forced, ".dui-toggle")).toBeNull();
    expect(block(".dui-toggle")).toContain("border: 0;");
    expect(block(".dui-pagination-link, .dui-pagination-step")).toContain(
      "border: 0;",
    );
  });

  test("draws the pressed Toggle and current page focus outlines in CanvasText", () => {
    expect(
      findRuleBlock(
        forcedColorsStyles(),
        ".dui-toggle[data-pressed]:focus-visible, .dui-pagination-link[data-current]:focus-visible",
      ),
    ).toBe("outline-color: CanvasText;");

    for (const selector of [
      ".dui-toggle:focus-visible",
      ".dui-pagination-link:focus-visible, .dui-pagination-step:focus-visible",
    ]) {
      // The forced-colors rule above only overrides the color, so the base
      // rule must still resolve to the 2px solid outline: a custom property
      // that carries the text or a later `outline-style: none` fails.
      const focus = block(selector);
      expect(effectiveValue(focus, "outline", OUTLINE_PARTS)).toBe(
        "2px solid var(--dui-color-focus-ring)",
      );
      expect(effectiveValue(focus, "outline-offset")).toBe("2px");
    }
  });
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

  // happy-dom does not compute the cascade from the stylesheet, so this
  // checks the selectors textually. The hover rule is guarded with `:not()`,
  // which raises its specificity above the pressed rule unless it also
  // excludes the pressed state.
  test("keeps the pressed surface while hovered", () => {
    // The helpers read active declarations only, so a stale comment cannot
    // satisfy either check.
    const hoverSelector =
      ".dui-toggle:hover:not([data-disabled]):not([data-pressed])";
    expect(findRuleBlock(css, hoverSelector)).not.toBeNull();
    // Hover rules without the pressed exclusion would repaint the pressed
    // surface on hover.
    expect(findRuleBlock(css, ".dui-toggle:hover")).toBeNull();
    expect(
      findRuleBlock(css, ".dui-toggle:hover:not([data-disabled])"),
    ).toBeNull();
    expect(block(".dui-toggle[data-pressed]")).toContain(
      "background: var(--dui-color-neutral-hover)",
    );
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

  test("references its label element for its name", () => {
    const { container } = render(<Meter label="Storage used" value={40} />);

    const meter = screen.getByRole("meter", { name: "Storage used" });
    const labelId = meter.getAttribute("aria-labelledby");
    expect(labelId).toBeTruthy();
    expect(container.querySelector(`[id="${labelId}"]`)?.textContent).toBe(
      "Storage used",
    );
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
