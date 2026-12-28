// SPDX-License-Identifier: Apache-2.0
import {
  clone,
  create,
  type DescMethod,
  type DescService,
  type MessageInitShape,
  toBinary,
} from "@bufbuild/protobuf";
import { base64Decode, base64Encode } from "@bufbuild/protobuf/wire";
import {
  type Duration,
  type Timestamp,
  TimestampSchema,
  timestampFromMs,
  timestampMs,
} from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  type ApiKey,
  ApiKeySchema,
  ApiKeyService,
} from "@delino/ownsand-protos/v1/api_key_pb";
import {
  BillingAccountRole,
  BillingMeter,
  type BillingMeterUsage,
  BillingMeterUsageSchema,
  BillingPhase,
  BillingService,
  LinkableBillingAccountSchema,
  type OrganizationBilling,
  OrganizationBillingSchema,
} from "@delino/ownsand-protos/v1/billing_pb";
import {
  AgentUpdateState,
  AgentVersionPolicyMode,
  ApiKeyState,
  Arch,
  BaseImage,
  BillingReason,
  type DeviceLimits,
  DeviceLimitsSchema,
  DeviceState,
  DeviceStateSchema,
  EnrollmentTokenState,
  ErrorCode,
  ErrorDetailSchema,
  GuestOs,
  HostOs,
  InvitationState,
  NetworkMode,
  PlacementFailureReason,
  PrincipalKind,
  type Resources,
  Role,
  SandboxEndReason,
  SandboxRestorePath,
  SandboxState,
  SandboxStateSchema,
  SnapshotExportState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type AgentVersionPolicy,
  AgentVersionPolicySchema,
  type Device,
  DeviceAllocationSchema,
  DeviceSchema,
  DeviceService,
  type EnrollmentToken,
  EnrollmentTokenSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  type Invitation,
  InvitationSchema,
  type Member,
  MemberSchema,
  MemberService,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  type Organization,
  OrganizationSchema,
  OrganizationService,
} from "@delino/ownsand-protos/v1/organization_pb";
import {
  type CreateSandboxRequest,
  type Sandbox,
  CreateSandboxRequestSchema,
  type Placement,
  SandboxSchema,
  type SandboxSource,
  SandboxService,
  SandboxSourceSchema,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  type Snapshot,
  SnapshotSchema,
  SnapshotService,
  type Template,
  TemplateSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { ACCOUNTS_URL } from "../config.ts";
import {
  deviceAllocatedVcpu,
  effectiveVcpuLimit,
  MAX_INT32,
} from "../format.ts";
import {
  isDisplayNameTooLong,
  MAX_DISPLAY_NAME_BYTES,
  MAX_DISK_GIB,
  MAX_INT64,
  MAX_TTL_SECONDS,
} from "../forms.ts";
import { uuidV7 } from "../uuid.ts";

/**
 * Validates a display name as the control plane does: the name as sent is
 * stored and returned unchanged. A blank name has only Unicode White_Space
 * characters, the set that Go `strings.TrimSpace` removes: U+0085 is in it and
 * U+FEFF is not, unlike JavaScript `trim()`. The byte limit and the control
 * character scan apply to the raw value, so a padded name that exceeds 100
 * bytes or carries an edge tab or newline is rejected even though trimming
 * would make it valid. The console forms trim before they send.
 */
function requireDisplayName(value: string): string {
  if (/^\p{White_Space}*$/u.test(value))
    throw new ConnectError("name is required", Code.InvalidArgument);
  if (isDisplayNameTooLong(value)) {
    throw new ConnectError(
      `invalid name: must be at most ${MAX_DISPLAY_NAME_BYTES} bytes`,
      Code.InvalidArgument,
    );
  }
  // Matches the control characters the server rejects (Go unicode.IsControl):
  // U+0000 to U+001F, U+007F and U+0080 to U+009F.
  if (/\p{Cc}/u.test(value)) {
    throw new ConnectError(
      "invalid name: must not contain control characters",
      Code.InvalidArgument,
    );
  }
  return value;
}

// The services whose messages carry display names.
const DISPLAY_NAME_SERVICES: ReadonlySet<DescService> = new Set([
  ApiKeyService,
  OrganizationService,
  SnapshotService,
]);

/**
 * A router transport that keeps a leading U+FEFF in display names.
 *
 * Workaround: the binary format of Protobuf-ES decodes each string with a
 * `TextDecoder` that drops a leading U+FEFF, which the control plane keeps.
 * The services that carry display names therefore use the JSON format. The
 * other services stay binary, like the console, because JSON cannot encode
 * some invalid values (for example an out-of-range duration) that the mock
 * must reject as the control plane does. Remove this when Protobuf-ES keeps a
 * leading U+FEFF.
 */
function createNamePreservingTransport(
  routes: Parameters<typeof createRouterTransport>[0],
): Transport {
  const binary = createRouterTransport(routes);
  const json = createRouterTransport(routes, {
    transport: { useBinaryFormat: false },
  });
  const select = (method: DescMethod) =>
    DISPLAY_NAME_SERVICES.has(method.parent) ? json : binary;
  return {
    unary: (method, ...rest) => select(method).unary(method, ...rest),
    stream: (method, ...rest) => select(method).stream(method, ...rest),
  };
}

/**
 * An in-browser fake of the OwnSand control plane for the development
 * server (`PUBLIC_OWNSAND_MOCK_API=true`), the unit tests and the end-to-end
 * suite. It applies the role matrix, so hidden actions are also rejected.
 * Production builds never include it.
 */

export const MOCK_USER = "mock-user-owner";
/** A seeded invitation secret that joins the Contoso organization. */
export const MOCK_INVITATION_SECRET = "osi_mock_contoso_invitation";

export const MOCK_IDS = {
  acme: "0193a000-0000-7000-8000-000000000001",
  northwind: "0193a000-0000-7000-8000-000000000002",
  contoso: "0193a000-0000-7000-8000-000000000003",
  buildBox: "0193a000-0000-7000-8000-0000000000d1",
  studioMac: "0193a000-0000-7000-8000-0000000000d2",
  runningSandbox: "0193a000-0000-7000-8000-0000000000a1",
  pausedSandbox: "0193a000-0000-7000-8000-0000000000a2",
  deletedSandbox: "0193a000-0000-7000-8000-0000000000a3",
  unreachableSandbox: "0193a000-0000-7000-8000-0000000000a4",
  snapshot: "0193a000-0000-7000-8000-0000000000b1",
  template: "0193a000-0000-7000-8000-0000000000c1",
  acmeBillingAccount: "0193a000-0000-7000-8000-0000000000e1",
  labBillingAccount: "0193a000-0000-7000-8000-0000000000e2",
} as const;

/** Billing states that the mock API can seed for an organization. */
export enum MockBillingState {
  /** Linked to a billing account in good standing. */
  AllowedLinked = "allowed_linked",
  /** No billing account linked, blocked since a day ago. */
  BlockedUnlinked = "blocked_unlinked",
  /** Linked to a billing account with debt, blocked since a day ago. */
  BlockedLinked = "blocked_linked",
  /** Linked to a billing account with debt, blocked since four days ago. */
  Suspended = "suspended",
}

/** A Delino Accounts billing account as the mock API knows it. */
export interface MockBillingAccount {
  billingAccountId: string;
  name: string;
  /** The mock user's role in the billing account. */
  role: BillingAccountRole;
  /** Creation time in Unix microseconds, the precision of the page token. */
  createTimeUnixMicros: bigint;
  balanceUsdMicros: bigint;
  subscriptionActive: boolean;
}

/**
 * The sort and continuation key of ListLinkableBillingAccounts. Like
 * Delino Accounts, it orders by creation time and then by account ID. The
 * time has a fixed width, so the string order is the tuple order.
 */
function billingAccountPageKey(account: MockBillingAccount): string {
  const time = account.createTimeUnixMicros.toString().padStart(19, "0");
  return `${time}:${account.billingAccountId.toLowerCase()}`;
}

/** Whether an account has an active subscription and a positive balance. */
function isPaying(account: MockBillingAccount | undefined): boolean {
  return (
    account !== undefined &&
    account.subscriptionActive &&
    account.balanceUsdMicros > 0n
  );
}

/** The billing accounts of the mock user. */
export const MOCK_BILLING_ACCOUNTS: readonly MockBillingAccount[] = [
  {
    billingAccountId: MOCK_IDS.acmeBillingAccount,
    name: "Acme Robotics billing",
    role: BillingAccountRole.OWNER,
    createTimeUnixMicros: 1_736_000_000_000_000n,
    balanceUsdMicros: 42_517_300n,
    subscriptionActive: true,
  },
  {
    billingAccountId: MOCK_IDS.labBillingAccount,
    name: "Research lab credits",
    role: BillingAccountRole.ADMIN,
    createTimeUnixMicros: 1_740_000_000_000_000n,
    // Debt: a balance below zero.
    balanceUsdMicros: -1_234_567n,
    subscriptionActive: true,
  },
];

/**
 * Usage of a linked seeded organization this month, for every meter in
 * BillingMeter order, with amounts from the control plane formulas. The
 * RPC costs are below $0.01.
 */
const SEEDED_USAGE: readonly (readonly [BillingMeter, bigint, bigint])[] = [
  // 12.5 GiB of relay egress at $0.09 per GiB.
  [BillingMeter.RELAY_EGRESS, 13_421_772_800n, 1_125_000n],
  // 3 GiB stored for 10 days at $0.03 per GiB-month (730 hours).
  [BillingMeter.R2_STORAGE, 3n * 2n ** 30n * 864_000n, 29_590n],
  // 1,240 Class A calls at $4.50 per million.
  [BillingMeter.CLASS_A_RPC, 1_240n, 5_580n],
  // 18,400 Class B calls at $0.36 per million.
  [BillingMeter.CLASS_B_RPC, 18_400n, 6_624n],
];

const METERS = [
  BillingMeter.RELAY_EGRESS,
  BillingMeter.R2_STORAGE,
  BillingMeter.CLASS_A_RPC,
  BillingMeter.CLASS_B_RPC,
] as const;

/** The default billing state of each seeded organization. */
const DEFAULT_BILLING: Readonly<Record<string, MockBillingState>> = {
  [MOCK_IDS.acme]: MockBillingState.AllowedLinked,
  [MOCK_IDS.northwind]: MockBillingState.Suspended,
  [MOCK_IDS.contoso]: MockBillingState.BlockedUnlinked,
};

const HOUR = 3600;
const SEEDED_ORGANIZATION_AGE_SECONDS = 60 * 24 * HOUR;
const SEEDED_MEMBERSHIP_AGE_SECONDS = 30 * 24 * HOUR;
const NANOS_PER_SECOND = 1_000_000_000n;
const MAX_ENROLLMENT_TTL_NANOS = BigInt(24 * HOUR) * NANOS_PER_SECOND;
const MAX_TTL_NANOS = BigInt(MAX_TTL_SECONDS) * NANOS_PER_SECOND;
const MAX_PINNED_VERSION_BYTES = 64;
const DAY_MS = 24 * HOUR * 1000;
/** A non-paying organization becomes suspended 3 days after its block. */
const SUSPEND_AFTER_MS = 3 * DAY_MS;
const now = () => Date.now();
const ts = (offsetSeconds = 0): Timestamp =>
  timestampFromMs(now() + offsetSeconds * 1000);
const dur = (seconds: number): Duration =>
  ({ seconds: BigInt(seconds), nanos: 0 }) as Duration;

/**
 * Mirrors `validate.Resources` in `go/ownsand/validate`: vcpu_count,
 * memory_mib and disk_gib must be present and greater than zero, and disk_gib
 * must be at most `MAX_DISK_GIB`.
 */
function requireResources(resources: Resources | undefined): void {
  if (resources === undefined) {
    throw new ConnectError(
      "invalid resources: is required",
      Code.InvalidArgument,
    );
  }
  if (resources.vcpuCount <= 0) {
    throw new ConnectError(
      "invalid resources.vcpu_count: must be greater than zero",
      Code.InvalidArgument,
    );
  }
  if (resources.memoryMib <= 0n) {
    throw new ConnectError(
      "invalid resources.memory_mib: must be greater than zero",
      Code.InvalidArgument,
    );
  }
  if (resources.diskGib <= 0n) {
    throw new ConnectError(
      "invalid resources.disk_gib: must be greater than zero",
      Code.InvalidArgument,
    );
  }
  if (resources.diskGib > BigInt(MAX_DISK_GIB)) {
    throw new ConnectError(
      `invalid resources.disk_gib: must be at most ${MAX_DISK_GIB}`,
      Code.InvalidArgument,
    );
  }
}

/**
 * Mirrors `validate.NetworkMode` in `go/ownsand/validate`: when a network
 * message is present, its mode must be NETWORK_MODE_OUTBOUND or
 * NETWORK_MODE_NONE. An omitted network message defaults to outbound.
 */
function requireNetworkMode(network: { mode: NetworkMode } | undefined): void {
  if (network === undefined) {
    return;
  }
  if (
    network.mode !== NetworkMode.OUTBOUND &&
    network.mode !== NetworkMode.NONE
  ) {
    throw new ConnectError(
      "invalid network.mode: must be NETWORK_MODE_OUTBOUND or NETWORK_MODE_NONE",
      Code.InvalidArgument,
    );
  }
}

const MAX_LABELS = 32;
const MAX_LABEL_KEY_BYTES = 63;
const MAX_LABEL_VALUE_BYTES = 255;
const LABEL_ENCODER = new TextEncoder();

/**
 * Mirrors `validate.Labels` in `go/ownsand/validate`: at most 32 entries, keys
 * of 1 to 63 bytes and values of at most 255 bytes (UTF-8 bytes, not
 * characters) and none of them with a U+0000 character. A violation is an
 * InvalidArgument error that names the rule and never echoes a label, because
 * labels must not hold secrets. The checks run in the order of the control
 * plane for each entry. The control plane's UTF-8 rule has no mock check: the
 * request encoder replaces an unpaired surrogate before the request reaches
 * the mock, so a label is always well formed here.
 */
function requireLabels(labels: Record<string, string>): void {
  const entries = Object.entries(labels);
  const reject = (rule: string): never => {
    throw new ConnectError(`invalid labels: ${rule}`, Code.InvalidArgument);
  };
  if (entries.length > MAX_LABELS) {
    reject(`must have at most ${MAX_LABELS} entries`);
  }
  for (const [key, value] of entries) {
    if (key === "") {
      reject("keys must not be empty");
    }
    if (LABEL_ENCODER.encode(key).length > MAX_LABEL_KEY_BYTES) {
      reject(`keys must be at most ${MAX_LABEL_KEY_BYTES} bytes`);
    }
    if (LABEL_ENCODER.encode(value).length > MAX_LABEL_VALUE_BYTES) {
      reject(`values must be at most ${MAX_LABEL_VALUE_BYTES} bytes`);
    }
    if (key.includes("\u0000")) {
      reject("keys must not contain a NUL byte");
    }
    if (value.includes("\u0000")) {
      reject("values must not contain a NUL byte");
    }
  }
}

/**
 * Mirrors the control plane's target `user_id` validation for member
 * mutations: an empty ID or an ID with a NUL byte is an InvalidArgument error
 * before any lookup, never a not-found result. A well-formed ID that names no
 * member stays the caller's not-found case.
 */
function requireTargetUserId(value: string): void {
  if (value === "") {
    throw new ConnectError(
      "invalid user_id: is required",
      Code.InvalidArgument,
    );
  }
  if (value.includes("\u0000")) {
    throw new ConnectError(
      "invalid user_id: must not contain a NUL byte",
      Code.InvalidArgument,
    );
  }
}

function ttlNanos(
  ttl: Duration | undefined,
  field: "idle_ttl" | "max_ttl" | "ttl",
): bigint {
  if (ttl === undefined) {
    throw new ConnectError(`${field} is required`, Code.InvalidArgument);
  }
  const { seconds, nanos } = ttl;
  if (
    seconds < 0n ||
    !Number.isInteger(nanos) ||
    nanos < 0 ||
    nanos >= Number(NANOS_PER_SECOND) ||
    (seconds === 0n && nanos === 0)
  ) {
    throw new ConnectError(
      `${field} must be a valid duration greater than zero`,
      Code.InvalidArgument,
    );
  }
  return seconds * NANOS_PER_SECOND + BigInt(nanos);
}

function addTtl(timestamp: Timestamp, durationNanos: bigint): Timestamp {
  const nanos = BigInt(timestamp.nanos) + durationNanos;
  return create(TimestampSchema, {
    seconds: timestamp.seconds + nanos / NANOS_PER_SECOND,
    nanos: Number(nanos % NANOS_PER_SECOND),
  });
}

function isPendingInvitation(
  { state, expireTime }: Invitation,
  cutoff: number,
): boolean {
  return (
    state === InvitationState.PENDING &&
    expireTime !== undefined &&
    timestampMs(expireTime) > cutoff
  );
}

function revokeInvitationsByCreator(org: OrgState, userId: string) {
  const cutoff = now();
  for (const { invitation } of org.invitations) {
    if (
      invitation.createdBy?.kind === PrincipalKind.USER &&
      invitation.createdBy.id === userId &&
      isPendingInvitation(invitation, cutoff)
    ) {
      invitation.state = InvitationState.REVOKED;
    }
  }
}

interface Membership {
  membershipId: string;
  personalKeys: ApiKey[];
  member: Member;
}

interface OrgState {
  organization: Organization;
  members: Membership[];
  invitations: { invitation: Invitation; secret: string }[];
  devices: Device[];
  tokens: EnrollmentToken[];
  apiKeys: ApiKey[];
  sandboxes: Sandbox[];
  /** Billing retains ownership after resume until the caller pauses or the sandbox ends. */
  billingPausedSandboxIds: Set<string>;
  /**
   * Create idempotency bookkeeping, kept apart from the user-visible sandbox
   * labels. Each key reserves the sandbox and encoded request for 24 hours.
   */
  createKeys: Map<
    string,
    { sandboxId: string; request: string; expiresAtMs: number }
  >;
  snapshots: Snapshot[];
  templates: Template[];
  policy: AgentVersionPolicy;
  billing: {
    /** The linked billing account, if any. */
    billingAccountId: string | undefined;
    /** Start of the non-payment in ms, if the organization is in one. */
    blockedSinceMs: number | undefined;
    /** Time of the last billing link removal, if any. */
    lastUnlinkMs?: number;
    /** Usage of the month below, one entry per meter in BillingMeter order. */
    usage: BillingMeterUsage[];
    /** Start of the UTC month, in ms, that `usage` belongs to. */
    usageMonthStartMs: number;
  };
}

function zeroUsage(): BillingMeterUsage[] {
  return METERS.map((meter) =>
    create(BillingMeterUsageSchema, {
      meter,
      quantity: 0n,
      amountUsdMicros: 0n,
    }),
  );
}

/** Start of the current UTC month in ms. */
function utcMonthStartMs(): number {
  const today = new Date(now());
  return Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), 1);
}

