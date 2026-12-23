// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, render } from "@testing-library/react";
import type * as React from "react";
import { renderToString } from "react-dom/server";
import { Textarea } from "./textarea.tsx";
import { TextField } from "./text-field.tsx";

afterEach(() => {
  cleanup();
});

const ERROR_MESSAGE = "Enter a value.";
const HELP_TEXT = "Use a full value.";

type FieldsetCase = {
  name: string;
  control: string;
  invalidBorder: string;
  field: (props: { disabled?: boolean }) => React.ReactElement;
};

const CASES: FieldsetCase[] = [
  {
    name: "TextField",
    control: "input",
    invalidBorder: ".dui-text-field[data-invalid] .dui-text-field-input",
    field: (props) => (
      <TextField
        label="Name"
        description={HELP_TEXT}
        error={ERROR_MESSAGE}
        {...props}
      />
    ),
  },
  {
    name: "Textarea",
    control: "textarea",
    invalidBorder: ".dui-text-field[data-invalid] .dui-textarea",
    field: (props) => (
      <Textarea
        label="Bio"
        description={HELP_TEXT}
        error={ERROR_MESSAGE}
        {...props}
      />
    ),
  },
];

/** Waits for the UI SDK to bind the field root and settle its state. */
async function settle() {
  await act(async () => {
    await Promise.resolve();
  });
}

function expectCues(
  container: HTMLElement,
  fieldCase: FieldsetCase,
  invalid: boolean,
) {
  const control = container.querySelector(fieldCase.control);
  expect(control).not.toBeNull();
  const root = control?.closest('[data-slot="field"]');
  expect(root).not.toBeNull();
  expect(control?.getAttribute("aria-invalid") === "true").toBe(invalid);
  expect(root?.hasAttribute("data-invalid")).toBe(invalid);
  expect(container.querySelector(fieldCase.invalidBorder) !== null).toBe(
    invalid,
  );

  const description = container.querySelector(
    '[data-slot="field-description"]',
  );
  expect(description?.textContent).toBe(HELP_TEXT);
  const error = container.querySelector('[data-slot="field-error"]');
  expect(error !== null).toBe(invalid);
  if (error) {
    expect(error.textContent).toBe(ERROR_MESSAGE);
  }

  const described = control?.getAttribute("aria-describedby")?.split(/\s+/);
  expect(described).toEqual(
    invalid ? [description?.id, error?.id] : [description?.id],
  );
  for (const id of described ?? []) {
    expect(container.querySelector(`[id="${id}"]`)).not.toBeNull();
  }
}

describe.each(CASES)("$name inside a native fieldset", (fieldCase) => {
  test("suppresses the invalid cues in a mounted disabled fieldset", async () => {
    const { container } = render(
      <fieldset disabled>{fieldCase.field({})}</fieldset>,
    );
    await settle();
    expectCues(container, fieldCase, false);
  });

  test("suppresses the invalid cues after hydrating a disabled fieldset", async () => {
    const tree = <fieldset disabled>{fieldCase.field({})}</fieldset>;
    const container = document.createElement("div");
    container.innerHTML = renderToString(tree);
    render(tree, { container, hydrate: true });
    await settle();
    expectCues(container, fieldCase, false);
  });

  test("hides and restores the cues when the fieldset toggles", async () => {
    const tree = (disabled: boolean) => (
      <fieldset disabled={disabled}>{fieldCase.field({})}</fieldset>
    );
    const { container, rerender } = render(tree(false));
    await settle();
    expectCues(container, fieldCase, true);

    for (const disabled of [true, false, true, false]) {
      rerender(tree(disabled));
      await settle();
      expectCues(container, fieldCase, !disabled);
    }
  });

  test("keeps the invalid cues in the first legend of a disabled fieldset", async () => {
    const { container } = render(
      <fieldset disabled>
        <legend>{fieldCase.field({})}</legend>
      </fieldset>,
    );
    await settle();
    expectCues(container, fieldCase, true);
  });

  test("still disables a control in a legend under another disabled fieldset", async () => {
    const { container } = render(
      <fieldset disabled>
        <fieldset>
          <legend>{fieldCase.field({})}</legend>
        </fieldset>
      </fieldset>,
    );
    await settle();
    expectCues(container, fieldCase, false);
  });

  test("suppresses the same cues for a disabled prop before and after hydration", async () => {
    const tree = fieldCase.field({ disabled: true });
    const container = document.createElement("div");
    container.innerHTML = renderToString(tree);
    expectCues(container, fieldCase, false);
    render(tree, { container, hydrate: true });
    await settle();
    expectCues(container, fieldCase, false);
  });
});
