// SPDX-License-Identifier: Apache-2.0
import { language, type MessageKey, t } from "./i18n";
import {
  display,
  isSecretKey,
  redactValue,
  secretMask,
  type Values,
} from "./operations";

export { redactValue };

const formats = new Map<string, Intl.NumberFormat>();

/** A number format for the selected language. */
function numberFormat(options?: Intl.NumberFormatOptions): Intl.NumberFormat {
  const key = language() + JSON.stringify(options);
  let format = formats.get(key);
  if (!format) {
    format = new Intl.NumberFormat(language(), options);
    formats.set(key, format);
  }
  return format;
}

/** Formats an amount in US dollars. */
export function formatUSD(
  amount: number,
  options: Intl.NumberFormatOptions,
): string {
  return numberFormat({
    style: "currency",
    currency: "USD",
    ...options,
  }).format(amount);
}

export function formatExactUSD(whole: string, fraction: string): string {
  const digits = numberFormat({ useGrouping: false });
  const amount = BigInt(whole);
  // BigInt has no negative zero, so format -0 as a number to keep the sign of
  // a negative amount whose whole-dollar part is zero.
  const value = amount === 0n && whole.startsWith("-") ? -0 : amount;
  return numberFormat({
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })
    .formatToParts(value)
    .map(({ type, value }) =>
      type === "fraction"
        ? fraction
            .padEnd(2, "0")
            .replace(/\d/g, (digit) => digits.format(+digit))
        : value,
    )
    .join("");
}

export enum BadgeTone {
  Neutral = "neutral",
  Accent = "accent",
  Success = "success",
  Warning = "warning",
  Danger = "danger",
}

export function isZeroTime(value: unknown): boolean {
  if (value == null || value === "") return true;
  return String(value).startsWith("0001-01-01T");
}

export function formatMicroUSD(value: unknown): string {
  if (typeof value === "bigint") {
    const negative = value < 0n;
    const micros = negative ? -value : value;
    const whole = micros / 1_000_000n;
    const fraction = (micros % 1_000_000n)
      .toString()
      .padStart(6, "0")
      .replace(/0+$/, "")
      .padEnd(2, "0");
    return formatExactUSD(`${negative ? "-" : ""}${whole}`, fraction);
  }
  // Dividing a large safe integer by 1,000,000 rounds in floating point and can
  // change the last micro-USD digit, so format exact integers as BigInt.
  if (typeof value === "number" && Number.isSafeInteger(value)) {
    return formatMicroUSD(BigInt(value));
  }
  if (typeof value !== "number" || Number.isNaN(value)) return "—";
  return formatUSD(value / 1_000_000, {
    minimumFractionDigits: 2,
    maximumFractionDigits: 6,
  });
}

export function formatNumber(value: unknown): string {
  if (typeof value === "bigint") return numberFormat().format(value);
  if (typeof value !== "number" || Number.isNaN(value)) return "—";
  return numberFormat().format(value);
}

/** The decimal separator that the selected language displays. */
export function decimalSeparator(): string {
  return (
    numberFormat()
      .formatToParts(0.5)
      .find((part) => part.type === "decimal")?.value ?? "."
  );
}

/** A number with a fixed count of decimals. */
export function formatDecimal(value: number, digits: number): string {
  return numberFormat({
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  }).format(value);
}

/** Formats a fractional rate as a percentage. */
export function formatPercent(value: unknown): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  return numberFormat({
    style: "percent",
    maximumFractionDigits: 2,
  }).format(value);
}

export function formatCompactTokens(value: unknown): string {
  if (typeof value === "bigint") {
    if (value <= 0n) return "—";
    return numberFormat({
      notation: "compact",
      maximumFractionDigits: value >= 1_000_000n ? 1 : 0,
    }).format(value);
  }
  if (typeof value !== "number" || Number.isNaN(value) || value <= 0)
    return "—";
  return numberFormat({
    notation: "compact",
    maximumFractionDigits: value >= 1_000_000 ? 1 : 0,
  }).format(value);
}

/** Scales a decimal rate by moving its decimal point six places. */
export function exactPerMillion(rate: string) {
  const match = /^(\d+)(?:\.(\d+))?(?:e([+-]?\d{1,2}))?$/i.exec(rate);
  if (!match) return undefined;
  const [, whole, fraction = "", exponent = "0"] = match;
  const digits = whole + fraction;
  const point = whole.length + Number(exponent) + 6;
  const scaledWhole = digits
    .slice(0, Math.max(0, point))
    .padEnd(Math.max(0, point), "0")
    .replace(/^0+/, "");
  const scaledFraction = (
    "0".repeat(Math.max(0, -point)) + digits.slice(Math.max(0, point))
  ).replace(/0+$/, "");
  return { whole: scaledWhole || "0", fraction: scaledFraction };
}

export function formatPerMillionUSD(perToken: unknown): string {
  if (perToken == null || perToken === "") return "—";
  const amount = exactPerMillion(String(perToken));
  if (amount) return formatExactUSD(amount.whole, amount.fraction);

  const parsed = Number(perToken);
  if (!Number.isFinite(parsed)) return String(perToken);
  return formatUSD(parsed * 1_000_000, {
    minimumFractionDigits: 2,
    maximumFractionDigits: 4,
  });
}