function seededUsage(): BillingMeterUsage[] {
  return SEEDED_USAGE.map(([meter, quantity, amountUsdMicros]) =>
    create(BillingMeterUsageSchema, { meter, quantity, amountUsdMicros }),
  );
}

/** Applies a seeded billing state to an organization. */
function applyBillingState(org: OrgState, state: MockBillingState): void {
  switch (state) {
    case MockBillingState.AllowedLinked:
      org.billing = {
        billingAccountId: MOCK_IDS.acmeBillingAccount,
        blockedSinceMs: undefined,
        usage: seededUsage(),
        usageMonthStartMs: utcMonthStartMs(),
      };
      return;
    case MockBillingState.BlockedUnlinked:
      org.billing = {
        billingAccountId: undefined,
        blockedSinceMs: now() - DAY_MS,
        usage: zeroUsage(),
        usageMonthStartMs: utcMonthStartMs(),
      };
      return;
    case MockBillingState.BlockedLinked:
      org.billing = {
        billingAccountId: MOCK_IDS.labBillingAccount,
        blockedSinceMs: now() - DAY_MS,
        usage: seededUsage(),
        usageMonthStartMs: utcMonthStartMs(),
      };
      return;
    case MockBillingState.Suspended:
      org.billing = {
        billingAccountId: MOCK_IDS.labBillingAccount,
        blockedSinceMs: now() - 4 * DAY_MS,
        usage: seededUsage(),
        usageMonthStartMs: utcMonthStartMs(),
      };
      pauseSandboxesForSuspension(org);
      return;
  }
}

/**
 * Like the suspension worker: running sandboxes are paused and remembered in
 * billingPausedSandboxIds so a payment resumes only them. Idempotent: an
 * already-paused sandbox is neither changed nor recorded.
 */
function pauseSandboxesForSuspension(org: OrgState) {
  for (const s of org.sandboxes) {
    if (s.state === SandboxState.RUNNING) {
      org.billingPausedSandboxIds.add(s.sandboxId);
      s.state = SandboxState.PAUSED;
    }
  }
}

function newMembership(
  orgId: string,
  userId: string,
  role: Role,
  displayName: string,
  joinTime: Timestamp,
): Membership {
  return {
    membershipId: newMockId(),
    personalKeys: [],
    member: create(MemberSchema, {
      organizationId: orgId,
      userId,
      role,
      displayName,
      joinTime,
    }),
  };
}

function emptyOrg(
  id: string,
  name: string,
  createTime: Timestamp,
  blockedSinceMs = now(),
): OrgState {
  return {
    organization: create(OrganizationSchema, {
      organizationId: id,
      name,
      createTime,
    }),
    members: [],
    invitations: [],
    devices: [],
    tokens: [],
    apiKeys: [],
    sandboxes: [],
    billingPausedSandboxIds: new Set(),
    createKeys: new Map(),
    snapshots: [],
    templates: [],
    policy: create(AgentVersionPolicySchema, {
      organizationId: id,
      mode: AgentVersionPolicyMode.FOLLOW_DEFAULT,
      revision: 0n,
    }),
    billing: {
      billingAccountId: undefined,
      blockedSinceMs,
      usage: zeroUsage(),
      usageMonthStartMs: utcMonthStartMs(),
    },
  };
}

