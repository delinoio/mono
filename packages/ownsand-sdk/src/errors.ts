// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { durationMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  BillingReason,
  type ErrorDetail,
  ErrorDetailSchema,
} from "@delino/ownsand-protos/v1/common_pb";

/** Base class of the errors that the SDK itself raises. */
export class OwnSandError extends Error {
  override name = "OwnSandError";
}

/**
 * The abort reason of a relay stream that the SDK closed after the consumer
 * took its terminal event. It is internal: the RPC logger reads it to tell a
 * completed call (`ok`) from one that the consumer or the caller cancelled,
 * and no operation surfaces it.
 */
export class RelayStreamCompletedError extends OwnSandError {
  override name = "RelayStreamCompletedError";
}

/** A successful sandbox RPC omitted its sandbox resource. */
export class MissingSandboxError extends OwnSandError {
  constructor() {
    super("the response carried no sandbox");
  }
}

/** The client configuration is incomplete or invalid. */
export class OwnSandConfigError extends OwnSandError {
  override name = "OwnSandConfigError";
}

/**
 * The credential of the client failed locally, before any request left the
 * SDK: the `accessToken` callback threw, or it returned no token or a value
 * that cannot be an HTTP header value. It is deterministic for the call, so
 * `classifyFailure` treats it as terminal, also when Connect wraps it as the
 * `cause` of a `ConnectError`; a retry or a relay recovery window would only
 * call the failing callback again. It is an `OwnSandConfigError`, so callers
 * that handled the former empty-token error keep working. Its message never
 * contains the token.
 */
export class OwnSandCredentialError extends OwnSandConfigError {
  override name = "OwnSandCredentialError";
}

/** A request failed validation before the SDK sent it. */
export class OwnSandValidationError extends OwnSandError {
  override name = "OwnSandValidationError";
  /** Field path of the request field that failed, for example `idle_ttl`. */
  readonly field: string;

  constructor(field: string, rule: string) {
    super(`${field} ${rule}`);
    this.field = field;
  }
}

/**
 * The sandbox handle was closed (`Sandbox.close()` or a successful
 * `Sandbox.delete()`). It is the error of a peer-to-peer operation on a
 * closed handle and of one whose session setup was still running at the close.
 * A relay-only handle keeps serving after a close.
 */
export class OwnSandHandleClosedError extends OwnSandError {
  override name = "OwnSandHandleClosedError";

  constructor() {
    super("sandbox handle closed");
  }
}

/**
 * A data path failure (peer-to-peer or relay). It is never an exit code.
 * When `outcomeUnknown` is true, the SDK cannot tell whether the command ran
 * or how it ended, for example after `AttachExec` returned `not_found`.
 */
export class DataPathError extends OwnSandError {
  override name = "DataPathError";
  readonly code: Code;
  readonly outcomeUnknown: boolean;

  constructor(
    message: string,
    options: { code: Code; outcomeUnknown?: boolean; cause?: unknown },
  ) {
    super(message, { cause: options.cause });
    this.code = options.code;
    this.outcomeUnknown = options.outcomeUnknown ?? false;
  }
}

/**
 * The agent sent a frame on an open stream that the framing rules reject: a
 * kind that is unspecified or of a newer schema, a kind that does not match
 * its payload, or a stream_id rule violation. It ends only the operation of
 * that stream. `classifyFailure` treats it as terminal: a retry would receive
 * the same frame again, so the operation must not recover from it.
 */
export class InvalidFrameError extends DataPathError {
  override name = "InvalidFrameError";

  constructor(message: string, options: { cause?: unknown } = {}) {
    super(message, { code: Code.Internal, cause: options.cause });
  }
}

/**
 * The consumer of a peer-to-peer stream did not keep up: the frames that the
 * agent sent and the consumer had not taken yet passed the per-stream limit
 * of frames or bytes. It fails only that stream and the session stays open.
 * It is not a `DataPathError`, so `classifyFailure` treats it as a transport
 * interruption and the operation continues on a new stream from the offsets
 * that it delivered.
 */
export class PeerStreamOverrunError extends OwnSandError {
  override name = "PeerStreamOverrunError";
}

/** Returns the OwnSand ErrorDetail of a Connect error, if it has one. */
export function errorDetailOf(error: unknown): ErrorDetail | undefined {
  if (!(error instanceof ConnectError)) {
    return undefined;
  }
  return error.findDetails(ErrorDetailSchema)[0];
}

/** Most `cause` links that `billingReasonOf` follows. */
const MAX_CAUSE_DEPTH = 8;

