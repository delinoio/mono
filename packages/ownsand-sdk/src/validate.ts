// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import type { SandboxSourceInput } from "./client.ts";
import { OwnSandValidationError } from "./errors.ts";
import { isUuidV7 } from "./uuidv7.ts";
import { ExecRequestSchema } from "@delino/ownsand-protos/v1/data_frame_pb";
import {
  Arch,
  BaseImage,
  HostOs,
  NetworkMode,
  SandboxPriority,
} from "@delino/ownsand-protos/v1/common_pb";
import type {
  Placement,
  SandboxSource,
} from "@delino/ownsand-protos/v1/sandbox_pb";

/**
 * Request rules that the SDK checks before it sends a request. They equal
 * the shared Go `validate` package; the control plane and the agent check
 * them again.
 */

/** Largest encoding of an exec request's command, env and working directory. */
export const MAX_EXEC_FIELDS_SIZE = 256 << 10;
/** Longest sandbox TTL: 7 days. */
export const MAX_TTL_MS = 7 * 24 * 60 * 60 * 1000;
export const MAX_LABELS = 32;
export const MAX_LABEL_KEY_SIZE = 63;
export const MAX_LABEL_VALUE_SIZE = 255;

const utf8 = new TextEncoder();

function validateUtf8(field: string, value: string): void {
  if (!value.isWellFormed()) {
    throw new OwnSandValidationError(field, "must be valid UTF-8");
  }
}

/** Checks that a resource ID is a canonical UUID v7, as the Go `validate` rule does. */
function validateUuidV7(field: string, value: string): void {
  if (typeof value !== "string" || value === "") {
    throw new OwnSandValidationError(field, "is required");
  }
  // Like the Go `uuidv7.Valid`, accept either hex case.
  if (!isUuidV7(value.toLowerCase())) {
    throw new OwnSandValidationError(field, "must be a canonical UUID v7");
  }
}

/**
 * Checks the source selectors and the selected value, and returns the
 * selected protobuf oneof case. Mirrors the Go `validate.SandboxSource`.
 */
export function validateSandboxSource(
  source: SandboxSourceInput | null | undefined,
): SandboxSource["source"] {
  const { baseImage, snapshotId, templateId } = source ?? {};
  const selectors: SandboxSource["source"][] = [];
  if (baseImage !== undefined) {
    selectors.push({ case: "baseImage", value: baseImage });
  }
  if (snapshotId !== undefined) {
    selectors.push({ case: "snapshotId", value: snapshotId });
  }
  if (templateId !== undefined) {
    selectors.push({ case: "templateId", value: templateId });
  }
  const [selected, extra] = selectors;
  if (selected === undefined || extra !== undefined) {
    throw new OwnSandValidationError(
      "source",
      "must define exactly one of baseImage, snapshotId or templateId",
    );
  }
  switch (selected.case) {
    case "baseImage":
      // The generated numeric enum also maps names and numeric strings, so
      // `BaseImage["LINUX"]` and `BaseImage["0"]` are defined. Accept only an
      // integer number before the lookup.
      if (
        typeof selected.value !== "number" ||
        !Number.isInteger(selected.value)
      ) {
        throw new OwnSandValidationError(
          "source.base_image",
          "must be a base image enum number",
        );
      }
      if (selected.value === BaseImage.UNSPECIFIED) {
        throw new OwnSandValidationError(
          "source.base_image",
          "must not be unspecified",
        );
      }
      if (BaseImage[selected.value] === undefined) {
        throw new OwnSandValidationError("source.base_image", "is unknown");
      }
      break;
    case "snapshotId":
      validateUuidV7("source.snapshot_id", selected.value);
      break;
    case "templateId":
      validateUuidV7("source.template_id", selected.value);
      break;
  }
  return selected;
}

/**
 * Checks an explicit network mode of a create request. An omitted mode stays
 * omitted, which the control plane reads as `OUTBOUND`. Mirrors the Go
 * `validate.NetworkMode`.
 */
