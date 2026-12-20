// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { act, cleanup, render, within } from "@testing-library/react";
import type * as React from "react";
import { renderToString } from "react-dom/server";
import { NumberInput } from "./number-input.tsx";
import { PasswordInput } from "./password-input.tsx";
import { Switch } from "./switch.tsx";
import { Textarea } from "./textarea.tsx";
import { TextField } from "./text-field.tsx";

// A failed assertion must not leave its container in the document, where it
// would add controls to the queries of later tests.
afterEach(() => {
  cleanup();
  document.body.replaceChildren();
});

type NameProps = {
  "aria-label"?: string;
  "aria-labelledby"?: string;
};

// PasswordInput starts visible so that its control has the textbox role, which
// the accessible name queries need. Its hidden state wires the same attributes.
const fields: ReadonlyArray<{
  name: string;
  role: string;
  render: (props: NameProps) => React.ReactElement;
}> = [
  {
    name: "PasswordInput",
    role: "textbox",
    render: (props) => (
      <PasswordInput label="Visible label" defaultVisible {...props} />
    ),
  },
  {
    name: "TextField",
    role: "textbox",
    render: (props) => <TextField label="Visible label" {...props} />,
  },
  {
    name: "Textarea",
    role: "textbox",
    render: (props) => <Textarea label="Visible label" {...props} />,
  },
  {
    name: "Switch",
    role: "switch",
    render: (props) => <Switch label="Visible label" {...props} />,
  },
  {
    name: "NumberInput",
    role: "textbox",
    render: (props) => <NumberInput label="Visible label" {...props} />,
  },
];

const cases: ReadonlyArray<{
  title: string;
  props: NameProps;
  expectedName: string;
}> = [
  { title: "only a visible label", props: {}, expectedName: "Visible label" },
  {
    title: "a caller aria-label",
    props: { "aria-label": "Caller name" },
    expectedName: "Caller name",
  },
  {
    title: "a caller aria-labelledby that names an element",
    props: { "aria-labelledby": "external-name" },
    expectedName: "External name",
  },
  {
    title: "a caller aria-labelledby and a caller aria-label",
    props: { "aria-label": "Caller name", "aria-labelledby": "external-name" },
    expectedName: "External name",
  },
  {
    title: "a blank caller aria-label",
    props: { "aria-label": "   " },
    expectedName: "Visible label",
  },
  {
    title: "a blank caller aria-labelledby",
    props: { "aria-labelledby": "   " },
    expectedName: "Visible label",
  },
  {
    title: "a caller aria-label and a blank aria-labelledby",
    props: { "aria-label": "Caller name", "aria-labelledby": "   " },
    expectedName: "Caller name",
  },
];

for (const field of fields) {
  for (const { title, props, expectedName } of cases) {
    test(`${field.name} with ${title} is named "${expectedName}" before and after hydration`, async () => {
      const fixture = (
        <>
          <span id="external-name">External name</span>
          {field.render(props)}
        </>
      );
      const container = document.createElement("div");
      container.innerHTML = renderToString(fixture);
      document.body.append(container);
      const scope = within(container);

      const control = scope.getByRole(field.role, { name: expectedName });
      // The visible label stays rendered whichever name the control takes.
      expect(scope.getByText("Visible label")).toBeTruthy();

      render(fixture, { container, hydrate: true });
      await act(async () => {});

      expect(scope.getByRole(field.role, { name: expectedName })).toBe(control);
      expect(scope.getByText("Visible label")).toBeTruthy();
      expect(scope.getAllByRole(field.role)).toHaveLength(1);
    });
  }
}

test("PasswordInput keeps the caller aria-label on its hidden password control", async () => {
  const fixture = (
    <PasswordInput label="Visible label" aria-label="Pass code" />
  );
  const container = document.createElement("div");
  container.innerHTML = renderToString(fixture);
  document.body.append(container);
  const control = container.querySelector("input") as HTMLInputElement;

  expect(control.type).toBe("password");
  expect(control.getAttribute("aria-label")).toBe("Pass code");
  expect(control.getAttribute("aria-labelledby")).toBe("");

  render(fixture, { container, hydrate: true });
  await act(async () => {});

  expect(container.querySelector("input")).toBe(control);
  expect(control.getAttribute("aria-label")).toBe("Pass code");
  expect(control.getAttribute("aria-labelledby")).toBe("");
});
