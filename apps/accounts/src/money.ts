// SPDX-License-Identifier: Apache-2.0
import { englishText, type MessageKey, type Text } from "./text.ts";

/**
 * Money helpers. Every amount is a `bigint` of micro-USD (1 USD =
 * 1,000,000), as the API sends it. Nothing here converts an amount to
 * `number`: parsing works on the decimal text and formatting on integer
 * division, and rounding happens only for display
 * (docs/repository-billing-contract.md).
 */

/** Micro-USD in one USD. */
export const MICROS_PER_USD = 1_000_000n;
const MICROS_PER_CREDIT = 1_000n;

/** Micro-USD in one cent. Paddle amounts are whole cents. */
export const MICROS_PER_CENT = 10_000n;

/**
 * The debt from which the owner cannot delete a billing account: $0.01. The
 * server (`deletionDebtLimitUSDMicros`) enforces the same limit; a smaller
 * debt stays on the deleted account.
 */
export const DELETION_DEBT_LIMIT_MICROS = MICROS_PER_CENT;

/**
 * The largest whole-cent amount that fits a signed 64-bit integer, in
 * micro-USD (the largest `int64` is 9223372036854775807, which is not a
 * whole number of cents). Every amount a user enters is sent as an `int64`
 * `*_usd_micros` field, so an entered amount above this value cannot be
 * sent (docs/repository-billing-contract.md).
 */
export const MAX_WHOLE_CENT_INT64_USD_MICROS = 9_223_372_036_854_770_000n;

/** Converts whole USD to micro-USD. */
export function usd(whole: bigint): bigint {
  return whole * MICROS_PER_USD;
}

/**
 * The monthly subscription price in micro-USD when the server does not send
 * one. The overview tab and the create-account dialog both show it.
 */
export const DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS = usd(10n);

/** Why a typed amount was rejected. */
export enum AmountError {
  Empty = "empty",
  Invalid = "invalid",
  TooPrecise = "too-precise",
  NotWholeCents = "not-whole-cents",
}

export type ParsedAmount =
  { ok: true; micros: bigint } | { ok: false; error: AmountError };

export function parseCredits(text: string): ParsedAmount {
  const value = text.trim();
  if (!value) return { ok: false, error: AmountError.Empty };
  if (!/^(?:\d{1,3}(?:,\d{3})+|\d+)$/.test(value)) {
    return {
      ok: false,
      error: /^\d+\.\d+$/.test(value)
        ? AmountError.TooPrecise
        : AmountError.Invalid,
    };
  }
  const micros = BigInt(value.replaceAll(",", "")) * MICROS_PER_CREDIT;
  if (micros % MICROS_PER_CENT !== 0n) {
    return { ok: false, error: AmountError.NotWholeCents };
  }
  return { ok: true, micros };
}

/** The catalog keys of the parse errors, for a field error. */
const AMOUNT_ERROR_KEYS = {
  [AmountError.Empty]: "validation.amountRequired",
  [AmountError.Invalid]: "validation.amountInvalid",
  [AmountError.TooPrecise]: "validation.amountTooPrecise",
  [AmountError.NotWholeCents]: "validation.amountNotWholeCents",
} as const satisfies Record<AmountError, MessageKey>;

/** The message of a parse error, for a field error. */
export function amountErrorMessage(
  error: AmountError,
  text: Text = englishText,
): string {
  return text.t(AMOUNT_ERROR_KEYS[error]);
}

/**
 * Divides with rounding half away from zero. Used only to round a value for
 * display.
 */
function divRound(value: bigint, divisor: bigint): bigint {
  const negative = value < 0n;
  const abs = negative ? -value : value;
  const rounded = (abs + divisor / 2n) / divisor;
  return negative ? -rounded : rounded;
}

/**
 * The exact decimal text of `scaled / 10^decimals`, for example `-1234.57`.
 * `Intl.NumberFormat` formats this text without converting it to `number`,
 * so amounts beyond the safe integer range keep every digit.
 */
function decimalText(
  scaled: bigint,
  decimals: number,
): Intl.StringNumericLiteral {
  const negative = scaled < 0n;
  const abs = negative ? -scaled : scaled;
  const unit = 10n ** BigInt(decimals);
  const fraction =
    decimals === 0 ? "" : `.${(abs % unit).toString().padStart(decimals, "0")}`;
  return `${negative ? "-" : ""}${abs / unit}${fraction}` as Intl.StringNumericLiteral;
}

export function formatUsd(micros: bigint, lang = englishText.lang): string {
  return new Intl.NumberFormat(lang, {
    style: "currency",
    currency: "USD",
  }).format(decimalText(divRound(micros, MICROS_PER_CENT), 2));
}

export function formatCredits(
  micros: bigint,
  text: Text = englishText,
): string {
  const count = new Intl.NumberFormat(text.lang, {
    maximumFractionDigits: 3,
  }).format(decimalText(micros, 3));
  const magnitude = micros < 0n ? -micros : micros;
  const plural =
    magnitude === MICROS_PER_CREDIT
      ? 1
      : magnitude < 2n * MICROS_PER_CREDIT
        ? 0
        : 2;
  return text.plural("billing.credits", plural, { count });
}

export function toAmountInput(micros: bigint): string {
  return (micros / MICROS_PER_CREDIT).toString();
}

export function formatCreditInputSyntax(micros: bigint): string {
  return (micros / MICROS_PER_CREDIT).toLocaleString("en-US");
}

export function paymentHint(input: string, text: Text): string | undefined {
  const parsed = parseCredits(input);
  return parsed.ok && parsed.micros <= MAX_WHOLE_CENT_INT64_USD_MICROS
    ? text.t("topUp.payment", { price: formatUsd(parsed.micros, text.lang) })
    : undefined;
}

export function withAmountInputGuidance(
  hint: string | undefined,
  exampleUsdMicros: bigint,
  text: Text = englishText,
  payment?: string,
): string {
  const guidance = text.t("amount.inputSyntax", {
    example: formatCreditInputSyntax(exampleUsdMicros),
  });
  return [hint, guidance, payment].filter(Boolean).join(" ");
}