export function validateNetworkMode(mode: NetworkMode | undefined): void {
  if (
    mode !== undefined &&
    mode !== NetworkMode.OUTBOUND &&
    mode !== NetworkMode.NONE
  ) {
    throw new OwnSandValidationError(
      "network.mode",
      "must be OUTBOUND or NONE",
    );
  }
}

/**
 * Checks the placement filters that are present. The control plane decides
 * whether the device exists and is eligible. Mirrors the placement rules of
 * the Go `validate.CreateSandboxRequest`.
 */
export function validatePlacement(placement: Placement | undefined): void {
  if (placement === undefined) {
    return;
  }
  const { deviceId, hostOs, arch } = placement;
  if (deviceId !== undefined) {
    validateUuidV7("placement.device_id", deviceId);
  }
  if (hostOs === HostOs.UNSPECIFIED) {
    throw new OwnSandValidationError(
      "placement.host_os",
      "must not be unspecified when present",
    );
  }
  if (arch === Arch.UNSPECIFIED) {
    throw new OwnSandValidationError(
      "placement.arch",
      "must not be unspecified when present",
    );
  }
}

export function validateQueue(
  priority: SandboxPriority | undefined,
  waitMs: number | undefined,
): void {
  if (
    priority !== undefined &&
    ![
      SandboxPriority.UNSPECIFIED,
      SandboxPriority.LOW,
      SandboxPriority.NORMAL,
      SandboxPriority.HIGH,
    ].includes(priority)
  ) {
    throw new OwnSandValidationError(
      "priority",
      "must be a defined sandbox priority",
    );
  }
  if (
    waitMs !== undefined &&
    (!Number.isFinite(waitMs) ||
      waitMs <= 0 ||
      waitMs > 86_400_000 ||
      nanosFromMs(waitMs) <= 0n)
  ) {
    throw new OwnSandValidationError(
      "max_queue_wait",
      "must be greater than zero and at most 24 hours",
    );
  }
}

/** Checks the interval between two `GetSandbox` polls in milliseconds. */
export function validatePollMs(pollMs: number): void {
  if (!Number.isFinite(pollMs) || pollMs < 0) {
    throw new OwnSandValidationError(
      "pollMs",
      "must be a finite number of milliseconds that is not negative",
    );
  }
}

/**
 * Checks `idle_ttl` and `max_ttl` in milliseconds. `idle_ttl` is required.
 * An absent `max_ttl` means no maximum lifetime, and `idle_ttl` is then at most
 * 7 days.
 */
export function validateTtl(
  idleTtlMs: number | undefined,
  maxTtlMs: number | undefined,
): void {
  if (idleTtlMs === undefined || idleTtlMs === null) {
    throw new OwnSandValidationError("idle_ttl", "is required");
  }
  if (!Number.isFinite(idleTtlMs) || idleTtlMs <= 0) {
    throw new OwnSandValidationError("idle_ttl", "must be greater than zero");
  }
  if (maxTtlMs !== undefined && (!Number.isFinite(maxTtlMs) || maxTtlMs <= 0)) {
    throw new OwnSandValidationError("max_ttl", "must be greater than zero");
  }
  // Compare the values that go on the wire, so that a positive TTL that rounds
  // to zero nanoseconds is rejected and the checks match the sent durations.
  const idleNanos = nanosFromMs(idleTtlMs);
  if (idleNanos <= 0n) {
    throw new OwnSandValidationError(
      "idle_ttl",
      "must be at least one nanosecond",
    );
  }
  const limitNanos = BigInt(MAX_TTL_MS) * 1_000_000n;
  if (maxTtlMs === undefined) {
    if (idleNanos > limitNanos) {
      throw new OwnSandValidationError(
        "idle_ttl",
        "must be at most 7 days without max_ttl",
      );
    }
    return;
  }
  const maxNanos = nanosFromMs(maxTtlMs);
  if (maxNanos <= 0n) {
    throw new OwnSandValidationError(
      "max_ttl",
      "must be at least one nanosecond",
    );
  }
  if (maxNanos > limitNanos) {
    throw new OwnSandValidationError("max_ttl", "must be at most 7 days");
  }
  if (idleNanos > maxNanos) {
    throw new OwnSandValidationError(
      "idle_ttl",
      "must not be greater than max_ttl",
    );
  }
}