function seed(northwindReadySnapshot: boolean): Map<string, OrgState> {
  const orgs = new Map<string, OrgState>();
  const acme = emptyOrg(
    MOCK_IDS.acme,
    "Acme Robotics",
    ts(-SEEDED_ORGANIZATION_AGE_SECONDS),
  );
  acme.members.push(
    newMembership(
      MOCK_IDS.acme,
      MOCK_USER,
      Role.OWNER,
      "Mina Kim",
      ts(-SEEDED_MEMBERSHIP_AGE_SECONDS),
    ),
    newMembership(
      MOCK_IDS.acme,
      "user-admin-jun",
      Role.ADMIN,
      "Jun Park",
      ts(-SEEDED_MEMBERSHIP_AGE_SECONDS),
    ),
    newMembership(
      MOCK_IDS.acme,
      "user-member-ada",
      Role.MEMBER,
      "",
      ts(-SEEDED_MEMBERSHIP_AGE_SECONDS),
    ),
  );
  acme.invitations.push({
    invitation: create(InvitationSchema, {
      invitationId: newMockId(),
      organizationId: MOCK_IDS.acme,
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      createTime: ts(-HOUR),
      expireTime: ts(6 * 24 * HOUR),
      secretPrefix: "osi_7f3a",
    }),
    secret: "osi_7f3a_unused",
  });
  acme.devices.push(
    create(DeviceSchema, {
      deviceId: MOCK_IDS.buildBox,
      organizationId: MOCK_IDS.acme,
      name: "build-box-1",
      state: DeviceState.ONLINE,
      hostOs: HostOs.LINUX,
      arch: Arch.AMD64,
      agentVersion: "1.4.2",
      updateState: AgentUpdateState.UP_TO_DATE,
      capabilities: {
        logicalCpuCount: 32,
        memoryMib: 131072n,
        freeDiskBytes: 900n * 1024n ** 3n,
        guestOses: [GuestOs.LINUX],
        builtBaseImages: [BaseImage.LINUX],
        optionalMaxTtlSupported: true,
      },
      limits: {
        vcpuCount: 16,
        memoryMib: 65536n,
        diskGib: 500n,
        vcpuOvercommitPercent: 150,
      },
      effectiveVcpuLimit: 24,
      effectiveVcpuLimitCount: 24n,
      limitsRevision: 0n,
      allocation: {
        vcpuCount: 10,
        vcpuTotalCount: 10n,
        memoryMib: 20480n,
        diskGib: 80n,
      },
      createTime: ts(-50 * 24 * HOUR),
      lastSeenTime: ts(-5),
    }),
    create(DeviceSchema, {
      deviceId: MOCK_IDS.studioMac,
      organizationId: MOCK_IDS.acme,
      name: "studio-mac",
      state: DeviceState.OFFLINE,
      hostOs: HostOs.MACOS,
      arch: Arch.ARM64,
      agentVersion: "1.4.1",
      updateState: AgentUpdateState.PENDING_IDLE,
      capabilities: {
        logicalCpuCount: 12,
        memoryMib: 65536n,
        guestOses: [GuestOs.LINUX, GuestOs.MACOS],
        builtBaseImages: [BaseImage.LINUX, BaseImage.MACOS],
        macosGuestsSupported: true,
        optionalMaxTtlSupported: true,
      },
      limits: {
        vcpuCount: 8,
        memoryMib: 32768n,
        diskGib: 200n,
        vcpuOvercommitPercent: 100,
      },
      effectiveVcpuLimit: 8,
      effectiveVcpuLimitCount: 8n,
      limitsRevision: 0n,
      allocation: {
        vcpuCount: 2,
        vcpuTotalCount: 2n,
        memoryMib: 4096n,
        diskGib: 20n,
      },
      createTime: ts(-3 * 24 * HOUR),
      lastSeenTime: ts(-2 * HOUR),
    }),
  );
  const sandbox = (
    id: string,
    deviceId: string,
    state: SandboxState,
    extra: Omit<MessageInitShape<typeof SandboxSchema>, "$typeName"> = {},
  ) =>
    create(SandboxSchema, {
      sandboxId: id,
      organizationId: MOCK_IDS.acme,
      deviceId,
      state,
      source: { source: { case: "baseImage", value: BaseImage.LINUX } },
      resources: { vcpuCount: 2, memoryMib: 4096n, diskGib: 20n },
      guestOs: GuestOs.LINUX,
      hostOs: HostOs.LINUX,
      arch: Arch.AMD64,
      network: { mode: NetworkMode.OUTBOUND },
      idleTtl: dur(HOUR),
      maxTtl: dur(24 * HOUR),
      idleDeadline: ts(HOUR),
      maxDeadline: ts(20 * HOUR),
      restorePath: SandboxRestorePath.BASE_IMAGE,
      createdBy: { kind: PrincipalKind.USER, id: MOCK_USER },
      createTime: ts(-4 * HOUR),
      ...extra,
    });
  acme.sandboxes.push(
    sandbox(MOCK_IDS.runningSandbox, MOCK_IDS.buildBox, SandboxState.RUNNING, {
      labels: { team: "ci", purpose: "integration-tests" },
    }),
    sandbox(MOCK_IDS.pausedSandbox, MOCK_IDS.buildBox, SandboxState.PAUSED, {
      labels: { team: "agents" },
    }),
    sandbox(MOCK_IDS.deletedSandbox, MOCK_IDS.buildBox, SandboxState.DELETED, {
      endReason: SandboxEndReason.IDLE_TTL_EXPIRED,
      endTime: ts(-HOUR),
    }),
    sandbox(
      MOCK_IDS.unreachableSandbox,
      MOCK_IDS.studioMac,
      SandboxState.UNREACHABLE,
      {
        lastKnownState: SandboxState.RUNNING,
        hostOs: HostOs.MACOS,
        arch: Arch.ARM64,
      },
    ),
  );
  acme.snapshots.push(
    create(SnapshotSchema, {
      snapshotId: MOCK_IDS.snapshot,
      organizationId: MOCK_IDS.acme,
      sourceSandboxId: MOCK_IDS.runningSandbox,
      deviceId: MOCK_IDS.buildBox,
      state: SnapshotState.READY,
      exportState: SnapshotExportState.NOT_EXPORTED,
      guestOs: GuestOs.LINUX,
      hostOs: HostOs.LINUX,
      arch: Arch.AMD64,
      resources: { vcpuCount: 2, memoryMib: 4096n, diskGib: 20n },
      hasMemoryState: true,
      sizeBytes: 3n * 1024n ** 3n,
      createTime: ts(-2 * HOUR),
    }),
  );
  acme.templates.push(
    create(TemplateSchema, {
      templateId: MOCK_IDS.template,
      organizationId: MOCK_IDS.acme,
      name: "node-24-toolchain",
      snapshotId: MOCK_IDS.snapshot,
      createTime: ts(-HOUR),
    }),
  );
  acme.tokens.push(
    create(EnrollmentTokenSchema, {
      enrollmentTokenId: newMockId(),
      organizationId: MOCK_IDS.acme,
      state: EnrollmentTokenState.USED,
      createTime: ts(-3 * 24 * HOUR),
      expireTime: ts(-2 * 24 * HOUR),
      useTime: ts(-3 * 24 * HOUR + 600),
      deviceId: MOCK_IDS.studioMac,
      tokenPrefix: "ose_91c2",
    }),
  );
  acme.apiKeys.push(
    create(ApiKeySchema, {
      apiKeyId: newMockId(),
      organizationId: MOCK_IDS.acme,
      name: "ci-runner",
      state: ApiKeyState.ACTIVE,
      createTime: ts(-10 * 24 * HOUR),
      keyPrefix: "osk_2b9d",
    }),
  );
  orgs.set(MOCK_IDS.acme, acme);

  const northwind = emptyOrg(
    MOCK_IDS.northwind,
    "Northwind Labs",
    ts(-SEEDED_ORGANIZATION_AGE_SECONDS),
  );
  northwind.members.push(
    newMembership(
      MOCK_IDS.northwind,
      "user-owner-lee",
      Role.OWNER,
      "Seo-yeon Lee",
      ts(-SEEDED_MEMBERSHIP_AGE_SECONDS),
    ),
    newMembership(
      MOCK_IDS.northwind,
      MOCK_USER,
      Role.MEMBER,
      "Mina Kim",
      ts(-SEEDED_MEMBERSHIP_AGE_SECONDS),
    ),
  );
  if (northwindReadySnapshot) {
    northwind.snapshots.push(
      create(SnapshotSchema, {
        snapshotId: newMockId(),
        organizationId: MOCK_IDS.northwind,
        state: SnapshotState.READY,
      }),
    );
  }
  orgs.set(MOCK_IDS.northwind, northwind);

  const contoso = emptyOrg(
    MOCK_IDS.contoso,
    "Contoso Research",
    ts(-SEEDED_ORGANIZATION_AGE_SECONDS),
  );
  contoso.members.push(
    newMembership(
      MOCK_IDS.contoso,
      "user-owner-ray",
      Role.OWNER,
      "Ray Choi",
      ts(-SEEDED_MEMBERSHIP_AGE_SECONDS),
    ),
  );
  contoso.invitations.push({
    invitation: create(InvitationSchema, {
      invitationId: newMockId(),
      organizationId: MOCK_IDS.contoso,
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      createTime: ts(-HOUR),
      expireTime: ts(24 * HOUR),
      secretPrefix: "osi_mock",
    }),
    secret: MOCK_INVITATION_SECRET,
  });
  orgs.set(MOCK_IDS.contoso, contoso);
  return orgs;
}

/** Options of a fake control plane, for tests. */
export interface MockTransportOptions {
  /** The signed-in user; a seeded member ID selects that member's role. */
  userId?: string;
  /** Billing states that replace the defaults of seeded organizations. */
  billing?: Readonly<Record<string, MockBillingState>>;
  /**
   * The billing accounts that ListLinkableBillingAccounts returns and that
   * the user can link, instead of MOCK_BILLING_ACCOUNTS.
   */
  linkableBillingAccounts?: readonly MockBillingAccount[];
  /**
   * Capabilities that replace the guest operating systems and the built base
   * images that seeded devices advertise, keyed by device ID. A field that is
   * absent keeps the seeded value. The seeded devices advertise only the guests
   * and images they can run, so a test uses this to add a device that can run
   * another guest.
   */
  deviceCapabilities?: Readonly<Record<string, MockDeviceCapabilities>>;
  /**
   * The state that ListSandboxes reports for a sandbox instead of its stored
   * state, or undefined to keep the stored state. The mock applies it before
   * the state, include-ended and device filters and before paging, as the
   * control plane filters the displayed state. It changes neither the stored
   * state nor the device allocation. A test fixture uses it to hold a sandbox
   * in DELETING while a deletion is pending.
   */
  sandboxDisplayState?: (sandbox: Sandbox) => SandboxState | undefined;
  /**
   * Platform, availability and limit overrides for seeded devices, keyed by
   * ID.
   */
  devicePlacement?: Readonly<
    Record<
      string,
      Partial<Pick<Device, "hostOs" | "arch" | "state" | "limits">>
    >
  >;
  /**
   * IDs of seeded snapshots that start exported. ExportSnapshot of a
   * NOT_EXPORTED snapshot needs an ONLINE holder, so a test that needs an
   * exported snapshot on an OFFLINE holder seeds it here.
   */
  exportedSnapshotIds?: readonly string[];
  /**
   * How many unused enrollment tokens to add to the Acme organization after
   * the seeded one, in listing order. A test uses this to fill more than one
   * page of 200 rows without a request for each row.
   */
  extraEnrollmentTokens?: number;
  /**
   * How many active API keys, named `key-0`, `key-1` and so on, to add to the
   * Acme organization after the seeded one, in listing order. A test uses
   * this to fill more than one page of 200 rows without a request for each
   * row.
   */
  extraApiKeys?: number;
  /** Members to add after the three seeded Acme members. */
  extraMembers?: number;
  /** Pending invitations to add after the seeded Acme invitation. */
  extraInvitations?: number;
  /** Online Linux devices to add after the two seeded Acme devices. */
  extraDevices?: number;
  /** Ready snapshots to add after the seeded Acme snapshot. */
  extraSnapshots?: number;
  /** IDs of additional copies of the seeded Acme snapshot. */
  extraSnapshotIds?: readonly string[];
  /** Give Northwind a ready snapshot for tests that use two organizations. */
  northwindReadySnapshot?: boolean;
  /** Disk, in GiB, that the seeded Acme snapshot (and its copies) records. */
  snapshotDiskGib?: number;
  /** Templates to add after the seeded Acme template. */
  extraTemplates?: number;
  /**
   * How many running sandboxes, labelled `extra=<index>`, to add to the Acme
   * organization after the seeded ones, on the seeded `build-box` device with
   * the settings of the seeded running sandbox. A test uses this to fill more
   * than one page of sandboxes without a request for each row.
   */
  extraSandboxes?: number;
}

/** The capability fields of a seeded device that a fixture can replace. */
export interface MockDeviceCapabilities {
  guestOses?: readonly GuestOs[];
  builtBaseImages?: readonly BaseImage[];
}

/** The guest operating system that a base image boots. */
export function guestOsOfBaseImage(image: BaseImage): GuestOs {
  switch (image) {
    case BaseImage.LINUX:
      return GuestOs.LINUX;
    case BaseImage.MACOS:
      return GuestOs.MACOS;
    case BaseImage.WINDOWS:
      return GuestOs.WINDOWS;
    default:
      throw new ConnectError(
        "invalid source: the base image must be specified",
        Code.InvalidArgument,
      );
  }
}

type ResolvedSandboxSource = {
  guestOs: GuestOs;
  baseImage?: BaseImage;
  snapshot?: Snapshot;
};

function placementMismatch(
  device: Device,
  placement: Placement | undefined,
  source: ResolvedSandboxSource,
  resources: Resources,
): string | undefined {
  const { hostOs, arch } = placement ?? {};
  if (
    hostOs !== undefined &&
    hostOs !== HostOs.UNSPECIFIED &&
    device.hostOs !== hostOs
  ) {
    return "host OS does not match";
  }
  if (arch !== undefined && arch !== Arch.UNSPECIFIED && device.arch !== arch) {
    return "architecture does not match";
  }
  const { guestOs, baseImage, snapshot } = source;
  if (
    snapshot !== undefined &&
    (device.hostOs !== snapshot.hostOs || device.arch !== snapshot.arch)
  ) {
    return "the snapshot needs a device with the same OS and architecture";
  }
  // A request that exceeds the limits of the device can never run there.
  if (resources.vcpuCount > (device.limits?.vcpuCount ?? 0)) {
    return "the request has more vCPUs than the device vCPU limit";
  }
  if (
    reservedMemoryMib(device, resources.memoryMib) >
    (device.limits?.memoryMib ?? 0n)
  ) {
    return "the request needs more memory than the device limit";
  }
  if (resources.diskGib > (device.limits?.diskGib ?? 0n)) {
    return "the request needs more disk than the device limit";
  }
  const caps = device.capabilities;
  if (
    !caps?.guestOses.includes(guestOs) ||
    (baseImage !== undefined && !caps.builtBaseImages.includes(baseImage))
  ) {
    return baseImage === undefined
      ? "the device does not support the guest OS"
      : "the device does not support the guest OS or has not built the base image";
  }
  if (
    snapshot !== undefined &&
    snapshot.exportState !== SnapshotExportState.EXPORTED &&
    snapshot.deviceId !== device.deviceId
  ) {
    return "the snapshot is not on this device and is not exported";
  }
  return undefined;
}

/**
 * Returns the request with every UUID field in lowercase text, like the real
 * API's canonicalization: the organization, the idempotency key, the explicit
 * placement device and the snapshot or template of the source. Other fields,
 * including user label text, are kept as sent.
 */
function canonicalizeCreateSandbox(
  req: CreateSandboxRequest,
): CreateSandboxRequest {
  const source = req.source?.source;
  return create(CreateSandboxRequestSchema, {
    ...req,
    organizationId: req.organizationId.toLowerCase(),
    idempotencyKey: req.idempotencyKey.toLowerCase(),
    source:
      source?.case === "snapshotId" || source?.case === "templateId"
        ? create(SandboxSourceSchema, {
            source: { case: source.case, value: source.value.toLowerCase() },
          })
        : req.source,
    placement:
      req.placement?.deviceId === undefined
        ? req.placement
        : { ...req.placement, deviceId: req.placement.deviceId.toLowerCase() },
  });
}

