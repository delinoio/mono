// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";

/**
 * Base class of the errors that the SDK itself raises. Errors of the server
 * stay `ConnectError` values with their Connect code; the SDK never maps
 * them to another type.
 */
export class SandRunError extends Error {
  override name = "SandRunError";
}

/** The client configuration is incomplete or invalid. */
export class SandRunConfigError extends SandRunError {
  override name = "SandRunConfigError";
}

/** Maximum depth for error chains and aggregate entries. */
const MAX_CAUSE_DEPTH = 8;
const MAX_REDACTION_VISITS = 64;
const DROPPED = Symbol("unchecked error value");

interface RedactionTraversal {
  ancestors: Set<Error>;
  remaining: number;
}

/**
 * Returns the Connect code of an error: the code of a `ConnectError`, also
 * when another error wraps it as its `cause`. It returns undefined for an
 * error without a Connect code.
 */
export function connectCodeOf(error: unknown): Code | undefined {
  let current: unknown = error;
  for (let depth = 0; depth <= MAX_CAUSE_DEPTH; depth++) {
    if (current instanceof ConnectError) {
      return current.code;
    }
    // Errors from another JavaScript realm fail `instanceof Error`; the
    // built-in tag check accepts them without accepting ordinary objects.
    if (!(current instanceof Error) && !isForeignError(current)) {
      return undefined;
    }
    let next: unknown;
    try {
      next = current.cause;
    } catch {
      // A throwing `cause` getter ends the lookup.
      return undefined;
    }
    if (next === undefined) {
      return undefined;
    }
    current = next;
  }
  return undefined;
}

/** Marks a `cause` whose getter threw, so callers can tell it from an absent cause. */
const UNREADABLE_CAUSE = Symbol("unreadable error cause");

/**
 * Reads the optional diagnostic `cause` of an error once. A throwing getter
 * must not replace the stream error that the retry policy classifies, so it
 * yields `UNREADABLE_CAUSE` instead of an exception.
 */
function readCause(error: Error): unknown {
  try {
    return error.cause;
  } catch {
    return UNREADABLE_CAUSE;
  }
}

/**
 * Reads the name of an error. A throwing getter yields undefined instead of an
 * exception that would replace the diagnostic of the error.
 */
function readName(error: Error): string | undefined {
  try {
    return error.name;
  } catch {
    return undefined;
  }
}

/**
 * `instanceof ConnectError` reads `name`, so it throws for some errors whose
 * name is unreadable. Check only the prototype chain of those.
 */
function isConnectError(
  error: Error,
  name: string | undefined,
): error is ConnectError {
  return name === undefined
    ? Object.prototype.isPrototypeOf.call(ConnectError.prototype, error)
    : error instanceof ConnectError;
}

const redactedWireErrors = new WeakSet<ConnectError>();

function isServerStreamError(error: ConnectError): boolean {
  // Connect-ES 2.3.0 marks decoded errors with this internal field. Use a
  // public provenance API when Connect exposes one. Track redacted copies
  // in the SDK because Connect reserves writes to the field for its decoder.
  return redactedWireErrors.has(error) || error.isWireError === true;
}

/**
 * Reports whether a failed stream call can continue on a new stream: a
 * transport interruption without a status from the server (a network or
 * body read failure, a stream that ended without its end-of-stream
 * message, or a stream that ended inside a frame), or a status that means "try again later" (`unavailable`,
 * `resource_exhausted`, `aborted` and `deadline_exceeded`). Every other
 * status is the server's answer and ends the helper with that error. An
 * SDK configuration error, also when Connect wraps it, is never retryable.
 */
