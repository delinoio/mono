// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { createRef } from "react";
import { NumberInput, type NumberInputDraft } from "./number-input.tsx";

afterEach(cleanup);

function field(
  value: number,
  disabled: boolean,
  draftRef = createRef<NumberInputDraft>(),
) {
  return (
    <NumberInput
      label="vCPUs"
      value={value}
      onValueChange={() => {}}
      disabled={disabled}
      min={1}
      max={100}
      preserveBelowMin
      validateDraftBounds="max"
      draftRef={draftRef}
    />
  );
}

function input() {
  return screen.getByLabelText<HTMLInputElement>("vCPUs");
}

async function type(value: string) {
  await act(async () => {
    fireEvent.input(input(), { target: { value } });
  });
}

describe("NumberInput disabled drafts", () => {
  test("shows the controlled value while disabled and restores the draft when enabled", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const view = render(field(2, false, draftRef));
    await type("0");
    expect(input().value).toBe("0");

    view.rerender(field(2, true, draftRef));
    expect(input().value).toBe("2");

    view.rerender(field(2, false, draftRef));
    expect(input().value).toBe("0");
  });

  test("keeps the typed draft when the controlled value changes while disabled", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const view = render(field(4, false, draftRef));
    await type("0");
    expect(input().value).toBe("0");

    view.rerender(field(2, true, draftRef));
    expect(input().value).toBe("2");

    view.rerender(field(4, false, draftRef));
    expect(input().value).toBe("0");
  });

  test("shows the controlled value when disabled without a draft", () => {
    const draftRef = createRef<NumberInputDraft>();
    const view = render(field(4, false, draftRef));
    expect(input().value).toBe("4");

    view.rerender(field(2, true, draftRef));
    expect(input().value).toBe("2");

    view.rerender(field(4, false, draftRef));
    expect(input().value).toBe("4");
  });
});
