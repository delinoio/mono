// SPDX-License-Identifier: Apache-2.0
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  BillingAccountRole,
  InvitationState,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  LedgerEntryKind,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  BillingStatus,
  BillingStatusReason,
  Meter,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import {
  englishText,
  type MessageKey,
  type PluralKey,
  type Text,
} from "./text.ts";

/** A protobuf response can contain an enum number absent from the local schema. */
function withUnknown<
  Keys extends Record<number, MessageKey> & { 0: MessageKey },
>(keys: Keys): (value: Extract<keyof Keys, number>) => MessageKey {
  return (value) => keys[value] ?? keys[0];
}

/** Catalog keys for enum labels. The zero-value key is the display fallback. */
export const labels = {
  role: withUnknown({
    [BillingAccountRole.UNSPECIFIED]: "role.unknown",
    [BillingAccountRole.OWNER]: "role.owner",
    [BillingAccountRole.ADMIN]: "role.admin",
    [BillingAccountRole.VIEWER]: "role.viewer",
  } as const satisfies Record<BillingAccountRole, MessageKey>),
  invitationState: withUnknown({
    [InvitationState.UNSPECIFIED]: "invitationState.unknown",
    [InvitationState.PENDING]: "invitationState.pending",
    [InvitationState.ACCEPTED]: "invitationState.accepted",
    [InvitationState.REVOKED]: "invitationState.revoked",
    [InvitationState.EXPIRED]: "invitationState.expired",
  } as const satisfies Record<InvitationState, MessageKey>),
  subscriptionStatus: withUnknown({
    [SubscriptionStatus.UNSPECIFIED]: "subscriptionStatus.unknown",
    [SubscriptionStatus.NONE]: "subscriptionStatus.none",
    [SubscriptionStatus.PENDING]: "subscriptionStatus.pending",
    [SubscriptionStatus.ACTIVE]: "subscriptionStatus.active",
    [SubscriptionStatus.PAST_DUE]: "subscriptionStatus.pastDue",
    [SubscriptionStatus.CANCELED]: "subscriptionStatus.canceled",
  } as const satisfies Record<SubscriptionStatus, MessageKey>),
  ledgerKind: withUnknown({
    [LedgerEntryKind.UNSPECIFIED]: "ledgerKind.unknown",
    [LedgerEntryKind.SUBSCRIPTION_CREDIT]: "ledgerKind.subscriptionCredit",
    [LedgerEntryKind.MANUAL_TOP_UP]: "ledgerKind.manualTopUp",
    [LedgerEntryKind.AUTO_TOP_UP]: "ledgerKind.autoTopUp",
    [LedgerEntryKind.USAGE]: "ledgerKind.usage",
    [LedgerEntryKind.EXPIRY]: "ledgerKind.expiry",
    [LedgerEntryKind.REFUND]: "ledgerKind.refund",
    [LedgerEntryKind.CHARGEBACK_REVERSAL]: "ledgerKind.chargebackReversal",
  } as const satisfies Record<LedgerEntryKind, MessageKey>),
  meter: withUnknown({
    [Meter.SANDRUN_CI_JOB]: "meter.job",
    [Meter.SANDFLOW_STEP]: "meter.step",
    [Meter.GATEWAY_INFERENCE]: "meter.inference",
    [Meter.SANDFLOW_R2_STORAGE]: "meter.runStorage",
    [Meter.UNSPECIFIED]: "meter.unknown",
    [Meter.OWNSAND_RELAY_EGRESS]: "meter.relayEgress",
    [Meter.OWNSAND_R2_STORAGE]: "meter.snapshotStorage",
    [Meter.OWNSAND_CLASS_A_RPC]: "meter.classARpc",
    [Meter.OWNSAND_CLASS_B_RPC]: "meter.classBRpc",
  } as const satisfies Record<Meter, MessageKey>),
  billingStatus: withUnknown({
    [BillingStatus.UNSPECIFIED]: "billingStatus.unknown",
    [BillingStatus.ALLOWED]: "billingStatus.active",
    [BillingStatus.BLOCKED]: "billingStatus.blocked",
    [BillingStatus.SUSPENDED]: "billingStatus.suspended",
  } as const satisfies Record<BillingStatus, MessageKey>),
  /** A reason without text has no key. */
  billingStatusReason: {
    [BillingStatusReason.UNSPECIFIED]: undefined,
    [BillingStatusReason.NONE]: undefined,
    [BillingStatusReason.NO_ACTIVE_SUBSCRIPTION]:
      "billingStatusReason.noActiveSubscription",
    [BillingStatusReason.NON_POSITIVE_BALANCE]:
      "billingStatusReason.noCreditLeft",
  } as const satisfies Record<BillingStatusReason, MessageKey | undefined>,
};

