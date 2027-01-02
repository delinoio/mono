// SPDX-License-Identifier: Apache-2.0

/**
 * Client-side checks of the console forms. They mirror the rules of the
 * control plane contract so that the user sees the problem before the
 * request; the control plane checks them again.
 */

import { create } from "@bufbuild/protobuf";
import {
  durationFromMs,
  durationMs,
  type FieldMask,
  FieldMaskSchema,
} from "@bufbuild/protobuf/wkt";
import {
  GuestOs,
  NetworkMode,
  Priority,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type RunnerProfile,
  RunnerProfileSchema,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { isUuidV7 } from "sandrun-sdk";
import { guestOsLabel } from "./format.ts";
import type { Localizer, Translate } from "./i18n.ts";

export const MINUTE_MS = 60_000;
export const HOUR_MS = 60 * MINUTE_MS;
export const MAX_TTL_MS = 7 * 24 * HOUR_MS;
export const MAX_QUEUE_WAIT_MS = 24 * HOUR_MS;
export const MAX_WARM_COUNT = 10;

// Runner profile resource limits of the SandRun API.
export const MAX_VCPU_COUNT = 1024;
export const MAX_MEMORY_MIB = 16_777_216;
export const MAX_DISK_GIB = 1_048_576;

// Runner profile name length limit of the SandRun API.
export const MAX_PROFILE_NAME_LENGTH = 40;
const PROFILE_NAME = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const MAX_WORKSPACE_PATH_BYTES = 1024;
// 255 bytes (the file name limit of the guest filesystems) minus 64 bytes for
// the longest sibling name that sync and download add. Keep it equal to
// the limit of the SandRun API.
export const MAX_WORKSPACE_FINAL_SEGMENT_BYTES = 191;
// The macOS guest looks a path up in a buffer of 1,024 bytes (PATH_MAX) that
// includes the terminating NUL, and sync reads sibling files of the workspace
// path with suffixes of up to 64 bytes, such as
// `.sandrun-sync-<uuid>.replace-alias`. The workspace path of a macOS profile
// therefore has at most 1,024 - 64 - 1 = 959 UTF-8 bytes. Linux and Windows
// keep MAX_WORKSPACE_PATH_BYTES. Keep it equal to the limit of the
// SandRun API.
export const MAX_MACOS_WORKSPACE_PATH_BYTES = 959;
// The file name limit of the macOS guest file system in UTF-16 code units,
// the unit in which HFS+ and APFS limit a name component. A native check on
// APFS (macOS 27.2.1) accepted 255 and rejected 256 single-unit characters,
// and accepted 127 and rejected 128 characters outside the Basic Multilingual
// Plane. `mkdir -p` fails with ENAMETOOLONG on a longer component, so a macOS
// workspace path keeps every component before the last at or under it.
// `String.prototype.length` counts UTF-16 code units, so a surrogate pair
// counts as 2. Keep it equal to the limit of the SandRun API.
export const MAX_MACOS_WORKSPACE_PARENT_SEGMENT_UTF16_UNITS = 255;
// The file name limit of the Linux guest file system (ext4) in UTF-8 bytes.
// `mkdir -p` fails with ENAMETOOLONG on a longer component, so a Linux
// workspace path keeps every component before the last at or under it. Keep
// it equal to the limit of the SandRun API.
export const MAX_LINUX_WORKSPACE_PARENT_SEGMENT_BYTES = 255;
const WORKSPACE_PATH_INVALID_CHARACTER = /[\x00-\x1f\x7f\p{Surrogate}]/u;
const WINDOWS_DRIVE_ROOT = /^[A-Za-z]:\\/;
const WINDOWS_PATH_INVALID_CHARACTER = /[/:*?"<>|]/;
const WINDOWS_DEVICE_NAME =
  /^(?:CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|(?:COM|LPT)[1-9¹²³])$/;
const utf8 = new TextEncoder();

/** How a runner profile form names its source. */
export enum SourceKind {
  BaseImage = "base_image",
  Template = "template",
  /**
   * A profile whose source oneof is unset, for example when a newer server
   * sends a source variant that this console does not define.
   */
  Unknown = "unknown",
}

/**
 * Guest OS values that the console offers and can validate. Windows stays
 * out: OwnSand Windows guests need NONE networking and SandRun requires
 * OUTBOUND, so the API rejects Windows profiles. A saved Windows profile
 * still opens in the dialog and must move to one of these guests before it
 * can be saved.
 */
export const SUPPORTED_GUEST_OSES: readonly GuestOs[] = [
  GuestOs.LINUX,
  GuestOs.MACOS,
];

/** The values of the runner profile form. */
export interface ProfileFormValues {
  name: string;
  workloadKind: WorkloadKind;
  workspacePath: string;
  guestOs: GuestOs;
  sourceKind: SourceKind;
  templateId: string;
  vcpuCount: number | null;
  memoryMib: number | null;
  diskGib: number | null;
  idleTtlMinutes: number | null;
  /** `null` means no maximum lifetime, for `DEV_SESSION` profiles only. */
  maxTtlHours: number | null;
  maxQueueWaitMinutes: number | null;
  /** `UNSPECIFIED` selects the default of the workload kind. */
  priority: Priority;
  warmCount: number | null;
}

export type ProfileField = keyof ProfileFormValues;
/**
 * A validation error as a catalog key and its values. Errors stay
 * untranslated so the visible text follows the selected language without
 * another validation.
 */
export type ProfileError = Parameters<Translate>;
export type ProfileErrors = Partial<Record<ProfileField, ProfileError>>;

export function emptyProfileForm(): ProfileFormValues {
  return {
    name: "",
    workloadKind: WorkloadKind.GITHUB_JOB,
    workspacePath: "",
    guestOs: GuestOs.LINUX,
    sourceKind: SourceKind.BaseImage,
    templateId: "",
    vcpuCount: 2,
    memoryMib: 4096,
    diskGib: 32,
    idleTtlMinutes: 30,
    maxTtlHours: 6,
    maxQueueWaitMinutes: 60,
    priority: Priority.UNSPECIFIED,
    warmCount: 0,
  };
}

// Keep these checks in sync with ValidWorkspacePath in the control plane.
export function workspacePathIssue(
  guestOs: GuestOs,
  path: string,
): Parameters<Translate> | undefined {
  const windows = guestOs === GuestOs.WINDOWS;
  // An unsupported guest OS has no path syntax to check. The Guest OS field
  // error explains the missing choice, so the path must not show a misleading
  // syntax error.
  if (!windows && !SUPPORTED_GUEST_OSES.includes(guestOs)) return undefined;
  if (path.trim() === "") {
    return ["profiles.form.workspacePath.required"];
  }
  // The macOS limit is smaller than the total limit of the other guests, so
  // the same message names the limit that applies to the guest OS.
  const totalLimit =
    guestOs === GuestOs.MACOS
      ? MAX_MACOS_WORKSPACE_PATH_BYTES
      : MAX_WORKSPACE_PATH_BYTES;
  if (path.length > totalLimit || utf8.encode(path).length > totalLimit) {
    return ["profiles.form.workspacePath.tooLong", { limit: totalLimit }];
  }
  if (WORKSPACE_PATH_INVALID_CHARACTER.test(path)) {
    return ["profiles.form.workspacePath.invalidCharacter"];
  }

  if (windows) {
    if (!WINDOWS_DRIVE_ROOT.test(path)) {
      return [
        "profiles.form.workspacePath.windowsAbsolute",
        {
          example: "C:\\work",
        },
      ];
    }
  } else if (!path.startsWith("/")) {
    return [
      "profiles.form.workspacePath.absolute",
      {
        example: "/home/dev/work",
      },
    ];
  }

  const components = path.slice(windows ? 3 : 1).split(windows ? "\\" : "/");
  for (const [index, component] of components.entries()) {
    if (component === "" || component === "." || component === "..") {
      return ["profiles.form.workspacePath.components"];
    }
    if (
      guestOs === GuestOs.MACOS &&
      index < components.length - 1 &&
      component.length > MAX_MACOS_WORKSPACE_PARENT_SEGMENT_UTF16_UNITS
    ) {
      return [
        "profiles.form.workspacePath.macosParentSegmentTooLong",
        { limit: String(MAX_MACOS_WORKSPACE_PARENT_SEGMENT_UTF16_UNITS) },
      ];
    }
    if (
      guestOs === GuestOs.LINUX &&
      index < components.length - 1 &&
      utf8.encode(component).length > MAX_LINUX_WORKSPACE_PARENT_SEGMENT_BYTES
    ) {
      return [
        "profiles.form.workspacePath.linuxParentSegmentTooLong",
        { limit: String(MAX_LINUX_WORKSPACE_PARENT_SEGMENT_BYTES) },
      ];
    }
    if (
      index === components.length - 1 &&
      utf8.encode(component).length > MAX_WORKSPACE_FINAL_SEGMENT_BYTES
    ) {
      return [
        "profiles.form.workspacePath.finalSegmentTooLong",
        { limit: String(MAX_WORKSPACE_FINAL_SEGMENT_BYTES) },
      ];
    }
    if (!windows) continue;
    if (WINDOWS_PATH_INVALID_CHARACTER.test(component)) {
      return [
        "profiles.form.workspacePath.windowsCharacters",
        {
          characters: '/ : * ? " < > |',
        },
      ];
    }
    if (component.endsWith(".") || component.endsWith(" ")) {
      return ["profiles.form.workspacePath.windowsTrailing"];
    }
    // Windows reserves device names even before extensions and ASCII spaces.
    const base = component.split(".", 1)[0]!.replace(/ +$/, "").toUpperCase();
    if (WINDOWS_DEVICE_NAME.test(base)) {
      return [
        "profiles.form.workspacePath.windowsDeviceName",
        {
          examples: "NUL, AUX, COM1",
        },
      ];
    }
  }
  return undefined;
}

function positive(value: number | null): boolean {
  return value !== null && Number.isFinite(value) && value > 0;
}

/** Converts a localized resource draft. NaN sends a fraction to range validation. */
export function parseProfileResourceDraft(draft: string): number | null {
  if (draft === "") return null;
  if (draft.startsWith("-")) return Number(draft);

  const [coefficient = "", exponent = "0"] = draft.split(/[eE]/, 2);
  const [whole = "", fraction = ""] = coefficient.split(".", 2);
  // Move the decimal point according to the exponent and check the fractional
  // digits before Number can round the draft to a whole value.
  const decimalPoint = Math.max(0, whole.length + Number(exponent));
  if (/[1-9]/.test((whole + fraction).slice(decimalPoint))) return NaN;
  return Number(draft);
}

const DURATION_DRAFT = /^(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/;

/** Returns the length of `digits` without its trailing zeros. */
function significantDigitsLength(digits: string): number {
  // Scan by hand: a regular expression for trailing zeros can take quadratic
  // time on a long draft.
  let length = digits.length;
  while (length > 0 && digits[length - 1] === "0") length -= 1;
  return length;
}

/**
 * Returns a canonical spelling of the exact value of a non-negative decimal
 * draft, so that two spellings of one value compare equal, or undefined for
 * other text.
 */
function exactDecimal(draft: string): string | undefined {
  const match = DURATION_DRAFT.exec(draft);
  if (match === null) return undefined;
  const [, whole = "", fraction = "", exponentText = "0"] = match;
  const digits = whole + fraction;
  const end = significantDigitsLength(digits);
  let start = 0;
  while (start < end && digits[start] === "0") start += 1;
  if (start === end) return "0";
  const exponent =
    Number(exponentText) - fraction.length + (digits.length - end);
  return `${digits.slice(start, end)}e${exponent}`;
}

/** Returns how often `factor` divides the positive integer `n`. */
function multiplicity(n: number, factor: number): number {
  let count = 0;
  for (let rest = n; rest % factor === 0; rest /= factor) count += 1;
  return count;
}

/** A number with a period as the decimal separator, with an optional exponent. */
const NUMBER_TEXT = /^-?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/;
/** A number whose periods can group thousands, such as `1.000`. */
const PERIOD_GROUPED = /^-?[1-9]\d{0,2}(?:\.\d{3})+(?:[eE][+-]?\d+)?$/;

/** Returns the decimal and grouping separators of a language. */
function numberSeparators(lang: string): { decimal: string; group?: string } {
  const parts = new Intl.NumberFormat(lang).formatToParts(1234567.5);
  return {
    decimal: parts.find((part) => part.type === "decimal")?.value ?? ".",
    group: parts.find((part) => part.type === "group")?.value,
  };
}

/**
 * Reads the text of a profile number field in the selected language. Returns
 * the number with a period as the decimal separator, which is what
 * parseProfileResourceDraft and parseProfileDurationFieldDraft take, `""` for
 * an empty field, or `undefined` for text that is not a number.
 *
 * A native number input cannot do this: the browser reads it with its own
 * locale instead of the console language and drops or rejects a decimal comma,
 * so `1,5` could become `15`. A language with a decimal comma also accepts a
 * period, unless the period can group thousands there (`1.000`), because that
 * text could mean one thousand. A language with a decimal period accepts no
 * comma. Only a truly empty text is an empty field.
 */
export function readNumberText(text: string, lang: string): string | undefined {
  if (text === "") return "";
  let number = text.trim();
  const { decimal, group } = numberSeparators(lang);
  if (decimal === ",") {
    if (number.includes(",")) {
      if (number.includes(".")) return undefined;
      number = number.replace(",", ".");
    } else if (group === "." && PERIOD_GROUPED.test(number)) {
      return undefined;
    }
  }
  // A second comma or any other separator fails here.
  return NUMBER_TEXT.test(number) ? number : undefined;
}

/**
 * Returns the text that a duration field shows for a saved value, with the
 * decimal separator of the selected language, so that readNumberText reads
 * it back as the same number.
 */
export function formatDurationText(value: number | null, lang: string): string {
  if (value === null) return "";
  return String(value).replace(".", numberSeparators(lang).decimal);
}

/**
 * Converts the number that readNumberText returns for a profile duration, in
 * minutes or hours (`unitMs` milliseconds). The draft is checked as an exact
 * decimal, so that Number cannot round a genuine fraction of a millisecond to a
 * whole value, however large or small its exponent is. A draft that is not a
 * whole number of milliseconds returns a number whose millisecond value is
 * fractional, which sends it to the whole millisecond field error. Other
 * drafts follow Number.
 *
 * The check takes time proportional to the length of the draft. With the
 * digits `D` of the draft and the decimal places `scale` that remain after
 * the exponent, the millisecond value is `D * unitMs / 10^scale`. Without the
 * trailing zeros of `D`, `D` is not divisible by 10, so `D * unitMs` can only
 * be divisible by `10^scale` when `scale` does not exceed the larger of the
 * 2-adic and 5-adic valuations of `unitMs`. Within that limit, only the last
 * `scale` digits of `D` decide the divisibility.
 */
export function parseProfileDurationDraft(
  draft: string,
  unitMs: number,
): number | null {
  if (draft === "") return null;
  const match = DURATION_DRAFT.exec(draft);
  const value = Number(draft);
  if (match === null || !Number.isFinite(value)) return value;
  const [, whole = "", fraction = "", exponentText = "0"] = match;
  const digits = whole + fraction;
  const significantLength = significantDigitsLength(digits);
  // The draft is zero.
  if (significantLength === 0) return value;
  const scale =
    fraction.length -
    Number(exponentText) -
    (digits.length - significantLength);
  if (scale <= 0) return value;
  if (
    scale <= Math.max(multiplicity(unitMs, 2), multiplicity(unitMs, 5)) &&
    (BigInt(
      digits.slice(Math.max(0, significantLength - scale), significantLength),
    ) *
      BigInt(unitMs)) %
      10n ** BigInt(scale) ===
      0n
  ) {
    return value;
  }
  // A half millisecond is far from any whole value for the roundoff
  // tolerance of normalizedDurationMs. Number may round the exact value of
  // the draft, but not by a whole millisecond within the profile limits.
  return (Math.floor(value * unitMs) + 0.5) / unitMs;
}

/**
 * Converts a duration draft like parseProfileDurationDraft, except that a draft
 * with the exact decimal value of the text that the form shows for the saved
 * value returns the saved value itself. A different decimal that Number rounds
 * to the saved value is checked like a new draft. The form shows a saved
 * duration in minutes or hours (see formFromProfile), and a millisecond count
 * such as 1 ms has no terminating decimal in minutes, so retyping the displayed
 * text would otherwise become a fractional millisecond draft and change the
 * update mask.
 * `saved` is null when the field has no saved value (create, or unset).
 */
export function parseProfileDurationFieldDraft(
  draft: string,
  unitMs: number,
  saved: number | null,
): number | null {
  // The Number comparison skips the exact one for most edits and rejects
  // text such as "", which has no value.
  if (
    saved !== null &&
    draft !== "" &&
    Number(draft) === saved &&
    exactDecimal(draft) === exactDecimal(String(saved))
  ) {
    return saved;
  }
  return parseProfileDurationDraft(draft, unitMs);
}

function normalizedDurationMs(value: number, unitMs: number): number {
  const ms = value * unitMs;
  const nearest = Math.round(ms);
  // Allow roundoff from displaying milliseconds in minutes or hours and
  // multiplying them back. Leave genuine fractions for field validation.
  return Math.abs(ms - nearest) <= Math.abs(ms) * Number.EPSILON ? nearest : ms;
}

const IDLE_TTL_TOO_LONG = "profiles.form.idleTtlTooLong";
const IDLE_TTL_TOO_LONG_WITHOUT_MAX_TTL =
  "profiles.form.idleTtlTooLongWithoutMaxTtl";

/**
 * Drops the idle-versus-maximum TTL comparison error once both TTLs are valid
 * and the idle TTL is at most the maximum TTL, or at most 7 days without a
 * maximum TTL. When the idle TTL still exceeds the effective bound, the error
 * names the rule that currently applies: the configured maximum TTL, or the
 * 7-day limit when a dev session profile has no maximum TTL. The comparison
 * error sits on the idle TTL field, so a correction of only the maximum TTL
 * would otherwise leave a stale explanation on screen until the next save.
 * The error stays as it is while either TTL is still invalid, including a
 * half-typed maximum such as `0` on the way to `0.75`, and every other error
 * stays as it is.
 */
export function clearedTtlComparisonError(
  errors: ProfileErrors,
  values: ProfileFormValues,
): ProfileErrors {
  const shown = errors.idleTtlMinutes?.[0];
  if (
    shown !== IDLE_TTL_TOO_LONG &&
    shown !== IDLE_TTL_TOO_LONG_WITHOUT_MAX_TTL
  ) {
    return errors;
  }
  const current = profileErrors(values);
  const nextError = current.idleTtlMinutes;
  const nextKey = nextError?.[0];
  if (
    nextKey === IDLE_TTL_TOO_LONG ||
    nextKey === IDLE_TTL_TOO_LONG_WITHOUT_MAX_TTL
  ) {
    return nextKey === shown
      ? errors
      : { ...errors, idleTtlMinutes: nextError };
  }
  if (
    current.idleTtlMinutes !== undefined ||
    current.maxTtlHours !== undefined
  ) {
    return errors;
  }
  return { ...errors, idleTtlMinutes: undefined };
}

/**
 * Recomputes the idle-versus-maximum TTL comparison error when an idle or
 * maximum TTL field changes. The error shows while both TTLs are valid and the
 * idle TTL exceeds the effective bound: the configured maximum TTL, or the
 * 7-day limit when a dev session profile has no maximum TTL. It clears once
 * both TTLs are valid and the idle TTL is within the bound, including when a
 * typed idle TTL passes through a valid value such as `8` on the way to `80`.
 * While either TTL is still invalid, the comparison error stays as it is,
 * including for a half-typed maximum such as `0` on the way to `0.75`. The
 * edited field's ordinary error clears, and every other error stays as it is.
 */
export function updatedTtlErrors(
  errors: ProfileErrors,
  field: "idleTtlMinutes" | "maxTtlHours" | "maxQueueWaitMinutes",
  values: ProfileFormValues,
): ProfileErrors {
  const next = { ...errors, [field]: undefined };
  if (field !== "maxQueueWaitMinutes") {
    const current = profileErrors(values).idleTtlMinutes;
    const key = current?.[0];
    if (
      key === IDLE_TTL_TOO_LONG ||
      key === IDLE_TTL_TOO_LONG_WITHOUT_MAX_TTL
    ) {
      return { ...next, idleTtlMinutes: current };
    }
  }
  return clearedTtlComparisonError(next, values);
}

/**
 * Rechecks the shown TTL errors after a workload kind change. A dev session can
 * leave the maximum TTL empty and a GitHub job cannot, and the idle TTL limit
 * follows that rule, so a shown message can describe the previous kind. An
 * error that still applies shows its current message. A field without an error
 * gets none before the next save.
 */
export function recheckedTtlErrors(
  errors: ProfileErrors,
  values: ProfileFormValues,
): ProfileErrors {
  const current = profileErrors(values);
  const next = { ...errors };
  for (const field of ["idleTtlMinutes", "maxTtlHours"] as const) {
    if (errors[field] !== undefined) next[field] = current[field];
  }
  return next;
}

/**
 * Returns the field errors of a runner profile form as untranslated
 * descriptors, or an empty object.
 */
export function profileErrors(
  values: ProfileFormValues,
  warmCountDraftHasFraction = false,
  saved?: Pick<ProfileFormValues, "guestOs" | "sourceKind" | "templateId">,
): ProfileErrors {
  const WHOLE_MILLISECONDS: ProfileError = ["profiles.form.wholeMilliseconds"];
  const errors: ProfileErrors = {};
  if (
    values.name.length < 1 ||
    values.name.length > MAX_PROFILE_NAME_LENGTH ||
    !PROFILE_NAME.test(values.name)
  ) {
    errors.name = ["profiles.form.nameInvalid", { example: "linux-build" }];
  }
  if (values.workloadKind === WorkloadKind.DEV_SESSION) {
    const issue = workspacePathIssue(values.guestOs, values.workspacePath);
    if (issue !== undefined) errors.workspacePath = issue;
  }
  if (values.guestOs === GuestOs.UNSPECIFIED) {
    errors.guestOs = ["profiles.form.guestOsRequired"];
  } else if (values.guestOs === GuestOs.WINDOWS) {
    // The API rejects every Windows profile: OwnSand Windows guests need NONE
    // networking and SandRun requires OUTBOUND. Remove this rule together
    // with the API rejection when SandRun supports Windows guests again.
    errors.guestOs = ["profiles.form.guestOsWindowsUnsupported"];
  } else if (!SUPPORTED_GUEST_OSES.includes(values.guestOs)) {
    // A newer server can send a guest OS value that this console does not
    // know; the profile needs a supported choice before it can save.
    errors.guestOs = ["profiles.form.guestOsUnsupported"];
  }
  if (values.sourceKind === SourceKind.Unknown) {
    errors.sourceKind = ["profiles.form.sourceRequired"];
  } else if (values.sourceKind === SourceKind.Template) {
    const templateId = values.templateId.trim();
    if (templateId === "") {
      errors.templateId = ["profiles.form.templateRequired"];
    } else if (!isUuidV7(templateId.toLowerCase())) {
      errors.templateId = ["profiles.form.templateInvalid"];
    }
  }
  const inheritedTemplate =
    saved === undefined ? undefined : inheritedTemplateError(saved, values);
  if (inheritedTemplate !== undefined && errors.templateId === undefined) {
    errors.templateId = inheritedTemplate;
  }
  if (values.vcpuCount === null || values.vcpuCount <= 0) {
    errors.vcpuCount = ["profiles.form.vcpuRequired"];
  } else if (
    !Number.isInteger(values.vcpuCount) ||
    values.vcpuCount > MAX_VCPU_COUNT
  ) {
    errors.vcpuCount = ["profiles.form.vcpuRange", { max: MAX_VCPU_COUNT }];
  }
  if (values.memoryMib === null || values.memoryMib <= 0) {
    errors.memoryMib = ["profiles.form.memoryRequired"];
  } else if (
    !Number.isInteger(values.memoryMib) ||
    values.memoryMib > MAX_MEMORY_MIB
  ) {
    errors.memoryMib = ["profiles.form.memoryRange", { max: MAX_MEMORY_MIB }];
  }
  if (values.diskGib === null || values.diskGib <= 0) {
    errors.diskGib = ["profiles.form.diskRequired"];
  } else if (
    !Number.isInteger(values.diskGib) ||
    values.diskGib > MAX_DISK_GIB
  ) {
    errors.diskGib = ["profiles.form.diskRange", { max: MAX_DISK_GIB }];
  }
  const idleTtlMs = normalizedDurationMs(values.idleTtlMinutes ?? 0, MINUTE_MS);
  const maxTtlMs = normalizedDurationMs(values.maxTtlHours ?? 0, HOUR_MS);
  const maxQueueWaitMs = normalizedDurationMs(
    values.maxQueueWaitMinutes ?? 0,
    MINUTE_MS,
  );
  if (!positive(values.idleTtlMinutes)) {
    errors.idleTtlMinutes = ["profiles.form.idleTtlRequired"];
  } else if (Number.isFinite(idleTtlMs) && !Number.isInteger(idleTtlMs)) {
    errors.idleTtlMinutes = WHOLE_MILLISECONDS;
  }
  if (
    values.maxTtlHours === null &&
    values.workloadKind === WorkloadKind.DEV_SESSION
  ) {
    if (errors.idleTtlMinutes === undefined && idleTtlMs > MAX_TTL_MS) {
      errors.idleTtlMinutes = [
        IDLE_TTL_TOO_LONG_WITHOUT_MAX_TTL,
        { max: MAX_TTL_MS / MINUTE_MS },
      ];
    }
  } else if (!positive(values.maxTtlHours)) {
    errors.maxTtlHours = ["profiles.form.maxTtlRequired"];
  } else if (maxTtlMs > MAX_TTL_MS) {
    errors.maxTtlHours = [
      "profiles.form.maxTtlTooLong",
      { max: MAX_TTL_MS / HOUR_MS },
    ];
  } else if (!Number.isInteger(maxTtlMs)) {
    errors.maxTtlHours = WHOLE_MILLISECONDS;
  } else if (errors.idleTtlMinutes === undefined && idleTtlMs > maxTtlMs) {
    errors.idleTtlMinutes = [IDLE_TTL_TOO_LONG];
  }
  if (!positive(values.maxQueueWaitMinutes)) {
    errors.maxQueueWaitMinutes = ["profiles.form.maxQueueWaitRequired"];
  } else if (maxQueueWaitMs > MAX_QUEUE_WAIT_MS) {
    errors.maxQueueWaitMinutes = [
      "profiles.form.maxQueueWaitTooLong",
      { max: MAX_QUEUE_WAIT_MS / MINUTE_MS },
    ];
  } else if (!Number.isInteger(maxQueueWaitMs)) {
    errors.maxQueueWaitMinutes = WHOLE_MILLISECONDS;
  }
  const { warmCount } = values;
  if (
    warmCountDraftHasFraction ||
    (warmCount !== null &&
      Number.isFinite(warmCount) &&
      !Number.isInteger(warmCount))
  ) {
    errors.warmCount = ["profiles.form.warmCountWholeNumber"];
  } else if (
    warmCount === null ||
    !Number.isFinite(warmCount) ||
    warmCount < 0 ||
    warmCount > MAX_WARM_COUNT
  ) {
    errors.warmCount = [
      "profiles.form.warmCountRange",
      {
        max: MAX_WARM_COUNT,
      },
    ];
  }
  return errors;
}

/**
 * Translates the errors of a runner profile form into the selected language.
 * The catalog interpolation does not format numbers, so this formats the
 * numeric limits (the resource maxima and duration bounds) for the selected
 * language.
 */
export function localizeProfileErrors(
  errors: ProfileErrors,
  { lang, t }: Localizer,
): Partial<Record<ProfileField, string>> {
  const numberFormat = new Intl.NumberFormat(lang);
  const text: Partial<Record<ProfileField, string>> = {};
  for (const [field, error] of Object.entries(errors) as [
    ProfileField,
    ProfileError | undefined,
  ][]) {
    // The form clears an error by setting its field to undefined.
    if (error === undefined) continue;
    const [key, values] = error;
    text[field] =
      values === undefined
        ? t(key)
        : t(
            key,
            Object.fromEntries(
              Object.entries(values).map(([name, value]) => [
                name,
                typeof value === "number" ? numberFormat.format(value) : value,
              ]),
            ),
          );
  }
  return text;
}

function profileSourceFromForm(
  values: ProfileFormValues,
): RunnerProfile["source"] {
  switch (values.sourceKind) {
    case SourceKind.BaseImage:
      return { case: "baseImage", value: values.guestOs };
    case SourceKind.Template:
      return {
        case: "ownsandTemplateId",
        value: canonicalTemplateId(values.templateId),
      };
    case SourceKind.Unknown:
      return { case: undefined };
  }
}

/**
 * Canonical form of a template ID: trimmed and, when it is a valid UUIDv7,
 * lowercased. UUIDs compare case-insensitively, so a case-only edit must
 * neither change the update mask nor the stored value. Malformed IDs are
 * only trimmed and still fail validation.
 */
function canonicalTemplateId(value: string): string {
  const trimmed = value.trim();
  const lowered = trimmed.toLowerCase();
  return isUuidV7(lowered) ? lowered : trimmed;
}

/**
 * The error of a template that a saved profile inherited from another guest
 * OS. A template belongs to one guest OS, so changing the guest OS while
 * keeping the saved template ID produces an incompatible source.
 */
function inheritedTemplateError(
  saved: Pick<ProfileFormValues, "guestOs" | "sourceKind" | "templateId">,
  values: Pick<ProfileFormValues, "guestOs" | "sourceKind" | "templateId">,
): ProfileError | undefined {
  if (
    saved.sourceKind !== SourceKind.Template ||
    values.sourceKind !== SourceKind.Template ||
    values.guestOs === saved.guestOs ||
    (values.guestOs !== GuestOs.LINUX && values.guestOs !== GuestOs.MACOS)
  ) {
    return undefined;
  }
  const savedTemplateId = canonicalTemplateId(saved.templateId);
  if (
    !isUuidV7(savedTemplateId) ||
    canonicalTemplateId(values.templateId) !== savedTemplateId
  ) {
    return undefined;
  }
  const guestOs = guestOsLabel(saved.guestOs);
  if (guestOs === undefined) return undefined;
  return ["profiles.form.templateGuestOsMismatch", { guestOs }];
}

/** Builds the runner profile of a valid form. */
export function profileFromForm(values: ProfileFormValues): RunnerProfile {
  return create(RunnerProfileSchema, {
    name: values.name,
    workloadKind: values.workloadKind,
    workspacePath:
      values.workloadKind === WorkloadKind.DEV_SESSION
        ? values.workspacePath
        : "",
    guestOs: values.guestOs,
    source: profileSourceFromForm(values),
    resources: {
      vcpuCount: values.vcpuCount!,
      memoryMib: BigInt(values.memoryMib!),
      diskGib: BigInt(values.diskGib!),
    },
    networkMode: NetworkMode.OUTBOUND,
    idleTtl: durationFromMs(
      normalizedDurationMs(values.idleTtlMinutes!, MINUTE_MS),
    ),
    maxTtl:
      values.maxTtlHours === null
        ? undefined
        : durationFromMs(normalizedDurationMs(values.maxTtlHours, HOUR_MS)),
    maxQueueWait: durationFromMs(
      normalizedDurationMs(values.maxQueueWaitMinutes!, MINUTE_MS),
    ),
    priority: values.priority,
    warmCount: values.warmCount!,
  });
}

/** The form values of an existing profile. */
export function formFromProfile(profile: RunnerProfile): ProfileFormValues {
  return {
    name: profile.name,
    workloadKind: profile.workloadKind,
    workspacePath: profile.workspacePath,
    guestOs: profile.guestOs,
    sourceKind:
      profile.source.case === "ownsandTemplateId"
        ? SourceKind.Template
        : profile.source.case === "baseImage"
          ? SourceKind.BaseImage
          : SourceKind.Unknown,
    templateId:
      profile.source.case === "ownsandTemplateId" ? profile.source.value : "",
    vcpuCount: profile.resources?.vcpuCount ?? null,
    memoryMib:
      profile.resources === undefined
        ? null
        : Number(profile.resources.memoryMib),
    diskGib:
      profile.resources === undefined
        ? null
        : Number(profile.resources.diskGib),
    idleTtlMinutes: minutes(
      profile.idleTtl === undefined ? undefined : durationMs(profile.idleTtl),
    ),
    maxTtlHours: hours(
      profile.maxTtl === undefined ? undefined : durationMs(profile.maxTtl),
    ),
    maxQueueWaitMinutes: minutes(
      profile.maxQueueWait === undefined
        ? undefined
        : durationMs(profile.maxQueueWait),
    ),
    priority: profile.priority,
    warmCount: profile.warmCount,
  };
}

function minutes(ms: number | undefined): number | null {
  return ms === undefined ? null : ms / MINUTE_MS;
}

function hours(ms: number | undefined): number | null {
  return ms === undefined ? null : ms / HOUR_MS;
}

/** A base image follows Guest OS even when the user never edits Source. */
export function requiresBaseImage(
  before: ProfileFormValues,
  after: ProfileFormValues,
): boolean {
  return (
    before.sourceKind === SourceKind.BaseImage &&
    after.sourceKind === SourceKind.BaseImage &&
    before.guestOs !== after.guestOs
  );
}

/** Only mutable fields that differ from the stored profile belong in the mask. */
export function profileUpdateMask(
  before: ProfileFormValues,
  after: ProfileFormValues,
): FieldMask {
  const paths: string[] = [];
  if (before.name !== after.name) paths.push("name");
  if (
    after.workloadKind === WorkloadKind.DEV_SESSION &&
    before.workspacePath !== after.workspacePath
  ) {
    paths.push("workspace_path");
  }
  if (before.guestOs !== after.guestOs) paths.push("guest_os");
  const beforeSource = profileSourceFromForm(before);
  const afterSource = profileSourceFromForm(after);
  if (
    afterSource.case !== undefined &&
    (beforeSource.case !== afterSource.case ||
      beforeSource.value !== afterSource.value)
  ) {
    paths.push(
      afterSource.case === "baseImage" ? "base_image" : "ownsand_template_id",
    );
  }
  if (before.vcpuCount !== after.vcpuCount) paths.push("resources.vcpu_count");
  if (before.memoryMib !== after.memoryMib) paths.push("resources.memory_mib");
  if (before.diskGib !== after.diskGib) paths.push("resources.disk_gib");
  if (before.idleTtlMinutes !== after.idleTtlMinutes) paths.push("idle_ttl");
  if (before.maxTtlHours !== after.maxTtlHours) paths.push("max_ttl");
  if (before.priority !== after.priority) paths.push("priority");
  if (before.maxQueueWaitMinutes !== after.maxQueueWaitMinutes) {
    paths.push("max_queue_wait");
  }
  if (before.warmCount !== after.warmCount) paths.push("warm_count");
  return create(FieldMaskSchema, { paths });
}

export const DEV_SESSION_LIMIT_MAX = 2_147_483_647;

/**
 * The untranslated error of the per-user dev session limit. `max` is the
 * inclusive maximum as a number; {@link localizeDevSessionLimitError} formats
 * it for the selected language.
 */
export type DevSessionLimitError = readonly [
  key: "settings.devSessionLimit.invalid",
  values: { readonly max: number },
];

/**
 * Validates a positive whole number for the per-user dev session limit and
 * returns the untranslated error, which states the inclusive range.
 */
export function devSessionLimitError(
  value: number | null,
): DevSessionLimitError | undefined {
  if (value === null) return undefined;
  if (!Number.isInteger(value) || value < 1 || value > DEV_SESSION_LIMIT_MAX) {
    return ["settings.devSessionLimit.invalid", { max: DEV_SESSION_LIMIT_MAX }];
  }
  return undefined;
}

/**
 * Translates a dev session limit error. The catalog interpolation does not
 * format numbers, so this passes the maximum formatted for the selected
 * language.
 */
export function localizeDevSessionLimitError(
  [key, { max }]: DevSessionLimitError,
  { lang, t }: Localizer,
): string {
  return t(key, { max: new Intl.NumberFormat(lang).format(max) });
}
