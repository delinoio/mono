// SPDX-License-Identifier: Apache-2.0
import {
  amountErrorMessage,
  formatCreditInputSyntax,
  MAX_WHOLE_CENT_INT64_USD_MICROS,
  parseCredits,
  usd,
} from "./money.ts";
import { englishText, type Text } from "./text.ts";

/** A field value that passed validation, or the message of the field error. */
export type Checked<T> = { ok: true; value: T } | { ok: false; error: string };

/** Upper limit of a billing account name, in Unicode code points. */
export const MAX_ACCOUNT_NAME_LENGTH = 100;

/**
 * The white space that Go's `strings.TrimSpace` removes (`unicode.IsSpace`):
 * U+0009 to U+000D, U+0020, U+0085, U+00A0, U+1680, U+2000 to U+200A,
 * U+2028, U+2029, U+202F, U+205F and U+3000. The API server trims billing
 * account names, display names, usernames and email addresses with it.
 * `String.prototype.trim` differs: it also removes U+FEFF and does not
 * remove U+0085, so the app cannot use it for a value that the server trims.
 * Keep this set equal to `unicode.IsSpace`.
 */
const GO_SPACE_CLASS =
  "\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000";
const GO_SPACE_EDGES = new RegExp(
  `^[${GO_SPACE_CLASS}]+|[${GO_SPACE_CLASS}]+$`,
  "g",
);

/** Removes the white space at the start and the end like `strings.TrimSpace`. */
export function trimGoSpace(input: string): string {
  return input.replace(GO_SPACE_EDGES, "");
}

/**
 * Checks a billing account name like the server: 1 to 100 Unicode code
 * points after the white space at the start and the end is removed (the set
 * of Go's `strings.TrimSpace`, see `trimGoSpace`), and no control
 * characters.
 */
export function checkAccountName(
  input: string,
  text: Text = englishText,
): Checked<string> {
  const name = trimGoSpace(input);
  if (name === "") {
    return { ok: false, error: text.t("validation.nameRequired") };
  }
  if ([...name].length > MAX_ACCOUNT_NAME_LENGTH) {
    return {
      ok: false,
      error: text.t("validation.nameTooLong", {
        max: new Intl.NumberFormat(text.lang).format(MAX_ACCOUNT_NAME_LENGTH),
      }),
    };
  }
  if (/\p{Cc}/u.test(name)) {
    return { ok: false, error: text.t("validation.nameControlCharacters") };
  }
  return { ok: true, value: name };
}

/** Upper limit of an email address in bytes (UTF-8). */
const MAX_EMAIL_BYTES = 254;

