// SPDX-License-Identifier: Apache-2.0

/**
 * Client-side checks of the create sandbox form (the TTLs and the resource
 * ranges). They mirror the rules of the protos contract so that the user sees
 * the problem before the request; the control plane checks them again.
 */

import { create } from "@bufbuild/protobuf";
import {
  type DeviceLimitsInput,
  DeviceLimitsInputSchema,
} from "@delino/ownsand-protos/v1/common_pb";
import { MAX_INT32 } from "./format.ts";
import { type MessageKey, sourceText, type Text } from "./text.ts";

export const MAX_TTL_SECONDS = 7 * 24 * 3600;
export const MAX_LABELS = 32;

export interface TtlInput {
  idleMinutes: number | null;
  /** Not checked when `noMaxTtl` is true. */
  maxHours: number | null;
  /** The sandbox has no maximum lifetime, so the request has no `max_ttl`. */
  noMaxTtl?: boolean;
}

/**
 * Whether a typed TTL is a fraction of its unit. `NaN` stands for a fraction
 * that the field keeps as text but that does not parse to one.
 */
function isFractionalTtl(value: number | null): boolean {
  return (
    value !== null &&
    (Number.isNaN(value) ||
      (Number.isFinite(value) && !Number.isInteger(value)))
  );
}

/**
 * Returns field errors of the TTL inputs, or an empty object. The form takes
 * whole minutes and hours, so it reports a fraction instead of rounding it.
 */
export function ttlErrors(
  input: TtlInput,
  text: Pick<Text, "t"> = sourceText,
): { idle?: string; max?: string } {
  const errors: { idle?: string; max?: string } = {};
  if (isFractionalTtl(input.idleMinutes)) {
    errors.idle = text.t("forms.ttl.idleWholeMinutes");
  } else if (input.idleMinutes === null || !(input.idleMinutes > 0)) {
    errors.idle = text.t("forms.ttl.idleRequired");
  } else if (input.noMaxTtl) {
    if (input.idleMinutes * 60 > MAX_TTL_SECONDS) {
      errors.idle = text.t("forms.ttl.idleTooLong");
    }
  } else if (input.idleMinutes === Infinity) {
    // A typed integer too large to parse reads as infinite. It is longer than
    // any maximum TTL, whether or not the maximum is valid.
    errors.idle = text.t("forms.ttl.idleLongerThanMax");
  }
  if (input.noMaxTtl) return errors;
  if (isFractionalTtl(input.maxHours)) {
    errors.max = text.t("forms.ttl.maxWholeHours");
  } else if (input.maxHours === null || !(input.maxHours > 0)) {
    errors.max = text.t("forms.ttl.maxRequired");
  } else if (input.maxHours * 3600 > MAX_TTL_SECONDS) {
    errors.max = text.t("forms.ttl.maxTooLong");
  }
  if (
    errors.idle === undefined &&
    errors.max === undefined &&
    input.idleMinutes! * 60 > input.maxHours! * 3600
  ) {
    errors.idle = text.t("forms.ttl.idleLongerThanMax");
  }
  return errors;
}

export interface ResourceInput {
  vcpu: number | null;
  memory: number | null;
  disk: number | null;
  /**
   * The smallest disk, in GiB, that the selected source accepts. A snapshot
   * records the disk of its source sandbox, and a restore needs at least that
   * much. Absent when the source has no minimum or the minimum is unknown.
   */
  minDisk?: number;
}

/**
 * The largest memory value that the form can hold exactly as a `number`
 * before converting it to the request's `int64`.
 */
export const MAX_RESOURCE_INT64 = Number.MAX_SAFE_INTEGER;

/**
 * The smallest memory allocation that the create form sends. A positive
 * value below it normalizes to this allocation.
 */
export const MIN_MEMORY_MIB = 256;

/**
 * The control plane's disk limit keeps the size in bytes within an `int64`.
 * See `go/ownsand/validate` and `docs/protos-ownsand-api-contract.md`.
 */
export const MAX_DISK_GIB = 8589934591;

/**
 * Returns field errors before the form sends resources outside the supported
 * ranges, or an empty object when all resources are valid.
 */