/**
 * A Windows guest has no outbound networking, so the request must choose
 * another network mode. The check runs after the device is known, so an
 * unknown explicit device stays not found, and before any state is saved.
 */
function assertGuestNetwork(
  source: ResolvedSandboxSource,
  networkMode: NetworkMode,
): void {
  if (
    source.guestOs === GuestOs.WINDOWS &&
    networkMode === NetworkMode.OUTBOUND
  ) {
    throw new ConnectError(
      "a Windows guest does not support outbound networking",
      Code.FailedPrecondition,
    );
  }
}

/**
 * Why a device that could run the request cannot run it now, with the reason
 * text of the control plane, or undefined when it can. The request must
 * already fit within the limits of the device, so the subtractions cannot go
 * below the int64 range.
 */
function transientReason(
  device: Device,
  resources: Resources,
): string | undefined {
  if (device.state !== DeviceState.ONLINE) return "the device is offline";
  const limits = device.limits;
  const vcpuLimit = effectiveVcpuLimit(
    limits?.vcpuCount ?? 0,
    limits?.vcpuOvercommitPercent ?? 0,
  );
  if (
    deviceAllocatedVcpu(device) + BigInt(resources.vcpuCount) >
    BigInt(vcpuLimit)
  ) {
    return "running sandboxes hold the vCPU capacity";
  }
  if (
    (device.allocation?.memoryMib ?? 0n) >
    (limits?.memoryMib ?? 0n) - reservedMemoryMib(device, resources.memoryMib)
  ) {
    return "running sandboxes hold the memory capacity";
  }
  if (
    (device.allocation?.diskGib ?? 0n) >
    (limits?.diskGib ?? 0n) - resources.diskGib
  ) {
    return "running sandboxes hold the disk capacity";
  }
  return undefined;
}

/**
 * The refusal of the control plane when no device can run the sandbox now:
 * `unavailable` with the placement failure reason, before any reservation.
 */
function noDeviceAvailableError(reason: string): ConnectError {
  const message = `no device can run the sandbox: ${reason}`;
  return new ConnectError(message, Code.Unavailable, undefined, [
    {
      desc: ErrorDetailSchema,
      value: {
        code: ErrorCode.UNAVAILABLE,
        message,
        placementFailureReason: PlacementFailureReason.NO_DEVICE_AVAILABLE,
      },
    },
  ]);
}

/**
 * An explicit device is exclusive and its permanent rules precede availability.
 * Automatic placement uses the first compatible online device with free
 * capacity in fixture order. A compatible device that is offline or full makes
 * a failed automatic placement retryable, with the reason of the last such
 * device like the control plane, unless a permanent guest network rule already
 * rejects the request.
 */
function placeSandbox(
  devices: Device[],
  placement: Placement | undefined,
  source: ResolvedSandboxSource,
  networkMode: NetworkMode,
  resources: Resources,
): Device {
  const deviceId = placement?.deviceId;
  if (deviceId === undefined) {
    const compatible = devices.filter(
      (d) =>
        (d.state === DeviceState.ONLINE || d.state === DeviceState.OFFLINE) &&
        placementMismatch(d, placement, source, resources) === undefined,
    );
    const free = compatible.find(
      (d) => transientReason(d, resources) === undefined,
    );
    if (free !== undefined) {
      assertGuestNetwork(source, networkMode);
      return free;
    }
    const last = compatible.at(-1);
    if (last !== undefined) {
      // The permanent guest network rule precedes availability, so an offline
      // host never turns a request that no device can ever run into a retry.
      assertGuestNetwork(source, networkMode);
      throw noDeviceAvailableError(transientReason(last, resources)!);
    }
    throw new ConnectError(
      "no device can run this sandbox",
      Code.FailedPrecondition,
    );
  }
  const device = devices.find(
    (d) => d.deviceId === deviceId && d.state !== DeviceState.REMOVED,
  );
  if (device === undefined) {
    throw new ConnectError("device not found", Code.NotFound);
  }
  const mismatch = placementMismatch(device, placement, source, resources);
  if (mismatch !== undefined) {
    throw new ConnectError(mismatch, Code.FailedPrecondition);
  }
  assertGuestNetwork(source, networkMode);
  const reason = transientReason(device, resources);
  if (reason !== undefined) {
    throw noDeviceAvailableError(reason);
  }
  return device;
}

const PAGE_TOKEN_PREFIX = "v1:";
const UUID_V7 =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const BILLING_ACCOUNT_PAGE_KEY = new RegExp(
  `^[0-9]{19}:${UUID_V7.source.replace(/^\^/, "")}`,
  UUID_V7.flags,
);

/**
 * Mirrors `validate.UUIDv7` in `go/ownsand/validate`: an empty or malformed
 * value is an InvalidArgument error, never a not-found result. A valid ID in
 * either hex case that names no record stays the caller's not-found or
 * empty-result case.
 */
function requireUuidV7(value: string, field: string): void {
  if (value === "") {
    throw new ConnectError(
      `invalid ${field}: is required`,
      Code.InvalidArgument,
    );
  }
  if (!UUID_V7.test(value)) {
    throw new ConnectError(
      `invalid ${field}: must be a canonical UUID v7`,
      Code.InvalidArgument,
    );
  }
}

/** The timestamp of the seeded IDs, so that a created ID sorts after them. */
const SEEDED_ID_MS = 0x0193a0000000;
let lastIdMs = 0;
let idCounter = 0;

/**
 * A UUID v7 that is strictly greater than every ID the mock created before,
 * like the control plane generator (a 12-bit counter after the timestamp), so
 * that the ascending ID order of a list is the creation order even for rows
 * created in one millisecond. A clock that runs backwards, or before the
 * seeded IDs, does not move a created ID before an older one.
 */
function newMockId(): string {
  let ms = Math.max(Date.now(), lastIdMs, SEEDED_ID_MS + 1);
  if (ms === lastIdMs) {
    idCounter += 1;
    if (idCounter > 0xfff) {
      ms += 1;
      idCounter = 0;
    }
  } else {
    idCounter = 0;
  }
  lastIdMs = ms;
  const id = uuidV7(ms).split("");
  const counter = idCounter.toString(16).padStart(3, "0");
  // Characters 15..17 hold the 12 random bits after the version nibble (14).
  id.splice(15, 3, ...counter);
  return id.join("");
}

/**
 * One page of a list, like the control plane: rows in ascending ID order, 50
 * rows by default and at most 200 (a negative size fails with
 * `invalid_argument`), starting after the row ID that the opaque page token
 * names. Most lists return a continuation token whenever a page is full.
 * The Accounts-backed billing list requires another eligible row and scopes
 * its token to the RPC and caller. The token is the unpadded base64url form
 * of the prefix and the last UUID v7, so it also works after that row is deleted.
 */
function pageOf<T>(
  rows: readonly T[],
  req: { pageSize: number; pageToken: string },
  idOf: (row: T) => string,
  {
    tokenPrefix = PAGE_TOKEN_PREFIX,
    keyPattern = UUID_V7,
    requireMoreRows = false,
  }: {
    tokenPrefix?: string;
    /** The form of the keys that idOf returns and that a token carries. */
    keyPattern?: RegExp;
    requireMoreRows?: boolean;
  } = {},
): { page: T[]; nextPageToken: string } {
  if (req.pageSize < 0) {
    throw new ConnectError("invalid page_size", Code.InvalidArgument);
  }
  const pageSize = req.pageSize === 0 ? 50 : Math.min(req.pageSize, 200);
  const limit = requireMoreRows ? pageSize + 1 : pageSize;
  let after = "";
  if (req.pageToken !== "") {
    after = decodePageToken(req.pageToken, tokenPrefix, keyPattern);
  }
  const page = rows
    .filter((row) => after === "" || idOf(row).toLowerCase() > after)
    .sort((a, b) => {
      const x = idOf(a).toLowerCase();
      const y = idOf(b).toLowerCase();
      return x < y ? -1 : x > y ? 1 : 0;
    })
    .slice(0, limit);
  const hasContinuation = page.length === limit;
  if (page.length > pageSize) page.pop();
  const last = page.at(-1);
  return {
    page,
    nextPageToken:
      hasContinuation && last !== undefined
        ? encodePageToken(idOf(last), tokenPrefix)
        : "",
  };
}

function encodePageToken(id: string, prefix: string): string {
  return base64Encode(
    new TextEncoder().encode(prefix + id.toLowerCase()),
    "url",
  );
}

function decodePageToken(
  token: string,
  prefix: string,
  keyPattern: RegExp,
): string {
  const invalid = new ConnectError("invalid page_token", Code.InvalidArgument);
  if (!/^[A-Za-z0-9_-]+$/.test(token)) throw invalid;
  let raw: string;
  try {
    // Keep any leading BOM in the text so it fails the prefix check.
    raw = new TextDecoder("utf-8", { ignoreBOM: true }).decode(
      base64Decode(token),
    );
  } catch {
    throw invalid;
  }
  if (!raw.startsWith(prefix)) throw invalid;
  const after = raw.slice(prefix.length);
  if (!keyPattern.test(after)) throw invalid;
  return after.toLowerCase();
}

/**
 * The memory that a sandbox reserves on a device. As on the control plane,
 * Windows reserves memory in whole 2 MiB units. A value at the int64 limit
 * stays as it is so the rounding itself never overflows.
 */
function reservedMemoryMib(device: Device, memoryMib: bigint): bigint {
  return device.hostOs === HostOs.WINDOWS &&
    memoryMib % 2n === 1n &&
    memoryMib < MAX_INT64
    ? memoryMib + 1n
    : memoryMib;
}

function adjustDeviceAllocation(
  device: Device,
  sandbox: Sandbox,
  direction: 1n | -1n,
): void {
  const { resources } = sandbox;
  if (resources === undefined) return;

  // Keep the fixture's existing allocation and apply each reservation once.
  const memory = reservedMemoryMib(device, resources.memoryMib);
  const cpus =
    deviceAllocatedVcpu(device) + direction * BigInt(resources.vcpuCount);
  const allocation = device.allocation;
  device.allocation = create(DeviceAllocationSchema, {
    vcpuTotalCount: cpus,
    vcpuCount: Number(cpus > BigInt(MAX_INT32) ? BigInt(MAX_INT32) : cpus),
    memoryMib: (allocation?.memoryMib ?? 0n) + direction * memory,
    diskGib: (allocation?.diskGib ?? 0n) + direction * resources.diskGib,
    macosGuestCount:
      (allocation?.macosGuestCount ?? 0) +
      (sandbox.guestOs === GuestOs.MACOS ? Number(direction) : 0),
  });
}

export function createMockTransport(
  options: MockTransportOptions = {},
): Transport {
  return createMockTransportFactory(options)();
}

