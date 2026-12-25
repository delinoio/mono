// SPDX-License-Identifier: Apache-2.0
import { invoke, isTauri } from "@tauri-apps/api/core";

/**
 * Error codes that select a text or an action. The Rust shell can add codes,
 * so every other value shows the general text. The services contract lists all
 * of them.
 */
export enum ErrorCode {
  InvalidArgument = "invalid-argument",
  InsecureHttpNotAccepted = "insecure-http-not-accepted",
  CredentialRequired = "credential-required",
  ConnectionNotFound = "connection-not-found",
  VaultDamaged = "vault-damaged",
  VaultKeyMissing = "vault-key-missing",
  VaultUnsupportedVersion = "vault-unsupported-version",
  SecureStorageUnavailable = "secure-storage-unavailable",
  StorageFailed = "storage-failed",
  CredentialMissing = "credential-missing",
  CredentialExpired = "credential-expired",
  SignInUnavailable = "sign-in-unavailable",
  SignInNotFound = "sign-in-not-found",
  SignInDenied = "sign-in-denied",
  SignInExpired = "sign-in-expired",
  SignInCanceled = "sign-in-canceled",
  SignInFailed = "sign-in-failed",
  BrowserUnavailable = "browser-unavailable",
  PermissionDenied = "permission-denied",
  ResourceNotFound = "resource-not-found",
  ResourceChanged = "resource-changed",
  RateLimited = "rate-limited",
  RequestRejected = "request-rejected",
  ServiceFailed = "service-failed",
  Unreachable = "unreachable",
  TlsFailed = "tls-failed",
  TimedOut = "timed-out",
  RedirectRefused = "redirect-refused",
  ResponseTooLarge = "response-too-large",
  UnreadableResponse = "unreadable-response",
  RelayUnreachable = "relay-unreachable",
  RelayLimited = "relay-limited",
  RelayFailed = "relay-failed",
  NotificationsExist = "notifications-exist",
  RegistrationUnavailable = "registration-unavailable",
  ResourceInUse = "resource-in-use",
  SyncCopyExists = "sync-copy-exists",
  SyncCopyMissing = "sync-copy-missing",
  SyncCopyUnreadable = "sync-copy-unreadable",
  SyncCopyTooLarge = "sync-copy-too-large",
  SyncUnsupportedVersion = "sync-unsupported-version",
  SyncPassphraseWrong = "sync-passphrase-wrong",
  SyncConflict = "sync-conflict",
  Internal = "internal",
}

/** The error value of a command, or the `failure` of a result. */
export interface CommandFailure {
  /** An `ErrorCode`, or a value of a newer Rust shell. */
  code: string;
  field?: string;
  retryAfterMs?: number;
}

/** A command that failed. */
export class CommandError extends Error {
  readonly failure: CommandFailure;

  constructor(failure: CommandFailure) {
    super(failure.code);
    this.name = "CommandError";
    this.failure = failure;
  }
}

function isFailure(value: unknown): value is CommandFailure {
  return (
    typeof value === "object" &&
    value !== null &&
    "code" in value &&
    typeof value.code === "string"
  );
}

/** Returns the failure of any thrown value. */
export function failureOf(error: unknown): CommandFailure {
  if (error instanceof CommandError) return error.failure;
  return isFailure(error) ? error : { code: ErrorCode.Internal };
}

/** Whether a command failed with one of the codes. */
export function failedWith(error: unknown, ...codes: ErrorCode[]): boolean {
  return codes.some((code) => code === failureOf(error).code);
}

/** Runs commands. Tests and the browser preview replace it. */
export interface Backend {
  call(command: string, args?: Record<string, unknown>): Promise<unknown>;
}

const tauriBackend: Backend = {
  call: (command, args) => invoke(command, args),
};

let backend: Backend | null = isTauri() ? tauriBackend : null;

/** `false` in a plain browser, where no command can run. */
export function hasBackend(): boolean {
  return backend !== null;
}

export function setBackend(next: Backend | null): void {
  backend = next;
}

/** Runs a command of the Rust shell and rejects with a `CommandError`. */
export async function call<T>(
  command: string,
  args?: Record<string, unknown>,
): Promise<T> {
  if (!backend) throw new CommandError({ code: ErrorCode.Internal });
  try {
    return (await backend.call(command, args)) as T;
  } catch (error) {
    const failure = failureOf(error);
    // Only a defect rejects without a code. Its text names no user data.
    if (!isFailure(error)) console.error("command_failed", { command, error });
    throw new CommandError(failure);
  }
}