export function resourceErrors(
  input: ResourceInput,
  text: Pick<Text, "lang" | "t"> = sourceText,
): {
  vcpu?: string;
  memory?: string;
  disk?: string;
} {
  const errors: { vcpu?: string; memory?: string; disk?: string } = {};
  const numberFormat = new Intl.NumberFormat(text.lang);
  const { vcpu, memory, disk } = input;
  if (vcpu !== null && (!Number.isInteger(vcpu) || vcpu > MAX_INT32)) {
    errors.vcpu = text.t("forms.resources.vcpuRange", {
      max: numberFormat.format(MAX_INT32),
    });
  } else if (vcpu === null || vcpu <= 0) {
    errors.vcpu = text.t("forms.resources.vcpuRequired");
  }
  if (
    memory !== null &&
    (!Number.isInteger(memory) || memory > MAX_RESOURCE_INT64)
  ) {
    errors.memory = text.t("forms.resources.memoryRange", {
      max: numberFormat.format(MAX_RESOURCE_INT64),
    });
  } else if (memory === null) {
    errors.memory = text.t("forms.resources.memoryRequired");
  } else if (memory <= 0) {
    errors.memory = text.t("forms.resources.memoryPositive", {
      min: numberFormat.format(MIN_MEMORY_MIB),
    });
  }
  if (disk !== null && (!Number.isInteger(disk) || disk > MAX_DISK_GIB)) {
    errors.disk = text.t("forms.resources.diskRange", {
      max: numberFormat.format(MAX_DISK_GIB),
    });
  } else if (disk === null || disk <= 0) {
    errors.disk = text.t("forms.resources.diskRequired");
  } else if (input.minDisk !== undefined && disk < input.minDisk) {
    errors.disk = text.t("forms.resources.diskMinimum", {
      min: numberFormat.format(input.minDisk),
    });
  }
  return errors;
}

const utf8 = new TextEncoder();
export const MAX_DISPLAY_NAME_BYTES = 100;

/** Checks the byte length of an already trimmed display name. */
export function isDisplayNameTooLong(name: string): boolean {
  return utf8.encode(name).byteLength > MAX_DISPLAY_NAME_BYTES;
}

/** Checks Unicode control characters that the OwnSand API rejects. */
export function hasControlCharacters(value: string): boolean {
  return /\p{Cc}/u.test(value);
}

/** Why a display name field is rejected before the request. */
export enum DisplayNameError {
  Required = "required",
  TooLong = "tooLong",
  ControlCharacters = "controlCharacters",
}

/**
 * Checks an already trimmed required display name.
 *
 * The control plane treats a name made only of Unicode White_Space characters
 * as blank. U+0085 NEXT LINE is in that set and JavaScript `trim()` keeps it,
 * so check the Unicode set instead of comparing with "".
 */
export function displayNameError(name: string): DisplayNameError | undefined {
  if (/^\p{White_Space}*$/u.test(name)) return DisplayNameError.Required;
  if (isDisplayNameTooLong(name)) return DisplayNameError.TooLong;
  return undefined;
}

/** U+0000, which `go/ownsand/validate` rejects in a label key or value. */
const NUL = "\u0000";

/**
 * Parses labels written as one `key=value` pair per line. Labels must not
 * contain secrets: every member and API key can read them.
 */
export function parseLabels(
  text: string,
  messages: Pick<Text, "t"> = sourceText,
): { labels: Record<string, string> } | { error: string } {
  // A Map keeps every key; assigning `labels["__proto__"]` on a plain object
  // would call the prototype setter and silently drop the label.
  const labels = new Map<string, string>();
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (line === "") continue;
    const at = line.indexOf("=");
    if (at <= 0)
      return {
        // A NUL character in the echo would make the message unreadable.
        error: messages.t("forms.labels.format", {
          line: line.slice(0, 40).replaceAll(NUL, ""),
        }),
      };
    const key = line.slice(0, at).trim();
    const value = line.slice(at + 1).trim();
    // The control plane rejects U+0000 in a label because PostgreSQL cannot
    // store it, so the form reports it before it sends the request.
    if (key.includes(NUL)) return { error: messages.t("forms.labels.keyNul") };
    if (value.includes(NUL))
      return { error: messages.t("forms.labels.valueNul") };
    if (utf8.encode(key).length > 63)
      return { error: messages.t("forms.labels.keyTooLong") };
    if (utf8.encode(value).length > 255)
      return { error: messages.t("forms.labels.valueTooLong") };
    if (labels.has(key))
      return { error: messages.t("forms.labels.duplicateKey") };
    labels.set(key, value);
  }
  if (labels.size > MAX_LABELS) {
    return { error: messages.t("forms.labels.tooMany", { max: MAX_LABELS }) };
  }
  // `Object.fromEntries` defines own data properties, including `__proto__`.
  return { labels: Object.fromEntries(labels) };
}