/** Largest `vcpu_count`: the `int32` range of the protobuf field. */
const MAX_VCPU_COUNT = 2n ** 31n - 1n;
/** Largest `memory_mib`: the `int64` range of the protobuf field. */
const MAX_INT64 = 2n ** 63n - 1n;
/** Largest disk size in GiB whose byte count fits in an `int64`, as in Go's `validate.MaxDiskGiB`. */
const MAX_DISK_GIB = MAX_INT64 >> 30n;
/** Longest protobuf Duration in seconds (`google.protobuf.Duration` range). */
const MAX_DURATION_SECONDS = 315_576_000_000n;

/**
 * Checks one resource value. The value must be a positive integer within the
 * specified range. A number must be a safe integer, so a fraction,
 * NaN, an infinity and a number that has lost integer precision are rejected;
 * a bigint is compared with the range directly. The check never relies on
 * `BigInt()` throwing, and the error names the rule, never the value.
 */
function validateResource(
  field: string,
  value: number | bigint,
  max: bigint,
): void {
  const rule = `must be an integer from 1 to ${max}`;
  let integer: bigint;
  if (typeof value === "bigint") {
    integer = value;
  } else if (typeof value === "number" && Number.isSafeInteger(value)) {
    integer = BigInt(value);
  } else {
    throw new OwnSandValidationError(field, rule);
  }
  if (integer <= 0n) {
    throw new OwnSandValidationError(field, "must be greater than zero");
  }
  if (integer > max) {
    throw new OwnSandValidationError(field, rule);
  }
}

/**
 * Checks that all three sandbox resources are positive integers. The maximum
 * values are the `int32` maximum for `vcpu_count`, the `int64` maximum for
 * `memory_mib`, and 8589934591 for `disk_gib`.
 */
export function validateResources(
  resources:
    | {
        vcpuCount: number;
        memoryMib: number | bigint;
        diskGib: number | bigint;
      }
    | undefined,
): void {
  if (resources === undefined) {
    throw new OwnSandValidationError("resources", "is required");
  }
  validateResource("resources.vcpu_count", resources.vcpuCount, MAX_VCPU_COUNT);
  validateResource("resources.memory_mib", resources.memoryMib, MAX_INT64);
  validateResource("resources.disk_gib", resources.diskGib, MAX_DISK_GIB);
}

/** Checks sandbox labels. */
export function validateLabels(
  labels: Readonly<Record<string, string>> | undefined,
): void {
  const entries = Object.entries(labels ?? {});
  if (entries.length > MAX_LABELS) {
    throw new OwnSandValidationError(
      "labels",
      `must have at most ${MAX_LABELS} entries`,
    );
  }
  for (const [key, value] of entries) {
    if (key === "") {
      throw new OwnSandValidationError("labels", "keys must not be empty");
    }
    validateUtf8("labels", key);
    validateUtf8("labels", value);
    if (utf8.encode(key).length > MAX_LABEL_KEY_SIZE) {
      throw new OwnSandValidationError(
        "labels",
        `keys must be at most ${MAX_LABEL_KEY_SIZE} bytes`,
      );
    }
    if (utf8.encode(value).length > MAX_LABEL_VALUE_SIZE) {
      throw new OwnSandValidationError(
        "labels",
        `values must be at most ${MAX_LABEL_VALUE_SIZE} bytes`,
      );
    }
    // U+0000 is valid UTF-8 and passes protobuf, but PostgreSQL text and jsonb
    // values cannot store it, so the control plane would fail the request
    // after the round trip. Mirrors the Go validator, in the same order; the
    // message names the rule and never the label.
    if (key.includes("\0")) {
      throw new OwnSandValidationError(
        "labels",
        "keys must not contain a NUL byte",
      );
    }
    if (value.includes("\0")) {
      throw new OwnSandValidationError(
        "labels",
        "values must not contain a NUL byte",
      );
    }
  }
}

