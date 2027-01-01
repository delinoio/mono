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
import {
  NumberInput,
  type NumberInputDraft,
  type NumberInputProps,
} from "./number-input.tsx";

afterEach(cleanup);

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
  const draftRef = createRef<NumberInputDraft>();
  const reports: boolean[] = [];
  render(
    <NumberInput
      label="Minutes"
      locale="en-US"
      defaultValue={5}
      min={1}
      max={1_000_000}
      draftRef={draftRef}
      validateDraftBounds
      onDraftChange={(invalid) => reports.push(invalid)}
      {...props}
    />,
  );
  const input = screen.getByRole<HTMLInputElement>("textbox", {
    name: "Minutes",
  });
  await act(async () => {
    fireEvent.input(input, { target: { value: text } });
  });
  await act(async () => {
    commit(input);
  });
  return {
    text: input.value,
    invalid: draftRef.current?.isInvalid(),
    hasFraction: draftRef.current?.hasFraction(),
    hasMalformedGrouping: draftRef.current?.hasMalformedGrouping(),
    reported: reports.at(-1),
  };
}

describe("NumberInput digit grouping", () => {
  test.each([
    ["en-US", "1,2,3"],
    ["en-US", "12,5"],
    ["en-US", "1,20"],
    ["en-US", "1,,200"],
    ["en-US", ",500"],
    ["en-US", "12,"],
    ["en-US", "1,200 000"],
    ["en-US", "1 2 3"],
    ["en-US", "1.0,0"],
    ["en-US", "1.0 0"],
    ["en-US", "12.0 00"],
    ["en-US", "1.0\u00a00"],
    ["de", "1.5"],
    ["de", "1.2.3"],
    ["de", "12.00"],
    ["de", "1,0 0"],
    ["de", "12,00 0"],
    ["de", "1,0.0"],
    ["fr", "1,0 0"],
    ["fr", "12,00 0"],
    ["es", "12.5"],
    ["pt-BR", "1.20"],
    ["fr", "12 5"],
    ["de-CH", "12'5"],
    ["ko", "12,5"],
    ["ja", "1,2,3"],
    ["zh-Hans", "1,2,3"],
    ["en-IN", "100,000"],
  ])("keeps %s text %s as an invalid draft", async (locale, text) => {
    for (const { commit } of commits) {
      for (const validateDraftBounds of [true, "max"] as const) {
        expect(
          await typeAndCommit(text, commit, { locale, validateDraftBounds }),
        ).toMatchObject({
          text,
          invalid: true,
          hasMalformedGrouping: true,
          reported: true,
        });
        cleanup();
      }
    }
  });

  test.each([
    ["en-US", "120", 120],
    ["en-US", "1200", 1200],
    ["en-US", "1,200", 1200],
    ["en-US", "1 200", 1200],
    ["en-US", "100,000", 100000],
    ["en-US", " 1,200 ", 1200],
    ["en-IN", "1,00,000", 100000],
    ["ko", "1,200", 1200],
    ["ja", "1,200", 1200],
    ["zh-Hans", "1,200", 1200],
    ["de", "1.200", 1200],
    ["de", "100.000", 100000],
    ["de", "1 200", 1200],
    ["es", "1.200", 1200],
    ["pt-BR", "1.200", 1200],
    ["fr", "1 200", 1200],
    ["fr", "1\u202f200", 1200],
    ["fr", "1\u00a0200", 1200],
    ["de-CH", "1'200", 1200],
    ["de-CH", "1\u2019200", 1200],
    ["ar-EG", "١٬٢٠٠", 1200],
  ])("accepts %s text %s", async (locale, text, value) => {
    // The group separator depends on the ICU data of the runtime.
    const shown = new Intl.NumberFormat(locale).format(value);
    for (const { commit } of commits) {
      expect(await typeAndCommit(text, commit, { locale })).toMatchObject({
        text: shown,
        invalid: false,
        hasMalformedGrouping: false,
        reported: false,
      });
      cleanup();
    }
  });

  test("leaves grouping to the SDK without bounds validation", async () => {
    for (const { commit } of commits) {
      expect(
        await typeAndCommit("1,2,3", commit, {
          validateDraftBounds: false,
          onDraftChange: undefined,
        }),
      ).toMatchObject({
        text: "123",
        invalid: false,
        hasFraction: false,
        hasMalformedGrouping: false,
      });
      cleanup();
    }
  });
});
