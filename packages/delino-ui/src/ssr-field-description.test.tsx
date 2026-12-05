// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, render } from "@testing-library/react";
import type * as React from "react";
import { renderToString } from "react-dom/server";
import { Checkbox } from "./checkbox.tsx";
import { NumberInput } from "./number-input.tsx";
import { PasswordInput } from "./password-input.tsx";
import { RadioGroup } from "./radio-group.tsx";
import { Select, SelectOption } from "./select.tsx";
import { Slider } from "./slider.tsx";
import { Switch } from "./switch.tsx";
import { Textarea } from "./textarea.tsx";
import { TextField } from "./text-field.tsx";

const containers: HTMLElement[] = [];

afterEach(() => {
  cleanup();
  for (const container of containers.splice(0)) {
    container.remove();
  }
});

type DescribedProps = {
  label: string;
  description?: React.ReactNode;
  "aria-describedby"?: string;
};

// Each case renders one field component with the given props.
const FIELD_CASES: ReadonlyArray<
  readonly [string, (props: DescribedProps) => React.ReactElement]
> = [
  ["Checkbox", (props) => <Checkbox {...props} />],
  ["TextField", (props) => <TextField {...props} />],
  ["Textarea", (props) => <Textarea {...props} />],
  ["PasswordInput", (props) => <PasswordInput {...props} />],
  ["NumberInput", (props) => <NumberInput {...props} />],
  ["Slider", (props) => <Slider defaultValue={40} {...props} />],
  [
    "Select",
    ({ "aria-describedby": _ignored, ...props }) => (
      <Select {...props}>
        <SelectOption value="a">A</SelectOption>
      </Select>
    ),
  ],
  ["Switch", (props) => <Switch {...props} />],
  [
    "RadioGroup",
    ({ "aria-describedby": _ignored, ...props }) => (
      <RadioGroup {...props}>{null}</RadioGroup>
    ),
  ],
];

const LIST_DESCRIPTION = (
  <ul>
    <li>First rule</li>
    <li>Second rule</li>
  </ul>
);

// The elements that an `aria-describedby` token in the container references.
function describedElements(container: HTMLElement): HTMLElement[] {
  const elements: HTMLElement[] = [];
  for (const owner of container.querySelectorAll("[aria-describedby]")) {
    const tokens = owner.getAttribute("aria-describedby")?.split(/\s+/) ?? [];
    for (const token of tokens) {
      // Generated IDs contain characters that need an attribute selector.
      const target = token
        ? container.querySelector<HTMLElement>(`[id="${token}"]`)
        : null;
      if (target) {
        elements.push(target);
      }
    }
  }
  return elements;
}

function mount(field: React.ReactElement) {
  const container = document.createElement("div");
  // innerHTML runs the markup through the HTML parser, as a browser does for
  // server-rendered documents.
  container.innerHTML = renderToString(field);
  document.body.append(container);
  containers.push(container);
  return container;
}

describe.each(FIELD_CASES)("%s description container", (_name, build) => {
  test("keeps a list inside the described element before and after hydration", async () => {
    const field = build({ label: "Example", description: LIST_DESCRIPTION });
    const container = mount(field);

    const described = describedElements(container);
    expect(described.length).toBeGreaterThan(0);
    expect(
      described.some(
        (element) =>
          element.querySelector("ul") !== null &&
          element.textContent?.includes("Second rule"),
      ),
    ).toBe(true);
    expect(container.querySelector("p ul")).toBeNull();

    render(field, { container, hydrate: true });
    await act(async () => {});

    expect(
      describedElements(container).some(
        (element) => element.querySelector("ul") !== null,
      ),
    ).toBe(true);
  });

  test("keeps plain text in the described element", () => {
    const container = mount(
      build({ label: "Example", description: "Plain help" }),
    );

    expect(
      describedElements(container).some(
        (element) => element.textContent === "Plain help",
      ),
    ).toBe(true);
  });

  test("does not reference a description for an empty description", () => {
    const container = mount(build({ label: "Example", description: "" }));

    // Fields that always render the element hide it, and the others omit it.
    for (const element of describedElements(container)) {
      expect(element.textContent).toBe("");
      expect(element.hidden).toBe(true);
    }
  });
});

describe("caller aria-describedby", () => {
  test.each([
    ["Checkbox", (props: DescribedProps) => <Checkbox {...props} />],
    ["TextField", (props: DescribedProps) => <TextField {...props} />],
  ])("%s keeps the caller's ID before the description ID", (_name, build) => {
    const container = mount(
      build({
        label: "Example",
        description: LIST_DESCRIPTION,
        "aria-describedby": "caller-note",
      }),
    );

    const tokens = container
      .querySelector("[aria-describedby]")
      ?.getAttribute("aria-describedby")
      ?.split(/\s+/);
    expect(tokens?.[0]).toBe("caller-note");
    expect(tokens?.length).toBeGreaterThan(1);
  });
});