/** Checks the command, env, working directory and timeout of an exec. */
export function validateExec(input: {
  command: readonly string[];
  env?: Readonly<Record<string, string>>;
  workingDirectory?: string;
  timeoutMs?: number;
}): void {
  if (
    input.command.length === 0 ||
    input.command[0] === "" ||
    input.command[0] === undefined
  ) {
    throw new OwnSandValidationError(
      "command",
      "needs a program as its first element",
    );
  }
  for (let index = 0; index < input.command.length; index++) {
    // An array hole or a non-string element (reachable through a cast) is not
    // a command argument. Reject it here: it would otherwise reach
    // `isWellFormed` as `undefined` and throw a raw TypeError.
    const argument: unknown = input.command[index];
    if (typeof argument !== "string") {
      throw new OwnSandValidationError("command", "elements must be strings");
    }
    validateUtf8("command", argument);
  }
  for (const [key, value] of Object.entries(input.env ?? {})) {
    validateUtf8("env", key);
    validateUtf8("env", value);
  }
  validateUtf8("working_directory", input.workingDirectory ?? "");
  const size = toBinary(
    ExecRequestSchema,
    create(ExecRequestSchema, {
      command: [...input.command],
      env: { ...input.env },
      workingDirectory: input.workingDirectory ?? "",
    }),
  ).length;
  if (size > MAX_EXEC_FIELDS_SIZE) {
    throw new OwnSandValidationError(
      "command",
      `command, env and working_directory encode to more than ${MAX_EXEC_FIELDS_SIZE} bytes`,
    );
  }
  if (
    input.timeoutMs !== undefined &&
    !(Number.isFinite(input.timeoutMs) && input.timeoutMs >= 0)
  ) {
    throw new OwnSandValidationError("timeout", "must not be negative");
  }
  // Zero means no timeout, but a positive value that rounds to zero
  // nanoseconds would silently mean the same, so reject it.
  if (
    input.timeoutMs !== undefined &&
    input.timeoutMs > 0 &&
    nanosFromMs(input.timeoutMs) <= 0n
  ) {
    throw new OwnSandValidationError(
      "timeout",
      "must be zero or at least one nanosecond",
    );
  }
  // The wire type is a protobuf Duration, which holds at most 315576000000
  // seconds; the Go validator rejects a larger timeout the same way.
  // Compare the seconds field of the sent Duration: a timeout inside the last
  // second keeps any in-range nanos, as in the Go validator.
  if (
    input.timeoutMs !== undefined &&
    durationFromMs(input.timeoutMs).seconds > MAX_DURATION_SECONDS
  ) {
    throw new OwnSandValidationError("timeout", "is not a valid duration");
  }
}

/**
 * Reports whether a non-empty path is absolute for either guest OS: a POSIX
 * path, a Windows drive path (`C:\` or `C:/`), a UNC path that starts with two
 * separators (mixed separators allowed) or a root local device path with a
 * rooted suffix (`\??\C:\`). A single leading backslash (`\file.txt`) is
 * root-relative on Windows, so it is not absolute. Mirrors the Go validator.
 */
function isAbsoluteGuestPath(path: string): boolean {
  if (path[0] === "/") {
    return true;
  }
  if (path[0] === "\\") {
    if (path.startsWith("\\??\\")) {
      return hasRootedSuffix(path.slice(4));
    }
    return path[1] === "\\" || path[1] === "/";
  }
  return (
    path.length >= 3 &&
    /^[A-Za-z]$/.test(path[0]!) &&
    path[1] === ":" &&
    (path[2] === "\\" || path[2] === "/")
  );
}

