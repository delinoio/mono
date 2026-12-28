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
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type * as React from "react";
import { hydrateRoot } from "react-dom/client";
import { renderToString } from "react-dom/server";
import {
  Drawer,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
  DrawerTrigger,
} from "./drawer.tsx";

// happy-dom lacks the popover API. Stubbing it lets the UI SDK render the
// sheet in place, as it does on the server.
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

function serverRender(tree: React.ReactElement): HTMLElement {
  const container = document.createElement("div");
  container.innerHTML = renderToString(tree);
  document.body.append(container);
  return container;
}

function dialogOf(container: HTMLElement): HTMLElement {
  const dialog = container.querySelector<HTMLElement>('[role="dialog"]');
  if (!dialog) {
    throw new Error("The container has no dialog.");
  }
  return dialog;
}

function referenced(container: HTMLElement, owner: HTMLElement, name: string) {
  const tokens = owner.getAttribute(name)?.split(/\s+/).filter(Boolean) ?? [];
  return tokens.map((token) =>
    Array.from(container.querySelectorAll(`[id="${token}"]`)),
  );
}

function expectNoDuplicateIds(container: HTMLElement) {
  const ids = Array.from(container.querySelectorAll("[id]")).map(
    (element) => element.id,
  );
  expect(new Set(ids).size).toBe(ids.length);
}

const WITH_DESCRIPTION = (
  <Drawer defaultOpen>
    <DrawerContent>
      <DrawerTitle>Filters</DrawerTitle>
      <DrawerDescription>Narrow the list.</DrawerDescription>
    </DrawerContent>
  </Drawer>
);

