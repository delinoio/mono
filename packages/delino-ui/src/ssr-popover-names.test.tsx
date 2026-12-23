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
import {
  Popover as SdkPopover,
  PopoverContent as SdkPopoverContent,
  PopoverDescription as SdkPopoverDescription,
  PopoverTitle as SdkPopoverTitle,
  PopoverTrigger as SdkPopoverTrigger,
} from "@ui-sdk/react/popover";
import type * as React from "react";
import { renderToString } from "react-dom/server";
import {
  createPopoverController,
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverTitle,
  PopoverTrigger,
} from "./popover.tsx";

// happy-dom lacks the popover API. Stubbing it lets the UI SDK render the
// popover in place, as it does on the server, where `renderToString` cannot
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

function getDialog(container: HTMLElement) {
  const dialog = container.querySelector('[role="dialog"]');
  if (!dialog) {
    throw new Error("No popover dialog in the markup.");
  }
  return dialog;
}

/**
 * The text of the elements that `attribute` of the dialog references, or
 * `undefined` when the attribute is absent. A reference to a missing element
 * reads as `null`, which no expectation below accepts.
 */
function referenced(container: HTMLElement, attribute: string) {
  const value = getDialog(container).getAttribute(attribute);
  if (value === null) {
    return undefined;
  }
  return value
    .split(/\s+/)
    .map(
      (id) =>
        container.querySelector(`#${CSS.escape(id)}`)?.textContent ?? null,
    );
}

function relationships(container: HTMLElement) {
  return {
    labelledBy: referenced(container, "aria-labelledby"),
    describedBy: referenced(container, "aria-describedby"),
  };
}

const trigger = <PopoverTrigger>Options</PopoverTrigger>;
const title = <PopoverTitle>Filter options</PopoverTitle>;
const description = <PopoverDescription>Choose one filter.</PopoverDescription>;

const bound = {
  labelledBy: ["Filter options"],
  describedBy: ["Choose one filter."],
};

/** Server-render, check, hydrate the same markup and check again. */
async function expectStable(
  tree: React.ReactElement,
  expected: ReturnType<typeof relationships>,
) {
  const { container } = serverRender(tree);
  expect(relationships(container)).toEqual(expected);
  const dialog = getDialog(container);

  const { reported, rerender } = await hydrate(container, tree);

  expect(reported).toEqual([]);
  expect(getDialog(container)).toBe(dialog);
  expect(relationships(container)).toEqual(expected);
  return { container, rerender };
}