// Go's net/mail allows RFC 5322 dot-atoms, including non-ASCII Unicode
// scalar values, in both parts of a plain address.
const EMAIL_ATOM =
  /^[a-z0-9!#$%&'*+/=?^`_{|}~\u0080-\uD7FF\uE000-\u{10FFFF}-]+$/iu;
const IPV4_ADDRESS = /^(?:0|[1-9][0-9]{0,2})(?:\.(?:0|[1-9][0-9]{0,2})){3}$/;
const IPV6_CHARACTERS = /^[0-9a-f:.]+$/i;

// Go treats these characters as part of the mailbox address. Reject each
// matched pair when it surrounds a pasted address.
const EMAIL_WRAPPER_PAIRS = [
  ["‹", "›"],
  ["«", "»"],
  ["“", "”"],
  ["＜", "＞"],
] as const;

function isEmailDotAtom(value: string): boolean {
  return value.split(".").every((atom) => EMAIL_ATOM.test(atom));
}

function isEmailDomain(domain: string): boolean {
  if (isEmailDotAtom(domain)) return true;
  if (!domain.startsWith("[") || !domain.endsWith("]")) return false;

  // The Go version in go.mod parses the bracket contents as a bare IP address.
  const address = domain.slice(1, -1);
  if (IPV4_ADDRESS.test(address)) {
    return address.split(".").every((octet) => Number(octet) <= 255);
  }
  if (!IPV6_CHARACTERS.test(address)) return false;

  try {
    new URL(`http://[${address}]/`);
    return true;
  } catch {
    return false;
  }
}

/** Checks an invitation email address (`local@domain`, at most 254 bytes). */
export function checkEmail(
  input: string,
  text: Text = englishText,
): Checked<string> {
  const email = trimGoSpace(input);
  if (email === "") {
    return { ok: false, error: text.t("validation.emailRequired") };
  }
  const [local = "", domain = "", extra] = email.split("@", 3);
  const hasWrapper = EMAIL_WRAPPER_PAIRS.some(
    ([opening, closing]) =>
      email.startsWith(opening) && email.endsWith(closing),
  );
  if (
    new TextEncoder().encode(email).length > MAX_EMAIL_BYTES ||
    extra !== undefined ||
    hasWrapper ||
    !isEmailDotAtom(local) ||
    !isEmailDomain(domain)
  ) {
    return {
      ok: false,
      error: text.t("validation.emailInvalid"),
    };
  }
  return { ok: true, value: email };
}

/** Limits of a manual top-up. */
export const TOP_UP_MIN_USD_MICROS = usd(25n);
export const TOP_UP_MAX_USD_MICROS = usd(10_000n);

/** Minimums of the automatic top-up settings. */
export const AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS = usd(10n);
export const AUTO_TOP_UP_MIN_AMOUNT_USD_MICROS = usd(25n);

/**
 * The amount that the input guidance of a field shows as its example: it is
 * accepted by `checkTopUpAmount`, the automatic top-up threshold and amount
 * checks and `checkAlertThreshold`, and it uses a thousands separator.
 */
export const AMOUNT_INPUT_EXAMPLE_USD_MICROS = usd(25n);

/**
 * The example of the automatic top-up monthly cap. The cap must be at least
 * the top-up amount, so the example is the largest amount a top-up can have.
 */
export const MONTHLY_CAP_INPUT_EXAMPLE_USD_MICROS = TOP_UP_MAX_USD_MICROS;

/** Default low-balance alert threshold. */
export const DEFAULT_ALERT_THRESHOLD_USD_MICROS = usd(10n);

/**
 * Checks a multiple of 10 credits with optional limits (inclusive). Every
 * comparison is between `bigint` micro-USD values. An amount never exceeds
 * `MAX_WHOLE_CENT_INT64_USD_MICROS`, the largest value that the API field
 * (`int64`) can carry; a smaller `limits.max` takes precedence.
 */
export function checkAmount(
  input: string,
  limits: { min?: bigint; max?: bigint } = {},
  text: Text = englishText,
): Checked<bigint> {
  const parsed = parseCredits(input);
  if (!parsed.ok) {
    return { ok: false, error: amountErrorMessage(parsed.error, text) };
  }
  if (limits.min !== undefined && parsed.micros < limits.min) {
    return {
      ok: false,
      error: text.t("validation.amountMin", {
        amount: formatCreditInputSyntax(limits.min),
      }),
    };
  }
  const max =
    limits.max !== undefined && limits.max < MAX_WHOLE_CENT_INT64_USD_MICROS
      ? limits.max
      : MAX_WHOLE_CENT_INT64_USD_MICROS;
  if (parsed.micros > max) {
    return {
      ok: false,
      error: text.t("validation.amountMax", {
        amount: formatCreditInputSyntax(max),
      }),
    };
  }
  return { ok: true, value: parsed.micros };
}

/** Checks a manual top-up: 25,000 to 10,000,000 credits in steps of 10. */
export function checkTopUpAmount(
  input: string,
  text: Text = englishText,
): Checked<bigint> {
  return checkAmount(
    input,
    { min: TOP_UP_MIN_USD_MICROS, max: TOP_UP_MAX_USD_MICROS },
    text,
  );
}

export interface AutoTopUpInput {
  enabled: boolean;
  threshold: string;
  amount: string;
  monthlyCap: string;
}

export interface AutoTopUpValues {
  enabled: boolean;
  thresholdUsdMicros: bigint;
  amountUsdMicros: bigint;
  monthlyCapUsdMicros: bigint;
}

export type AutoTopUpField = "threshold" | "amount" | "monthlyCap";

export type AutoTopUpErrors = Partial<Record<AutoTopUpField, string>>;

/**
 * Checks the automatic top-up settings like the server. When enabled: a
 * threshold of at least 10,000 credits, an amount from 25,000 to 10,000,000
 * credits and a monthly cap of at least the amount, all in steps of 10.
 * When disabled, the values are kept and must be empty (zero) or
 * non-negative multiples of 10 credits.
 */
export function checkAutoTopUp(
  input: AutoTopUpInput,
  text: Text = englishText,
):
  | { ok: true; value: AutoTopUpValues }
  | { ok: false; errors: AutoTopUpErrors } {
  const errors: AutoTopUpErrors = {};
  const read = (
    key: AutoTopUpField,
    value: string,
    min: bigint | undefined,
    max?: bigint,
  ): bigint => {
    if (!input.enabled && value.trim() === "") return 0n;
    const checked = checkAmount(value, { min, max }, text);
    if (!checked.ok) {
      errors[key] = checked.error;
      return 0n;
    }
    return checked.value;
  };
  const threshold = read(
    "threshold",
    input.threshold,
    input.enabled ? AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS : undefined,
  );
  const amount = read(
    "amount",
    input.amount,
    input.enabled ? AUTO_TOP_UP_MIN_AMOUNT_USD_MICROS : undefined,
    input.enabled ? TOP_UP_MAX_USD_MICROS : undefined,
  );
  const monthlyCap = read("monthlyCap", input.monthlyCap, undefined);
  if (
    input.enabled &&
    errors.monthlyCap === undefined &&
    errors.amount === undefined &&
    monthlyCap < amount
  ) {
    errors.monthlyCap = text.t("validation.monthlyCapBelowAmount", {
      amount: formatCreditInputSyntax(amount),
    });
  }
  if (Object.keys(errors).length > 0) {
    return { ok: false, errors };
  }
  return {
    ok: true,
    value: {
      enabled: input.enabled,
      thresholdUsdMicros: threshold,
      amountUsdMicros: amount,
      monthlyCapUsdMicros: monthlyCap,
    },
  };
}

/** Checks a low-balance alert threshold: zero or a positive multiple of 10 credits. */
export function checkAlertThreshold(
  input: string,
  text: Text = englishText,
): Checked<bigint> {
  return checkAmount(input, { min: 0n }, text);
}