describe("Drawer description in server markup", () => {
  test("links the description and the title before hydration", () => {
    const container = serverRender(WITH_DESCRIPTION);
    const dialog = dialogOf(container);
    const description = container.querySelector("p");

    const described = referenced(container, dialog, "aria-describedby");
    expect(described).toHaveLength(1);
    expect(described[0]).toEqual([description]);
    expect(description?.textContent).toBe("Narrow the list.");
    const labelled = referenced(container, dialog, "aria-labelledby");
    expect(labelled).toHaveLength(1);
    expect(labelled[0]).toEqual([container.querySelector("h2")]);
  });

  test("links a description inside a wrapping element or fragment", () => {
    const container = serverRender(
      <Drawer defaultOpen>
        <DrawerContent>
          <header>
            <>
              <DrawerTitle>Filters</DrawerTitle>
              {[
                <DrawerDescription key="d">Narrow the list.</DrawerDescription>,
              ]}
            </>
          </header>
        </DrawerContent>
      </Drawer>,
    );
    expect(
      referenced(container, dialogOf(container), "aria-describedby"),
    ).toEqual([[container.querySelector("p")]]);
  });

  test("emits no description reference without a description", () => {
    const container = serverRender(
      <Drawer defaultOpen>
        <DrawerContent>
          <DrawerTitle>Filters</DrawerTitle>
          <p>Plain text.</p>
        </DrawerContent>
      </Drawer>,
    );
    expect(dialogOf(container).hasAttribute("aria-describedby")).toBe(false);
    expect(
      referenced(container, dialogOf(container), "aria-labelledby"),
    ).toEqual([[container.querySelector("h2")]]);
  });

  test("keeps a caller aria-describedby", () => {
    const container = serverRender(
      <Drawer defaultOpen>
        <DrawerContent aria-describedby="note">
          <DrawerTitle>Filters</DrawerTitle>
          <DrawerDescription>Narrow the list.</DrawerDescription>
          <p id="note">Note</p>
        </DrawerContent>
      </Drawer>,
    );
    expect(dialogOf(container).getAttribute("aria-describedby")).toBe("note");
  });

  test("keeps a caller aria-describedby after the description binds", async () => {
    const content = (
      <DrawerContent aria-describedby="note">
        <DrawerTitle>Filters</DrawerTitle>
        <DrawerDescription>Narrow the list.</DrawerDescription>
        <p id="note">Note</p>
      </DrawerContent>
    );
    // The reference of the caller comes first, then the description that the
    // UI SDK names after it binds.
    const expectBoth = async () => {
      const dialog = await screen.findByRole("dialog");
      await waitFor(() => {
        const tokens = (dialog.getAttribute("aria-describedby") ?? "")
          .split(/\s+/)
          .filter(Boolean);
        expect(tokens).toHaveLength(2);
        expect(tokens[0]).toBe("note");
        expect(document.getElementById(tokens[1])?.localName).toBe("p");
        expect(document.getElementById(tokens[1])?.textContent).toBe(
          "Narrow the list.",
        );
      });
    };

    const open = render(<Drawer defaultOpen>{content}</Drawer>);
    await expectBoth();
    open.unmount();

    render(
      <Drawer>
        <DrawerTrigger>Open</DrawerTrigger>
        {content}
      </Drawer>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    await expectBoth();
  });

  test("keeps a caller aria-describedby when no description is rendered", async () => {
    render(
      <Drawer defaultOpen>
        <DrawerContent aria-describedby="note">
          <DrawerTitle>Filters</DrawerTitle>
          <p id="note">Note</p>
        </DrawerContent>
      </Drawer>,
    );
    const dialog = await screen.findByRole("dialog");
    expect(dialog.getAttribute("aria-describedby")).toBe("note");
  });

  test("keeps a caller render element on the sheet", () => {
    const container = serverRender(
      <Drawer defaultOpen>
        <DrawerContent render={<section data-custom="" />}>
          <DrawerTitle>Filters</DrawerTitle>
          <DrawerDescription>Narrow the list.</DrawerDescription>
        </DrawerContent>
      </Drawer>,
    );
    const dialog = dialogOf(container);
    expect(dialog.localName).toBe("section");
    expect(dialog.hasAttribute("data-custom")).toBe(true);
    expect(referenced(container, dialog, "aria-describedby")).toEqual([
      [container.querySelector("p")],
    ]);
  });

  test("does not guess a description from a caller content ID", () => {
    for (const id of ["filters-content", "filters"]) {
      const container = serverRender(
        <Drawer defaultOpen>
          <DrawerContent id={id}>
            <DrawerTitle>Filters</DrawerTitle>
            <DrawerDescription>Narrow the list.</DrawerDescription>
          </DrawerContent>
        </Drawer>,
      );
      const dialog = dialogOf(container);
      expect(dialog.id).toBe(id);
      expect(dialog.hasAttribute("aria-describedby")).toBe(false);
      container.remove();
    }
  });

  test("does not guess a description from a render element ID", () => {
    const container = serverRender(
      <Drawer defaultOpen>
        <DrawerContent render={<section id="filters-content" />}>
          <DrawerTitle>Filters</DrawerTitle>
          <DrawerDescription>Narrow the list.</DrawerDescription>
        </DrawerContent>
      </Drawer>,
    );
    const dialog = dialogOf(container);
    expect(dialog.id).toBe("filters-content");
    expect(dialog.hasAttribute("aria-describedby")).toBe(false);
  });

  test("keeps a caller content ID stable through hydration", async () => {
    const tree = (
      <Drawer defaultOpen>
        <DrawerContent id="filters-content">
          <DrawerTitle>Filters</DrawerTitle>
          <DrawerDescription>Narrow the list.</DrawerDescription>
        </DrawerContent>
      </Drawer>
    );
    const container = serverRender(tree);
    const dialog = dialogOf(container);
    const errors: unknown[] = [];
    const logged = rs.spyOn(console, "error").mockImplementation(() => {});
    let root: ReturnType<typeof hydrateRoot> | undefined;
    await act(async () => {
      root = hydrateRoot(container, tree, {
        onRecoverableError: (error) => errors.push(error),
      });
    });
    const reported = logged.mock.calls.slice();
    logged.mockRestore();
    expect(errors).toEqual([]);
    expect(reported).toEqual([]);
    expect(dialogOf(container)).toBe(dialog);
    const described = referenced(container, dialog, "aria-describedby");
    // After binding, the SDK links the real description or nothing, never a
    // guessed ID that points at no element.
    for (const matches of described) {
      expect(matches).toHaveLength(1);
    }
    expectNoDuplicateIds(container);
    await act(async () => root?.unmount());
  });

  test("keeps the references after hydration without a mismatch", async () => {
    const container = serverRender(WITH_DESCRIPTION);
    const dialog = dialogOf(container);
    const description = container.querySelector("p");
    const before = dialog.getAttribute("aria-describedby");
    const errors: unknown[] = [];
    const logged = rs.spyOn(console, "error").mockImplementation(() => {});

    let root: ReturnType<typeof hydrateRoot> | undefined;
    await act(async () => {
      root = hydrateRoot(container, WITH_DESCRIPTION, {
        onRecoverableError: (error) => errors.push(error),
      });
    });
    const reported = logged.mock.calls.slice();
    logged.mockRestore();

    expect(errors).toEqual([]);
    expect(reported).toEqual([]);
    expect(dialogOf(container)).toBe(dialog);
    expect(dialog.getAttribute("aria-describedby")).toBe(before);
    expect(referenced(container, dialog, "aria-describedby")).toEqual([
      [description],
    ]);
    expect(referenced(container, dialog, "aria-labelledby")).toEqual([
      [container.querySelector("h2")],
    ]);
    expectNoDuplicateIds(container);
    await act(async () => root?.unmount());
  });
});