/**
 * Names of the services. They are product names, so they are not
 * translated; an unknown service uses the catalog text.
 */
const SERVICE_NAMES = {
  [ServiceId.UNSPECIFIED]: undefined,
  [ServiceId.SANDRUN]: "SandRun",
  [ServiceId.SANDFLOW]: "SandFlow",
  [ServiceId.GATEWAY]: "Gateway Cloud",
  [ServiceId.OWNSAND]: "OwnSand",
} as const satisfies Record<ServiceId, string | undefined>;

/** The name of a service. */
export function serviceName(
  service: ServiceId,
  text: Text = englishText,
): string {
  return SERVICE_NAMES[service] ?? text.t("service.unknown");
}

/** Plural groups of the units of the meters, for quantities. */
const METER_UNITS = {
  [Meter.SANDRUN_CI_JOB]: "quantity.jobs",
  [Meter.SANDFLOW_STEP]: "quantity.steps",
  [Meter.GATEWAY_INFERENCE]: "quantity.requests",
  [Meter.SANDFLOW_R2_STORAGE]: "quantity.byteSeconds",
  [Meter.UNSPECIFIED]: undefined,
  [Meter.OWNSAND_RELAY_EGRESS]: "quantity.bytes",
  [Meter.OWNSAND_R2_STORAGE]: "quantity.byteSeconds",
  [Meter.OWNSAND_CLASS_A_RPC]: "quantity.calls",
  [Meter.OWNSAND_CLASS_B_RPC]: "quantity.calls",
} as const satisfies Record<Meter, PluralKey | undefined>;

/**
 * Stable meter identifiers of `LedgerEntry.meter` (`<service>.<meter>`) and
 * their enum values.
 */
const METER_IDS: ReadonlyMap<string, Meter> = new Map([
  ["sandrun.ci_job", Meter.SANDRUN_CI_JOB],
  ["sandflow.step", Meter.SANDFLOW_STEP],
  ["gateway.inference", Meter.GATEWAY_INFERENCE],
  ["sandflow.r2_storage", Meter.SANDFLOW_R2_STORAGE],
  ["ownsand.relay_egress", Meter.OWNSAND_RELAY_EGRESS],
  ["ownsand.r2_storage", Meter.OWNSAND_R2_STORAGE],
  ["ownsand.class_a_rpc", Meter.OWNSAND_CLASS_A_RPC],
  ["ownsand.class_b_rpc", Meter.OWNSAND_CLASS_B_RPC],
]);

/** Stable service identifiers of `LedgerEntry.service`. */
const SERVICE_IDS: ReadonlyMap<string, ServiceId> = new Map([
  ["sandrun", ServiceId.SANDRUN],
  ["sandflow", ServiceId.SANDFLOW],
  ["gateway", ServiceId.GATEWAY],
  ["ownsand", ServiceId.OWNSAND],
]);

/** The meter of a stable meter identifier, or undefined for an unknown one. */
export function meterFromId(id: string): Meter | undefined {
  return METER_IDS.get(id);
}

/** The label of a stable service identifier; an unknown one shows as is. */
export function serviceLabel(id: string, text: Text = englishText): string {
  const service = SERVICE_IDS.get(id);
  return service === undefined ? id : serviceName(service, text);
}

/** The label of a stable meter identifier; an unknown one shows as is. */
export function meterLabel(id: string, text: Text = englishText): string {
  const meter = meterFromId(id);
  return meter === undefined ? id : text.t(labels.meter(meter));
}

/** Formats an integer count for the language, exactly (no `number`). */
export function formatCount(value: bigint, lang = englishText.lang): string {
  return new Intl.NumberFormat(lang).format(value);
}

