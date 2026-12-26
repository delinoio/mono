// SPDX-License-Identifier: Apache-2.0

/** SandFlow globals for a single async TypeScript workflow module. */
interface WorkflowStepOptions {
  /** Additional attempts on failure, from 0 (default) to 10. */
  retries?: number;
  /** Display label for related operations in the run history. */
  group?: string;
  /** One-based ordinal of an earlier operation in this run. */
  parent?: number;
}

declare function agent(
  name: string,
  prompt: string,
  options?: WorkflowStepOptions,
): Promise<{ sessionId: string; text: string }>;

declare function command(
  name: string,
  argv: readonly [string, ...string[]],
  options?: WorkflowStepOptions,
): Promise<{ exitCode: number; stdout: string; stderr: string }>;

declare function approval(
  name: string,
  prompt: string,
  options?: WorkflowStepOptions,
): Promise<boolean>;

declare function sleep(
  ms: number,
  options?: WorkflowStepOptions,
): Promise<null>;

declare function waitForEvent<T = unknown>(
  event: string,
  options?: WorkflowStepOptions,
): Promise<T>;