/** Creates transports for different users of the same mock control plane. */
export function createMockTransportFactory(
  options: MockTransportOptions = {},
): (userId?: string) => Transport {
  const defaultUserId = options.userId ?? MOCK_USER;
  const orgs = seed(options.northwindReadySnapshot ?? false);
  // Extra rows exercise pagination without contributing to the seeded totals.
  const paginationSandboxes = new WeakSet<Sandbox>();
  const acmeOrg = orgs.get(MOCK_IDS.acme);
  if (acmeOrg !== undefined) {
    for (let i = 0; i < (options.extraMembers ?? 0); i++) {
      const number = String(i + 1).padStart(3, "0");
      acmeOrg.members.push(
        newMembership(
          MOCK_IDS.acme,
          `user-extra-${number}`,
          Role.MEMBER,
          `Fixture member ${number}`,
          ts(-SEEDED_MEMBERSHIP_AGE_SECONDS),
        ),
      );
    }
    const seededSnapshot = acmeOrg.snapshots[0]!;
    if (options.snapshotDiskGib !== undefined) {
      seededSnapshot.resources!.diskGib = BigInt(options.snapshotDiskGib);
    }
    const snapshotIds = [
      ...Array.from({ length: options.extraSnapshots ?? 0 }, () => newMockId()),
      ...(options.extraSnapshotIds ?? []),
    ];
    for (const snapshotId of snapshotIds) {
      const snapshot = clone(SnapshotSchema, seededSnapshot);
      snapshot.snapshotId = snapshotId;
      acmeOrg.snapshots.push(snapshot);
    }
    const seededTemplate = acmeOrg.templates[0]!;
    for (let i = 0; i < (options.extraTemplates ?? 0); i++) {
      const template = clone(TemplateSchema, seededTemplate);
      template.templateId = newMockId();
      template.name = `Template ${String(i + 2).padStart(3, "0")}`;
      acmeOrg.templates.push(template);
    }
    const seededInvitation = acmeOrg.invitations[0]!.invitation;
    for (let i = 0; i < (options.extraInvitations ?? 0); i++) {
      const invitation = clone(InvitationSchema, seededInvitation);
      invitation.invitationId = newMockId();
      invitation.secretPrefix = `osi_${String(i).padStart(4, "0")}`;
      acmeOrg.invitations.push({
        invitation,
        secret: `${invitation.secretPrefix}_unused`,
      });
    }
    for (let i = 0; i < (options.extraEnrollmentTokens ?? 0); i++) {
      acmeOrg.tokens.push(
        create(EnrollmentTokenSchema, {
          enrollmentTokenId: newMockId(),
          organizationId: MOCK_IDS.acme,
          state: EnrollmentTokenState.PENDING,
          createdBy: { kind: PrincipalKind.USER, id: defaultUserId },
          createTime: ts(),
          expireTime: ts(HOUR),
          tokenPrefix: `ose_${String(i).padStart(4, "0")}`,
        }),
      );
    }
    const template = acmeOrg.sandboxes.find(
      (s) => s.sandboxId === MOCK_IDS.runningSandbox,
    );
    for (
      let i = 0;
      template !== undefined && i < (options.extraSandboxes ?? 0);
      i++
    ) {
      const extra = clone(SandboxSchema, template);
      extra.sandboxId = newMockId();
      extra.labels = { extra: String(i) };
      acmeOrg.sandboxes.push(extra);
      paginationSandboxes.add(extra);
    }
    const buildBox = acmeOrg.devices.find(
      (d) => d.deviceId === MOCK_IDS.buildBox,
    );
    for (
      let i = 0;
      buildBox !== undefined && i < (options.extraDevices ?? 0);
      i++
    ) {
      const device = clone(DeviceSchema, buildBox);
      device.deviceId = newMockId();
      device.name = `Device ${String(i + 3).padStart(3, "0")}`;
      device.allocation = undefined;
      acmeOrg.devices.push(device);
    }
    for (let i = 0; i < (options.extraApiKeys ?? 0); i++) {
      acmeOrg.apiKeys.push(
        create(ApiKeySchema, {
          apiKeyId: newMockId(),
          organizationId: MOCK_IDS.acme,
          name: `key-${i}`,
          state: ApiKeyState.ACTIVE,
          createdBy: { kind: PrincipalKind.USER, id: defaultUserId },
          createTime: ts(),
          keyPrefix: `osk_${String(i).padStart(4, "0")}`,
        }),
      );
    }
  }
  for (const [orgId, state] of Object.entries({
    ...DEFAULT_BILLING,
    ...options.billing,
  })) {
    const org = orgs.get(orgId);
    if (org !== undefined) applyBillingState(org, state);
  }
  for (const org of orgs.values()) {
    for (const device of org.devices) {
      Object.assign(device, options.devicePlacement?.[device.deviceId]);
    }
    for (const snapshot of org.snapshots) {
      if (options.exportedSnapshotIds?.includes(snapshot.snapshotId))
        snapshot.exportState = SnapshotExportState.EXPORTED;
    }
    for (const device of org.devices) {
      const caps = options.deviceCapabilities?.[device.deviceId];
      if (caps === undefined || device.capabilities === undefined) continue;
      if (caps.guestOses !== undefined)
        device.capabilities.guestOses = [...caps.guestOses];
      if (caps.builtBaseImages !== undefined)
        device.capabilities.builtBaseImages = [...caps.builtBaseImages];
    }
  }
  const linkable = (
    options.linkableBillingAccounts ?? MOCK_BILLING_ACCOUNTS
  ).filter(
    (a) =>
      a.role === BillingAccountRole.OWNER ||
      a.role === BillingAccountRole.ADMIN,
  );
  // Copies, so a test's accounts are never changed.
  const billingAccounts = new Map<string, MockBillingAccount>(
    [...MOCK_BILLING_ACCOUNTS, ...(options.linkableBillingAccounts ?? [])].map(
      (a) => [a.billingAccountId, { ...a }],
    ),
  );

  // An organization whose billing account is not paying but that carries no
  // block start (a linked-allowed seed whose account a test overrode to a zero
  // balance or an inactive subscription) would otherwise take "now" as its
  // block start on every read, so its deadline would move forward forever and
  // it would never be suspended. Anchor the block once, when the transport is
  // created; explicitly seeded block starts are kept.
  for (const org of orgs.values()) {
    const { billingAccountId, blockedSinceMs } = org.billing;
    if (blockedSinceMs !== undefined) continue;
    const account =
      billingAccountId === undefined
        ? undefined
        : billingAccounts.get(billingAccountId);
    if (!isPaying(account)) org.billing.blockedSinceMs = now();
  }

  return (userId = defaultUserId) =>
    createMockTransportFor(userId, {
      orgs,
      linkable,
      billingAccounts,
      paginationSandboxes,
      sandboxDisplayState: options.sandboxDisplayState,
    });
}

