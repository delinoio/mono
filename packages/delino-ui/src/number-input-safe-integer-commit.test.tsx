// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { NumberInput, type NumberInputProps } from "./number-input.tsx";

afterEach(cleanup);

// A range whose maximum is one half step past a grid point, so rounding to the
// nearest grid point passes the safe-integer range. The grid starts at `min`
// and its last point at or below `max` is `lastPoint`.
const range = {
  min: -9007199254740954,
  max: 9007199254740991,
  step: 10,
};
const lastPoint = 9007199254740986;

const commits = [
  {
    key: "Enter",
    commit: (input: HTMLInputElement) =>
      fireEvent.keyDown(input, { key: "Enter" }),
  },
  { key: "blur", commit: (input: HTMLInputElement) => fireEvent.blur(input) },
];

/** Types `text` into a new field, commits it and returns what the field kept. */
async function typeAndCommit(
  text: string,
  commit: (input: HTMLInputElement) => unknown,
  props: Partial<NumberInputProps>,
) {
  const values: (number | null)[] = [];
  const committed: (number | null)[] = [];
  const { container } = render(
    <NumberInput
      label="Tickets"
      name="tickets"
      locale="en-US"
      defaultValue={0}
      onValueChange={(value) => values.push(value)}
      onValueCommit={(value) => committed.push(value)}
      {...props}
    />,
  );
  const input = screen.getByRole<HTMLInputElement>("textbox", {
    name: "Tickets",
  });
  await act(async () => {
    fireEvent.input(input, { target: { value: text } });
  });
  await act(async () => {
    commit(input);
  });
  const submitted = container.querySelector<HTMLInputElement>(
    'input[name="tickets"]',
  );
  return {
    text: input.value,
    selected: values.at(-1),
    committed,
    submitted: submitted?.value,
  };
}

describe.each(commits)(
  "NumberInput commit with $key near the safe-integer maximum",
  ({ commit }) => {
    test("keeps the last grid point for a typed maximum", async () => {
      const result = await typeAndCommit("9007199254740991", commit, range);

      expect(result).toEqual({
        text: "9,007,199,254,740,986",
        selected: lastPoint,
        committed: [lastPoint],
        submitted: String(lastPoint),
      });
    });

    test.each([
      { typed: "9007199254740976", kept: 9007199254740976 },
      { typed: "9007199254740980", kept: 9007199254740976 },
      { typed: "9007199254740982", kept: 9007199254740986 },
    ])("snaps the interior value $typed to $kept", async ({ typed, kept }) => {
      const result = await typeAndCommit(typed, commit, range);

      expect(result.selected).toBe(kept);
      expect(result.committed).toEqual([kept]);
      expect(result.submitted).toBe(String(kept));
    });

    test.each([
      { props: { min: 0, max: 100, step: 7 }, typed: "100", kept: 98 },
      { props: { min: 0, max: 100, step: 7 }, typed: "52", kept: 49 },
      { props: { min: 0, max: 1, step: 0.1 }, typed: "0.34", kept: 0.3 },
      { props: { min: 0, max: 1, step: 0.3 }, typed: "1", kept: 0.9 },
    ])(
      "snaps $typed to $kept in an ordinary range",
      async ({ props, typed, kept }) => {
        const result = await typeAndCommit(typed, commit, props);

        expect(result.text).toBe(String(kept));
        expect(result.selected).toBe(kept);
        expect(result.committed).toEqual([kept]);
      },
    );
  },
);
