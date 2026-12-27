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
  waitFor,
  within,
} from "@testing-library/react";
import type * as React from "react";
import { renderToString } from "react-dom/server";
import { Button } from "./button.tsx";
import { Tooltip, TooltipContent, TooltipTrigger } from "./tooltip.tsx";
import { triggerUnnamedHint } from "./tooltip-trigger-name.ts";

// happy-dom lacks the popover API. Stubbing it lets the UI SDK render the
// tooltip in place, as it does on the server, where `renderToString` cannot
// render a portal.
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

type TriggerProps = React.ComponentProps<typeof TooltipTrigger>;
type TooltipRootProps = Omit<React.ComponentProps<typeof Tooltip>, "children">;

function Fixture({
  trigger,
  children = <svg aria-hidden="true" />,
  root,
}: {
  trigger?: TriggerProps;
  children?: React.ReactNode;
  root?: TooltipRootProps;
}) {
  return (
    <>
      <p id="external">Caller help</p>
      <p id="other">Other help</p>
      <Tooltip {...root}>
        <TooltipTrigger {...trigger}>{children}</TooltipTrigger>
        <TooltipContent>Hint</TooltipContent>
      </Tooltip>
    </>
  );
}

/** Parse the server markup into the document, as a browser does. */
function serverRender(tree: React.ReactElement) {
  const container = document.createElement("div");
  container.innerHTML = renderToString(tree);
  document.body.append(container);
  const button = container.querySelector("button");
  if (!button) {
    throw new Error("The server markup has no button.");
  }
  return { container, button, scope: within(container) };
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
      onRecoverableError: (error: unknown) => reported.push(error),
    } as Parameters<typeof render>[1]);
    rerender = result.rerender;
  });
  logged.mockRestore();
  return { reported, rerender };
}

function tokens(element: Element, name: string): string[] {
  return element.getAttribute(name)?.split(/\s+/).filter(Boolean) ?? [];
}

function expectReferencesResolve(container: HTMLElement, button: Element) {
  for (const name of ["aria-labelledby", "aria-describedby"]) {
    for (const token of tokens(button, name)) {
      expect(container.querySelector(`[id="${token}"]`)).not.toBeNull();
    }
  }
}