export function formatDateTime(
  value: unknown,
  { year, second }: Pick<Intl.DateTimeFormatOptions, "year" | "second"> = {},
): string {
  if (isZeroTime(value)) return "—";
  const date = new Date(String(value));
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleString(language(), {
    year,
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second,
  });
}

export function formatDateShort(value: unknown): string {
  if (isZeroTime(value)) return "—";
  const date = new Date(String(value));
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleDateString(language(), {
    month: "short",
    day: "numeric",
  });
}

/** Formats a calendar date with its year for dates that can span years. */
export function formatDateShortWithYear(value: unknown): string {
  if (isZeroTime(value)) return "—";
  const date = new Date(String(value));
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleDateString(language(), {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

/**
 * The value of a `datetime-local` input for a time, in the local time zone and
 * to the minute. With `seconds`, keep nonzero seconds and milliseconds so an
 * unchanged form does not change the instant. Empty for a missing time.
 */
export function dateTimeInputValue(
  value: unknown,
  { seconds = false }: { seconds?: boolean } = {},
): string {
  if (isZeroTime(value)) return "";
  const date = new Date(String(value));
  if (Number.isNaN(date.getTime())) return "";
  const pad = (part: number, width = 2) => String(part).padStart(width, "0");
  const day = `${pad(date.getFullYear(), 4)}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
  const minute = `${day}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
  if (!seconds) return minute;
  const second = date.getSeconds();
  const milliseconds = date.getMilliseconds();
  if (second === 0 && milliseconds === 0) return minute;
  return `${minute}:${pad(second)}${milliseconds ? `.${pad(milliseconds, 3)}` : ""}`;
}

/** `inline` gives the form for the middle of a sentence. */
export function formatRelativeTime(value: unknown, inline = false): string {
  if (isZeroTime(value)) return t("time.never");
  const date = new Date(String(value));
  if (Number.isNaN(date.getTime())) return String(value);
  const diffMs = Date.now() - date.getTime();
  const absSec = Math.round(Math.abs(diffMs) / 1000);
  if (absSec < 60)
    return diffMs < 0
      ? t("time.withinMinute")
      : t(inline ? "time.justNowInline" : "time.justNow");
  const mins = Math.round(absSec / 60);
  if (mins < 60)
    return t(diffMs >= 0 ? "time.minutesAgo" : "time.inMinutes", {
      count: mins,
    });
  const hours = Math.round(mins / 60);
  if (hours < 24)
    return t(diffMs >= 0 ? "time.hoursAgo" : "time.inHours", {
      count: hours,
    });
  const days = Math.round(hours / 24);
  if (days < 30)
    return t(diffMs >= 0 ? "time.daysAgo" : "time.inDays", {
      count: days,
    });
  return formatDateShortWithYear(value);
}

export function formatDuration(ms: unknown): string {
  if (typeof ms !== "number" || Number.isNaN(ms)) return "—";
  if (ms >= 1000) return t("common.ms", { value: formatNumber(ms) });
  return t("common.msValue", { ms: Math.round(ms) });
}

const isoDateTime =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;
const perTokenRates: Record<string, true> = {
  InputUSD: true,
  OutputUSD: true,
  CachedUSD: true,
  CacheWriteUSD: true,
};

/** Fields that hold an identifier keep the value as received. */
function isIdentifierField(key: string): boolean {
  return (
    key.toLowerCase() === "id" ||
    key.toLowerCase() === "key" ||
    /(?:ID|Id|_id|_ID)$/.test(key)
  );
}

export function formatCell(key: string, value: unknown): string {
  if (value == null || value === "" || isZeroTime(value)) return "—";
  if (
    key === "MicroUSD" &&
    (typeof value === "number" || typeof value === "bigint")
  )
    return formatMicroUSD(value);
  if (
    perTokenRates[key] &&
    (typeof value === "string" || typeof value === "number")
  )
    return formatPerMillionUSD(value);
  if (typeof value === "boolean") return t(value ? "common.yes" : "common.no");
  if (Array.isArray(value)) return String(value.length);
  if (typeof value === "object") return display(value);
  if (typeof value === "number" || typeof value === "bigint")
    return isIdentifierField(key) ? String(value) : formatNumber(value);
  if (typeof value === "string" && isoDateTime.test(value))
    return isIdentifierField(key)
      ? value
      : key === "RetiresAt"
        ? formatDateShortWithYear(value)
        : formatDateTime(value, { year: "numeric" });
  return String(value);
}

export function statusTone(status: string): BadgeTone {
  const lower = status.toLowerCase();
  if (
    lower === "active" ||
    lower === "ok" ||
    lower === "healthy" ||
    lower === "fresh" ||
    lower === "success" ||
    lower === "confirmed" ||
    lower.startsWith("2")
  ) {
    return BadgeTone.Success;
  }
  if (
    lower.includes("revok") ||
    lower.includes("error") ||
    lower.includes("fail") ||
    lower.includes("block") ||
    lower.includes("unhealthy") ||
    lower.startsWith("4") ||
    lower.startsWith("5")
  ) {
    return BadgeTone.Danger;
  }
  if (
    lower.includes("pend") ||
    lower.includes("degrad") ||
    lower.includes("stale") ||
    lower.includes("cool") ||
    lower.includes("retir") ||
    lower.includes("unsettled")
  ) {
    return BadgeTone.Warning;
  }
  if (
    lower.includes("run") ||
    lower.includes("sched") ||
    lower.includes("mock")
  ) {
    return BadgeTone.Accent;
  }
  return BadgeTone.Neutral;
}

const healthLabels: Record<string, MessageKey | undefined> = {
  healthy: "health.healthy",
  degraded: "health.degraded",
  stale: "health.stale",
  unhealthy: "health.unhealthy",
  unknown: "health.unknown",
};

/** The name of a health state. A state that the console does not know stays as received. */
export function healthLabel(health: string): string {
  const label = healthLabels[health.toLowerCase()];
  return label ? t(label) : health.charAt(0).toUpperCase() + health.slice(1);
}

// The YAML card is submitted back as the complete configuration, so mask only
// string values. `redactValue` also masks lists, and whole entries with a secret
// name, which would drop a provider or alias that the user named "secret".
export function redactSecretStrings(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(redactSecretStrings);
  if (value && typeof value === "object")
    return Object.fromEntries(
      Object.entries(value as Values).map(([key, item]) => [
        key,
        typeof item === "string" && isSecretKey(key)
          ? secretMask
          : redactSecretStrings(item),
      ]),
    );
  return value;
}

export function asRecord(value: unknown): Values {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Values)
    : {};
}

export function asArray<T = Values>(value: unknown): T[] {
  return Array.isArray(value) ? (value as T[]) : [];
}
/** Compares two JSON values without depending on the key order of objects. */
export function sameValue(left: unknown, right: unknown): boolean {
  if (Object.is(left, right)) return true;
  if (
    left === null ||
    right === null ||
    typeof left !== "object" ||
    typeof right !== "object"
  )
    return false;
  if (Array.isArray(left) || Array.isArray(right))
    return (
      Array.isArray(left) &&
      Array.isArray(right) &&
      left.length === right.length &&
      left.every((value, index) => sameValue(value, right[index]))
    );
  const leftRecord = left as Record<string, unknown>;
  const rightRecord = right as Record<string, unknown>;
  const keys = Object.keys(leftRecord);
  return (
    keys.length === Object.keys(rightRecord).length &&
    keys.every(
      (key) =>
        Object.hasOwn(rightRecord, key) &&
        sameValue(leftRecord[key], rightRecord[key]),
    )
  );
}

// Only simple words stay plain. The Gateway parses the preview back, so anything
// that YAML could read as another type or syntax must be quoted.
const plainScalar = /^[A-Za-z_](?:[A-Za-z0-9_./ -]*[A-Za-z0-9_./-])?$/;
const reservedScalar = /^(?:null|true|false|yes|no|on|off|y|n)$/i;

function yamlString(value: string): string {
  if (plainScalar.test(value) && !reservedScalar.test(value)) return value;
  // A JSON string is a YAML double-quoted scalar, but YAML rejects or folds
  // these characters when they appear unescaped.
  return JSON.stringify(value).replace(
    /[\u007f-\u009f\u2028\u2029\ufeff\ufffe\uffff]/g,
    (char) => `\\u${char.charCodeAt(0).toString(16).padStart(4, "0")}`,
  );
}

export function toYamlPreview(value: unknown, indent = 0): string {
  const pad = "  ".repeat(indent);
  if (value === null || value === undefined) return "null";
  if (typeof value === "boolean" || typeof value === "number")
    return String(value);
  if (typeof value === "string") return yamlString(value);
  if (Array.isArray(value)) {
    if (value.length === 0) return "[]";
    return value
      .map((item) => {
        if (item && typeof item === "object") {
          const nested = toYamlPreview(item, indent + 1);
          const lines = nested.split("\n");
          return `${pad}- ${lines[0].trimStart()}${lines.length > 1 ? "\n" + lines.slice(1).join("\n") : ""}`;
        }
        return `${pad}- ${toYamlPreview(item, indent + 1)}`;
      })
      .join("\n");
  }
  const entries = Object.entries(value as Values).filter(
    ([, v]) => v !== undefined,
  );
  if (entries.length === 0) return "{}";
  return entries
    .map(([key, v]) => {
      const k = yamlString(key);
      if (v && typeof v === "object") {
        const isEmpty = Array.isArray(v)
          ? v.length === 0
          : Object.keys(v as Values).length === 0;
        if (isEmpty) return `${pad}${k}: ${Array.isArray(v) ? "[]" : "{}"}`;
        return `${pad}${k}:\n${toYamlPreview(v, indent + 1)}`;
      }
      return `${pad}${k}: ${toYamlPreview(v, indent + 1)}`;
    })
    .join("\n");
}
