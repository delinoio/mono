// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rstest, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  within,
} from "@testing-library/react";
import { renderToString } from "react-dom/server";
import { Toggle, ToggleGroup } from "./toggle.tsx";

afterEach(cleanup);

enum ValueProp {
  Default = "defaultValue",
  Controlled = "value",
}

enum ModeProp {
  Omitted = "omitted",
  Single = "single",
  Multiple = "multiple",
}

const valueProps = [ValueProp.Default, ValueProp.Controlled];

function fixture(
  prop: ValueProp,
  value: string[],
  mode: ModeProp,
  onValueChange?: (value: string[]) => void,
) {
  const props = {
    [prop]: value,
    ...(mode === ModeProp.Omitted
      ? {}
      : { multiple: mode === ModeProp.Multiple }),
  };
  return (
    <ToggleGroup aria-label="View" onValueChange={onValueChange} {...props}>
      <Toggle value="a">A</Toggle>
      <Toggle value="b">B</Toggle>
    </ToggleGroup>
  );
}

// Returns the `aria-pressed` states of A and B in this order.
function pressed(container: HTMLElement) {
  const scope = within(container);
  return ["A", "B"].map((name) =>
    scope.getByRole("button", { name }).getAttribute("aria-pressed"),
  );
}

// Server markup first, then hydrate the same tree in the same container.
async function hydrate(element: React.ReactElement) {
  const container = document.createElement("div");
  container.innerHTML = renderToString(element);
  document.body.append(container);
  const server = pressed(container);
  render(element, { container, hydrate: true });
  await act(async () => {});
  return { container, server };
}

for (const prop of valueProps) {
  for (const mode of [ModeProp.Omitted, ModeProp.Single]) {
    test(`presses only the first ${prop} entry in single mode (${mode}) before and after hydration`, async () => {
      const onValueChange = rstest.fn();
      const { container, server } = await hydrate(
        fixture(prop, ["a", "b"], mode, onValueChange),
      );

      expect(server).toEqual(["true", "false"]);
      expect(pressed(container)).toEqual(["true", "false"]);
      expect(onValueChange).not.toHaveBeenCalled();
    });

    test(`presses the first of a reordered ${prop} list in single mode (${mode})`, async () => {
      const { container, server } = await hydrate(
        fixture(prop, ["b", "a"], mode),
      );

      expect(server).toEqual(["false", "true"]);
      expect(pressed(container)).toEqual(["false", "true"]);
    });
  }

  test(`presses both ${prop} entries with multiple before and after hydration`, async () => {
    const { container, server } = await hydrate(
      fixture(prop, ["a", "b"], ModeProp.Multiple),
    );

    expect(server).toEqual(["true", "true"]);
    expect(pressed(container)).toEqual(["true", "true"]);
  });

  test(`presses neither button for an empty ${prop} list`, async () => {
    const { container, server } = await hydrate(
      fixture(prop, [], ModeProp.Omitted),
    );

    expect(server).toEqual(["false", "false"]);
    expect(pressed(container)).toEqual(["false", "false"]);
  });
}

test("keeps one pressed button when a controlled value update lists two values", async () => {
  const onValueChange = rstest.fn();
  const { container } = await hydrate(
    fixture(ValueProp.Controlled, ["b"], ModeProp.Omitted, onValueChange),
  );
  expect(pressed(container)).toEqual(["false", "true"]);

  render(
    fixture(ValueProp.Controlled, ["b", "a"], ModeProp.Omitted, onValueChange),
    { container },
  );
  expect(pressed(container)).toEqual(["false", "true"]);

  render(
    fixture(ValueProp.Controlled, ["a", "b"], ModeProp.Omitted, onValueChange),
    { container },
  );
  expect(pressed(container)).toEqual(["true", "false"]);

  render(fixture(ValueProp.Controlled, [], ModeProp.Omitted, onValueChange), {
    container,
  });
  expect(pressed(container)).toEqual(["false", "false"]);
  expect(onValueChange).not.toHaveBeenCalled();
});

test("presses both buttons after a controlled update with multiple", async () => {
  const { container } = await hydrate(
    fixture(ValueProp.Controlled, ["b"], ModeProp.Multiple),
  );

  render(fixture(ValueProp.Controlled, ["b", "a"], ModeProp.Multiple), {
    container,
  });

  expect(pressed(container)).toEqual(["true", "true"]);
});

test("lets an explicit empty controlled value win over a default value", async () => {
  const element = (
    <ToggleGroup aria-label="View" value={[]} defaultValue={["a", "b"]}>
      <Toggle value="a">A</Toggle>
      <Toggle value="b">B</Toggle>
    </ToggleGroup>
  );
  const { container, server } = await hydrate(element);

  expect(server).toEqual(["false", "false"]);
  expect(pressed(container)).toEqual(["false", "false"]);
});

test("lets a controlled value win over a default value and shapes it", async () => {
  const element = (
    <ToggleGroup aria-label="View" value={["b", "a"]} defaultValue={["a"]}>
      <Toggle value="a">A</Toggle>
      <Toggle value="b">B</Toggle>
    </ToggleGroup>
  );
  const { container, server } = await hydrate(element);

  expect(server).toEqual(["false", "true"]);
  expect(pressed(container)).toEqual(["false", "true"]);
});

test("moves the selection and reports one value when another button is pressed in an uncontrolled single group", async () => {
  const onValueChange = rstest.fn();
  const { container } = await hydrate(
    <ToggleGroup
      aria-label="View"
      defaultValue={["a"]}
      onValueChange={onValueChange}
    >
      <Toggle value="a">A</Toggle>
      <Toggle value="b">B</Toggle>
    </ToggleGroup>,
  );
  expect(pressed(container)).toEqual(["true", "false"]);

  fireEvent.click(within(container).getByRole("button", { name: "B" }));

  expect(pressed(container)).toEqual(["false", "true"]);
  expect(onValueChange).toHaveBeenCalledTimes(1);
  expect(onValueChange.mock.calls[0]?.[0]).toEqual(["b"]);
});