describe("TooltipTrigger name in server markup and after hydration", () => {
  test("names an icon-only trigger from the tooltip before and after hydration", async () => {
    const fixture = <Fixture />;
    const { container, button, scope } = serverRender(fixture);

    const content = container.querySelector('[role="tooltip"]');
    expect(content?.hasAttribute("hidden")).toBe(true);
    expect(button.getAttribute("aria-labelledby")).toBe(content?.id);
    expect(button.hasAttribute("aria-describedby")).toBe(false);
    expect(scope.getByRole("button", { name: "Hint" })).toBe(button);

    const { reported } = await hydrate(container, fixture);

    expect(reported).toEqual([]);
    expect(container.querySelector("button")).toBe(button);
    expect(button.getAttribute("aria-labelledby")).toBe(content?.id);
    expect(button.hasAttribute("aria-describedby")).toBe(false);
    expect(scope.getByRole("button", { name: "Hint" })).toBe(button);
    expectReferencesResolve(container, button);
  });

  test("hands the name and the description over as the trigger gains and loses its own name", async () => {
    const { container, button, scope } = serverRender(<Fixture />);
    const { reported, rerender } = await hydrate(container, <Fixture />);
    expect(reported).toEqual([]);

    act(() => button.focus());
    expect(document.activeElement).toBe(button);

    rerender(<Fixture trigger={{ "aria-label": "New label" }} />);
    await waitFor(() =>
      expect(
        scope.getByRole("button", { name: "New label", description: "Hint" }),
      ).toBe(button),
    );
    expect(button.hasAttribute("aria-labelledby")).toBe(false);
    expect(button.getAttribute("aria-describedby")).toBe(
      container.querySelector('[role="tooltip"]')?.id,
    );
    expect(container.querySelector("button")).toBe(button);
    expect(document.activeElement).toBe(button);

    rerender(<Fixture />);
    await waitFor(() =>
      expect(scope.getByRole("button", { name: "Hint" })).toBe(button),
    );
    expect(button.hasAttribute("aria-describedby")).toBe(false);
    expect(button.getAttribute("aria-labelledby")).toBe(
      container.querySelector('[role="tooltip"]')?.id,
    );
    expect(container.querySelector("button")).toBe(button);
    expect(document.activeElement).toBe(button);
  });

  test("follows a name that a rendered element gains after mount", async () => {
    const element = (label?: string) => (
      <Fixture trigger={{ render: <Button aria-label={label} /> }} />
    );
    const { container, button, scope } = serverRender(element());
    const { reported, rerender } = await hydrate(container, element());
    expect(reported).toEqual([]);
    await waitFor(() =>
      expect(scope.getByRole("button", { name: "Hint" })).toBe(button),
    );

    rerender(element("Render label"));
    await waitFor(() =>
      expect(
        scope.getByRole("button", {
          name: "Render label",
          description: "Hint",
        }),
      ).toBe(button),
    );
    rerender(element());
    await waitFor(() =>
      expect(scope.getByRole("button", { name: "Hint" })).toBe(button),
    );
  });

  test("follows text that the trigger gains and loses after mount", async () => {
    const { container, button, scope } = serverRender(<Fixture />);
    const { reported, rerender } = await hydrate(container, <Fixture />);
    expect(reported).toEqual([]);

    rerender(<Fixture>Save</Fixture>);
    await waitFor(() =>
      expect(
        scope.getByRole("button", { name: "Save", description: "Hint" }),
      ).toBe(button),
    );
    rerender(<Fixture />);
    await waitFor(() =>
      expect(scope.getByRole("button", { name: "Hint" })).toBe(button),
    );
  });

  const NAMED_TRIGGERS: [
    string,
    { trigger?: TriggerProps; children?: React.ReactNode; own: string },
  ][] = [
    [
      "aria-label",
      { trigger: { "aria-label": "Existing label" }, own: "Existing label" },
    ],
    ["title", { trigger: { title: "Existing title" }, own: "Existing title" }],
    ["text", { children: "Save", own: "Save" }],
  ];

  test.each(NAMED_TRIGGERS)(
    "keeps the own %s of the trigger and describes it with the tooltip",
    async (_kind, { trigger, children, own }) => {
      const fixture = <Fixture trigger={trigger}>{children}</Fixture>;
      const { container, button, scope } = serverRender(fixture);

      expect(button.hasAttribute("aria-labelledby")).toBe(false);
      expect(
        scope.getByRole("button", { name: own, description: "Hint" }),
      ).toBe(button);

      const { reported } = await hydrate(container, fixture);

      expect(reported).toEqual([]);
      expect(button.hasAttribute("aria-labelledby")).toBe(false);
      await waitFor(() =>
        expect(
          scope.getByRole("button", { name: own, description: "Hint" }),
        ).toBe(button),
      );
    },
  );

  test("reads an image description and skips hidden text in the server markup", () => {
    const image = serverRender(
      <Fixture>
        <img alt="Logo" src="data:," />
      </Fixture>,
    );
    expect(image.button.hasAttribute("aria-labelledby")).toBe(false);
    expect(
      image.scope.getByRole("button", { name: "Logo", description: "Hint" }),
    ).toBe(image.button);
    cleanup();
    document.body.replaceChildren();

    const hidden = serverRender(
      <Fixture>
        <span aria-hidden="true">Save</span>
      </Fixture>,
    );
    expect(hidden.button.getAttribute("aria-labelledby")).toBe(
      hidden.container.querySelector('[role="tooltip"]')?.id,
    );
    expect(hidden.scope.getByRole("button", { name: "Hint" })).toBe(
      hidden.button,
    );
  });

  test.each([
    ["an image with hidden", <img alt="Logo" src="data:," hidden />],
    [
      "an image with aria-hidden",
      <img alt="Logo" src="data:," aria-hidden="true" />,
    ],
    [
      "an image inside an aria-hidden element",
      <span aria-hidden="true">
        <img alt="Logo" src="data:," />
      </span>,
    ],
    [
      "an image inside a hidden element",
      <span hidden>
        <img alt="Logo" src="data:," />
      </span>,
    ],
  ])(
    "names a trigger whose only image is hidden: %s",
    async (_label, children) => {
      expect(triggerUnnamedHint({ children })).toBe(true);
      const fixture = <Fixture>{children}</Fixture>;
      const { container, button } = serverRender(fixture);
      const content = container.querySelector('[role="tooltip"]');
      expect(button.getAttribute("aria-labelledby")).toBe(content?.id);
      expect(button.hasAttribute("aria-describedby")).toBe(false);

      const { reported } = await hydrate(container, fixture);

      expect(reported).toEqual([]);
      // The SDK reads the mounted trigger after hydration and keeps the name.
      await act(async () => {});
      expect(button.getAttribute("aria-labelledby")).toBe(content?.id);
      expect(button.hasAttribute("aria-describedby")).toBe(false);
    },
  );

  test("keeps describing a trigger with a visible image", () => {
    expect(triggerUnnamedHint({ children: <img alt="Logo" /> })).toBe(false);
    const { button, scope } = serverRender(
      <Fixture>
        <img alt="Logo" src="data:," />
      </Fixture>,
    );
    expect(button.hasAttribute("aria-labelledby")).toBe(false);
    expect(
      scope.getByRole("button", { name: "Logo", description: "Hint" }),
    ).toBe(button);
  });

  test("ignores a hidden image when it reads the mounted trigger", async () => {
    // A component hides the children from the hint, so only the mounted
    // trigger decides.
    function Inner({ hidden }: { hidden?: boolean }) {
      return hidden ? (
        <img alt="Logo" src="data:," hidden />
      ) : (
        <img alt="Logo" src="data:," />
      );
    }
    const { container, rerender } = render(
      <Fixture>
        <Inner hidden />
      </Fixture>,
    );
    const button = container.querySelector("button");
    const content = container.querySelector('[role="tooltip"]');
    expect(button).not.toBeNull();
    await waitFor(() =>
      expect(button?.getAttribute("aria-labelledby")).toBe(content?.id),
    );
    expect(button?.hasAttribute("aria-describedby")).toBe(false);

    rerender(
      <Fixture>
        <Inner />
      </Fixture>,
    );
    await waitFor(() =>
      expect(button?.hasAttribute("aria-labelledby")).toBe(false),
    );
    expect(button?.getAttribute("aria-describedby")).toBe(content?.id);
  });

  test("keeps a name that only a nested component provides", async () => {
    // The server cannot see inside a component, so the name comes from the
    // trigger text as soon as the browser reads it.
    function Inner() {
      return <span>Inner</span>;
    }
    const fixture = (
      <Fixture>
        <Inner />
      </Fixture>
    );
    const { container, button, scope } = serverRender(fixture);
    const { reported } = await hydrate(container, fixture);
    expect(reported).toEqual([]);
    await waitFor(() =>
      expect(
        scope.getByRole("button", { name: "Inner", description: "Hint" }),
      ).toBe(button),
    );
  });

  test("keeps the requested relationship in each explicit mode", async () => {
    const label = <Fixture root={{ type: "label" }} />;
    const unnamedLabel = serverRender(label);
    expect(unnamedLabel.scope.getByRole("button", { name: "Hint" })).toBe(
      unnamedLabel.button,
    );
    expect((await hydrate(unnamedLabel.container, label)).reported).toEqual([]);
    expect(unnamedLabel.scope.getByRole("button", { name: "Hint" })).toBe(
      unnamedLabel.button,
    );
    cleanup();
    document.body.replaceChildren();

    const description = (
      <Fixture
        root={{ type: "description" }}
        trigger={{ "aria-label": "Own" }}
      />
    );
    const named = serverRender(description);
    expect(
      named.scope.getByRole("button", { name: "Own", description: "Hint" }),
    ).toBe(named.button);
    expect((await hydrate(named.container, description)).reported).toEqual([]);
    await waitFor(() =>
      expect(
        named.scope.getByRole("button", { name: "Own", description: "Hint" }),
      ).toBe(named.button),
    );
    cleanup();
    document.body.replaceChildren();

    const unnamedDescription = <Fixture root={{ type: "description" }} />;
    const bare = serverRender(unnamedDescription);
    expect(
      (await hydrate(bare.container, unnamedDescription)).reported,
    ).toEqual([]);
    await act(async () => {});
    expect(bare.button.hasAttribute("aria-labelledby")).toBe(false);
    expect(bare.button.getAttribute("aria-describedby")).toBe(
      bare.container.querySelector('[role="tooltip"]')?.id,
    );
  });

  test("forwards no hint attribute to the element when the tooltip has no root", () => {
    const logged = rs.spyOn(console, "error").mockImplementation(() => {});
    const { container } = render(
      <TooltipTrigger>
        <svg aria-hidden="true" />
      </TooltipTrigger>,
    );
    const reported = logged.mock.calls.slice();
    logged.mockRestore();
    expect(reported).toEqual([]);
    expect(container.querySelector("button")?.hasAttribute("unnamed")).toBe(
      false,
    );
  });
});