function createMockTransportFor(
  userId: string,
  {
    orgs,
    linkable,
    billingAccounts,
    paginationSandboxes,
    sandboxDisplayState,
  }: {
    sandboxDisplayState: MockTransportOptions["sandboxDisplayState"];
    orgs: Map<string, OrgState>;
    linkable: MockBillingAccount[];
    billingAccounts: Map<string, MockBillingAccount>;
    paginationSandboxes: WeakSet<Sandbox>;
  },
): Transport {
  /** The billing phase of an organization, computed like the control plane. */
  const billingOf = (org: OrgState): OrganizationBilling => {
    const { billingAccountId, blockedSinceMs } = org.billing;
    const account =
      billingAccountId === undefined
        ? undefined
        : billingAccounts.get(billingAccountId);
    const linked = account !== undefined;
    if (isPaying(account)) {
      return create(OrganizationBillingSchema, {
        phase: BillingPhase.ALLOWED,
        reason: BillingReason.UNSPECIFIED,
        linked: true,
      });
    }
    const since = blockedSinceMs ?? now();
    const suspended = now() >= since + SUSPEND_AFTER_MS;
    return create(OrganizationBillingSchema, {
      phase: suspended ? BillingPhase.SUSPENDED : BillingPhase.BLOCKED,
      reason: suspended
        ? BillingReason.SUSPENDED
        : linked
          ? BillingReason.BLOCKED
          : BillingReason.ACCOUNT_REQUIRED,
      linked,
      blockedSince: timestampFromMs(since),
      suspendTime: timestampFromMs(since + SUSPEND_AFTER_MS),
    });
  };
  /**
   * Billing enforcement of the resource-creating RPCs: a blocked or
   * suspended organization fails with resource_exhausted and an ErrorDetail
   * with the billing reason, like the control plane.
   */
  const requireBillingAllowed = (org: OrgState) => {
    const billing = billingOf(org);
    if (billing.phase === BillingPhase.ALLOWED) return;
    const message =
      billing.reason === BillingReason.ACCOUNT_REQUIRED
        ? `This organization has no linked billing account. Link one and pay at ${ACCOUNTS_URL}.`
        : billing.reason === BillingReason.BLOCKED
          ? `The billing account of this organization has no active subscription or no balance. Pay at ${ACCOUNTS_URL}.`
          : `This organization is suspended for non-payment. Pay at ${ACCOUNTS_URL}.`;
    throw new ConnectError(message, Code.ResourceExhausted, undefined, [
      {
        desc: ErrorDetailSchema,
        value: {
          code: ErrorCode.RESOURCE_EXHAUSTED,
          message,
          billingReason: billing.reason,
        },
      },
    ]);
  };
  /** Removes the billing link and applies the same grace period as the API. */
  const unlink = (org: OrgState) => {
    if (org.billing.billingAccountId === undefined) return;
    const wasPaying = billingOf(org).phase === BillingPhase.ALLOWED;
    org.billing.billingAccountId = undefined;
    const unlinkTime = now();
    const { lastUnlinkMs, blockedSinceMs } = org.billing;
    const blockStart = wasPaying ? unlinkTime : (blockedSinceMs ?? unlinkTime);
    org.billing.blockedSinceMs =
      lastUnlinkMs !== undefined && unlinkTime - lastUnlinkMs < 30 * DAY_MS
        ? Math.min(blockStart, unlinkTime - SUSPEND_AFTER_MS)
        : blockStart;
    org.billing.lastUnlinkMs = unlinkTime;
  };

  // Organization IDs are stored in canonical lowercase; like the server, match
  // a caller's spelling case-insensitively for every organization-scoped RPC.
  // The server also validates the ID before it authorizes the caller, so a
  // malformed ID is invalid_argument and only a UUID v7 can be not_found.
  const membership = (orgId: string) => {
    requireUuidV7(orgId, "organization_id");
    const org = orgs.get(orgId.toLowerCase());
    const m = org?.members.find(({ member }) => member.userId === userId);
    if (org === undefined || m === undefined) {
      throw new ConnectError("organization not found", Code.NotFound);
    }
    // Lazy transition: a block that outlived the suspension deadline pauses
    // the sandboxes the first time the organization is touched afterwards.
    if (billingOf(org).phase === BillingPhase.SUSPENDED) {
      pauseSandboxesForSuspension(org);
    }
    return { org, role: m.member.role, membership: m };
  };
  const requireAdmin = (role: Role) => {
    if (role !== Role.OWNER && role !== Role.ADMIN) {
      throw new ConnectError("needs the admin role", Code.PermissionDenied);
    }
  };
  const requireOwner = (role: Role) => {
    if (role !== Role.OWNER) {
      throw new ConnectError("needs the owner role", Code.PermissionDenied);
    }
  };
  const withRole = (org: Organization, role: Role) =>
    create(OrganizationSchema, { ...org, callerRole: role });
  // Sandbox IDs are stored in canonical lowercase; like the server, match a
  // caller's spelling case-insensitively.
  const findSandbox = (org: OrgState, id: string) => {
    const lowered = id.toLowerCase();
    const s = org.sandboxes.find((x) => x.sandboxId === lowered);
    if (s === undefined)
      throw new ConnectError("sandbox not found", Code.NotFound);
    return s;
  };
  // Device IDs are stored in canonical lowercase; like the server, match a
  // caller's spelling case-insensitively.
  const findDevice = (org: OrgState, id: string) => {
    const lowered = id.toLowerCase();
    const d = org.devices.find((x) => x.deviceId === lowered);
    if (d === undefined)
      throw new ConnectError("device not found", Code.NotFound);
    return d;
  };
  // The sandbox as the API reports it, like the control plane's shown state: a
  // terminal sandbox keeps its stored state; otherwise the test hook may hold a
  // pending-delete DELETING first, and a sandbox on a device that is not ONLINE
  // then shows as UNREACHABLE with that underlying state as lastKnownState.
  // It returns a copy and never changes the stored row or the allocation.
  // PauseSandbox, ResumeSandbox and CreateSnapshot reject a sandbox that this
  // shows as UNREACHABLE; their other state checks use the stored state.
  const shownSandbox = (org: OrgState, s: Sandbox): Sandbox => {
    if (s.state === SandboxState.DELETED || s.state === SandboxState.FAILED)
      return s;
    const underlying = sandboxDisplayState?.(s) ?? s.state;
    const device = org.devices.find((d) => d.deviceId === s.deviceId);
    const unreachable =
      device !== undefined && device.state !== DeviceState.ONLINE;
    if (!unreachable) {
      if (underlying === s.state) return s;
      const copy = clone(SandboxSchema, s);
      copy.state = underlying;
      return copy;
    }
    if (underlying === SandboxState.UNREACHABLE) return s;
    const copy = clone(SandboxSchema, s);
    copy.state = SandboxState.UNREACHABLE;
    copy.lastKnownState = underlying;
    return copy;
  };
  // Shared by the legacy and the strict limits RPC: the numeric rules and the
  // derived effective vCPU limit of the server.
  const applyDeviceLimits = (
    org: OrgState,
    deviceId: string,
    l: DeviceLimits | undefined,
    preserveVcpuOvercommit = false,
  ) => {
    if (
      l === undefined ||
      l.vcpuCount < 0 ||
      l.memoryMib < 0n ||
      l.diskGib < 0n
    ) {
      throw new ConnectError(
        "limits must not be negative",
        Code.InvalidArgument,
      );
    }
    const preservingDevice = preserveVcpuOvercommit
      ? findDevice(org, deviceId)
      : undefined;
    const p =
      preservingDevice?.limits?.vcpuOvercommitPercent ??
      l.vcpuOvercommitPercent;
    if (p < 100 || p > 400 || p % 25 !== 0) {
      throw new ConnectError(
        "limits.vcpu_overcommit_percent must be 100 to 400 in steps of 25",
        Code.InvalidArgument,
      );
    }
    const device = preservingDevice ?? findDevice(org, deviceId);
    if (device.state === DeviceState.REMOVED) {
      throw new ConnectError("device not found", Code.NotFound);
    }
    device.limits = { ...l, vcpuOvercommitPercent: p };
    // Like the server: the exact int64 value, and the int32 field capped.
    const effective = effectiveVcpuLimit(l.vcpuCount, p);
    device.effectiveVcpuLimitCount = BigInt(effective);
    device.effectiveVcpuLimit = Math.min(effective, MAX_INT32);
    // Like the server: every save increments the ordering token of the limits.
    device.limitsRevision = (device.limitsRevision ?? 0n) + 1n;
    return device;
  };
  // Snapshot IDs are stored in canonical lowercase; like the server, match a
  // caller's spelling case-insensitively.
  const findSnapshot = (org: OrgState, id: string) => {
    const lowered = id.toLowerCase();
    const s = org.snapshots.find((x) => x.snapshotId === lowered);
    if (s === undefined)
      throw new ConnectError("snapshot not found", Code.NotFound);
    return s;
  };
  const resolveSource = (
    org: OrgState,
    source: SandboxSource | undefined,
  ): ResolvedSandboxSource => {
    let snapshot: Snapshot;
    switch (source?.source.case) {
      case "baseImage":
        return {
          guestOs: guestOsOfBaseImage(source.source.value),
          baseImage: source.source.value,
        };
      case "snapshotId":
        snapshot = findSnapshot(org, source.source.value);
        break;
      case "templateId": {
        const id = source.source.value;
        const template = org.templates.find((t) => t.templateId === id);
        if (template === undefined)
          throw new ConnectError("template not found", Code.NotFound);
        snapshot = findSnapshot(org, template.snapshotId);
        break;
      }
      default:
        throw new ConnectError(
          "invalid source: set a base image, a snapshot or a template",
          Code.InvalidArgument,
        );
    }
    return { guestOs: snapshot.guestOs, snapshot };
  };
  const secret = (prefix: string) =>
    `${prefix}_${Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
      b.toString(16).padStart(2, "0"),
    ).join("")}`;

  return createNamePreservingTransport((router) => {
    router.service(OrganizationService, {
      createOrganization(req) {
        const name = requireDisplayName(req.name);
        const id = newMockId();
        const createdAtMs = now();
        const createTime = timestampFromMs(createdAtMs);
        const org = emptyOrg(id, name, createTime, createdAtMs);
        org.members.push(
          newMembership(id, userId, Role.OWNER, "Mina Kim", createTime),
        );
        orgs.set(id, org);
        return { organization: withRole(org.organization, Role.OWNER) };
      },
      getOrganization(req) {
        const { org, role } = membership(req.organizationId);
        return { organization: withRole(org.organization, role) };
      },
      listOrganizations(req) {
        const all = [...orgs.values()]
          .map((org) => ({
            org,
            m: org.members.find(({ member }) => member.userId === userId)
              ?.member,
          }))
          .filter((x) => x.m !== undefined)
          .map((x) => withRole(x.org.organization, x.m!.role));
        const { page, nextPageToken } = pageOf(
          all,
          req,
          (o) => o.organizationId,
        );
        return { organizations: page, nextPageToken };
      },
      deleteOrganization(req) {
        const { org, role } = membership(req.organizationId);
        requireOwner(role);
        // Delete by the stored canonical key, not the caller's spelling.
        orgs.delete(org.organization.organizationId);
        return {};
      },
      transferOwnership(req) {
        const { org, role } = membership(req.organizationId);
        requireOwner(role);
        // Like the control plane, the owner cannot transfer to themselves;
        // this runs before any lookup or change.
        if (req.userId === userId) {
          throw new ConnectError(
            "invalid user_id: the caller is already the owner",
            Code.InvalidArgument,
          );
        }
        requireTargetUserId(req.userId);
        const target = org.members.find(
          ({ member }) => member.userId === req.userId,
        )?.member;
        if (target === undefined)
          throw new ConnectError("member not found", Code.NotFound);
        for (const { member } of org.members) {
          if (member.userId === userId) member.role = Role.ADMIN;
        }
        target.role = Role.OWNER;
        // An ownership transfer removes the billing link.
        unlink(org);
        return {};
      },
    });

    router.service(MemberService, {
      createInvitation(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        if (req.role !== Role.ADMIN && req.role !== Role.MEMBER) {
          throw new ConnectError(
            "invalid role: must be ROLE_ADMIN or ROLE_MEMBER; use TransferOwnership for the owner",
            Code.InvalidArgument,
          );
        }
        const value = secret("osi");
        // Read the clock once so the lifetime is exactly seven days even when
        // the clock advances between two reads.
        const createdAtMs = now();
        const invitation = create(InvitationSchema, {
          invitationId: newMockId(),
          organizationId: org.organization.organizationId,
          role: req.role,
          state: InvitationState.PENDING,
          createdBy: { kind: PrincipalKind.USER, id: userId },
          createTime: timestampFromMs(createdAtMs),
          expireTime: timestampFromMs(createdAtMs + 7 * DAY_MS),
          secretPrefix: value.slice(0, 8),
        });
        org.invitations.push({ invitation, secret: value });
        return { invitation, invitationSecret: value };
      },
      listInvitations(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const cutoff = now();
        const invitations = org.invitations
          .map(({ invitation }) => invitation)
          .filter((invitation) => isPendingInvitation(invitation, cutoff));
        const { page, nextPageToken } = pageOf(
          invitations,
          req,
          (invitation) => invitation.invitationId,
        );
        return { invitations: page, nextPageToken };
      },
      revokeInvitation(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireUuidV7(req.invitationId, "invitation_id");
        // Invitation IDs are stored in canonical lowercase; like the server,
        // match a caller's spelling case-insensitively.
        const invitationId = req.invitationId.toLowerCase();
        const entry = org.invitations.find(
          (i) => i.invitation.invitationId === invitationId,
        );
        if (entry === undefined)
          throw new ConnectError("invitation not found", Code.NotFound);
        if (!isPendingInvitation(entry.invitation, now())) {
          throw new ConnectError(
            "only a pending invitation can be revoked",
            Code.FailedPrecondition,
          );
        }
        entry.invitation.state = InvitationState.REVOKED;
        return { invitation: entry.invitation };
      },
      acceptInvitation(req) {
        for (const org of orgs.values()) {
          const entry = org.invitations.find(
            (i) =>
              i.secret === req.invitationSecret &&
              i.invitation.state === InvitationState.PENDING,
          );
          if (entry === undefined) continue;
          // Like the control plane, an invitation at or after its expiry is
          // indistinguishable from an unknown secret, and the check runs
          // before the membership check.
          const acceptedAt = now();
          const { expireTime } = entry.invitation;
          if (expireTime !== undefined && acceptedAt >= timestampMs(expireTime))
            continue;
          if (org.members.some(({ member }) => member.userId === userId)) {
            throw new ConnectError(
              "you are already a member",
              Code.AlreadyExists,
            );
          }
          entry.invitation.state = InvitationState.ACCEPTED;
          const row = newMembership(
            org.organization.organizationId,
            userId,
            entry.invitation.role,
            "Mina Kim",
            timestampFromMs(acceptedAt),
          );
          org.members.push(row);
          return {
            organization: withRole(org.organization, row.member.role),
            member: row.member,
          };
        }
        throw new ConnectError("invitation not found", Code.NotFound);
      },
      listMembers(req) {
        const { org } = membership(req.organizationId);
        const { page, nextPageToken } = pageOf(
          org.members,
          req,
          (row) => row.membershipId,
        );
        return { members: page.map(({ member }) => member), nextPageToken };
      },
      updateMemberRole(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        // Mirrors the real API: only admin and member can be assigned. An
        // omitted, unspecified, unknown or owner role is rejected before the
        // member lookup, so nothing is read or changed.
        if (req.role !== Role.ADMIN && req.role !== Role.MEMBER) {
          throw new ConnectError(
            "invalid role: must be ROLE_ADMIN or ROLE_MEMBER; use TransferOwnership for the owner",
            Code.InvalidArgument,
          );
        }
        requireTargetUserId(req.userId);
        const target = org.members.find(
          ({ member }) => member.userId === req.userId,
        )?.member;
        if (target === undefined)
          throw new ConnectError("member not found", Code.NotFound);
        if (target.role === Role.OWNER) {
          throw new ConnectError(
            "use ownership transfer for the owner",
            Code.PermissionDenied,
          );
        }
        if (target.role === Role.ADMIN && req.role === Role.MEMBER) {
          revokeInvitationsByCreator(org, target.userId);
        }
        target.role = req.role;
        return { member: target };
      },
      removeMember(req) {
        const { org, role } = membership(req.organizationId);
        if (req.userId === userId) {
          if (role === Role.OWNER) {
            throw new ConnectError(
              "the owner cannot leave",
              Code.FailedPrecondition,
            );
          }
        } else {
          requireAdmin(role);
        }
        requireTargetUserId(req.userId);
        const target = org.members.find(
          ({ member }) => member.userId === req.userId,
        )?.member;
        if (target === undefined) {
          throw new ConnectError("member not found", Code.NotFound);
        }
        if (target.role === Role.OWNER) {
          throw new ConnectError(
            "the owner cannot be removed",
            Code.PermissionDenied,
          );
        }
        revokeInvitationsByCreator(org, target.userId);
        org.members = org.members.filter(
          ({ member }) => member.userId !== req.userId,
        );
        return {};
      },
    });

    router.service(DeviceService, {
      createEnrollmentToken(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireBillingAllowed(org);
        const durationNanos = ttlNanos(req.ttl, "ttl");
        if (durationNanos > MAX_ENROLLMENT_TTL_NANOS) {
          throw new ConnectError(
            "ttl must be at most 24 hours",
            Code.InvalidArgument,
          );
        }
        const createTime = ts();
        const value = secret("ose");
        const token = create(EnrollmentTokenSchema, {
          enrollmentTokenId: newMockId(),
          organizationId: org.organization.organizationId,
          state: EnrollmentTokenState.PENDING,
          createdBy: { kind: PrincipalKind.USER, id: userId },
          createTime,
          expireTime: addTtl(createTime, durationNanos),
          tokenPrefix: value.slice(0, 8),
        });
        // The control plane lists in ascending ID order (UUID v7), so a new
        // token is last.
        org.tokens.push(token);
        return { token, enrollmentToken: value };
      },
      listEnrollmentTokens(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        // The control plane derives EXPIRED when it reads an unused, unrevoked
        // token at or after its expiry. The stored record stays PENDING, so the
        // list returns a copy and a later revoke still finds a pending token.
        const nowNanos = BigInt(now()) * 1_000_000n;
        const { page, nextPageToken } = pageOf(
          org.tokens,
          req,
          (t) => t.enrollmentTokenId,
        );
        return {
          tokens: page.map((t) =>
            t.state === EnrollmentTokenState.PENDING &&
            t.expireTime !== undefined &&
            nowNanos >=
              t.expireTime.seconds * NANOS_PER_SECOND +
                BigInt(t.expireTime.nanos)
              ? (() => {
                  const expired = clone(EnrollmentTokenSchema, t);
                  expired.state = EnrollmentTokenState.EXPIRED;
                  return expired;
                })()
              : t,
          ),
          nextPageToken,
        };
      },
      revokeEnrollmentToken(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireUuidV7(req.enrollmentTokenId, "enrollment_token_id");
        // Enrollment token IDs are stored in canonical lowercase; like the
        // server, match a caller's spelling case-insensitively.
        const enrollmentTokenId = req.enrollmentTokenId.toLowerCase();
        const token = org.tokens.find(
          (t) => t.enrollmentTokenId === enrollmentTokenId,
        );
        if (token === undefined)
          throw new ConnectError("token not found", Code.NotFound);
        // Mirrors the real API: revoking a revoked token returns it unchanged.
        if (token.state === EnrollmentTokenState.REVOKED) return { token };
        if (token.state !== EnrollmentTokenState.PENDING) {
          throw new ConnectError(
            "only an unused token can be revoked",
            Code.FailedPrecondition,
          );
        }
        token.state = EnrollmentTokenState.REVOKED;
        return { token };
      },
      listDevices(req) {
        const { org } = membership(req.organizationId);
        const { state } = req;
        if (
          state !== undefined &&
          (state === DeviceState.UNSPECIFIED ||
            !DeviceStateSchema.values.some((value) => value.number === state))
        ) {
          throw new ConnectError(
            "invalid state: must be a device state",
            Code.InvalidArgument,
          );
        }
        const devices = org.devices.filter((d) =>
          state === undefined
            ? d.state !== DeviceState.REMOVED
            : d.state === state,
        );
        const { page, nextPageToken } = pageOf(devices, req, (d) => d.deviceId);
        return { devices: page, nextPageToken };
      },
      getDevice(req) {
        const { org } = membership(req.organizationId);
        requireUuidV7(req.deviceId, "device_id");
        return { device: findDevice(org, req.deviceId) };
      },
      updateDeviceLimits(req) {
        // Legacy RPC: a missing value reads as zero.
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireUuidV7(req.deviceId, "device_id");
        return { device: applyDeviceLimits(org, req.deviceId, req.limits) };
      },
      replaceDeviceLimits(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireUuidV7(req.deviceId, "device_id");
        const l = req.limits;
        // Explicit zero counts as present. Check capacities before overcommit.
        const missing =
          l === undefined
            ? "limits"
            : l.vcpuCount === undefined
              ? "limits.vcpu_count"
              : l.memoryMib === undefined
                ? "limits.memory_mib"
                : l.diskGib === undefined
                  ? "limits.disk_gib"
                  : !req.preserveVcpuOvercommit &&
                      l.vcpuOvercommitPercent === undefined
                    ? "limits.vcpu_overcommit_percent"
                    : undefined;
        if (l === undefined || missing !== undefined) {
          throw new ConnectError(
            `${missing} is required`,
            Code.InvalidArgument,
          );
        }
        if (
          req.preserveVcpuOvercommit &&
          l.vcpuOvercommitPercent !== undefined
        ) {
          throw new ConnectError(
            "limits.vcpu_overcommit_percent must be omitted when preserve_vcpu_overcommit is true",
            Code.InvalidArgument,
          );
        }
        return {
          device: applyDeviceLimits(
            org,
            req.deviceId,
            create(DeviceLimitsSchema, {
              vcpuCount: l.vcpuCount,
              memoryMib: l.memoryMib,
              diskGib: l.diskGib,
              vcpuOvercommitPercent: l.vcpuOvercommitPercent,
            }),
            req.preserveVcpuOvercommit,
          ),
        };
      },
      removeDevice(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireUuidV7(req.deviceId, "device_id");
        const previous = findDevice(org, req.deviceId);
        const device = create(DeviceSchema, {
          deviceId: previous.deviceId,
          organizationId: previous.organizationId,
          createTime: previous.createTime,
          state: DeviceState.REMOVED,
          limits: { vcpuOvercommitPercent: 100 },
          // Like the server, the scrub keeps the revision of the row.
          limitsRevision: previous.limitsRevision,
          allocation: { vcpuTotalCount: 0n },
        });
        org.devices[org.devices.indexOf(previous)] = device;
        const endTime = ts();
        for (const s of org.sandboxes) {
          if (
            s.deviceId === device.deviceId &&
            s.state !== SandboxState.DELETED
          ) {
            s.state = SandboxState.DELETED;
            org.billingPausedSandboxIds.delete(s.sandboxId);
            delete s.lastKnownState;
            s.endReason = SandboxEndReason.DEVICE_REMOVED;
            s.endTime = endTime;
          }
        }
        // Like the real control plane, delete the records of snapshots that
        // exist only on the removed device, and the templates that reference
        // them. An exported snapshot is organization data: it stays, without
        // a local copy.
        const dropped = new Set(
          org.snapshots
            .filter(
              (s) =>
                s.deviceId === device.deviceId &&
                s.exportState !== SnapshotExportState.EXPORTED,
            )
            .map((s) => s.snapshotId),
        );
        org.snapshots = org.snapshots.filter((s) => !dropped.has(s.snapshotId));
        org.templates = org.templates.filter((t) => !dropped.has(t.snapshotId));
        for (const s of org.snapshots) {
          if (s.deviceId === device.deviceId) s.deviceId = "";
        }
        return { device };
      },
      getAgentVersionPolicy(req) {
        const { org } = membership(req.organizationId);
        return { policy: org.policy };
      },
      updateAgentVersionPolicy(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        switch (req.mode) {
          case AgentVersionPolicyMode.FOLLOW_DEFAULT:
          case AgentVersionPolicyMode.HOLD:
            if (req.pinnedVersion !== "") {
              throw new ConnectError(
                "invalid pinned_version: must be empty unless the mode is PIN",
                Code.InvalidArgument,
              );
            }
            break;
          case AgentVersionPolicyMode.PIN:
            if (
              req.pinnedVersion === "" ||
              /[ \t\r\n]/.test(req.pinnedVersion) ||
              new TextEncoder().encode(req.pinnedVersion).byteLength >
                MAX_PINNED_VERSION_BYTES
            ) {
              throw new ConnectError(
                "invalid pinned_version: a version is required for PIN",
                Code.InvalidArgument,
              );
            }
            // PostgreSQL text cannot store U+0000; the server rejects it too.
            if (req.pinnedVersion.includes("\u0000")) {
              throw new ConnectError(
                "invalid pinned_version: must not contain a NUL byte",
                Code.InvalidArgument,
              );
            }
            break;
          default:
            throw new ConnectError(
              "invalid mode: must be FOLLOW_DEFAULT, PIN or HOLD",
              Code.InvalidArgument,
            );
        }
        org.policy = create(AgentVersionPolicySchema, {
          organizationId: org.organization.organizationId,
          mode: req.mode,
          pinnedVersion: req.pinnedVersion,
          // Like the server, never go back to before the previous update, even
          // after a backward clock step.
          updateTime: timestampFromMs(
            Math.max(
              now(),
              org.policy.updateTime ? timestampMs(org.policy.updateTime) : 0,
            ),
          ),
          updatedBy: { kind: PrincipalKind.USER, id: userId },
          // Like the server: every save increments the ordering token.
          revision: (org.policy.revision ?? 0n) + 1n,
        });
        return { policy: org.policy };
      },
    });

    function scopedKeys(organizationId: string, headers: Headers) {
      const { org, role, membership: caller } = membership(organizationId);
      const scope = headers.get("Delino-Key-Scope");
      if (scope === "personal") return caller.personalKeys;
      if (scope && scope !== "organization") {
        throw new ConnectError(
          "invalid Delino-Key-Scope",
          Code.InvalidArgument,
        );
      }
      requireAdmin(role);
      return org.apiKeys;
    }

    router.service(ApiKeyService, {
      createApiKey(req, ctx) {
        const keys = scopedKeys(req.organizationId, ctx.requestHeader);
        const name = requireDisplayName(req.name);
        const value = secret("osk");
        const apiKey = create(ApiKeySchema, {
          apiKeyId: newMockId(),
          organizationId: req.organizationId.toLowerCase(),
          name,
          state: ApiKeyState.ACTIVE,
          createdBy: { kind: PrincipalKind.USER, id: userId },
          createTime: ts(),
          keyPrefix: value.slice(0, 8),
        });
        // The control plane lists in ascending ID order (UUID v7), so a new key
        // is last.
        keys.push(apiKey);
        return { apiKey, apiKeySecret: value };
      },
      listApiKeys(req, ctx) {
        const { page, nextPageToken } = pageOf(
          scopedKeys(req.organizationId, ctx.requestHeader),
          req,
          (k) => k.apiKeyId,
        );
        return { apiKeys: page, nextPageToken };
      },
      revokeApiKey(req, ctx) {
        const keys = scopedKeys(req.organizationId, ctx.requestHeader);
        requireUuidV7(req.apiKeyId, "api_key_id");
        // API key IDs are stored in canonical lowercase; like the server,
        // match a caller's spelling case-insensitively.
        const apiKeyId = req.apiKeyId.toLowerCase();
        const key = keys.find((k) => k.apiKeyId === apiKeyId);
        if (key === undefined)
          throw new ConnectError("API key not found", Code.NotFound);
        if (key.state === ApiKeyState.REVOKED) return { apiKey: key };
        key.state = ApiKeyState.REVOKED;
        key.revokeTime = ts();
        return { apiKey: key };
      },
    });

    router.service(SandboxService, {
      createSandbox(rawReq) {
        // Same as the real API: spell every UUID of the request in lowercase
        // before anything uses it, so two hex cases of one request name one
        // organization, one device, one source and one idempotency key.
        const req = canonicalizeCreateSandbox(rawReq);
        const { org } = membership(req.organizationId);
        requireBillingAllowed(org);
        if (req.idempotencyKey === "") {
          throw new ConnectError(
            "invalid idempotency_key: is required",
            Code.InvalidArgument,
          );
        }
        if (!UUID_V7.test(req.idempotencyKey)) {
          throw new ConnectError(
            "invalid idempotency_key: must be a canonical UUID v7",
            Code.InvalidArgument,
          );
        }
        // Like the real API, a snapshot or template source ID must be a UUID v7
        // (an explicit empty one included), and the check follows the
        // idempotency key and precedes the resources. It runs before the replay
        // lookup and the source lookup, so a rejected request leaves no
        // allocation and a reserved key reports this error, not a conflict.
        switch (req.source?.source.case) {
          case "snapshotId":
            requireUuidV7(req.source.source.value, "source.snapshot_id");
            break;
          case "templateId":
            requireUuidV7(req.source.source.value, "source.template_id");
            break;
          default:
            break;
        }
        // The real API validates the resources before the TTLs.
        requireResources(req.resources);
        const idleTtlNanos = ttlNanos(req.idleTtl, "idle_ttl");
        // An absent maximum TTL means no maximum lifetime.
        const maxTtlNanos =
          req.maxTtl === undefined
            ? undefined
            : ttlNanos(req.maxTtl, "max_ttl");
        if (maxTtlNanos === undefined && idleTtlNanos > MAX_TTL_NANOS) {
          throw new ConnectError(
            "idle_ttl must be at most 7 days without max_ttl",
            Code.InvalidArgument,
          );
        }
        if (maxTtlNanos !== undefined && maxTtlNanos > MAX_TTL_NANOS) {
          throw new ConnectError(
            "max_ttl must be at most 7 days",
            Code.InvalidArgument,
          );
        }
        if (maxTtlNanos !== undefined && idleTtlNanos > maxTtlNanos) {
          throw new ConnectError(
            "idle_ttl must not be greater than max_ttl",
            Code.InvalidArgument,
          );
        }
        // The real API validates the network mode after the TTLs and before the
        // replay lookup and placement.
        requireNetworkMode(req.network);
        // Like the real API, an explicit placement device ID (even an empty
        // one) must be a UUID v7. The check runs before the replay lookup and
        // any state change, so a rejected request leaves no allocation and the
        // same idempotency key stays usable.
        if (req.placement?.deviceId !== undefined) {
          requireUuidV7(req.placement.deviceId, "placement.device_id");
        }
        // Like the real API, reject labels that break the label rules before the
        // replay lookup and any state change, so a rejected request leaves no
        // allocation and the same idempotency key stays usable.
        requireLabels(req.labels);
        // Map entries serialize in insertion order, so sort labels first to make
        // the comparison independent of label order (the real API hashes a
        // deterministic encoding).
        const canonical = create(CreateSandboxRequestSchema, {
          ...req,
          labels: Object.fromEntries(
            Object.entries(req.labels).sort(([a], [b]) =>
              a < b ? -1 : a > b ? 1 : 0,
            ),
          ),
        });
        const request = Array.from(
          toBinary(CreateSandboxRequestSchema, canonical),
          (b) => b.toString(16).padStart(2, "0"),
        ).join("");
        const nowMs = now();
        const known = org.createKeys.get(req.idempotencyKey);
        if (known !== undefined && known.expiresAtMs > nowMs) {
          // Same as the real API: a known key bound to other parameters fails.
          if (known.request !== request) {
            throw new ConnectError(
              "the idempotency_key was used with other parameters",
              Code.AlreadyExists,
            );
          }
          return { sandbox: findSandbox(org, known.sandboxId) };
        }
        const source = resolveSource(org, req.source);
        const minimumDiskGib = source.snapshot?.resources?.diskGib;
        if (
          minimumDiskGib !== undefined &&
          (req.resources?.diskGib ?? 0n) < minimumDiskGib
        ) {
          throw new ConnectError(
            "invalid resources.disk_gib: must be at least the snapshot's disk size",
            Code.InvalidArgument,
          );
        }
        const device = placeSandbox(
          org.devices,
          req.placement,
          source,
          req.network?.mode ?? NetworkMode.OUTBOUND,
          req.resources!,
        );
        const createTime = timestampFromMs(nowMs);
        const sandbox = create(SandboxSchema, {
          sandboxId: newMockId(),
          organizationId: req.organizationId,
          deviceId: device.deviceId,
          state: SandboxState.RUNNING,
          source: req.source,
          sourceSnapshotId: source.snapshot?.snapshotId ?? "",
          resources: req.resources,
          hostOs: device.hostOs,
          arch: device.arch,
          guestOs: source.guestOs,
          network: req.network ?? { mode: NetworkMode.OUTBOUND },
          labels: { ...req.labels },
          idleTtl: req.idleTtl,
          maxTtl: req.maxTtl,
          idleDeadline: addTtl(createTime, idleTtlNanos),
          maxDeadline:
            maxTtlNanos === undefined
              ? undefined
              : addTtl(createTime, maxTtlNanos),
          createdBy: { kind: PrincipalKind.USER, id: userId },
          createTime,
        });
        org.sandboxes.unshift(sandbox);
        adjustDeviceAllocation(device, sandbox, 1n);
        org.createKeys.set(req.idempotencyKey, {
          sandboxId: sandbox.sandboxId,
          request,
          expiresAtMs: nowMs + DAY_MS,
        });
        return { sandbox };
      },
      getSandbox(req) {
        const { org } = membership(req.organizationId);
        requireUuidV7(req.sandboxId, "sandbox_id");
        const s = findSandbox(org, req.sandboxId);
        return { sandbox: shownSandbox(org, s) };
      },
      listSandboxes(req) {
        const { org } = membership(req.organizationId);
        const { state } = req;
        if (
          state !== undefined &&
          (state === SandboxState.UNSPECIFIED ||
            !SandboxStateSchema.values.some((value) => value.number === state))
        ) {
          throw new ConnectError(
            "invalid state: must be a sandbox state",
            Code.InvalidArgument,
          );
        }
        if (req.deviceId !== undefined) {
          requireUuidV7(req.deviceId, "device_id");
        }
        const projected = org.sandboxes.map((s) => shownSandbox(org, s));
        const ended = (s: Sandbox) =>
          s.state === SandboxState.DELETED || s.state === SandboxState.FAILED;
        const filtered = projected
          .filter((s) => req.includeEnded || state !== undefined || !ended(s))
          .filter((s) => state === undefined || s.state === state)
          .filter(
            (s) =>
              req.deviceId === undefined ||
              s.deviceId === req.deviceId.toLowerCase(),
          );
        const { page, nextPageToken } = pageOf(
          filtered,
          req,
          (s) => s.sandboxId,
        );
        return { sandboxes: page, nextPageToken };
      },
      deleteSandbox(req) {
        const { org } = membership(req.organizationId);
        requireUuidV7(req.sandboxId, "sandbox_id");
        const s = findSandbox(org, req.sandboxId);
        if (
          s.state !== SandboxState.DELETED &&
          s.state !== SandboxState.FAILED
        ) {
          s.state = SandboxState.DELETED;
          org.billingPausedSandboxIds.delete(s.sandboxId);
          delete s.lastKnownState;
          if (!paginationSandboxes.has(s)) {
            adjustDeviceAllocation(findDevice(org, s.deviceId), s, -1n);
          }
          s.endReason = SandboxEndReason.DELETED_BY_CALLER;
          s.endTime = ts();
        }
        return { sandbox: s };
      },
      pauseSandbox(req) {
        const { org } = membership(req.organizationId);
        requireUuidV7(req.sandboxId, "sandbox_id");
        const s = findSandbox(org, req.sandboxId);
        if (shownSandbox(org, s).state === SandboxState.UNREACHABLE) {
          throw new ConnectError(
            "the sandbox's device is offline",
            Code.Unavailable,
          );
        }
        if (
          s.state !== SandboxState.RUNNING &&
          s.state !== SandboxState.PAUSED
        ) {
          throw new ConnectError(
            "the sandbox is not running",
            Code.FailedPrecondition,
          );
        }
        org.billingPausedSandboxIds.delete(s.sandboxId);
        s.state = SandboxState.PAUSED;
        return { sandbox: s };
      },
      resumeSandbox(req) {
        const { org } = membership(req.organizationId);
        requireBillingAllowed(org);
        requireUuidV7(req.sandboxId, "sandbox_id");
        const s = findSandbox(org, req.sandboxId);
        if (shownSandbox(org, s).state === SandboxState.UNREACHABLE) {
          throw new ConnectError(
            "the sandbox's device is offline",
            Code.Unavailable,
          );
        }
        if (
          s.state !== SandboxState.RUNNING &&
          s.state !== SandboxState.PAUSED
        ) {
          throw new ConnectError(
            "the sandbox is not paused",
            Code.FailedPrecondition,
          );
        }
        s.state = SandboxState.RUNNING;
        return { sandbox: s };
      },
    });

    router.service(SnapshotService, {
      createSnapshot(req) {
        const { org } = membership(req.organizationId);
        requireBillingAllowed(org);
        requireUuidV7(req.sandboxId, "sandbox_id");
        const s = findSandbox(org, req.sandboxId);
        if (shownSandbox(org, s).state === SandboxState.UNREACHABLE) {
          throw new ConnectError(
            "the sandbox's device is offline",
            Code.Unavailable,
          );
        }
        if (
          s.state !== SandboxState.RUNNING &&
          s.state !== SandboxState.PAUSED
        ) {
          throw new ConnectError(
            "the sandbox is not running or paused",
            Code.FailedPrecondition,
          );
        }
        const snapshot = create(SnapshotSchema, {
          snapshotId: newMockId(),
          organizationId: org.organization.organizationId,
          sourceSandboxId: s.sandboxId,
          deviceId: s.deviceId,
          state: SnapshotState.READY,
          exportState: SnapshotExportState.NOT_EXPORTED,
          guestOs: s.guestOs,
          hostOs: s.hostOs,
          arch: s.arch,
          resources: s.resources,
          // The snapshot keeps the source sandbox's network mode; a sandbox
          // without an explicit network defaults to outbound, as on create.
          networkMode: s.network?.mode ?? NetworkMode.OUTBOUND,
          sizeBytes: 2n * 1024n ** 3n,
          createTime: ts(),
        });
        org.snapshots.unshift(snapshot);
        return { snapshot };
      },
      getSnapshot(req) {
        const { org } = membership(req.organizationId);
        requireUuidV7(req.snapshotId, "snapshot_id");
        return { snapshot: findSnapshot(org, req.snapshotId) };
      },
      listSnapshots(req) {
        const { org } = membership(req.organizationId);
        // A present filter must be a UUID v7, like the control plane requires;
        // then match it case-insensitively against canonical lowercase IDs.
        if (req.sandboxId !== undefined) {
          requireUuidV7(req.sandboxId, "sandbox_id");
        }
        const sandboxFilter = req.sandboxId?.toLowerCase();
        if (req.deviceId !== undefined) {
          requireUuidV7(req.deviceId, "device_id");
        }
        const deviceFilter = req.deviceId?.toLowerCase();
        const filtered = org.snapshots
          .filter(
            (s) =>
              sandboxFilter === undefined ||
              s.sourceSandboxId === sandboxFilter,
          )
          .filter(
            (s) => deviceFilter === undefined || s.deviceId === deviceFilter,
          );
        const { page, nextPageToken } = pageOf(
          filtered,
          req,
          (s) => s.snapshotId,
        );
        return { snapshots: page, nextPageToken };
      },
      deleteSnapshot(req) {
        const { org } = membership(req.organizationId);
        requireUuidV7(req.snapshotId, "snapshot_id");
        const { snapshotId } = findSnapshot(org, req.snapshotId);
        if (org.templates.some((t) => t.snapshotId === snapshotId)) {
          throw new ConnectError(
            "a template references this snapshot; delete the template first",
            Code.FailedPrecondition,
          );
        }
        org.snapshots = org.snapshots.filter(
          (s) => s.snapshotId !== snapshotId,
        );
        return {};
      },
      exportSnapshot(req) {
        const { org } = membership(req.organizationId);
        requireBillingAllowed(org);
        requireUuidV7(req.snapshotId, "snapshot_id");
        const s = findSnapshot(org, req.snapshotId);
        // An exported snapshot stays idempotent. A first export needs a live
        // agent channel on the device that holds the snapshot.
        if (s.exportState !== SnapshotExportState.EXPORTED) {
          const holder = org.devices.find((d) => d.deviceId === s.deviceId);
          if (holder?.state !== DeviceState.ONLINE) {
            throw new ConnectError(
              "no device that holds the snapshot has a live agent channel",
              Code.Unavailable,
            );
          }
        }
        s.exportState = SnapshotExportState.EXPORTED;
        return { snapshot: s };
      },
      createTemplate(req) {
        const { org } = membership(req.organizationId);
        requireBillingAllowed(org);
        requireUuidV7(req.snapshotId, "snapshot_id");
        const { snapshotId } = findSnapshot(org, req.snapshotId);
        const name = requireDisplayName(req.name);
        if (org.templates.some((template) => template.name === name)) {
          throw new ConnectError(
            "a template with this name already exists",
            Code.AlreadyExists,
          );
        }
        const template = create(TemplateSchema, {
          templateId: newMockId(),
          organizationId: org.organization.organizationId,
          name,
          snapshotId,
          createdBy: { kind: PrincipalKind.USER, id: userId },
          createTime: ts(),
        });
        org.templates.unshift(template);
        return { template };
      },
      listTemplates(req) {
        const { org } = membership(req.organizationId);
        const { page, nextPageToken } = pageOf(
          org.templates,
          req,
          (t) => t.templateId,
        );
        return { templates: page, nextPageToken };
      },
      deleteTemplate(req) {
        const { org } = membership(req.organizationId);
        requireUuidV7(req.templateId, "template_id");
        const templateId = req.templateId.toLowerCase();
        const remaining = org.templates.filter(
          (t) => t.templateId !== templateId,
        );
        if (remaining.length === org.templates.length) {
          throw new ConnectError("template not found", Code.NotFound);
        }
        org.templates = remaining;
        return {};
      },
    });

    router.service(BillingService, {
      getBillingStatus(req) {
        const { org, role } = membership(req.organizationId);
        return {
          billing: billingOf(org),
          billingAccountId:
            role === Role.OWNER ? org.billing.billingAccountId : undefined,
        };
      },
      getBillingUsage(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const account =
          org.billing.billingAccountId === undefined
            ? undefined
            : billingAccounts.get(org.billing.billingAccountId);
        if (account === undefined) {
          throw new ConnectError(
            "the organization has no linked billing account",
            Code.FailedPrecondition,
          );
        }
        const monthStartMs = utcMonthStartMs();
        return {
          billingAccountId: account.billingAccountId,
          billingAccountName: account.name,
          balanceUsdMicros: account.balanceUsdMicros,
          monthStart: timestampFromMs(monthStartMs),
          // Seeded usage belongs to its own month; a later month has none.
          meterUsages:
            org.billing.usageMonthStartMs === monthStartMs
              ? org.billing.usage
              : zeroUsage(),
        };
      },
      listLinkableBillingAccounts(req) {
        const { role } = membership(req.organizationId);
        requireOwner(role);
        const { page, nextPageToken } = pageOf(
          linkable,
          req,
          billingAccountPageKey,
          {
            tokenPrefix: `v1:ListLinkableBillingAccounts:${encodeURIComponent(userId)}:`,
            keyPattern: BILLING_ACCOUNT_PAGE_KEY,
            requireMoreRows: true,
          },
        );
        return {
          billingAccounts: page.map((a) =>
            create(LinkableBillingAccountSchema, {
              billingAccountId: a.billingAccountId,
              name: a.name,
              role: a.role,
            }),
          ),
          nextPageToken,
        };
      },
      linkBillingAccount(req) {
        const { org, role } = membership(req.organizationId);
        requireOwner(role);
        requireUuidV7(req.billingAccountId, "billing_account_id");
        // The control plane accepts either hex case and stores the lower-case
        // ID, so the lookup is case-insensitive like the other mock handlers.
        const requestedId = req.billingAccountId.toLowerCase();
        const isRequested = (a: MockBillingAccount) =>
          a.billingAccountId.toLowerCase() === requestedId;
        const account = linkable.find(isRequested);
        if (account === undefined) {
          // Like accounts-api, a viewer learns that the role is too low, while
          // an account without a membership stays not found.
          const viewed = [...billingAccounts.values()].some(
            (a) => isRequested(a) && a.role === BillingAccountRole.VIEWER,
          );
          if (viewed) {
            throw new ConnectError(
              "needs the owner or admin role of the billing account",
              Code.PermissionDenied,
            );
          }
          throw new ConnectError("billing account not found", Code.NotFound);
        }
        const current = org.billing.billingAccountId;
        if (current !== undefined && current !== account.billingAccountId) {
          throw new ConnectError(
            "the organization is linked to another billing account; unlink it first",
            Code.AlreadyExists,
          );
        }
        org.billing.billingAccountId = account.billingAccountId;
        const billing = billingOf(org);
        // A paying account ends the non-payment; otherwise the earlier
        // block start is kept, so relinking never restarts the 3 days.
        if (billing.phase === BillingPhase.ALLOWED) {
          org.billing.blockedSinceMs = undefined;
          for (const sandbox of org.sandboxes) {
            if (
              sandbox.state === SandboxState.PAUSED &&
              org.billingPausedSandboxIds.has(sandbox.sandboxId)
            ) {
              sandbox.state = SandboxState.RUNNING;
            }
          }
        }
        return { billing, billingAccountName: account.name };
      },
      unlinkBillingAccount(req) {
        const { org, role } = membership(req.organizationId);
        requireOwner(role);
        if (
          req.expectedBillingAccountId !== undefined &&
          req.expectedBillingAccountId.toLowerCase() !==
            org.billing.billingAccountId
        ) {
          throw new ConnectError(
            "the linked billing account changed; review the current account and confirm again",
            Code.FailedPrecondition,
          );
        }
        unlink(org);
        return { billing: billingOf(org) };
      },
    });
  });
}