/**
 * Reports whether the part of a root local device path after `\??\` has a
 * separator after the volume. The volume is the first component (`C:`), or
 * `UNC` with a host and a share. A path that is all volume, such as `\??\foo`,
 * is not absolute for the Windows guest. Mirrors the Go validator.
 */
function hasRootedSuffix(rest: string): boolean {
  const need = /^unc(?:[\\/]|$)/i.test(rest) ? 3 : 1;
  return rest.split(/[\\/]/).length > need;
}

/** Checks that a path is absolute for some guest OS. */
export function validateGuestPath(field: string, path: string): void {
  if (path === "") {
    throw new OwnSandValidationError(field, "is required");
  }
  validateUtf8(field, path);
  const absolute = isAbsoluteGuestPath(path);
  if (!absolute) {
    throw new OwnSandValidationError(field, "must be an absolute guest path");
  }
}

/**
 * Checks the ID of an exec to attach to: a canonical UUID v7 in lowercase.
 * The UUID v7 check accepts either hex case, so an uppercase spelling gets
 * the lowercase rule; two spellings of one UUID would be two different execs.
 * Mirrors the Go `validate.ExecID`.
 */
export function validateExecId(field: string, value: string): void {
  if (value === "") {
    throw new OwnSandValidationError(field, "is required");
  }
  if (!isUuidV7(value.toLowerCase())) {
    throw new OwnSandValidationError(field, "must be a canonical UUID v7");
  }
  if (value !== value.toLowerCase()) {
    throw new OwnSandValidationError(
      field,
      "must be a canonical lowercase UUID v7",
    );
  }
}

/**
 * The largest offset that the wire carries: the offset fields are signed
 * 64-bit integers, and a `bigint` above this value is only rejected by the
 * protobuf encoder after the session or relay grant exists.
 */
const MAX_OFFSET = 2n ** 63n - 1n;

/**
 * Checks a stream or file offset: it must not be negative and must not exceed
 * the largest signed 64-bit integer. Mirrors the Go validator, whose `int64`
 * offset cannot exceed the upper bound.
 */
export function validateOffset(field: string, value: bigint): void {
  if (value < 0n) {
    throw new OwnSandValidationError(field, "must not be negative");
  }
  if (value > MAX_OFFSET) {
    throw new OwnSandValidationError(
      field,
      "must not exceed 9223372036854775807",
    );
  }
}

/** The largest file mode that a write may set (`07777`, the protobuf rule). */
const MAX_FILE_MODE = 0o7777;

/**
 * Checks the mode of a written file. It travels in `finish.mode` of the last
 * chunk, so without this check a bad mode is only rejected after the upload.
 * Mirrors the Go validator.
 */
export function validateFileMode(mode: number): void {
  if (!Number.isInteger(mode) || mode < 0 || mode > MAX_FILE_MODE) {
    throw new OwnSandValidationError(
      "finish.mode",
      "must be an integer from 0 to 07777",
    );
  }
}

/**
 * Converts milliseconds to a whole number of nanoseconds, rounding half up to
 * the nearest nanosecond. The integer and fractional millisecond parts are
 * converted separately so that large values do not lose precision.
 */
function nanosFromMs(ms: number): bigint {
  const whole = Math.floor(ms);
  const fraction = ms - whole;
  return BigInt(whole) * 1_000_000n + BigInt(Math.round(fraction * 1_000_000));
}

/**
 * Converts milliseconds to a protobuf Duration at nanosecond precision.
 * Fractions of a nanosecond round to the nearest nanosecond.
 */
export function durationFromMs(ms: number): { seconds: bigint; nanos: number } {
  const total = nanosFromMs(ms);
  return {
    seconds: total / 1_000_000_000n,
    nanos: Number(total % 1_000_000_000n),
  };
}