describe("TooltipTrigger keeps caller descriptions", () => {
  const fixture = (trigger: TriggerProps, root?: TooltipRootProps) => (
    <Fixture trigger={trigger} root={root}>
      Save
    </Fixture>
  );

  test("lists the caller reference before the tooltip before and after hydration", async () => {
    const tree = fixture({ "aria-describedby": "external" });
    const { container, button, scope } = serverRender(tree);
    const tooltipId = container.querySelector('[role="tooltip"]')?.id;

    expect(tokens(button, "aria-describedby")).toEqual(["external", tooltipId]);
    expect(
      scope.getByRole("button", {
        name: "Save",
        description: "Caller help Hint",
      }),
    ).toBe(button);

    const { reported } = await hydrate(container, tree);

    expect(reported).toEqual([]);
    expect(container.querySelector("button")).toBe(button);
    expect(tokens(button, "aria-describedby")).toEqual(["external", tooltipId]);
    expect(
      scope.getByRole("button", {
        name: "Save",
        description: "Caller help Hint",
      }),
    ).toBe(button);
    expectReferencesResolve(container, button);
  });

  test("keeps both references while the tooltip opens and closes", async () => {
    const tree = fixture({ "aria-describedby": "external other" });
    const { container, button, scope } = serverRender(tree);
    const tooltipId = container.querySelector('[role="tooltip"]')?.id;
    const expected = ["external", "other", tooltipId];
    expect((await hydrate(container, tree)).reported).toEqual([]);

    expect(tokens(button, "aria-describedby")).toEqual(expected);
    // The tooltip opens on keyboard focus, not on pointer focus.
    fireEvent.keyDown(document.body, { key: "Tab" });
    act(() => button.focus());
    await waitFor(() =>
      expect(
        container.querySelector('[role="tooltip"]')?.hasAttribute("hidden"),
      ).toBe(false),
    );
    expect(tokens(button, "aria-describedby")).toEqual(expected);
    expect(
      scope.getByRole("button", {
        name: "Save",
        description: "Caller help Other help Hint",
      }),
    ).toBe(button);

    act(() => button.blur());
    await waitFor(() =>
      expect(
        container.querySelector('[role="tooltip"]')?.hasAttribute("hidden"),
      ).toBe(true),
    );
    expect(tokens(button, "aria-describedby")).toEqual(expected);
  });

  test("keeps the tooltip reference alone without a caller description", () => {
    const { container, button, scope } = serverRender(fixture({}));
    expect(tokens(button, "aria-describedby")).toEqual([
      container.querySelector('[role="tooltip"]')?.id ?? "",
    ]);
    expect(
      scope.getByRole("button", { name: "Save", description: "Hint" }),
    ).toBe(button);
  });

  test("keeps the caller reference when the tooltip names the trigger", async () => {
    const tree = (
      <Fixture
        root={{ type: "label" }}
        trigger={{ "aria-describedby": "external" }}
      />
    );
    const { container, button, scope } = serverRender(tree);
    expect(tokens(button, "aria-describedby")).toEqual(["external"]);
    expect(
      scope.getByRole("button", { name: "Hint", description: "Caller help" }),
    ).toBe(button);
    expect((await hydrate(container, tree)).reported).toEqual([]);
    expect(tokens(button, "aria-describedby")).toEqual(["external"]);
  });

  test("does not repeat a tooltip reference that the caller already lists", async () => {
    const first = serverRender(fixture({}));
    const tooltipId = first.container.querySelector('[role="tooltip"]')?.id;
    cleanup();
    document.body.replaceChildren();
    // Hydration reuses the id that React generates for the same tree position.
    const tree = fixture({ "aria-describedby": `external ${tooltipId}` });
    const { button } = serverRender(tree);
    expect(
      tokens(button, "aria-describedby").filter((id) => id === tooltipId),
    ).toHaveLength(1);
  });

  test("keeps the caller reference of an unconnected trigger", () => {
    const { container } = render(
      <>
        <p id="external">Caller help</p>
        <TooltipTrigger aria-describedby="external">Save</TooltipTrigger>
      </>,
    );
    expect(
      container.querySelector("button")?.getAttribute("aria-describedby"),
    ).toBe("external");
  });

  test("composes with a caller render function and a render element", () => {
    const withFunction = serverRender(
      fixture({
        "aria-describedby": "external",
        render: (props) => <button {...props} data-custom="" />,
      }),
    );
    const tooltipId =
      withFunction.container.querySelector('[role="tooltip"]')?.id;
    expect(withFunction.button.hasAttribute("data-custom")).toBe(true);
    expect(tokens(withFunction.button, "aria-describedby")).toEqual([
      "external",
      tooltipId,
    ]);
    cleanup();
    document.body.replaceChildren();

    const withElement = serverRender(
      fixture({
        "aria-describedby": "external",
        render: <button data-custom="" />,
      }),
    );
    expect(withElement.button.hasAttribute("data-custom")).toBe(true);
    expect(tokens(withElement.button, "aria-describedby")[0]).toBe("external");
    expect(tokens(withElement.button, "aria-describedby")).toHaveLength(2);
  });
});