export function isRetryableStreamError(error: unknown): boolean {
  if (!(error instanceof ConnectError)) {
    // A fetch or body read failure that Connect did not wrap.
    return !(error instanceof SandRunError);
  }
  if (!isServerStreamError(error)) {
    if (hasConfigErrorCause(error)) {
      // Connect wraps an interceptor failure, for example a token source that
      // returned no token. A new stream fails in the same way.
      return false;
    }
    // An unreadable cause counts as "no config cause" and "no transport
    // cause": the code of the status still decides.
    const cause = readCause(error);
    if (
      (cause !== undefined &&
        cause !== UNREADABLE_CAUSE &&
        !(cause instanceof ConnectError)) ||
      error.rawMessage.startsWith(
        "protocol error: missing EndStreamResponse",
      ) ||
      // The decoder raises this local error when the body ends inside a
      // frame. A server status never reaches this branch: it has wire
      // provenance and keeps its own code.
      error.rawMessage.startsWith("protocol error: incomplete envelope")
    ) {
      return true;
    }
  }
  switch (error.code) {
    case Code.Unavailable:
    case Code.ResourceExhausted:
    case Code.Aborted:
    case Code.DeadlineExceeded:
      return true;
    default:
      return false;
  }
}

/**
 * Reports whether a `SandRunConfigError` is in the `cause` chain of an error.
 * An unreadable link ends the search without a match.
 */
function hasConfigErrorCause(error: Error): boolean {
  let current: unknown = readCause(error);
  for (let depth = 0; depth < MAX_CAUSE_DEPTH; depth++) {
    if (current instanceof SandRunConfigError) {
      return true;
    }
    if (!(current instanceof Error)) {
      return false;
    }
    current = readCause(current);
  }
  return false;
}

/**
 * Redacts error messages and strings in causes and aggregate entries.
 * Preserves Connect diagnostics and error classes. Drops links that cannot
 * be checked within the traversal limits. Copies an error whose `name` cannot
 * be read and gives the copy a readable name.
 */
export function redactError(
  error: unknown,
  secrets: readonly string[],
): unknown {
  const present = secrets.filter((s) => s.length > 0);
  if (present.length === 0) {
    return error;
  }
  return redactChain(error, present, 0, {
    ancestors: new Set(),
    remaining: MAX_REDACTION_VISITS,
  });
}

function redactText(text: string, secrets: readonly string[]): string {
  let out = text;
  for (const secret of secrets) {
    if (out.includes(secret)) {
      out = out.split(secret).join("[redacted]");
    }
  }
  return out;
}

function isForeignError(value: unknown): value is Error {
  if (typeof value !== "object" || value === null) {
    return false;
  }
  try {
    // The built-in Error tag works across realms. Ignore custom tags so
    // ordinary objects cannot opt into diagnostic traversal.
    return (
      !(Symbol.toStringTag in value) &&
      Object.prototype.toString.call(value) === "[object Error]"
    );
  } catch {
    return false;
  }
}