/**
 * Returns the billing reason of an error: the first `billingReason` other
 * than `UNSPECIFIED` among the ErrorDetails of a `resource_exhausted`
 * ConnectError, also when an SDK error such as a `DataPathError` wraps it as
 * its `cause`. It returns `BillingReason.UNSPECIFIED` for every other error.
 *
 * Billing enforcement of the control plane rejects a call with such an error
 * when the organization has no linked billing account (`ACCOUNT_REQUIRED`),
 * is blocked for non-payment (`BLOCKED`) or is suspended (`SUSPENDED`). The
 * error is terminal: the SDK never retries it, and the caller must not retry
 * the call until the billing of the organization changes. Its `rawMessage`
 * names the reason and contains the billing link https://accounts.delino.io.
 */
export function billingReasonOf(error: unknown): BillingReason {
  let current: unknown = error;
  for (let depth = 0; depth <= MAX_CAUSE_DEPTH; depth++) {
    if (current instanceof ConnectError) {
      if (current.code !== Code.ResourceExhausted) {
        return BillingReason.UNSPECIFIED;
      }
      // Use the first detail with a specified reason, so a detail without
      // one never hides a later detail that carries it.
      return (
        current
          .findDetails(ErrorDetailSchema)
          .find((detail) => detail.billingReason !== BillingReason.UNSPECIFIED)
          ?.billingReason ?? BillingReason.UNSPECIFIED
      );
    }
    if (!(current instanceof Error)) {
      return BillingReason.UNSPECIFIED;
    }
    // Read the cause once through the guarded reader: a throwing getter must
    // not replace the original error with the getter's exception.
    const { cause, readable } = readCause(current);
    if (!readable || cause === undefined) {
      return BillingReason.UNSPECIFIED;
    }
    current = cause;
  }
  return BillingReason.UNSPECIFIED;
}

/**
 * Reports whether an error is a billing error: a `resource_exhausted` error
 * with a billing reason (see `billingReasonOf`). Every reason other than
 * `UNSPECIFIED` counts, also a value that a newer server adds.
 */
export function isBillingError(error: unknown): boolean {
  return billingReasonOf(error) !== BillingReason.UNSPECIFIED;
}

/** How the relay recovery rules treat a failed call. */
export enum FailureClass {
  /** Ends the operation at once with the error. */
  Terminal = "terminal",
  /** A transport interruption without a valid terminal status. */
  Interruption = "interruption",
  /** `unavailable`, for example AGENT_CHANNEL_LOST or GRANT_INVALID. */
  Unavailable = "unavailable",
  /** `resource_exhausted`: at capacity or rate limited; retry after a delay. */
  ResourceExhausted = "resource_exhausted",
}

/** Identifies a local credential error, including the cause Connect wraps. */
export function isLocalCredentialError(error: unknown): boolean {
  return (
    error instanceof OwnSandCredentialError ||
    (error instanceof ConnectError &&
      error.cause instanceof OwnSandCredentialError)
  );
}

// Connect-ES 2.3.0 marks a status decoded from the wire with this internal
// field. Use a public provenance API when Connect exposes one. A redacted
// copy is tracked here because the ConnectError constructor resets the field
// and Connect reserves writes to it for its decoder.
const redactedWireStatuses = new WeakSet<ConnectError>();

/** Reports whether a Connect error is a status the server sent. */
function isServerStatus(error: ConnectError): boolean {
  return redactedWireStatuses.has(error) || error.isWireError === true;
}

/**
 * Classifies an error of an `AuthorizeRelay` or relay call under the relay
 * recovery rules of docs/packages-ownsand-sdk-foundation.md.
 *
 * Transport interruptions are errors that carry no terminal status from the
 * server: a network or body read failure (Connect wraps it with the original
 * error as `cause`), a server stream that ended without its end-of-stream
 * message or inside a Connect envelope, and an `aborted` status without an
 * OwnSand ErrorDetail. A status that the server sent keeps its code, also
 * when its message has the text of a decoder error. An `aborted` status with
 * an ErrorDetail is an explicit, terminal result (for example from the guest
 * helper for a file that changed during a read). A local credential failure
 * (`OwnSandCredentialError`) is terminal.
 */
