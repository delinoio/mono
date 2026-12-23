// SPDX-License-Identifier: Apache-2.0
import {
  afterAll,
  afterEach,
  beforeAll,
  describe,
  expect,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { renderToString } from "react-dom/server";
import { Select, SelectOption } from "./select.tsx";

// happy-dom lacks the popover API. Without it the UI SDK portals the list to
// the body, which a server renderer cannot do. Stubbing the API makes the SDK
// render the list in place, as it does on the server and in current browsers.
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

function expectNamedListbox(container: HTMLElement, name: string) {
  const listbox = within(container).getByRole("listbox", { name });
  const ids = listbox.getAttribute("aria-labelledby")?.split(/\s+/) ?? [];
  expect(ids.length).toBeGreaterThan(0);
  for (const id of ids) {
    expect(container.querySelector(`[id="${id}"]`)).not.toBeNull();
  }
  return listbox;
}

describe("Select listbox name", () => {
  test("names an initially open list before and after hydration", async () => {
    const field = (
      <Select defaultOpen defaultValue="monthly" label="Plan">
        <SelectOption value="monthly">Monthly</SelectOption>
      </Select>
    );
    const container = document.createElement("div");
    container.innerHTML = renderToString(field);
    document.body.append(container);

    const listbox = expectNamedListbox(container, "Plan");
    const option = within(listbox).getByRole("option", { name: "Monthly" });
    expect(option.getAttribute("aria-selected")).toBe("true");

    render(field, { container, hydrate: true });
    await act(async () => {});

    expect(expectNamedListbox(container, "Plan")).toBe(listbox);
    expect(option.getAttribute("aria-selected")).toBe("true");
    expect(
      within(container).getByRole("combobox", { name: "Plan" }),
    ).toBeTruthy();
  });

  test("keeps the names when a closed list is opened with the keyboard", async () => {
    const values: (string | null)[] = [];
    render(
      <Select label="Role" onValueChange={(value) => values.push(value)}>
        <SelectOption value="viewer">Viewer</SelectOption>
        <SelectOption value="editor">Editor</SelectOption>
      </Select>,
    );
    const trigger = screen.getByRole("combobox", { name: "Role" });

    await act(async () => {
      fireEvent.keyDown(trigger, { key: "ArrowDown" });
    });
    expectNamedListbox(document.body, "Role");

    await act(async () => {
      fireEvent.click(screen.getByRole("option", { name: "Editor" }));
    });
    expect(values).toEqual(["editor"]);
    expect(trigger.textContent).toContain("Editor");
    expect(screen.getByRole("combobox", { name: "Role" })).toBe(trigger);
  });
});