/**
 * The plural rules of an integer read only its small values and its remainder
 * by 1,000,000, so a larger count can be replaced by a small one with the same
 * remainder.
 */
const PLURAL_RULE_MODULUS = 1_000_000n;

/**
 * The `number` that selects the plural form of `quantity`.
 *
 * Workaround: `Intl.PluralRules` takes no `bigint`, and `Number(quantity)`
 * rounds a large count. ICU also classifies `1e18` and its multiples as `one`
 * in French and Portuguese. Remove it when `Intl.PluralRules.select` classifies
 * a `bigint` exactly in all supported browsers.
 */
function pluralOperand(quantity: bigint): number {
  // Plural rules ignore the sign.
  const count = quantity < 0n ? -quantity : quantity;
  return Number(
    count < PLURAL_RULE_MODULUS
      ? count
      : PLURAL_RULE_MODULUS + (count % PLURAL_RULE_MODULUS),
  );
}

/** Formats a meter quantity with the unit of the meter. */
export function formatQuantity(
  quantity: bigint,
  meter: Meter | undefined,
  text: Text = englishText,
): string {
  const unit = meter === undefined ? undefined : METER_UNITS[meter];
  const count = formatCount(quantity, text.lang);
  // The operand only selects the plural form; the shown count is the exact
  // `bigint` text.
  return unit === undefined
    ? count
    : text.plural(unit, pluralOperand(quantity), { count });
}

/**
 * The Date of a protobuf Timestamp with sub-millisecond nanoseconds truncated.
 *
 * Workaround: `timestampDate` from `@bufbuild/protobuf/wkt` rounds nanoseconds
 * to the nearest millisecond, so a timestamp in the last 500 microseconds of a
 * day shows the next day at 00:00. Truncating keeps the calendar day and time
 * of the timestamp. Remove it when `timestampDate` truncates or the app needs
 * sub-millisecond display.
 */
function timestampToDate(ts: Timestamp): Date {
  return new Date(Number(ts.seconds) * 1000 + Math.trunc(ts.nanos / 1_000_000));
}

/**
 * Formats a protobuf Timestamp as a date and time with the given time zone,
 * or the browser time zone when none is given.
 *
 * The short zone name or offset suffixes the time, so repeated local times
 * during a daylight saving change stay distinguishable.
 */
function formatTimeInZone(
  ts: Timestamp | undefined,
  lang: string,
  timeZone?: string,
): string {
  if (ts === undefined) return "—";
  const date = timestampToDate(ts);
  const zoneOptions: Intl.DateTimeFormatOptions =
    timeZone === undefined ? {} : { timeZone };
  const time = date.toLocaleString(lang, {
    dateStyle: "medium",
    timeStyle: "short",
    ...zoneOptions,
  });
  // `dateStyle` and `timeStyle` cannot be combined with `timeZoneName`, so the
  // zone name or offset comes from a separate formatter.
  const zone = new Intl.DateTimeFormat(lang, {
    ...zoneOptions,
    timeZoneName: "short",
  })
    .formatToParts(date)
    .find((part) => part.type === "timeZoneName")?.value;
  return zone === undefined ? time : `${time} ${zone}`;
}

/**
 * Formats a protobuf Timestamp as a date and time with the browser time zone.
 *
 * The short zone name or offset suffixes the time, so repeated local times
 * during a daylight saving change stay distinguishable.
 */
export function formatTime(
  ts: Timestamp | undefined,
  lang = englishText.lang,
): string {
  return formatTimeInZone(ts, lang);
}

/**
 * Formats a protobuf Timestamp as a date and time in UTC with the short zone
 * name, for times that the API defines in UTC regardless of the browser zone.
 */
export function formatUtcTime(
  ts: Timestamp | undefined,
  lang = englishText.lang,
): string {
  return formatTimeInZone(ts, lang, "UTC");
}

/** Formats a protobuf Timestamp as a date in the language. */
export function formatDate(
  ts: Timestamp | undefined,
  lang = englishText.lang,
): string {
  if (ts === undefined) return "—";
  return timestampToDate(ts).toLocaleDateString(lang, { dateStyle: "medium" });
}

