// SPDX-License-Identifier: Apache-2.0

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

/** Reads a date string of a service, or `null` when it is not a date. */
export function dateMs(value: string | null | undefined): number | null {
  if (!value) return null;
  const ms = Date.parse(value);
  return Number.isNaN(ms) ? null : ms;
}

/** "4 min. ago" for the last week, and a date for older times. */
export function formatAgo(ms: number, lang: string, nowMs = Date.now()) {
  // A clock difference to the service must not show a time in the future.
  const age = Math.max(0, nowMs - ms);
  const relative = new Intl.RelativeTimeFormat(lang, {
    numeric: "auto",
    style: "short",
  });
  if (age < HOUR) return relative.format(-Math.floor(age / MINUTE), "minute");
  if (age < DAY) return relative.format(-Math.floor(age / HOUR), "hour");
  if (age < 7 * DAY) return relative.format(-Math.floor(age / DAY), "day");
  return new Intl.DateTimeFormat(lang, { dateStyle: "medium" }).format(ms);
}

/** A time for data that is not current: only the time for today. */
export function formatTime(ms: number, lang: string, nowMs = Date.now()) {
  const sameDay =
    new Date(ms).toDateString() === new Date(nowMs).toDateString();
  return new Intl.DateTimeFormat(
    lang,
    sameDay
      ? { timeStyle: "short" }
      : { dateStyle: "medium", timeStyle: "short" },
  ).format(ms);
}

export function formatNumber(value: number, lang: string, digits = 0) {
  return new Intl.NumberFormat(lang, { maximumFractionDigits: digits }).format(
    value,
  );
}

export function formatPercent(value: number, lang: string) {
  return new Intl.NumberFormat(lang, {
    style: "percent",
    maximumFractionDigits: 1,
  }).format(value);
}
