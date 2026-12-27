// SPDX-License-Identifier: Apache-2.0
import { englishText } from "./text.ts";
import { describe, expect, test } from "@rstest/core";
import {
  AmountError,
  formatCredits,
  paymentHint,
  formatUsd,
  formatCreditInputSyntax,
  parseCredits,
  toAmountInput,
  usd,
  withAmountInputGuidance,
} from "./money.ts";

describe("formatUsd", () => {
  test.each([
    [0n, "$0.00"],
    [1n, "$0.00"],
    [4_999n, "$0.00"],
    [5_000n, "$0.01"],
    [10_000n, "$0.01"],
    [12_345_678n, "$12.35"],
    [12_344_999n, "$12.34"],
    [25_000_000n, "$25.00"],
    [1_234_567_890_000n, "$1,234,567.89"],
    [-1_500_000n, "-$1.50"],
    [-5_000n, "-$0.01"],
    [-4_999n, "$0.00"],
    // Beyond the safe integer range of `number`.
    [9_223_372_036_854_775_807n, "$9,223,372,036,854.78"],
    [-9_223_372_036_854_775_808n, "-$9,223,372,036,854.78"],
  ])("formats %s micro-USD as %s", (micros, text) => {
    expect(formatUsd(micros)).toBe(text);
  });
});

describe("formatCredits", () => {
  test.each([
    [0n, "0 credits"],
    [1n, "0.001 credits"],
    [-1n, "-0.001 credits"],
    [1_000n, "1 credit"],
    [-1_000n, "-1 credit"],
    [1_001n, "1.001 credits"],
    [1_000_000n, "1,000 credits"],
    [1_234_500n, "1,234.5 credits"],
    [9_223_372_036_854_775_807n, "9,223,372,036,854,775.807 credits"],
    [-9_223_372_036_854_775_808n, "-9,223,372,036,854,775.808 credits"],
  ])("formats %s micro-USD as %s", (micros, expected) => {
    expect(formatCredits(micros)).toBe(expected);
  });
});

describe("formatting for the selected language", () => {
  test("formats USD with the conventions of the language and every digit", () => {
    expect(formatUsd(-1_500_000n, "de")).toBe(
      new Intl.NumberFormat("de", {
        style: "currency",
        currency: "USD",
      }).format(-1.5),
    );
    // Beyond the safe integer range of `number`: no digit is lost.
    expect(formatUsd(9_223_372_036_854_775_807n, "de")).toMatch(
      /^9\.223\.372\.036\.854,78\s\$$/,
    );
    expect(formatUsd(12_345_678n, "ja")).toBe("$12.35");
  });
});

describe("credit inputs", () => {
  test.each([
    [0n, "0", "0"],
    [10_000n, "10", "10"],
    [25_010_000n, "25010", "25,010"],
    [9_223_372_036_854_770_000n, "9223372036854770", "9,223,372,036,854,770"],
  ])("round-trips %s micro-USD", (micros, plain, grouped) => {
    expect(toAmountInput(micros)).toBe(plain);
    expect(formatCreditInputSyntax(micros)).toBe(grouped);
    for (const input of [plain, grouped, ` ${grouped} `]) {
      expect(parseCredits(input)).toEqual({ ok: true, micros });
    }
  });
  test.each([
    [" ", AmountError.Empty],
    ["$25", AmountError.Invalid],
    ["25.00", AmountError.TooPrecise],
    ["1,00", AmountError.Invalid],
    ["-10", AmountError.Invalid],
    ["1e3", AmountError.Invalid],
    ["0x10", AmountError.Invalid],
    ["25,001", AmountError.NotWholeCents],
  ])("rejects %j", (input, error) => {
    expect(parseCredits(input)).toEqual({ ok: false, error });
  });
  test("shows the pre-tax payment for a valid draft", () => {
    expect(paymentHint("25,010", englishText)).toBe(
      "Payment before tax: $25.01.",
    );
    expect(paymentHint("25001", englishText)).toBeUndefined();
    expect(paymentHint("9223372036854780", englishText)).toBeUndefined();
  });
  test("appends an accepted example to a hint", () => {
    const guidance = withAmountInputGuidance(undefined, usd(25n));
    expect(guidance).toContain("for example 25,000.");
    expect(withAmountInputGuidance("Limit.", usd(25n))).toBe(
      `Limit. ${guidance}`,
    );
  });
});