export function classifyFailure(error: unknown): FailureClass {
  // Every other DataPathError is an interruption (the write path relies on
  // that for its deadline retry), so this terminal subclass is checked first.
  if (
    error instanceof InvalidFrameError ||
    error instanceof MissingSandboxError
  ) {
    return FailureClass.Terminal;
  }
  if (isLocalCredentialError(error)) {
    return FailureClass.Terminal;
  }
  if (!(error instanceof ConnectError)) {
    return FailureClass.Interruption;
  }
  if (error.cause !== undefined && !(error.cause instanceof ConnectError)) {
    return FailureClass.Interruption;
  }
  // Connect raises these local decoder errors when the response body ends
  // without its end-of-stream message or inside an envelope.
  if (
    !isServerStatus(error) &&
    (error.rawMessage.startsWith("protocol error: missing EndStreamResponse") ||
      error.rawMessage.startsWith("protocol error: incomplete envelope"))
  ) {
    return FailureClass.Interruption;
  }
  switch (error.code) {
    case Code.Unavailable:
      return FailureClass.Unavailable;
    case Code.ResourceExhausted:
      // A billing error is terminal everywhere, also under relay recovery
      // and in the createSandbox retry: only a change of the organization's
      // billing can lift it.
      return isBillingError(error)
        ? FailureClass.Terminal
        : FailureClass.ResourceExhausted;
    case Code.Aborted:
      return errorDetailOf(error) === undefined
        ? FailureClass.Interruption
        : FailureClass.Terminal;
    default:
      return FailureClass.Terminal;
  }
}

/** Returns the retry delay of an error detail in milliseconds, or 0. */
export function retryAfterMs(error: unknown): number {
  const after = errorDetailOf(error)?.retryAfter;
  if (after === undefined) {
    return 0;
  }
  return durationMs(after);
}

/** Converts an ErrorDetail of a data channel error frame to a ConnectError. */
export function connectErrorFromDetail(detail: ErrorDetail): ConnectError {
  const code =
    detail.code >= 1 && detail.code <= 16 ? (detail.code as number) : 2;
  return new ConnectError(detail.message, code as Code, undefined, [
    { desc: ErrorDetailSchema, value: detail },
  ]);
}

/**
 * Returns the `cause` for a Connect error that `redactError` rebuilds. The
 * original cause can hold a secret in its message, stack or own causes, so it
 * is never kept, but `classifyFailure` reads it: a Connect error with a
 * defined cause that is not a Connect error is a transport interruption, and
 * a credential error as cause is terminal. The replacement keeps exactly that
 * signal, so redaction never changes how the relay recovery rules and the
 * `createSandbox` retry treat the error:
 *
 * - no cause, or a Connect error as cause (`classifyFailure` ignores it and
 *   decides by the code): no cause;
 * - an `OwnSandCredentialError`: a new one with the redacted message;
 * - any other cause: a generic `Error` with a fixed message.
 */
function replacementCause(
  cause: unknown,
  redact: (text: string) => string,
): Error | undefined {
  if (cause === undefined || cause instanceof ConnectError) {
    return undefined;
  }
  if (cause instanceof OwnSandCredentialError) {
    return new OwnSandCredentialError(redact(cause.message));
  }
  return new Error("transport failure");
}

/**
 * Reads the optional `cause` of an error. An adapter can define `cause` as an
 * accessor that throws; that read must not replace the original failure, so a
 * throw marks the cause as unreadable instead of propagating.
 */
function readCause(error: Error): { cause: unknown; readable: boolean } {
  try {
    return { cause: error.cause, readable: true };
  } catch {
    return { cause: undefined, readable: false };
  }
}

type ErrorDetails = ConnectError["details"];

/** Reports whether a string or a key of a JSON value holds a secret. */
function jsonHolds(value: unknown, holds: (text: string) => boolean): boolean {
  if (typeof value === "string") {
    return holds(value);
  }
  if (typeof value !== "object" || value === null) {
    return false;
  }
  return Object.entries(value).some(
    ([key, item]) => holds(key) || jsonHolds(item, holds),
  );
}

/** Reports whether `bytes` contains the non-empty `part`. */
function containsBytes(bytes: Uint8Array, part: Uint8Array): boolean {
  for (
    let at = bytes.indexOf(part[0]!);
    at >= 0;
    at = bytes.indexOf(part[0]!, at + 1)
  ) {
    if (part.every((byte, i) => bytes[at + i] === byte)) {
      return true;
    }
  }
  return false;
}

/**
 * Removes the secrets from the structured details of a Connect error and
 * returns `undefined` if no detail holds one. An OwnSand `ErrorDetail` keeps
 * its fields and gets a redacted message. The SDK cannot rewrite a detail of
 * another type, so it drops one that holds a secret. The `debug` JSON of a
 * wire detail repeats the fields, so a rebuilt detail never keeps it.
 */
