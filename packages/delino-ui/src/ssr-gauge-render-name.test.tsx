// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render, within } from "@testing-library/react";
import type * as React from "react";
import { renderToString } from "react-dom/server";
import { Meter } from "./meter.tsx";
import { Progress } from "./progress.tsx";
import { Slider } from "./slider.tsx";

type NameProps = {
  "aria-label"?: string;
  "aria-labelledby"?: string;
};

type RenderProp = React.ComponentProps<typeof Progress>["render"] &
  React.ComponentProps<typeof Meter>["render"] &
  React.ComponentProps<typeof Slider>["render"];

type Case = {
  name: string;
  role: string;
  label: string;
  /** Accessible names of the thumbs, which the root name never changes. */
  thumbs: readonly string[];
  component: (props: NameProps & { render: RenderProp }) => React.ReactElement;
};

const CASES: Case[] = [
  {
    name: "Progress",
    role: "progressbar",
    label: "Upload",
    thumbs: [],
    component: (props) => <Progress label="Upload" value={5} {...props} />,
  },
  {
    name: "Meter",
    role: "meter",
    label: "Storage used",
    thumbs: [],
    component: (props) => <Meter label="Storage used" value={5} {...props} />,
  },
  {
    name: "range Slider",
    role: "group",
    label: "Price",
    thumbs: ["Price 1 of 2", "Price 2 of 2"],
    component: (props) => (
      <Slider label="Price" defaultValue={[10, 80]} {...props} />
    ),
  },
];

/** The two forms of a custom root that carries the given naming props. */
const RENDER_FORMS: {
  form: string;
  renderRoot: (names: NameProps) => RenderProp;
}[] = [
  {
    form: "element",
    renderRoot: (names) => <section {...names} />,
  },
  {
    form: "callback",
    renderRoot: (names) => (props: React.ComponentProps<"section">) => (
      <section {...props} {...names} />
    ),
  },
];

type Scenario = {
  scenario: string;
  direct?: NameProps;
  custom?: NameProps;
  /** The expected root name. `undefined` means the visible label. */
  expected?: string;
};

const SCENARIOS: Scenario[] = [
  { scenario: "no custom name" },
  {
    scenario: "a custom aria-label",
    custom: { "aria-label": "Popup uploads" },
    expected: "Popup uploads",
  },
  {
    scenario: "a custom aria-labelledby",
    custom: { "aria-labelledby": "external" },
    expected: "External name",
  },
  {
    scenario: "both custom names",
    custom: { "aria-label": "Popup uploads", "aria-labelledby": "external" },
    expected: "External name",
  },
  {
    scenario: "blank custom names",
    custom: { "aria-label": " ", "aria-labelledby": " " },
  },
  {
    scenario: "an empty custom aria-labelledby",
    custom: { "aria-labelledby": "" },
  },
  {
    scenario: "a blank custom aria-labelledby with an aria-label",
    custom: { "aria-label": "Popup uploads", "aria-labelledby": " " },
    expected: "Popup uploads",
  },
  {
    scenario: "an undefined custom aria-labelledby",
    custom: { "aria-labelledby": undefined },
  },
  {
    scenario: "a direct aria-label",
    direct: { "aria-label": "Direct name" },
    expected: "Direct name",
  },
  {
    scenario: "a direct aria-labelledby and a custom aria-label",
    direct: { "aria-labelledby": "external" },
    custom: { "aria-label": "Popup uploads" },
    expected: "External name",
  },
  {
    scenario: "a direct aria-label and a custom aria-labelledby",
    direct: { "aria-label": "Direct name" },
    custom: { "aria-labelledby": "external" },
    expected: "External name",
  },
];

afterEach(() => {
  cleanup();
  document.body.replaceChildren();
});

describe.each(CASES)("$name custom render name", (testCase) => {
  const { role, label, thumbs, component } = testCase;

  for (const { form, renderRoot } of RENDER_FORMS) {
    test.each(SCENARIOS)(
      `names the ${form} root in server markup and after hydration with $scenario`,
      ({ direct, custom, expected = label }) => {
        const fixture = (
          <>
            <span id="external">External name</span>
            {component({ ...direct, render: renderRoot(custom ?? {}) })}
          </>
        );
        const container = document.createElement("div");
        container.innerHTML = renderToString(fixture);
        document.body.append(container);
        const root = container.querySelector("section");
        const view = within(container);

        const assertNames = () => {
          expect(view.getByRole(role, { name: expected })).toBe(root);
          expect(view.getByText(label)).toBeTruthy();
          for (const thumb of thumbs) {
            expect(view.getByRole("slider", { name: thumb })).toBeTruthy();
          }
        };

        assertNames();
        const recoverable: unknown[] = [];
        render(fixture, {
          container,
          hydrate: true,
          onRecoverableError: (error) => recoverable.push(error),
        });
        assertNames();
        expect(recoverable).toEqual([]);
      },
    );
  }
});