/** The largest value of an `int64` device limit: 2^63 - 1. */
export const MAX_INT64 = 9223372036854775807n;

/** Parses a non-negative whole number of the `int64` range without rounding. */
export function parseInt64Limit(
  text: string,
): { value: bigint } | { error: "blank" | "invalid" } {
  const trimmed = text.trim();
  if (trimmed === "") return { error: "blank" };
  // Digits only: a sign, a decimal point, an exponent or a separator is not a
  // whole number. `Number` would round above 2^53, so the digits go straight
  // to `BigInt`.
  if (!/^\d+$/.test(trimmed)) return { error: "invalid" };
  const value = BigInt(trimmed);
  if (value > MAX_INT64) return { error: "invalid" };
  return { value };
}

/** The limit fields of the device form that can carry an error. */
export enum DeviceLimitField {
  Vcpu = "vcpu",
  Memory = "memory",
  Disk = "disk",
}

/**
 * The limit fields of the device form. A blank vCPU input is `null`. Memory
 * and disk are the text of their inputs: an `int64` limit above 2^53 is not
 * exact as a `number`, so the form keeps the digits and parses them on save.
 */
export interface DeviceLimitsForm {
  vcpu: number | null;
  memoryMib: string;
  diskGib: string;
  overcommitPercent: number;
}

export interface DeviceLimitError {
  field: DeviceLimitField;
  error: MessageKey;
  values?: Parameters<Text["t"]>[1];
}

/**
 * Builds the ReplaceDeviceLimits input of the device form. The RPC needs
 * every value, and a blank input is not zero: it returns the message key
 * for the first blank field, so the form never sends a silent zero. An
 * explicit zero is a value. The vCPU limit must be a whole number from 0 to
 * 2147483647 (the `int32` of the request). A memory or disk limit must be a
 * whole number from 0 to 9223372036854775807 and keeps its exact value.
 */
export function deviceLimitsInput(
  form: DeviceLimitsForm,
): { limits: DeviceLimitsInput } | DeviceLimitError {
  const memory = parseInt64Limit(form.memoryMib);
  const disk = parseInt64Limit(form.diskGib);
  const blank: [DeviceLimitField, MessageKey] | undefined =
    form.vcpu === null
      ? [DeviceLimitField.Vcpu, "forms.deviceLimits.vcpuRequired"]
      : "error" in memory && memory.error === "blank"
        ? [DeviceLimitField.Memory, "forms.deviceLimits.memoryRequired"]
        : "error" in disk && disk.error === "blank"
          ? [DeviceLimitField.Disk, "forms.deviceLimits.diskRequired"]
          : undefined;
  if (blank !== undefined) {
    return { error: blank[1], field: blank[0] };
  }
  // The vCPU limit is an int32 on the wire: the generated serializer throws on
  // anything else, which the page would show as the generic notice.
  if (
    !Number.isInteger(form.vcpu) ||
    form.vcpu! < 0 ||
    form.vcpu! > MAX_INT32
  ) {
    return {
      error: "forms.deviceLimits.vcpuRange",
      values: { max: MAX_INT32 },
      field: DeviceLimitField.Vcpu,
    };
  }
  if ("error" in memory) {
    return {
      error: "forms.deviceLimits.memoryRange",
      values: { max: MAX_INT64.toString() },
      field: DeviceLimitField.Memory,
    };
  }
  if ("error" in disk) {
    return {
      error: "forms.deviceLimits.diskRange",
      values: { max: MAX_INT64.toString() },
      field: DeviceLimitField.Disk,
    };
  }
  return {
    limits: create(DeviceLimitsInputSchema, {
      vcpuCount: form.vcpu!,
      memoryMib: memory.value,
      diskGib: disk.value,
      vcpuOvercommitPercent: form.overcommitPercent,
    }),
  };
}
