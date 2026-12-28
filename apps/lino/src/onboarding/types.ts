// SPDX-License-Identifier: Apache-2.0
export type ComputerMode = "both" | "chat" | "worker";
export type Limits = { vcpuCount: number; memoryMib: number; diskGib: number };
export const minimum: Limits = { vcpuCount: 2, memoryMib: 4096, diskGib: 32 };
export const resources = ({ vcpuCount, memoryMib, diskGib }: Limits) => ({
  vcpuCount,
  memoryMib: BigInt(memoryMib),
  diskGib: BigInt(diskGib),
});

export type DeviceStatus = {
  installed: boolean;
  needsRepair: boolean;
  version: string;
  organizationId: string;
  pendingOrganizationId?: string;
  deviceId: string;
  connected: boolean;
  newWorkPaused: boolean;
  sandboxes: number;
  snapshots: number;
  images: number;
  linuxReady: boolean;
  cpuCount: number;
  memoryMib: number;
  freeDiskBytes: number;
  supported: boolean;
  sandboxIds: string[];
  confirmation: string;
};

export type LocalRequest = {
  action:
    | "status"
    | "install"
    | "repair"
    | "enroll"
    | "image"
    | "pause"
    | "resume"
    | "impact"
    | "uninstall";
  organizationId?: string;
  token?: string;
  confirmation?: string;
};

export type SetupStep =
  | "idle"
  | "checking"
  | "organization"
  | "billing"
  | "installing"
  | "enrolling"
  | "image"
  | "limits"
  | "testing"
  | "connecting"
  | "vendor"
  | "ready"
  | "conflict"
  | "unsupported"
  | "removal"
  | "error";

export const failures = [
  "permission_denied",
  "install_canceled",
  "install_failed",
  "enrollment_failed",
  "image_failed",
  "impact_changed",
  "unavailable",
  "rate_limited",
  "limits",
  "test_failed",
  "unauthenticated",
  "configuration",
  "paused",
] as const;
export type SetupError = (typeof failures)[number];
type Choice = { id: string; name: string };
export type SetupState = {
  mode: ComputerMode;
  limits: Limits;
  step: SetupStep;
  busy: boolean;
  organizations: Choice[];
  billingAccounts: Choice[];
  billingLinked: boolean;
  organizationId: string;
  runnerOrganizationId: string;
  device?: DeviceStatus;
  error?: SetupError;
};

export const initialState: SetupState = {
  mode: "both",
  limits: minimum,
  step: "idle",
  busy: false,
  organizations: [],
  billingAccounts: [],
  billingLinked: false,
  organizationId: "",
  runnerOrganizationId: "",
};

export async function pages<T>(
  read: (pageToken: string) => Promise<{ items: T[]; nextPageToken: string }>,
) {
  const seen = new Set<string>();
  const out: T[] = [];
  let token = "";
  do {
    if (seen.has(token)) throw "configuration";
    seen.add(token);
    const page = await read(token);
    out.push(...page.items);
    token = page.nextPageToken;
  } while (token);
  return out;
}