function redactDetails(
  details: ErrorDetails,
  secrets: readonly string[],
  redact: (text: string) => string,
): ErrorDetails | undefined {
  const encoded = secrets.map((s) => new TextEncoder().encode(s));
  const holds = (text: string) => secrets.some((s) => text.includes(s));
  const bytesHold = (bytes: Uint8Array) =>
    encoded.some((s) => containsBytes(bytes, s));
  let changed = false;
  const out: ErrorDetails = [];
  for (const detail of details) {
    let type: string;
    let value: Uint8Array;
    try {
      if ("desc" in detail) {
        type = detail.desc.typeName;
        value = toBinary(detail.desc, create(detail.desc, detail.value));
      } else {
        ({ type, value } = detail);
      }
    } catch {
      // A detail that cannot be encoded cannot be checked for a secret.
      changed = true;
      continue;
    }
    const dirtyValue = holds(type) || bytesHold(value);
    const dirtyDebug = !("desc" in detail) && jsonHolds(detail.debug, holds);
    if (!dirtyValue && !dirtyDebug) {
      out.push(detail);
      continue;
    }
    changed = true;
    if (!dirtyValue) {
      out.push({ type, value });
      continue;
    }
    if (type !== ErrorDetailSchema.typeName) {
      continue;
    }
    try {
      const message = fromBinary(ErrorDetailSchema, value, {
        readUnknownFields: false,
      });
      message.message = redact(message.message);
      const rewritten = toBinary(ErrorDetailSchema, message);
      if (!bytesHold(rewritten)) {
        out.push({ type, value: rewritten });
      }
    } catch {
      // Drop a detail that holds a secret and does not decode.
    }
  }
  return changed ? out : undefined;
}

/**
 * Removes the secrets from the metadata of a Connect error, which holds the
 * response headers and trailers that a server or proxy can echo a credential
 * into, and returns `undefined` if no entry holds one. A value gets its
 * secrets redacted. An entry whose name holds a secret is dropped. `Headers`
 * lowercases names, so names are compared without case.
 */
function redactMetadata(
  metadata: Headers,
  secrets: readonly string[],
  redact: (text: string) => string,
): Headers | undefined {
  const names = secrets.map((s) => s.toLowerCase());
  let changed = false;
  const out = new Headers();
  for (const [name, value] of metadata) {
    if (names.some((s) => name.includes(s))) {
      changed = true;
      continue;
    }
    const redacted = redact(value);
    if (redacted !== value) {
      changed = true;
    }
    out.append(name, redacted);
  }
  return changed ? out : undefined;
}

/**
 * With a redaction secret, replaces every occurrence in the error message,
 * in the metadata (see `redactMetadata`) and in the structured details (see
 * `redactDetails`) and discards the original cause even if the message is
 * clean. A rebuilt Connect error keeps its code, other metadata and detail
 * content and failure classification (see `replacementCause`).
 */
export function redactError(
  error: unknown,
  secrets: readonly string[],
): unknown {
  const present = secrets.filter((s) => s.length > 0);
  if (present.length === 0 || !(error instanceof Error)) {
    return error;
  }
  let changed = false;
  const redact = (text: string): string => {
    let out = text;
    for (const secret of present) {
      if (out.includes(secret)) {
        out = out.split(secret).join("[redacted]");
        changed = true;
      }
    }
    return out;
  };
  const { cause, readable } = readCause(error);
  if (error instanceof ConnectError) {
    const raw = redact(error.rawMessage);
    const metadata = redactMetadata(error.metadata, present, redact);
    if (metadata !== undefined) {
      changed = true;
    }
    const details = redactDetails(error.details, present, redact);
    if (details !== undefined) {
      changed = true;
    }
    // An unreadable cause is deliberately dropped (the rebuilt error carries
    // no accessor), so classification stays code-based. The original error is
    // returned only when its cause was readable and absent.
    if (!changed && readable && cause === undefined) {
      return error;
    }
    const copy = new ConnectError(
      raw,
      error.code,
      metadata ?? error.metadata,
      undefined,
      replacementCause(cause, redact),
    );
    copy.details = details ?? error.details;
    if (isServerStatus(error)) {
      redactedWireStatuses.add(copy);
    }
    return copy;
  }
  const message = redact(error.message);
  if (!changed && readable && cause === undefined) {
    return error;
  }
  // A credential error stays a credential error, so that redaction never
  // turns a terminal failure into a retryable one.
  const copy =
    error instanceof OwnSandCredentialError
      ? new OwnSandCredentialError(message)
      : new OwnSandError(message);
  copy.name = redact(error.name);
  return copy;
}