/**
 * Formats a date string of the Logto Account API. A missing value gives an
 * empty string, and a value that is not a date is returned unchanged.
 */
export function formatIsoDate(value: string | undefined, lang: string): string {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(lang, {
    month: "short",
    day: "numeric",
    year: "numeric",
  }).format(date);
}

/**
 * Formats a date string of the Logto Account API as the local date and short
 * time. A missing value gives an empty string, and a value that is not a date
 * is returned unchanged.
 */
export function formatIsoDateTime(
  value: string | undefined,
  lang: string,
): string {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(lang, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

/** A UTC calendar month. */
export interface UtcMonth {
  year: number;
  /** 1 to 12. */
  month: number;
}

/** The UTC calendar month of a time. */
export function utcMonthOf(date: Date): UtcMonth {
  return { year: date.getUTCFullYear(), month: date.getUTCMonth() + 1 };
}

/** Moves a month by `delta` months. */
export function addMonths(value: UtcMonth, delta: number): UtcMonth {
  const index = value.year * 12 + (value.month - 1) + delta;
  return { year: Math.floor(index / 12), month: (index % 12) + 1 };
}

/** Formats a month in the language, for example `November 2026`. */
export function formatMonth(value: UtcMonth, lang = englishText.lang): string {
  const date = new Date(0);
  // Date.UTC adds 1900 to years from 0 to 99.
  date.setUTCFullYear(value.year, value.month - 1, 1);
  return new Intl.DateTimeFormat(lang, {
    year: "numeric",
    month: "long",
    timeZone: "UTC",
  }).format(date);
}

/**
 * The `resource_exhausted` message of `CreateInvitation` when the inviter or
 * the address reached its limit in 24 hours (the contract of
 * the Accounts API).
 */
const INVITATION_LIMIT_MESSAGE = "too many invitations; try again later";

/**
 * The `failed_precondition` message of `AcceptInvitation` when the invitation
 * is expired, revoked, already accepted, or its billing account was deleted
 * (the contract of the Accounts API).
 */
const INVALID_INVITATION_MESSAGE = "the invitation is no longer valid";

/**
 * True when `AcceptInvitation` failed because the invitation can never be
 * accepted again. Other failures, such as an unavailable server, stay retryable.
 */
export function isInvalidInvitationError(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    error.code === Code.FailedPrecondition &&
    error.rawMessage === INVALID_INVITATION_MESSAGE
  );
}

/**
 * A server message when it has readable content, or the localized fallback
 * when it is empty or contains only white space. A readable message stays
 * as received, including its surrounding white space.
 */
function readableServerMessage(message: string, fallback: string): string {
  return message.trim() === "" ? fallback : message;
}

/**
 * A short, plain message for an RPC error. It never includes request data
 * or credentials, only the server's message for validation errors. A server
 * message with readable content is shown as received, untranslated; one that
 * is empty or only white space uses the localized fallback. `fallback`
 * replaces the generic sentence when the error has no more specific message.
 */
export function errorMessage(
  error: unknown,
  text: Text = englishText,
  fallback?: string,
): string {
  if (!(error instanceof ConnectError)) {
    return fallback ?? text.t("errors.generic");
  }
  switch (error.code) {
    case Code.Unauthenticated:
      return text.t("errors.sessionEnded");
    case Code.PermissionDenied:
      return readableServerMessage(
        error.rawMessage,
        text.t("errors.permissionDenied"),
      );
    case Code.NotFound:
      return text.t("errors.notFound");
    case Code.AlreadyExists:
      return readableServerMessage(
        error.rawMessage,
        text.t("errors.alreadyExists"),
      );
    case Code.Unavailable:
      return text.t("errors.unavailable");
    case Code.ResourceExhausted:
      // Only the invitation limit has a message that is written for the
      // reader. Other resource_exhausted messages, such as the request size
      // limit, are technical, so they keep the generic text.
      return error.rawMessage === INVITATION_LIMIT_MESSAGE
        ? error.rawMessage
        : text.t("errors.tooManyRequests");
    case Code.InvalidArgument:
    case Code.FailedPrecondition:
      return readableServerMessage(
        error.rawMessage,
        text.t("errors.invalidRequest"),
      );
    default:
      return fallback ?? text.t("errors.generic");
  }
}