describe("initially open popover in server markup", () => {
  test("binds the title and description with an in-tree trigger", async () => {
    const { container } = await expectStable(
      <Popover defaultOpen>
        {trigger}
        <PopoverContent>
          {title}
          {description}
        </PopoverContent>
      </Popover>,
      bound,
    );

    const scope = within(container);
    expect(scope.getByRole("dialog", { name: "Filter options" })).toBe(
      getDialog(container),
    );
  });

  test("binds them without an in-tree trigger", async () => {
    await expectStable(
      <>
        <button type="button">Outside</button>
        <Popover open>
          <PopoverContent>
            {title}
            {description}
          </PopoverContent>
        </Popover>
      </>,
      bound,
    );
  });

  test("finds them in host elements, fragments and arrays", async () => {
    await expectStable(
      <Popover open>
        <PopoverContent>
          <div>
            <>{[<div key="head">{title}</div>]}</>
          </div>
          {[
            <PopoverDescription key="d">Choose one filter.</PopoverDescription>,
          ]}
        </PopoverContent>
      </Popover>,
      bound,
    );
  });

  test("binds them when the popover keeps focus on open", async () => {
    await expectStable(
      <Popover open>
        <PopoverContent initialFocus="none">
          {title}
          {description}
        </PopoverContent>
      </Popover>,
      bound,
    );
  });

  test("binds the unwrapped UI SDK parts too", async () => {
    await expectStable(
      <SdkPopover defaultOpen>
        <SdkPopoverTrigger>Options</SdkPopoverTrigger>
        <SdkPopoverContent>
          <SdkPopoverTitle>Filter options</SdkPopoverTitle>
          <SdkPopoverDescription>Choose one filter.</SdkPopoverDescription>
        </SdkPopoverContent>
      </SdkPopover>,
      bound,
    );
  });

  test("references caller ids on the title and description", async () => {
    const { container } = await expectStable(
      <Popover open>
        <PopoverContent>
          <PopoverTitle id="filters-title">Filter options</PopoverTitle>
          <PopoverDescription id="filters-description">
            Choose one filter.
          </PopoverDescription>
        </PopoverContent>
      </Popover>,
      bound,
    );

    const dialog = getDialog(container);
    expect(dialog.getAttribute("aria-labelledby")).toBe("filters-title");
    expect(dialog.getAttribute("aria-describedby")).toBe("filters-description");
  });

  test("keeps the trigger name when there is no title", async () => {
    await expectStable(
      <Popover defaultOpen>
        {trigger}
        <PopoverContent>{description}</PopoverContent>
      </Popover>,
      { labelledBy: ["Options"], describedBy: ["Choose one filter."] },
    );
  });

  test("keeps the name of a trigger with a caller id after the content", async () => {
    await expectStable(
      <Popover defaultOpen>
        <PopoverContent>{description}</PopoverContent>
        <PopoverTrigger id="options-trigger">Options</PopoverTrigger>
      </Popover>,
      { labelledBy: ["Options"], describedBy: ["Choose one filter."] },
    );
  });

  test("keeps the fallback to a trigger that another component renders", async () => {
    function Toolbar() {
      return <PopoverTrigger>Options</PopoverTrigger>;
    }
    await expectStable(
      <Popover defaultOpen>
        <Toolbar />
        <PopoverContent>{description}</PopoverContent>
      </Popover>,
      { labelledBy: ["Options"], describedBy: ["Choose one filter."] },
    );
  });

  test("omits the description reference when there is none", async () => {
    await expectStable(
      <Popover defaultOpen>
        {trigger}
        <PopoverContent>{title}</PopoverContent>
      </Popover>,
      { labelledBy: ["Filter options"], describedBy: undefined },
    );
  });

  test("references nothing without a title, description or trigger", async () => {
    await expectStable(
      <Popover open>
        <PopoverContent aria-label="Filters">Body</PopoverContent>
      </Popover>,
      { labelledBy: undefined, describedBy: undefined },
    );
  });

  test("finds a trigger inside the content", async () => {
    await expectStable(
      <Popover open>
        <PopoverContent>
          <PopoverTrigger>Options</PopoverTrigger>
        </PopoverContent>
      </Popover>,
      { labelledBy: ["Options"], describedBy: undefined },
    );
  });

  test("lets a caller aria-labelledby replace the title reference", async () => {
    await expectStable(
      <>
        <span id="own-name">Own name</span>
        <Popover open>
          <PopoverContent aria-labelledby="own-name">
            {title}
            {description}
          </PopoverContent>
        </Popover>
      </>,
      { labelledBy: ["Own name"], describedBy: ["Choose one filter."] },
    );
  });

  test("names the popover by a trigger outside it once that connects", async () => {
    const controller = createPopoverController();
    const tree = (
      <>
        <PopoverTrigger controller={controller}>Outside</PopoverTrigger>
        <Popover controller={controller} open>
          <PopoverContent>Body</PopoverContent>
        </Popover>
      </>
    );
    const { container } = serverRender(tree);
    expect(relationships(container).labelledBy).toBeUndefined();

    const { reported } = await hydrate(container, tree);

    expect(reported).toEqual([]);
    await waitFor(() =>
      expect(relationships(container).labelledBy).toEqual(["Outside"]),
    );
  });

  test("drops references to parts that are removed after hydration", async () => {
    const tree = (parts: React.ReactNode) => (
      <Popover defaultOpen>
        {trigger}
        <PopoverContent>{parts}</PopoverContent>
      </Popover>
    );
    const { container, rerender } = await expectStable(
      tree([
        <PopoverTitle key="title">Filter options</PopoverTitle>,
        <PopoverDescription key="description">
          Choose one filter.
        </PopoverDescription>,
      ]),
      bound,
    );

    await act(async () => {
      rerender(tree(null));
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    expect(relationships(container)).toEqual({
      labelledBy: ["Options"],
      describedBy: undefined,
    });
  });
});

test("opening a closed popover keeps its name, description, focus and Escape", async () => {
  const view = render(
    <Popover>
      {trigger}
      <PopoverContent>
        {title}
        {description}
        <input aria-label="Query" />
      </PopoverContent>
    </Popover>,
  );
  const opener = view.getByRole("button", { name: "Options" });
  opener.focus();

  fireEvent.click(opener);

  const dialog = await view.findByRole("dialog", { name: "Filter options" });
  await waitFor(() => expect(relationships(document.body)).toEqual(bound));
  await waitFor(() =>
    expect(document.activeElement).toBe(
      view.getByRole("textbox", { name: "Query" }),
    ),
  );

  fireEvent.keyDown(dialog.querySelector("input") as HTMLElement, {
    key: "Escape",
  });

  await waitFor(() => expect(view.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(opener));
});
