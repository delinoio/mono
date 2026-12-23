// SPDX-License-Identifier: Apache-2.0
import {
  afterAll,
  afterEach,
  beforeAll,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { act, cleanup, render, within } from "@testing-library/react";
import {
  MenuContent as SdkMenuContent,
  MenuContextTrigger,
  MenuGroup as SdkMenuGroup,
  MenuGroupLabel as SdkMenuGroupLabel,
  Menu as SdkMenu,
  MenuItem as SdkMenuItem,
  MenuRadioGroup,
  MenuTrigger as SdkMenuTrigger,
} from "@ui-sdk/react/menu";
import type * as React from "react";
import { renderToString } from "react-dom/server";
import {
  createMenuController,
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuTrigger,
} from "./menu.tsx";

// happy-dom lacks the popover API. Stubbing it lets the UI SDK render the menu
// in place, as it does on the server, where `renderToString` cannot render a
// portal.
beforeAll(() => {
  Object.assign(HTMLElement.prototype, {
    showPopover() {},
    hidePopover() {},
  });
});
afterAll(() => {
  Reflect.deleteProperty(HTMLElement.prototype, "showPopover");
  Reflect.deleteProperty(HTMLElement.prototype, "hidePopover");
});

afterEach(() => {
  cleanup();
  document.body.replaceChildren();
});

/** Parse the server markup into the document, as a browser does. */
function serverRender(tree: React.ReactElement) {
  const container = document.createElement("div");
  container.innerHTML = renderToString(tree);
  document.body.append(container);
  return { container, scope: within(container) };
}

/**
 * Hydrate the markup and report what React logged. The caller expects an
 * empty list: neither a mismatch nor a recoverable error is acceptable.
 */
async function hydrate(container: HTMLElement, tree: React.ReactElement) {
  const reported: unknown[] = [];
  const logged = rs.spyOn(console, "error").mockImplementation((...args) => {
    reported.push(args);
  });
  let rerender!: (next: React.ReactElement) => void;
  await act(async () => {
    const result = render(tree, {
      container,
      hydrate: true,
      onRecoverableError: (error) => reported.push(error),
    });
    rerender = result.rerender;
  });
  // The SDK registers parts in a later task, so wait for its updates.
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  logged.mockRestore();
  return { reported, rerender };
}

/** The elements that `aria-labelledby` of `element` names. */
function labelledBy(container: HTMLElement, element: Element) {
  const value = element.getAttribute("aria-labelledby");
  if (!value) {
    return [];
  }
  return value
    .split(/\s+/)
    .map((id) => container.querySelector(`#${CSS.escape(id)}`));
}

function getMenu(container: HTMLElement) {
  const menu = container.querySelector('[role="menu"]');
  if (!menu) {
    throw new Error("The markup has no menu.");
  }
  return menu;
}

function getGroup(container: HTMLElement) {
  const group = container.querySelector('[role="group"]');
  if (!group) {
    throw new Error("The markup has no group.");
  }
  return group;
}

function Fixture() {
  return (
    <Menu defaultOpen>
      <MenuTrigger>Actions</MenuTrigger>
      <MenuContent>
        <MenuGroup>
          <MenuGroupLabel>Edit commands</MenuGroupLabel>
          <MenuItem value="copy">Copy</MenuItem>
        </MenuGroup>
      </MenuContent>
    </Menu>
  );
}

/**
 * Checks the names of the menu and group, before and after hydration, and that
 * hydration keeps the nodes and their ids.
 */
async function expectStableNames(
  tree: React.ReactElement,
  names: { menu: string | RegExp; group: string | RegExp },
) {
  const { container, scope } = serverRender(tree);
  const menu = scope.getByRole("menu", { name: names.menu });
  const group = scope.getByRole("group", { name: names.group });
  const ids = () => [
    menu.id,
    group.id,
    menu.getAttribute("aria-labelledby"),
    group.getAttribute("aria-labelledby"),
  ];
  const before = ids();
  expect(labelledBy(container, menu)).not.toContain(null);
  expect(labelledBy(container, group)).not.toContain(null);

  const { reported } = await hydrate(container, tree);

  expect(reported).toEqual([]);
  expect(scope.getByRole("menu", { name: names.menu })).toBe(menu);
  expect(scope.getByRole("group", { name: names.group })).toBe(group);
  expect(ids()).toEqual(before);
  expect(labelledBy(container, menu)).not.toContain(null);
  expect(labelledBy(container, group)).not.toContain(null);
  return { container, menu, group };
}

describe("server-rendered menu names", () => {
  test("name the menu by its trigger and the group by its label", async () => {
    const { container, menu, group } = await expectStableNames(<Fixture />, {
      menu: "Actions",
      group: "Edit commands",
    });

    expect(labelledBy(container, menu)).toEqual([
      container.querySelector('[data-slot="menu-trigger"]'),
    ]);
    expect(labelledBy(container, group)).toEqual([
      container.querySelector('[data-slot="menu-group-label"]'),
    ]);
  });

  test("name parts composed from UI SDK itself", async () => {
    await expectStableNames(
      <SdkMenu defaultOpen>
        <SdkMenuTrigger>Actions</SdkMenuTrigger>
        <SdkMenuContent>
          <SdkMenuGroup>
            <SdkMenuGroupLabel>Edit commands</SdkMenuGroupLabel>
            <SdkMenuItem value="copy">Copy</SdkMenuItem>
          </SdkMenuGroup>
        </SdkMenuContent>
      </SdkMenu>,
      { menu: "Actions", group: "Edit commands" },
    );
  });

  test("find parts in host elements, fragments and lists", async () => {
    await expectStableNames(
      <Menu defaultOpen>
        <div>{[<MenuTrigger key="trigger">Actions</MenuTrigger>]}</div>
        <MenuContent>
          <MenuGroup>
            <div>
              <>
                <MenuGroupLabel>Edit commands</MenuGroupLabel>
              </>
            </div>
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
        </MenuContent>
      </Menu>,
      { menu: "Actions", group: "Edit commands" },
    );
  });

  test("name the menu when the content is before its trigger", async () => {
    await expectStableNames(
      <Menu defaultOpen>
        <MenuContent>
          <MenuGroup>
            <MenuGroupLabel>Edit commands</MenuGroupLabel>
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
        </MenuContent>
        <MenuTrigger id="caller-trigger">Actions</MenuTrigger>
      </Menu>,
      { menu: "Actions", group: "Edit commands" },
    );
  });

  test("refer to caller ids of the trigger and label", async () => {
    const { menu, group } = await expectStableNames(
      <Menu defaultOpen>
        <MenuTrigger id="caller-trigger">Actions</MenuTrigger>
        <MenuContent>
          <MenuGroup>
            <MenuGroupLabel id="caller-label">Edit commands</MenuGroupLabel>
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
        </MenuContent>
      </Menu>,
      { menu: "Actions", group: "Edit commands" },
    );

    expect(menu.getAttribute("aria-labelledby")).toBe("caller-trigger");
    expect(group.getAttribute("aria-labelledby")).toBe("caller-label");
  });

  test("leave a group without a label unnamed", async () => {
    const tree = (
      <Menu defaultOpen>
        <MenuTrigger>Actions</MenuTrigger>
        <MenuContent>
          <MenuGroup>
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
          <MenuGroup>
            <MenuGroupLabel>Edit commands</MenuGroupLabel>
            <MenuItem value="paste">Paste</MenuItem>
          </MenuGroup>
        </MenuContent>
      </Menu>
    );
    const { container } = serverRender(tree);
    const groups = () => [...container.querySelectorAll('[role="group"]')];
    expect(groups()[0].hasAttribute("aria-labelledby")).toBe(false);
    expect(labelledBy(container, groups()[1])).not.toContain(null);

    const { reported } = await hydrate(container, tree);

    expect(reported).toEqual([]);
    expect(groups()[0].hasAttribute("aria-labelledby")).toBe(false);
    expect(labelledBy(container, groups()[1])).not.toContain(null);
  });

  test("add no reference when the menu has no trigger of its own", async () => {
    const other = createMenuController();
    const tree = (
      <Menu defaultOpen>
        <MenuContextTrigger>Area</MenuContextTrigger>
        <MenuTrigger controller={other}>Elsewhere</MenuTrigger>
        <MenuContent aria-describedby="hint">
          <MenuItem value="copy">Copy</MenuItem>
        </MenuContent>
      </Menu>
    );
    const { container } = serverRender(tree);
    expect(getMenu(container).hasAttribute("aria-labelledby")).toBe(false);

    const { reported } = await hydrate(container, tree);

    expect(reported).toEqual([]);
    expect(getMenu(container).hasAttribute("aria-labelledby")).toBe(false);
  });

  test("keep a caller aria-label", async () => {
    const tree = (
      <Menu defaultOpen>
        <MenuTrigger>Actions</MenuTrigger>
        <MenuContent aria-label="Caller menu">
          <MenuGroup aria-label="Caller group">
            <MenuGroupLabel>Edit commands</MenuGroupLabel>
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
        </MenuContent>
      </Menu>
    );
    const { container } = await expectStableNames(tree, {
      menu: "Caller menu",
      group: "Caller group",
    });

    expect(getMenu(container).hasAttribute("aria-labelledby")).toBe(false);
    expect(getGroup(container).hasAttribute("aria-labelledby")).toBe(false);
  });

  test("keep a caller aria-label of a custom render element", async () => {
    await expectStableNames(
      <Menu defaultOpen>
        <MenuTrigger>Actions</MenuTrigger>
        <MenuContent render={<div aria-label="Caller menu" />}>
          <MenuGroup render={<div aria-label="Caller group" />}>
            <MenuGroupLabel>Edit commands</MenuGroupLabel>
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
        </MenuContent>
      </Menu>,
      { menu: "Caller menu", group: "Caller group" },
    );
  });

  test("keep a caller aria-labelledby", async () => {
    const tree = (
      <>
        <p id="menu-name">Caller menu</p>
        <p id="group-name">Caller group</p>
        <Menu defaultOpen>
          <MenuTrigger>Actions</MenuTrigger>
          <MenuContent aria-labelledby="menu-name">
            <MenuGroup aria-labelledby="group-name">
              <MenuGroupLabel>Edit commands</MenuGroupLabel>
              <MenuItem value="copy">Copy</MenuItem>
            </MenuGroup>
          </MenuContent>
        </Menu>
      </>
    );
    const { menu, group } = await expectStableNames(tree, {
      menu: "Caller menu",
      group: "Caller group",
    });

    expect(menu.getAttribute("aria-labelledby")).toBe("menu-name");
    expect(group.getAttribute("aria-labelledby")).toBe("group-name");
  });

  test("add no reference for a label that names a radio group", async () => {
    const tree = (
      <Menu defaultOpen>
        <MenuTrigger>Actions</MenuTrigger>
        <MenuContent>
          <MenuRadioGroup name="view">
            <MenuGroup className="inner">
              <MenuGroupLabel>Edit commands</MenuGroupLabel>
              <MenuItem value="copy">Copy</MenuItem>
            </MenuGroup>
          </MenuRadioGroup>
        </MenuContent>
      </Menu>
    );
    const { container } = serverRender(tree);
    const inner = () => container.querySelector(".inner") as Element;
    expect(inner().hasAttribute("aria-labelledby")).toBe(false);

    const { reported } = await hydrate(container, tree);

    expect(reported).toEqual([]);
    expect(inner().hasAttribute("aria-labelledby")).toBe(false);
  });

  test("name a group after hydration when its label is inside a component", async () => {
    function Heading() {
      return <MenuGroupLabel>Edit commands</MenuGroupLabel>;
    }
    const tree = (
      <Menu defaultOpen>
        <MenuTrigger>Actions</MenuTrigger>
        <MenuContent>
          <MenuGroup>
            <Heading />
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
        </MenuContent>
      </Menu>
    );
    const { container, scope } = serverRender(tree);
    expect(getGroup(container).hasAttribute("aria-labelledby")).toBe(false);

    const { reported } = await hydrate(container, tree);

    expect(reported).toEqual([]);
    expect(scope.getByRole("group", { name: "Edit commands" })).toBe(
      getGroup(container),
    );
  });

  test("drop the group name when the label leaves", async () => {
    const tree = (label: boolean) => (
      <Menu defaultOpen>
        <MenuTrigger>Actions</MenuTrigger>
        <MenuContent>
          <MenuGroup>
            {label ? <MenuGroupLabel>Edit commands</MenuGroupLabel> : null}
            <MenuItem value="copy">Copy</MenuItem>
          </MenuGroup>
        </MenuContent>
      </Menu>
    );
    const { container } = serverRender(tree(true));
    const { rerender } = await hydrate(container, tree(true));

    await act(async () => {
      rerender(tree(false));
    });

    expect(getGroup(container).hasAttribute("aria-labelledby")).toBe(false);
  });
});
