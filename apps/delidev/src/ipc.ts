// SPDX-License-Identifier: Apache-2.0
import { invoke, isTauri } from "@tauri-apps/api/core";

export enum ErrorCode {
  StorageFailed = "storage-failed",
  CredentialExpired = "credential-expired",
  SignInCanceled = "sign-in-canceled",
  Internal = "internal",
}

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
    if (!isFailure(error)) console.error("command_failed", { command });
    throw new CommandError(failure);
  }
}
