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
import type * as React from "react";
import { hydrateRoot } from "react-dom/client";
import { renderToStaticMarkup, renderToString } from "react-dom/server";
import {
  Accordion,
  AccordionHeadingLevel,
  AccordionItem,
} from "./accordion.tsx";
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
import {
  Popover,
  PopoverClose,
  PopoverContent,
  PopoverDescription,
  PopoverTitle,
  PopoverTrigger,
} from "./popover.tsx";

afterEach(() => {
  cleanup();
});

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

    async function openDrawer({ root, content }: Placement) {
      const rootTarget = document.createElement("div");
      const contentHost = document.createElement("div");
      document.body.append(rootTarget, contentHost);
      hosts.push(rootTarget, contentHost);
      const contentTarget = contentHost.attachShadow({ mode: "open" });
      render(
        <Drawer container={root ? rootTarget : undefined}>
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
});
