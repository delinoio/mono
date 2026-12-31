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

type SandOS = "linux" | "macos" | "windows";
type SandArch = "amd64" | "arm64";
interface SandboxSpec {
  guestOs?: SandOS;
  baseImage?: SandOS;
  snapshotId?: string;
  templateId?: string;
  vcpu?: number;
  memoryMib?: number;
  diskGib?: number;
  priority?: "low" | "normal" | "high";
  maxQueueWaitMs?: number;
  idleTtlMs?: number;
  maxTtlMs?: number;
  placement?: { deviceId?: string; hostOs?: SandOS; arch?: SandArch };
  networkMode?: "outbound" | "none";
  labels?: Record<string, string>;
}
interface SandDevice {
  deviceId: string;
  name: string;
  state: "online" | "offline" | "removed";
  hostOs: SandOS;
  arch: SandArch;
  limits: {
    vcpuCount: number;
    memoryMib: number;
    diskGib: number;
    vcpuOvercommitPercent: number;
  } | null;
  allocation: {
    vcpuTotalCount: number | null;
    memoryMib: number;
    diskGib: number;
    macosGuestCount: number;
  } | null;
  hostLoad: {
    cpuBusyPerMille: number | null;
    availableMemoryMib: number | null;
    sampleTime: string | null;
  } | null;
  newWorkPaused: boolean;
}
interface SandExecOptions {
  cwd?: string;
  env?: Record<string, string>;
  timeoutSeconds?: number;
  maxOutputBytes?: number;
}
declare namespace sand {
  function devices(options?: WorkflowStepOptions): Promise<SandDevice[]>;
  function provision(
    spec: SandboxSpec,
    options?: WorkflowStepOptions,
  ): Promise<{
    sandboxId: string;
    deviceId: string;
    guestOs: SandOS;
    restorePath: string;
  }>;
  function exec(
    sandboxId: string,
    argv: readonly [string, ...string[]],
    execOptions?: SandExecOptions,
    options?: WorkflowStepOptions,
  ): Promise<{
    exitCode: number;
    stdout: string;
    stderr: string;
    truncated: boolean;
  }>;
  function readFile(
    sandboxId: string,
    path: string,
    options?: WorkflowStepOptions,
  ): Promise<{ content: string; truncated: boolean }>;
  function writeFile(
    sandboxId: string,
    path: string,
    content: string,
    fileOptions?: { mode?: number },
    options?: WorkflowStepOptions,
  ): Promise<{ bytesWritten: number }>;
  function snapshot(
    sandboxId: string,
    options?: WorkflowStepOptions,
  ): Promise<{ snapshotId: string; state: "ready" }>;
  function pause(
    sandboxId: string,
    options?: WorkflowStepOptions,
  ): Promise<null>;
  function resume(
    sandboxId: string,
    options?: WorkflowStepOptions,
  ): Promise<null>;
  function release(
    sandboxId: string,
    options?: WorkflowStepOptions,
  ): Promise<null>;
}

type CrewVendor = "claude_code" | "openai_codex";
interface CrewOptions {
  vendor?: CrewVendor;
  prompt: string;
  workspacePath?: string;
  permissionMode?: "read_only" | "auto_approve" | "ask";
  sessionSecretIds?: string[];
  outputSchemaJson?: string;
  fallbackVendors?: CrewVendor[];
  label?: string;
}
type CrewSpec = CrewOptions &
  (
    | {
        sandboxSpec?: Omit<SandboxSpec, "networkMode" | "placement"> & {
          placement?: { deviceId?: string; arch?: SandArch };
        };
        existingSandboxId?: never;
      }
    | { existingSandboxId: string; sandboxSpec?: never }
  );
interface CrewResult {
  sessionId: string;
  text: string;
  sandboxId: string;
  deviceId: string;
}
declare namespace crew {
  function run(
    spec: CrewSpec,
    options?: WorkflowStepOptions,
  ): Promise<CrewResult>;
  function attach(
    sandboxId: string,
    spec: CrewOptions,
    options?: WorkflowStepOptions,
  ): Promise<CrewResult>;
  function send(
    sessionId: string,
    text: string,
    options?: WorkflowStepOptions,
  ): Promise<{ sessionId: string; text: string }>;
}