function redactChain(
  value: unknown,
  secrets: readonly string[],
  depth: number,
  traversal: RedactionTraversal,
): unknown {
  if (depth > MAX_CAUSE_DEPTH || traversal.remaining === 0) {
    return DROPPED;
  }
  traversal.remaining--;
  if (typeof value === "string") {
    return redactText(value, secrets);
  }
  const localError = value instanceof Error;
  if (!localError && !isForeignError(value)) {
    return value;
  }
  if (traversal.ancestors.has(value)) {
    return DROPPED;
  }
  traversal.ancestors.add(value);
  let originalCause: unknown;
  let checkedCause: unknown;
  let aggregate: { entries: unknown[]; changed: boolean } | undefined;
  try {
    try {
      originalCause = value.cause;
      checkedCause =
        originalCause === undefined
          ? undefined
          : redactChain(originalCause, secrets, depth + 1, traversal);
    } catch {
      // The cause is optional diagnostics. A getter that throws must not
      // replace the request error, so treat the cause as absent. Marking it
      // as dropped makes the copy omit the unreadable cause.
      originalCause = DROPPED;
      checkedCause = undefined;
    }
    // Standard foreign aggregates have the Error tag and an own,
    // non-enumerable errors property.
    aggregate =
      value instanceof AggregateError ||
      (!localError &&
        Object.getOwnPropertyDescriptor(value, "errors")?.enumerable === false)
        ? redactAggregateEntries(value, secrets, depth + 1, traversal)
        : undefined;
  } finally {
    // Remove the ancestor even when a property read throws so an aggregate
    // can keep inspecting its other entries.
    traversal.ancestors.delete(value);
  }

  const cause = checkedCause === DROPPED ? undefined : checkedCause;
  const causeChanged = !Object.is(checkedCause, originalCause);
  // Never return an error whose name is unreadable: Connect reads `name` when
  // it normalizes a transport failure, and the getter's exception would replace
  // the diagnostic.
  const name = readName(value);
  if (!aggregate && isConnectError(value, name)) {
    const raw = redactText(value.rawMessage, secrets);
    if (raw === value.rawMessage && !causeChanged && name !== undefined) {
      return value;
    }
    const copy = new ConnectError(
      raw,
      value.code,
      value.metadata,
      undefined,
      cause,
    );
    copy.details = value.details;
    if (isServerStreamError(value)) {
      redactedWireErrors.add(copy);
    }
    return copy;
  }
  const message = redactText(value.message, secrets);
  if (
    message === value.message &&
    !causeChanged &&
    !aggregate?.changed &&
    name !== undefined
  ) {
    return value;
  }
  const prototype = Object.getPrototypeOf(value);
  if (aggregate) {
    const options = cause === undefined ? undefined : { cause };
    const copy = new AggregateError(aggregate.entries, message, options);
    Object.setPrototypeOf(copy, prototype);
    Object.defineProperty(copy, "name", {
      configurable: true,
      writable: true,
      value: name ?? "AggregateError",
    });
    try {
      const stack = value.stack;
      if (typeof stack === "string") {
        copy.stack = redactText(stack, secrets);
      }
    } catch {
      // Keep the fresh stack if the source stack cannot be read.
    }
    return copy;
  }
  if (typeof DOMException === "function" && value instanceof DOMException) {
    // DOMException getters require internal slots from the constructor.
    const copy = new DOMException(message, name ?? "Error");
    if (prototype !== DOMException.prototype) {
      Object.setPrototypeOf(copy, prototype);
    }
    if (name === undefined) {
      // Shadow the throwing getter that the restored prototype can carry.
      Object.defineProperty(copy, "name", {
        configurable: true,
        writable: true,
        value: "Error",
      });
    }
    if (cause !== undefined) {
      Object.defineProperty(copy, "cause", {
        value: cause,
        writable: true,
        enumerable: false,
        configurable: true,
      });
    }
    return copy;
  }
  // Define the name before restoring the prototype, which may have a
  // read-only name or a getter that requires state from the original error.
  const copy = new Error(message, cause === undefined ? undefined : { cause });
  Object.defineProperty(copy, "name", {
    value: name ?? "Error",
    writable: true,
    enumerable: false,
    configurable: true,
  });
  Object.setPrototypeOf(copy, prototype);
  return copy;
}

function redactAggregateEntries(
  value: Error & { errors?: unknown },
  secrets: readonly string[],
  depth: number,
  traversal: RedactionTraversal,
): { entries: unknown[]; changed: boolean } {
  let original: readonly unknown[];
  let length: number;
  try {
    const errors: unknown = value.errors;
    if (!Array.isArray(errors)) {
      return { entries: [], changed: true };
    }
    original = errors;
    length = original.length;
  } catch {
    return { entries: [], changed: true };
  }
  if (!Number.isSafeInteger(length) || length < 0) {
    return { entries: [], changed: true };
  }

  const entries: unknown[] = [];
  let changed = false;
  let index = 0;
  if (depth <= MAX_CAUSE_DEPTH) {
    // Read by index so traversal does not visit the unchecked suffix or use
    // an iterator supplied by the source array.
    for (; index < length && traversal.remaining > 0; index++) {
      let entry: unknown;
      try {
        entry = original[index];
      } catch {
        traversal.remaining--;
        changed = true;
        continue;
      }
      let checked: unknown;
      try {
        checked = redactChain(entry, secrets, depth, traversal);
      } catch {
        // An entry whose properties cannot be read is omitted rather than
        // returned unchecked, so it neither leaks text nor replaces the
        // aggregate.
        changed = true;
        continue;
      }
      changed ||= !Object.is(checked, entry);
      if (checked !== DROPPED) {
        entries.push(checked);
      }
    }
  }
  return { entries, changed: changed || index < length };
}
