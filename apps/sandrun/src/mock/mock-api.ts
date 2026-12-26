// SPDX-License-Identifier: Apache-2.0
import {
  clone,
  create,
  type DescEnum,
  type MessageInitShape,
} from "@bufbuild/protobuf";
import {
  configureTextEncoding,
  getTextEncoding,
} from "@bufbuild/protobuf/wire";
import {
  type Duration,
  DurationSchema,
  type Timestamp,
  timestampFromMs,
  TimestampSchema,
} from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type HandlerContext,
  type Transport,
} from "@connectrpc/connect";
import {
  AgentCredential,
  type AgentIntegration,
  AgentIntegrationSchema,
  AgentIntegrationService,
  type CreateAgentIntegrationRequest,
  UpdateAgentIntegrationRequestSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import {
  type ApiKey,
  ApiKeySchema,
  ApiKeyService,
} from "@delino/sandrun-protos/v1/api_key_pb";
import {
  AuditAction,
  type AuditEvent,
  AuditEventSchema,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  AgentVendor,
  AgentVendorSchema,
  ApiKeyState,
  DeviceState,
  GitHubInstallationState,
  GuestOs,
  GuestOsSchema,
  InvitationState,
  NetworkMode,
  OwnSandLinkState,
  Priority,
  PrioritySchema,
  RequestEndReason,
  RequestState,
  RequestStateSchema,
  Role,
  RunnerEndReason,
  ResourcesSchema,
  RunnerState,
  RunnerStateSchema,
  WorkloadKind,
  WorkloadKindSchema,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type DevSession,
  DevSessionSchema,
  DevSessionService,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  type GitHubInstallation,
  GitHubInstallationSchema,
  GitHubInstallOrganizationMismatchSchema,
  GitHubService,
} from "@delino/sandrun-protos/v1/github_pb";
import {
  type Invitation,
  InvitationSchema,
  type Member,
  MemberSchema,
  MemberService,
} from "@delino/sandrun-protos/v1/member_pb";
import {
  type Organization,
  OrganizationSchema,
  OrganizationService,
  OrganizationSettingsSchema,
} from "@delino/sandrun-protos/v1/organization_pb";
import {
  type OwnSandLink,
  OwnSandLinkAlreadyExistsSchema,
  OwnSandLinkSchema,
  OwnSandLinkService,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import {
  type RunnerProfile,
  RunnerProfileSchema,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type DeviceCapacity,
  DeviceCapacitySchema,
  type Request,
  RequestSchema,
  type Runner,
  RunnerSchema,
  RunnerStateCountSchema,
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import type { QueryClient } from "@tanstack/react-query";
import { isUuidV7 } from "sandrun-sdk";
import { createQueryClient } from "../api.ts";
import { MAX_CALLBACK_CODE_BYTES } from "../github-callback.ts";
import {
  compareTimestamps,
  PAUSE_TRANSITION_STATES,
  TERMINAL_REQUEST_STATES,
  TERMINAL_RUNNER_STATES,
} from "../format.ts";
import {
  MAX_DISK_GIB,
  MAX_MACOS_WORKSPACE_PATH_BYTES,
  MAX_MEMORY_MIB,
  MAX_QUEUE_WAIT_MS,
  MAX_TTL_MS,
  MAX_VCPU_COUNT,
  OPENAI_MAX_QUEUE_WAIT_MS,
  workspacePathIssue,
} from "../forms.ts";
import {
  AGENT_INTEGRATION_NAME_LIMIT,
  API_KEY_NAME_LIMIT,
  DisplayNameError,
  ORGANIZATION_NAME_LIMIT,
  trimDisplayName,
  validateDisplayName,
} from "../name.ts";
import { compareQueueOrder, type QueuePosition } from "../queue.ts";
import { can, Permission } from "../roles.ts";
import { uuidV7 } from "../uuid.ts";
import { getVerifiedCodexGuestOses } from "../verified-codex-guest-oses.ts";

/**
 * An in-browser fake of the SandRun control plane for the development server
 * (`PUBLIC_SANDRUN_MOCK_API=true`), the unit tests and the end-to-end suite. It
 * applies the role matrix, so hidden actions are also rejected. Production
 * builds never include it.
 */

export const MOCK_USER = "mock-user-owner";
/** A seeded invitation secret that joins the Contoso organization. */
export const MOCK_INVITATION_SECRET = "sri_mock_contoso_invitation";
/** The origin of the mock OpenAI webhook URLs. */
export const MOCK_API_ORIGIN = "https://sandrun.api.delino.io";

export const MOCK_IDS = {
  /** Owner; fully set up. */
  acme: "0193b00c-0000-7000-8000-000000000001",
  /** Member; the OwnSand link is INVALID. */
  northwind: "0193b000-0000-7000-8000-000000000002",
  /** Joined with the seeded invitation. */
  contoso: "0193b000-0000-7000-8000-000000000003",
  /** Admin; nothing is set up yet. */
  globex: "0193b000-0000-7000-8000-000000000004",
  ownsandAcme: "0193a000-0000-7000-8000-000000000001",
  ownsandNorthwind: "0193a000-0000-7000-8000-000000000002",
  ownsandAcmeLink: "0193b000-0000-7000-8000-0000000000a1",
  ownsandNorthwindLink: "0193b000-0000-7000-8000-0000000000a2",
  linuxProfile: "0193b000-0000-7000-8000-0000000000b1",
  codexProfile: "0193b000-0000-7000-8000-0000000000b2",
  devProfile: "0193b000-0000-7000-8000-0000000000b3",
  cursorProfile: "0193b000-0000-7000-8000-0000000000b4",
  /**
   * The last profile of a list longer than three profiles. Its ID sorts after
   * every generated UUID v7, so it stays on the last page of the ID cursor.
   */
  lastProfile: "ffffffff-ffff-7fff-8fff-ffffffffffff",
  codexIntegration: "0193b000-0000-7000-8000-0000000000c1",
  cursorIntegration: "0193b002-0000-7000-8000-0000000000c2",
  installation: "0193b000-0000-7000-8000-0000000000d1",
  queuedJob: "0193b000-0000-7000-8000-0000000000e1",
  queuedAgent: "0193b000-0000-7000-8000-0000000000e2",
  queuedDev: "0193b000-0000-7000-8000-0000000000e3",
  runningJob: "0193b000-0000-7000-8000-0000000000e4",
  endedJob: "0193b000-0000-7000-8000-0000000000e5",
  busyRunner: "0193b000-0000-7000-8000-0000000000f1",
  warmRunner: "0193b000-0000-7000-8000-0000000000f2",
  deletedRunner: "0193b000-0000-7000-8000-0000000000f3",
  devSessionOwn: "0193b000-0000-7000-8000-0000000000a1",
  devSessionOther: "0193b000-0000-7000-8000-0000000000a2",
  apiKey: "0193b000-0000-7000-8000-000000000091",
  linuxDevice: "0193a000-0000-7000-8000-0000000000d1",
  macDevice: "0193a000-0000-7000-8000-0000000000d2",
  windowsDevice: "0193a000-0000-7000-8000-0000000000d3",
} as const;

const OTHER_ADMIN = "mock-user-ada";
const OTHER_MEMBER = "mock-user-lin";
const LATER_MEMBER = "mock-user-nora";

const IDLE_GITHUB_RUNNER_STATES = new Set([
  RunnerState.CREATING,
  RunnerState.PREPARING,
  RunnerState.WARM,
  RunnerState.WAITING_FOR_WORK,
]);

const OPEN_RUNNER_STATES: ReadonlySet<RunnerState> = new Set([
  RunnerState.CREATING,
  RunnerState.PREPARING,
  RunnerState.WARM,
  RunnerState.WAITING_FOR_WORK,
  RunnerState.BUSY,
  RunnerState.DELETING,
]);

const now = () => Date.now();
const ts = (offsetSeconds = 0): Timestamp =>
  timestampFromMs(now() + offsetSeconds * 1000);
const dur = (seconds: number): Duration =>
  create(DurationSchema, { seconds: BigInt(seconds) });

type PersonalApiKey = ApiKey & { userId: string };

const INT64_MAX = 9_223_372_036_854_775_807n;
const MOCK_GITHUB_ACCOUNT_ID_OFFSET = 1000n;
// The production API displays `sandrun_` and the first 4 characters after it.
const API_KEY_DISPLAY_PREFIX_LENGTH = "sandrun_".length + 4;
// Valid protobuf Timestamp range: 0001-01-01T00:00:00Z to 9999-12-31T23:59:59Z.
const TIMESTAMP_MIN_SECONDS = -62_135_596_800n;
const TIMESTAMP_MAX_SECONDS = 253_402_300_799n;
const TIMESTAMP_MAX_NANOS = 999_999_999;
// `maxSettingLength` of the production integration service.
const MAX_CURSOR_POOL_NAME_CHARS = 200;

/**
 * Derive a deterministic GitHub account ID for a linked installation. The
 * account ID is an int64 field, so an installation ID near the int64 maximum
 * must not overflow when the offset is added: it subtracts the offset instead.
 * The result stays positive and differs from the installation ID.
 */
function mockGitHubAccountId(githubInstallationId: bigint): bigint {
  return githubInstallationId > INT64_MAX - MOCK_GITHUB_ACCOUNT_ID_OFFSET
    ? githubInstallationId - MOCK_GITHUB_ACCOUNT_ID_OFFSET
    : githubInstallationId + MOCK_GITHUB_ACCOUNT_ID_OFFSET;
}

interface MockMembership {
  readonly membershipId: string;
  member: Member;
}

interface OrgState {
  organization: Organization;
  members: MockMembership[];
  invitations: (Invitation & { secret: string })[];
  link: OwnSandLink | undefined;
  installations: GitHubInstallation[];
  integrations: AgentIntegration[];
  profiles: RunnerProfile[];
  requests: Request[];
  runners: Runner[];
  devSessions: DevSession[];
  apiKeys: PersonalApiKey[];
  audit: AuditEvent[];
}

function devSessionWithProfileName(
  org: OrgState,
  session: DevSession,
): DevSession {
  const profile = org.profiles.find(
    (profile) => profile.runnerProfileId === session.runnerProfileId,
  );
  return {
    ...session,
    runnerProfileName: profile?.name ?? session.runnerProfileName,
  };
}

function isEligibleInvitation(invitation: Invitation, at: number): boolean {
  return (
    invitation.state === InvitationState.PENDING &&
    invitation.expireTime !== undefined &&
    // Compare seconds and nanos: rounding the expiry to milliseconds would
    // treat a sub-millisecond-future expiry as equal to `at` and reject it.
    compareTimestamps(invitation.expireTime, timestampFromMs(at)) > 0
  );
}

function newMembership(
  organizationId: string,
  userId: string,
  role: Role,
  displayName: string,
  joinTime = ts(-30 * 86400),
): MockMembership {
  return {
    membershipId: uuidV7(),
    member: create(MemberSchema, {
      organizationId,
      userId,
      role,
      displayName,
      joinTime,
    }),
  };
}

function emptyOrg(organizationId: string, name: string): OrgState {
  return {
    organization: create(OrganizationSchema, {
      organizationId,
      name,
      createTime: ts(),
      settings: {},
      settingsRevision: 1n,
    }),
    members: [],
    invitations: [],
    link: undefined,
    installations: [],
    integrations: [],
    profiles: [],
    requests: [],
    runners: [],
    devSessions: [],
    apiKeys: [],
    audit: [],
  };
}

function profile(
  organizationId: string,
  init: MessageInitShape<typeof RunnerProfileSchema>,
): RunnerProfile {
  const p = create(RunnerProfileSchema, init);
  p.organizationId = organizationId;
  p.networkMode = NetworkMode.OUTBOUND;
  p.resources ??= create(ResourcesSchema, {
    vcpuCount: 4,
    memoryMib: 8192n,
    diskGib: 64n,
  });
  p.idleTtl ??= dur(1800);
  p.maxTtl ??= dur(6 * 3600);
  p.maxQueueWait ??= dur(3600);
  p.createTime ??= ts(-7 * 86400);
  p.updateTime ??= p.createTime;
  if (p.workloadKind === WorkloadKind.GITHUB_JOB)
    p.githubLabel = `sandrun-${p.name}`;
  return p;
}

/** Give a seeded organization an installation beyond the first full page. */
function seedMoreGitHubInstallations(
  org: OrgState,
  accountPrefix: string,
  firstGitHubId: bigint,
) {
  for (let row = 2; row <= 201; row++) {
    org.installations.push(
      create(GitHubInstallationSchema, {
        installationId: uuidV7(),
        organizationId: org.organization.organizationId,
        githubInstallationId: firstGitHubId + BigInt(row),
        githubAccountLogin: `${accountPrefix}-${row}`,
        state: GitHubInstallationState.ACTIVE,
        githubRunnerGroupId: 1n,
        runnerGroupName: "Default",
        createTime: ts(-9 * 86400),
      }),
    );
  }
}

function seed(
  userId: string,
  runnerProfileCount: number,
  agentIntegrationPageSize: number | undefined,
  fillAcmeRoster: boolean,
  acmeDevWorkspacePath: string,
) {
  const orgs = new Map<string, OrgState>();
  const devicePools = new Map<string, DeviceCapacity[]>();

  const acme = emptyOrg(MOCK_IDS.acme, "Acme Robotics");
  acme.organization.settings = {
    $typeName: "delino.sandrun.v1.OrganizationSettings",
    maxDevSessionsPerUser: 2,
  };
  acme.members.push(
    newMembership(MOCK_IDS.acme, userId, Role.OWNER, "Mina Kim"),
    newMembership(MOCK_IDS.acme, OTHER_ADMIN, Role.ADMIN, "Ada Park"),
    newMembership(MOCK_IDS.acme, OTHER_MEMBER, Role.MEMBER, ""),
  );
  // Fill the first page and give the console one more member to load.
  const filledLength = fillAcmeRoster ? 200 : acme.members.length;
  for (let index = acme.members.length; index < filledLength; index++) {
    acme.members.push(
      newMembership(
        MOCK_IDS.acme,
        `mock-user-roster-${index}`,
        Role.MEMBER,
        `Roster member ${index}`,
      ),
    );
  }
  acme.members.push(
    newMembership(MOCK_IDS.acme, LATER_MEMBER, Role.MEMBER, "Nora Lee"),
  );
  acme.link = create(OwnSandLinkSchema, {
    organizationId: MOCK_IDS.acme,
    ownsandLinkId: MOCK_IDS.ownsandAcmeLink,
    ownsandOrganizationId: MOCK_IDS.ownsandAcme,
    state: OwnSandLinkState.ACTIVE,
    credentialSet: true,
    credentialSetAt: ts(-10 * 86400),
    createTime: ts(-10 * 86400),
  });
  acme.installations.push(
    create(GitHubInstallationSchema, {
      installationId: MOCK_IDS.installation,
      organizationId: MOCK_IDS.acme,
      githubInstallationId: 41_000_001n,
      githubAccountLogin: "acme-robotics",
      githubAccountId: 9_000_001n,
      state: GitHubInstallationState.ACTIVE,
      githubRunnerGroupId: 1n,
      runnerGroupName: "Default",
      createTime: ts(-9 * 86400),
    }),
  );
  seedMoreGitHubInstallations(acme, "acme-robotics", 42_000_000n);
  acme.integrations.push(
    create(AgentIntegrationSchema, {
      agentIntegrationId: MOCK_IDS.codexIntegration,
      organizationId: MOCK_IDS.acme,
      vendor: AgentVendor.OPENAI_CODEX,
      name: "codex-prod",
      settings: { case: "openaiCodex", value: {} },
      credentials: [
        {
          credential: AgentCredential.ENVIRONMENT_KEY,
          credentialSet: true,
          credentialSetAt: ts(-8 * 86400),
        },
        {
          credential: AgentCredential.WEBHOOK_SECRET,
          credentialSet: true,
          credentialSetAt: ts(-8 * 86400),
        },
        {
          credential: AgentCredential.API_KEY,
          credentialSet: true,
          credentialSetAt: ts(-8 * 86400),
        },
      ],
      webhookUrl: `${MOCK_API_ORIGIN}/webhooks/openai/${MOCK_IDS.codexIntegration}`,
      createTime: ts(-8 * 86400),
      updateTime: ts(-8 * 86400),
    }),
  );
  // Put cursor-team on the second page of the console's integration list.
  const firstIntegrationPageSize = agentIntegrationPageSize ?? 1;
  for (let index = 2; index <= firstIntegrationPageSize; index += 1) {
    acme.integrations.push(
      create(AgentIntegrationSchema, {
        agentIntegrationId: `0193b001-0000-7000-8000-${index.toString(16).padStart(12, "0")}`,
        organizationId: MOCK_IDS.acme,
        vendor: AgentVendor.CURSOR,
        name: `cursor-pool-${index}`,
        settings: { case: "cursor", value: { poolName: `pool-${index}` } },
      }),
    );
  }
  acme.integrations.push(
    create(AgentIntegrationSchema, {
      agentIntegrationId: MOCK_IDS.cursorIntegration,
      organizationId: MOCK_IDS.acme,
      vendor: AgentVendor.CURSOR,
      name: "cursor-team",
      settings: { case: "cursor", value: { poolName: "team-pool" } },
      credentials: [
        {
          credential: AgentCredential.SERVICE_ACCOUNT_API_KEY,
          credentialSet: true,
          credentialSetAt: ts(-6 * 86400),
        },
      ],
      createTime: ts(-6 * 86400),
      updateTime: ts(-6 * 86400),
    }),
  );
  const linuxBuild = profile(MOCK_IDS.acme, {
    runnerProfileId: MOCK_IDS.linuxProfile,
    name: "linux-build",
    workloadKind: WorkloadKind.GITHUB_JOB,
    guestOs: GuestOs.LINUX,
    source: { case: "baseImage", value: GuestOs.LINUX },
    priority: Priority.HIGH,
    warmCount: 1,
  });
  acme.profiles.push(
    profile(MOCK_IDS.acme, {
      runnerProfileId: MOCK_IDS.codexProfile,
      name: "codex-linux",
      workloadKind: WorkloadKind.AGENT_SESSION,
      agentIntegrationId: MOCK_IDS.codexIntegration,
      guestOs: GuestOs.LINUX,
      source: { case: "baseImage", value: GuestOs.LINUX },
      priority: Priority.NORMAL,
      maxQueueWait: dur(300),
    }),
    profile(MOCK_IDS.acme, {
      runnerProfileId: MOCK_IDS.devProfile,
      name: "windows-dev",
      workloadKind: WorkloadKind.DEV_SESSION,
      workspacePath: acmeDevWorkspacePath,
      guestOs: GuestOs.WINDOWS,
      source: {
        case: "ownsandTemplateId",
        value: "0193a000-0000-7000-8000-0000000000c9",
      },
      priority: Priority.NORMAL,
    }),
  );
  if (agentIntegrationPageSize !== undefined) {
    acme.profiles.push(
      profile(MOCK_IDS.acme, {
        runnerProfileId: MOCK_IDS.cursorProfile,
        name: "cursor-linux",
        workloadKind: WorkloadKind.AGENT_SESSION,
        agentIntegrationId: MOCK_IDS.cursorIntegration,
        guestOs: GuestOs.LINUX,
        source: { case: "baseImage", value: GuestOs.LINUX },
        priority: Priority.NORMAL,
      }),
    );
  }
  // Lists are served in ascending profile ID order, so the insertion order of
  // the generated profiles does not matter.
  acme.profiles.unshift(linuxBuild);
  if (runnerProfileCount > 3) {
    const generated = runnerProfileCount - acme.profiles.length;
    acme.profiles.push(
      ...Array.from({ length: generated }, (_, index) =>
        profile(MOCK_IDS.acme, {
          runnerProfileId:
            index === generated - 1 ? MOCK_IDS.lastProfile : uuidV7(),
          name: `fixture-linux-${index + 1}`,
          workloadKind: WorkloadKind.GITHUB_JOB,
          guestOs: GuestOs.LINUX,
          source: { case: "baseImage", value: GuestOs.LINUX },
          priority: Priority.NORMAL,
        }),
      ),
    );
  }
  acme.requests.push(
    create(RequestSchema, {
      requestId: MOCK_IDS.queuedJob,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      sourceKey: "31000001",
      state: RequestState.QUEUED,
      priority: Priority.HIGH,
      queuedAt: ts(-240),
      githubJob: {
        githubInstallationId: 41_000_001n,
        repositoryFullName: "acme-robotics/firmware",
        githubWorkflowRunId: 77_001n,
        jobName: "test (ubuntu)",
        githubJobId: 31_000_001n,
      },
    }),
    create(RequestSchema, {
      requestId: MOCK_IDS.queuedAgent,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.codexProfile,
      kind: WorkloadKind.AGENT_SESSION,
      sourceKey: "sess_codex_4711",
      state: RequestState.QUEUED,
      priority: Priority.NORMAL,
      queuedAt: ts(-600),
    }),
    create(RequestSchema, {
      requestId: MOCK_IDS.queuedDev,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.devProfile,
      kind: WorkloadKind.DEV_SESSION,
      state: RequestState.QUEUED,
      priority: Priority.NORMAL,
      queuedAt: ts(-60),
      ownerUserId: userId,
    }),
    create(RequestSchema, {
      requestId: MOCK_IDS.runningJob,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      sourceKey: "31000000",
      state: RequestState.RUNNING,
      priority: Priority.HIGH,
      queuedAt: ts(-1200),
      startedAt: ts(-1100),
      runnerId: MOCK_IDS.busyRunner,
      githubJob: {
        githubInstallationId: 41_000_001n,
        repositoryFullName: "acme-robotics/firmware",
        githubWorkflowRunId: 77_000n,
        jobName: "build (ubuntu)",
        githubJobId: 31_000_000n,
      },
    }),
    create(RequestSchema, {
      requestId: MOCK_IDS.endedJob,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      sourceKey: "30999999",
      state: RequestState.ENDED,
      endReason: RequestEndReason.COMPLETED,
      priority: Priority.HIGH,
      queuedAt: ts(-7200),
      startedAt: ts(-7000),
      endedAt: ts(-6000),
      runnerId: MOCK_IDS.deletedRunner,
      githubJob: {
        githubInstallationId: 41_000_001n,
        repositoryFullName: "acme-robotics/site",
        githubWorkflowRunId: 76_000n,
        jobName: "deploy",
        githubJobId: 30_999_999n,
      },
    }),
  );
  acme.runners.push(
    create(RunnerSchema, {
      runnerId: MOCK_IDS.busyRunner,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      state: RunnerState.BUSY,
      ownsandSandboxId: "0193a000-0000-7000-8000-0000000000a1",
      ownsandDeviceId: MOCK_IDS.linuxDevice,
      requestId: MOCK_IDS.runningJob,
      githubInstallationId: 41_000_001n,
      createdAt: ts(-1150),
      guestOs: GuestOs.LINUX,
    }),
    create(RunnerSchema, {
      runnerId: MOCK_IDS.warmRunner,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      state: RunnerState.WARM,
      ownsandSandboxId: "0193a000-0000-7000-8000-0000000000a2",
      ownsandDeviceId: MOCK_IDS.linuxDevice,
      githubInstallationId: 41_000_001n,
      createdAt: ts(-900),
      guestOs: GuestOs.LINUX,
    }),
    create(RunnerSchema, {
      runnerId: MOCK_IDS.deletedRunner,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      state: RunnerState.DELETED,
      endReason: RunnerEndReason.WORK_DONE,
      ownsandSandboxId: "0193a000-0000-7000-8000-0000000000a3",
      ownsandDeviceId: MOCK_IDS.linuxDevice,
      requestId: MOCK_IDS.endedJob,
      githubInstallationId: 41_000_001n,
      createdAt: ts(-7100),
      endedAt: ts(-5900),
      guestOs: GuestOs.LINUX,
    }),
  );
  devicePools.set(MOCK_IDS.ownsandAcme, [
    create(DeviceCapacitySchema, {
      ownsandDeviceId: MOCK_IDS.linuxDevice,
      name: "build-box",
      state: DeviceState.ONLINE,
      hostOs: "linux",
      arch: "amd64",
      limits: {
        vcpuCount: 16,
        memoryMib: 65536n,
        diskGib: 1000n,
        vcpuOvercommitPercent: 150,
      },
      effectiveVcpuLimit: 24n,
      allocation: { vcpuCount: 8n, memoryMib: 16384n, diskGib: 128n },
    }),
    create(DeviceCapacitySchema, {
      ownsandDeviceId: MOCK_IDS.macDevice,
      name: "studio-mac",
      state: DeviceState.ONLINE,
      hostOs: "macos",
      arch: "arm64",
      limits: {
        vcpuCount: 12,
        memoryMib: 65536n,
        diskGib: 900n,
        vcpuOvercommitPercent: 100,
      },
      effectiveVcpuLimit: 12n,
      allocation: { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
    }),
    create(DeviceCapacitySchema, {
      ownsandDeviceId: MOCK_IDS.windowsDevice,
      name: "win-desk",
      state: DeviceState.OFFLINE,
      hostOs: "windows",
      arch: "amd64",
      limits: {
        vcpuCount: 8,
        memoryMib: 32768n,
        diskGib: 500n,
        vcpuOvercommitPercent: 100,
      },
      effectiveVcpuLimit: 8n,
      allocation: { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
    }),
  ]);
  acme.devSessions.push(
    create(DevSessionSchema, {
      devSessionId: MOCK_IDS.queuedDev,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.devProfile,
      runnerProfileName: "windows-dev",
      ownerUserId: userId,
      label: "msvc build",
      guestOs: GuestOs.WINDOWS,
      workspacePath: "C:\\work",
      state: RequestState.QUEUED,
      queuedAt: ts(-60),
    }),
    create(DevSessionSchema, {
      devSessionId: MOCK_IDS.devSessionOther,
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.devProfile,
      runnerProfileName: "windows-dev",
      ownerUserId: LATER_MEMBER,
      label: "compiler check",
      guestOs: GuestOs.WINDOWS,
      workspacePath: "C:\\work",
      state: RequestState.ENDED,
      endReason: RequestEndReason.SESSION_TTL_EXPIRED,
      queuedAt: ts(-86400),
      startedAt: ts(-86000),
      endedAt: ts(-60000),
    }),
  );
  acme.apiKeys.push(
    Object.assign(
      create(ApiKeySchema, {
        apiKeyId: MOCK_IDS.apiKey,
        organizationId: MOCK_IDS.acme,
        name: "claude-on-laptop",
        displayPrefix: "sandrun_k3Jd",
        state: ApiKeyState.ACTIVE,
        createdAt: ts(-5 * 86400),
        expiresAt: ts(85 * 86400),
        lastUsedAt: ts(-3600),
      }),
      { userId },
    ),
  );
  acme.audit.push(
    create(AuditEventSchema, {
      auditEventId: uuidV7(),
      organizationId: MOCK_IDS.acme,
      action: AuditAction.OWNSAND_LINK_SET,
      actorUserId: userId,
      targetKind: AuditTargetKind.OWNSAND_LINK,
      targetId: acme.link.ownsandLinkId,
      createTime: ts(-10 * 86400),
    }),
    create(AuditEventSchema, {
      auditEventId: uuidV7(),
      organizationId: MOCK_IDS.acme,
      action: AuditAction.DEV_SESSION_CREATED,
      actorUserId: userId,
      actorApiKeyId: MOCK_IDS.apiKey,
      targetKind: AuditTargetKind.DEV_SESSION,
      targetId: MOCK_IDS.queuedDev,
      subjectUserId: userId,
      createTime: ts(-60),
    }),
    create(AuditEventSchema, {
      auditEventId: uuidV7(),
      organizationId: MOCK_IDS.acme,
      action: AuditAction.DEV_SESSION_CREATED,
      actorUserId: LATER_MEMBER,
      targetKind: AuditTargetKind.DEV_SESSION,
      targetId: MOCK_IDS.devSessionOther,
      subjectUserId: LATER_MEMBER,
      createTime: ts(-86400),
    }),
  );
  orgs.set(MOCK_IDS.acme, acme);

  const northwind = emptyOrg(MOCK_IDS.northwind, "Northwind Labs");
  northwind.members.push(
    newMembership(MOCK_IDS.northwind, OTHER_ADMIN, Role.OWNER, "Ada Park"),
    newMembership(MOCK_IDS.northwind, userId, Role.MEMBER, "Mina Kim"),
  );
  northwind.link = create(OwnSandLinkSchema, {
    organizationId: MOCK_IDS.northwind,
    ownsandLinkId: MOCK_IDS.ownsandNorthwindLink,
    ownsandOrganizationId: MOCK_IDS.ownsandNorthwind,
    state: OwnSandLinkState.INVALID,
    credentialSet: true,
    credentialSetAt: ts(-40 * 86400),
    createTime: ts(-40 * 86400),
  });
  northwind.profiles.push(
    profile(MOCK_IDS.northwind, {
      runnerProfileId: uuidV7(),
      name: "mac-build",
      workloadKind: WorkloadKind.GITHUB_JOB,
      guestOs: GuestOs.MACOS,
      source: { case: "baseImage", value: GuestOs.MACOS },
      priority: Priority.HIGH,
    }),
    profile(MOCK_IDS.northwind, {
      runnerProfileId: uuidV7(),
      name: "linux-dev",
      workloadKind: WorkloadKind.DEV_SESSION,
      workspacePath: `/home/dev/${"x".repeat(180)}/sentinel`,
      guestOs: GuestOs.LINUX,
      source: { case: "baseImage", value: GuestOs.LINUX },
      priority: Priority.NORMAL,
    }),
    profile(MOCK_IDS.northwind, {
      runnerProfileId: uuidV7(),
      name: "w".repeat(40),
      workloadKind: WorkloadKind.GITHUB_JOB,
      guestOs: GuestOs.LINUX,
      source: { case: "baseImage", value: GuestOs.LINUX },
      priority: Priority.HIGH,
    }),
  );
  northwind.installations.push(
    create(GitHubInstallationSchema, {
      installationId: uuidV7(),
      organizationId: MOCK_IDS.northwind,
      githubInstallationId: 41_000_002n,
      githubAccountLogin: "northwind",
      state: GitHubInstallationState.ACTIVE,
      runnerGroupName: "Default",
      createTime: ts(-40 * 86400),
    }),
  );
  seedMoreGitHubInstallations(northwind, "northwind", 43_000_000n);
  northwind.integrations.push(
    create(AgentIntegrationSchema, {
      agentIntegrationId: "0193b000-0000-7000-8000-0000000000c3",
      organizationId: MOCK_IDS.northwind,
      vendor: AgentVendor.CURSOR,
      name: "W".repeat(64),
      settings: { case: "cursor", value: { poolName: "northwind-pool" } },
    }),
  );
  orgs.set(MOCK_IDS.northwind, northwind);

  const contoso = emptyOrg(MOCK_IDS.contoso, "Contoso");
  contoso.members.push(
    newMembership(MOCK_IDS.contoso, OTHER_ADMIN, Role.OWNER, "Ada Park"),
  );
  contoso.invitations.push(
    Object.assign(
      create(InvitationSchema, {
        invitationId: uuidV7(),
        organizationId: MOCK_IDS.contoso,
        role: Role.MEMBER,
        state: InvitationState.PENDING,
        createdByUserId: OTHER_ADMIN,
        createTime: ts(-3600),
        expireTime: ts(6 * 86400),
        secretPrefix: "sri_mock",
      }),
      { secret: MOCK_INVITATION_SECRET },
    ),
  );
  orgs.set(MOCK_IDS.contoso, contoso);

  const globex = emptyOrg(MOCK_IDS.globex, "Globex");
  globex.members.push(
    newMembership(MOCK_IDS.globex, OTHER_ADMIN, Role.OWNER, "Ada Park"),
    newMembership(MOCK_IDS.globex, userId, Role.ADMIN, "Mina Kim"),
  );
  orgs.set(MOCK_IDS.globex, globex);
  return { orgs, devicePools };
}

function listPageSize(pageSize: number): number {
  if (pageSize < 0) {
    throw new ConnectError(
      "page_size must not be negative",
      Code.InvalidArgument,
    );
  }
  return pageSize === 0 ? 50 : Math.min(pageSize, 200);
}

type PageRequest = { pageSize: number; pageToken: string };

function invalidPageToken(): ConnectError {
  return new ConnectError("invalid page_token", Code.InvalidArgument);
}

/** Serves one page of a list with numeric offsets as page tokens. */
function page<T>(
  items: readonly T[],
  req: PageRequest,
  continueAfterFullPage = false,
): { items: T[]; nextPageToken: string } {
  const size = listPageSize(req.pageSize);
  if (/[^0-9]/.test(req.pageToken)) throw invalidPageToken();
  const start = Number(req.pageToken);
  if (!Number.isSafeInteger(start)) throw invalidPageToken();
  const slice = items.slice(start, start + size);
  const hasNextPage = continueAfterFullPage
    ? slice.length === size
    : start + size < items.length;
  const next = hasNextPage ? String(start + size) : "";
  return { items: slice, nextPageToken: next };
}

const ID_CURSOR_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

/**
 * Serves one page of a list whose page token is the ID of the last returned
 * item, as in the production API, so removing an item that the client already
 * saw (including the cursor row) cannot skip a surviving one. Items are served
 * in ascending ID order. IDs are UUID v7 values from a monotonic generator, so
 * ascending ID order equals insertion order for generated IDs. A full page is
 * always followed by a continuation, which can end in an empty terminal page.
 */
function idCursorPage<T>(
  items: readonly T[],
  req: PageRequest,
  idOf: (item: T) => string,
): { items: T[]; nextPageToken: string } {
  const size = listPageSize(req.pageSize);
  if (req.pageToken !== "" && !ID_CURSOR_PATTERN.test(req.pageToken))
    throw invalidPageToken();
  const ordered = [...items].sort((a, b) =>
    idOf(a) < idOf(b) ? -1 : idOf(a) > idOf(b) ? 1 : 0,
  );
  const unseen =
    req.pageToken === ""
      ? ordered
      : ordered.filter((item) => idOf(item) > req.pageToken);
  const page = unseen.slice(0, size);
  return {
    items: page,
    nextPageToken: page.length === size ? idOf(page[page.length - 1]) : "",
  };
}

function cursorPage<T>(
  items: readonly T[],
  size: number,
  tokenFor: (item: T) => string,
): { items: T[]; nextPageToken: string } {
  return {
    items: items.slice(0, size),
    nextPageToken: items.length > size ? tokenFor(items[size - 1]) : "",
  };
}

function requestPageToken({
  priority,
  queuedAt,
  requestId,
}: QueuePosition): string {
  return `q1:${priority}:${queuedAt?.seconds ?? 0n}:${queuedAt?.nanos ?? 0}:${requestId}`;
}

/** Builds the timestamp of a page token, which must be in protobuf range. */
function pageTokenTimestamp(seconds: string, nanos: string): Timestamp {
  const secondsValue = BigInt(seconds);
  if (
    secondsValue < TIMESTAMP_MIN_SECONDS ||
    secondsValue > TIMESTAMP_MAX_SECONDS
  ) {
    throw invalidPageToken();
  }
  return create(TimestampSchema, {
    seconds: secondsValue,
    nanos: Number(nanos),
  });
}

function requestPageBoundary(token: string): QueuePosition {
  const match = /^q1:([0-9]+):(-?[0-9]{1,19}):([0-9]{1,9}):(.+)$/s.exec(token);
  if (match === null) throw invalidPageToken();
  const [, priorityText, seconds, nanos, requestId] = match;
  const priority = Number(priorityText) as Priority;
  if (PrioritySchema.value[priority] === undefined) throw invalidPageToken();
  // Like the production parser, take only canonical lowercase UUID text.
  if (!ID_CURSOR_PATTERN.test(requestId)) throw invalidPageToken();
  return {
    priority,
    queuedAt: pageTokenTimestamp(seconds, nanos),
    requestId,
  };
}

function activeRequestPage(items: Request[], req: PageRequest) {
  const size = listPageSize(req.pageSize);
  if (req.pageToken !== "") {
    const boundary = requestPageBoundary(req.pageToken);
    items = items.filter((item) => compareQueueOrder(item, boundary) > 0);
  }
  return cursorPage(items, size, requestPageToken);
}

/** Orders ended requests: newest end first, then by ID. */
function compareEndedOrder(a: EndedPosition, b: EndedPosition): number {
  return (
    compareTimestamps(b.endedAt, a.endedAt) ||
    a.requestId.localeCompare(b.requestId)
  );
}

type EndedPosition = Pick<Request, "endedAt" | "requestId">;

/** The part of a mixed request list that a page boundary is in. */
enum RequestSection {
  Open = "o",
  Ended = "e",
}

function mixedRequestPageToken(request: Request): string {
  if (!TERMINAL_REQUEST_STATES.has(request.state)) {
    const { priority, queuedAt, requestId } = request;
    return `m1:${RequestSection.Open}:${priority}:${queuedAt?.seconds ?? 0n}:${queuedAt?.nanos ?? 0}:${requestId}`;
  }
  const { endedAt, requestId } = request;
  return `m1:${RequestSection.Ended}:${endedAt?.seconds ?? 0n}:${endedAt?.nanos ?? 0}:${requestId}`;
}

/** Whether a request sorts after the boundary of an `m1` page token. */
function requestsAfter(token: string): (request: Request) => boolean {
  const openPrefix = `m1:${RequestSection.Open}:`;
  if (token.startsWith(openPrefix)) {
    const boundary = requestPageBoundary(
      `q1:${token.slice(openPrefix.length)}`,
    );
    // Every ended request follows the open part, also one that ended after
    // the token was issued.
    return (r) =>
      TERMINAL_REQUEST_STATES.has(r.state) ||
      compareQueueOrder(r, boundary) > 0;
  }
  const match = /^m1:e:(-?[0-9]{1,19}):([0-9]{1,9}):(.+)$/s.exec(token);
  if (match === null) throw invalidPageToken();
  const [, seconds, nanos, requestId] = match;
  const boundary: EndedPosition = {
    endedAt: pageTokenTimestamp(seconds, nanos),
    requestId,
  };
  return (r) =>
    TERMINAL_REQUEST_STATES.has(r.state) && compareEndedOrder(r, boundary) > 0;
}

/**
 * Pages open requests followed by ended ones. The token is a sort key, so a
 * request that ends between pages does not shift the rows after it.
 */
function mixedRequestPage(items: Request[], req: PageRequest) {
  const size = listPageSize(req.pageSize);
  if (req.pageToken !== "") items = items.filter(requestsAfter(req.pageToken));
  return cursorPage(items, size, mixedRequestPageToken);
}

function activeRunnerPage(items: Runner[], req: PageRequest) {
  const size = listPageSize(req.pageSize);
  const prefix = "r1:";
  if (req.pageToken !== "") {
    const boundary = req.pageToken.slice(prefix.length);
    if (!req.pageToken.startsWith(prefix) || !isUuidV7(boundary)) {
      throw invalidPageToken();
    }
    items = items.filter((item) => item.runnerId > boundary);
  }
  items.sort((a, b) =>
    a.runnerId < b.runnerId ? -1 : a.runnerId > b.runnerId ? 1 : 0,
  );
  return cursorPage(items, size, (item) => prefix + item.runnerId);
}

function includesEnded<State>(
  states: readonly State[],
  includeEnded: boolean,
  terminalStates: ReadonlySet<State>,
): boolean {
  return states.length === 0
    ? includeEnded
    : states.some((state) => terminalStates.has(state));
}

function validateListFilter(
  field: string,
  schema: DescEnum,
  values: readonly number[],
): void {
  for (const value of values) {
    if (schema.value[value] === undefined) {
      throw new ConnectError(
        `invalid ${field}: must be a defined ${schema.name} value`,
        Code.InvalidArgument,
      );
    }
  }
}

/**
 * Mirrors the API's runner_profile_id list filter: an empty filter selects
 * every profile, a valid UUID v7 matches in any hex case and anything else is
 * rejected before filtering and pagination.
 */
function normalizeRunnerProfileFilter(value: string): string {
  if (value === "") return "";
  const lowered = value.toLowerCase();
  if (!isUuidV7(lowered)) {
    throw new ConnectError(
      "invalid runner_profile_id: must be a UUID v7",
      Code.InvalidArgument,
    );
  }
  return lowered;
}

/** Mirrors the API's owner_user_id filter: an explicit value must be set. */
function requireOwnerUserIdFilter(value: string): void {
  if (value === "") {
    throw new ConnectError(
      "invalid owner_user_id: is empty",
      Code.InvalidArgument,
    );
  }
  if (value.includes("\0")) {
    throw new ConnectError(
      "invalid owner_user_id: must not contain NUL",
      Code.InvalidArgument,
    );
  }
}

/**
 * Mirrors the API's membership target check for UpdateMemberRole,
 * RemoveMember and TransferOwnership: the target user ID must be set and free
 * of NUL. Callers run it after authorization, as the API does.
 */
function requireMembershipTargetUserId(value: string): void {
  if (value === "") {
    throw new ConnectError(
      "invalid user_id: is required",
      Code.InvalidArgument,
    );
  }
  if (value.includes("\0")) {
    throw new ConnectError(
      "invalid user_id: must not contain NUL",
      Code.InvalidArgument,
    );
  }
}

function requireValidDisplayName(name: string, limit: number): void {
  const error = validateDisplayName(name, limit);
  if (error === undefined) return;
  throw new ConnectError(
    error === DisplayNameError.ControlCharacter
      ? "invalid name: must not contain control characters"
      : `name must have 1 to ${limit} characters`,
    Code.InvalidArgument,
  );
}

export interface MockTransportOptions {
  /** The signed-in user. Default: `MOCK_USER`. */
  userId?: string;
  /**
   * The Acme runner profile count. Lists serve in ascending profile ID order,
   * so a larger list ends with the fixed `MOCK_IDS.lastProfile` profile.
   */
  runnerProfileCount?: number;
  /** Seeds the Acme dev profile path directly, including paths from older profiles. */
  acmeDevWorkspacePath?: string;
  /** Fail the first Acme roster continuation for retry tests. Default: true. */
  failFirstAcmeMemberContinuation?: boolean;
  /**
   * Fill the first Acme roster page with generated members, so that Nora Lee
   * is on a second page. With `false`, the roster has only its four named
   * members on one page. Default: true.
   */
  fillAcmeRoster?: boolean;
  /** Caps integration pages and seeds a profile that uses the second page. */
  agentIntegrationPageSize?: number;
  /** Adds work fixtures to seeded organizations without changing the defaults. */
  workFixtures?: readonly {
    organizationId: string;
    requests?: readonly MessageInitShape<typeof RequestSchema>[];
    runners?: readonly MessageInitShape<typeof RunnerSchema>[];
    devSessions?: readonly MessageInitShape<typeof DevSessionSchema>[];
  }[];
  /** Gives a fixture access to each organization's backing request records. */
  onSeededRequests?: (organizationId: string, requests: Request[]) => void;
  /** Adds personal API keys for fixture members. */
  apiKeyFixtures?: readonly (MessageInitShape<typeof ApiKeySchema> & {
    organizationId: string;
    userId: string;
  })[];
  /** Returns a synthetic secret for invitation or API key creation in tests. */
  createCredentialSecret?: (kind: "invitation" | "apiKey") => string;
  /**
   * GitHub installation states that the fixture owns, as if
   * `CreateGitHubInstallUrl` had issued each one for the organization. Like an
   * issued state, each one expires and works once.
   */
  githubInstallStateFixtures?: readonly {
    organizationId: string;
    state: string;
  }[];
  /** Selects the fixture identity for an invitation acceptance request. */
  invitationAcceptor?: (context: HandlerContext) => string | undefined;
  /** Adds invitations to seeded organizations. */
  invitationFixtures?: readonly (MessageInitShape<typeof InvitationSchema> & {
    organizationId: string;
    secret: string;
  })[];
  /**
   * Ends each WatchQueue stream after its snapshot and this many
   * milliseconds, like the control plane before 14 minutes. Default: the
   * stream stays open until the client cancels it.
   */
  watchQueueEndsAfterMs?: number;
}

/**
 * A queue watcher of one organization. A published event is queued for the
 * stream; `undefined` only wakes the stream so that it rechecks whether the
 * membership that opened it still exists.
 */
type Watcher = (
  event: MessageInitShape<typeof WatchQueueResponseSchema> | undefined,
) => void;

/**
 * The query client of a mock build. It keeps the console's default cache
 * freshness; an e2e build replaces this module to control cache age.
 */
export function createMockQueryClient(): QueryClient {
  return createQueryClient();
}

export function createMockTransport(
  options: MockTransportOptions = {},
): Transport {
  const userId = options.userId ?? MOCK_USER;
  const { orgs, devicePools } = seed(
    userId,
    options.runnerProfileCount ?? 3,
    options.agentIntegrationPageSize,
    options.fillAcmeRoster ?? true,
    options.acmeDevWorkspacePath ?? "C:\\work",
  );
  for (const {
    organizationId,
    requests = [],
    runners = [],
    devSessions = [],
  } of options.workFixtures ?? []) {
    const org = orgs.get(organizationId);
    if (org === undefined)
      throw new Error(`Unknown fixture organization ${organizationId}`);
    org.requests.push(
      ...requests.map((r) => create(RequestSchema, { ...r, organizationId })),
    );
    org.runners.push(
      ...runners.map((r) => create(RunnerSchema, { ...r, organizationId })),
    );
    org.devSessions.push(
      ...devSessions.map((s) =>
        create(DevSessionSchema, { ...s, organizationId }),
      ),
    );
  }
  if (options.onSeededRequests !== undefined) {
    for (const [organizationId, org] of orgs) {
      options.onSeededRequests(organizationId, org.requests);
    }
  }
  for (const { userId, ...key } of options.apiKeyFixtures ?? []) {
    const org = orgs.get(key.organizationId);
    if (org === undefined)
      throw new Error(`Unknown fixture organization ${key.organizationId}`);
    org.apiKeys.push(Object.assign(create(ApiKeySchema, key), { userId }));
  }
  for (const { secret, ...invitation } of options.invitationFixtures ?? []) {
    const org = orgs.get(invitation.organizationId);
    if (org === undefined)
      throw new Error(
        `Unknown fixture organization ${invitation.organizationId}`,
      );
    org.invitations.push(
      Object.assign(create(InvitationSchema, invitation), { secret }),
    );
  }
  let failAcmeContinuation = options.failFirstAcmeMemberContinuation ?? true;
  const watchers = new Map<string, Set<Watcher>>();
  const issuedStates = new Map<
    string,
    { organizationId: string; expiresAtMs: number }
  >();
  for (const { organizationId, state } of options.githubInstallStateFixtures ??
    []) {
    issuedStates.set(state, { organizationId, expiresAtMs: now() + 600_000 });
  }

  const membership = (orgId: string): { org: OrgState; role: Role } => {
    // Organization IDs are UUIDs whose hexadecimal letters the production API
    // accepts in any case; the mock stores them in lowercase.
    const org = orgs.get(orgId.toLowerCase());
    const m = org?.members.find((x) => x.member.userId === userId)?.member;
    if (org === undefined || m === undefined) {
      throw new ConnectError("organization not found", Code.NotFound);
    }
    return { org, role: m.role };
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
  const withRole = (org: OrgState, role: Role) =>
    create(OrganizationSchema, { ...org.organization, callerRole: role });
  const audit = (
    org: OrgState,
    action: AuditAction,
    targetKind: AuditTargetKind,
    targetId: string,
    subjectUserId = "",
    createTime = ts(),
    actorUserId = userId,
  ) => {
    org.audit.unshift(
      create(AuditEventSchema, {
        auditEventId: uuidV7(),
        organizationId: org.organization.organizationId,
        action,
        actorUserId,
        targetKind,
        targetId,
        subjectUserId,
        createTime,
      }),
    );
  };
  const revokeInvitation = (
    org: OrgState,
    invitation: Invitation,
    revokedAt: Timestamp,
  ) => {
    invitation.state = InvitationState.REVOKED;
    audit(
      org,
      AuditAction.INVITATION_REVOKED,
      AuditTargetKind.INVITATION,
      invitation.invitationId,
      undefined,
      revokedAt,
    );
  };
  const revokeInvitationsByCreator = (org: OrgState, creatorId: string) => {
    const at = now();
    const revokedAt = timestampFromMs(at);
    for (const invitation of org.invitations) {
      if (
        invitation.createdByUserId === creatorId &&
        isEligibleInvitation(invitation, at)
      ) {
        revokeInvitation(org, invitation, revokedAt);
      }
    }
  };
  const revokePersonalKey = (org: OrgState, key: PersonalApiKey) => {
    if (key.state === ApiKeyState.REVOKED) return;
    const revokedAt = ts();
    key.state = ApiKeyState.REVOKED;
    key.revokedAt = revokedAt;
    audit(
      org,
      AuditAction.API_KEY_REVOKED,
      AuditTargetKind.API_KEY,
      key.apiKeyId,
      key.userId,
      revokedAt,
    );
  };
  // Wake the queue streams of an organization after its members changed, so
  // that a stream whose membership ended stops instead of waiting for its
  // next timer tick.
  const wakeWatchers = (org: OrgState) => {
    for (const w of watchers.get(org.organization.organizationId) ?? [])
      w(undefined);
  };
  const publish = (
    org: OrgState,
    event: MessageInitShape<typeof WatchQueueResponseSchema>,
  ) => {
    for (const w of watchers.get(org.organization.organizationId) ?? [])
      w(event);
  };
  const secret = (prefix: string) =>
    `${prefix}_${Array.from(crypto.getRandomValues(new Uint8Array(24)), (b) =>
      b.toString(16).padStart(2, "0"),
    ).join("")}`;
  const findProfile = (org: OrgState, id: string) => {
    const p = org.profiles.find((x) => x.runnerProfileId === id);
    if (p === undefined)
      throw new ConnectError("runner profile not found", Code.NotFound);
    return p;
  };
  const findIntegration = (org: OrgState, id: string) => {
    const i = org.integrations.find((x) => x.agentIntegrationId === id);
    if (i === undefined)
      throw new ConnectError("agent integration not found", Code.NotFound);
    return i;
  };
  const findInstallation = (org: OrgState, id: string) => {
    const i = org.installations.find((x) => x.installationId === id);
    if (i === undefined)
      throw new ConnectError("installation not found", Code.NotFound);
    return i;
  };
  const endRequest = (
    org: OrgState,
    r: Request,
    state: RequestState,
    reason: RequestEndReason,
  ) => {
    r.state = state;
    r.endReason = reason;
    r.endedAt = ts();
    const session = org.devSessions.find((s) => s.devSessionId === r.requestId);
    if (session !== undefined) {
      session.state = state;
      session.endReason = reason;
      session.endedAt = r.endedAt;
      session.resumeQueuedAt = undefined;
      session.deviceState = DeviceState.UNSPECIFIED;
    }
    publish(org, { event: { case: "request", value: r } });
  };
  // The dev sessions whose pause or resume is in progress, with the number of
  // reads that still show the state in between.
  const settlingPauses = new Map<string, number>();
  const ownedDevSession = (org: OrgState, id: string, verb: string) => {
    const s = org.devSessions.find((x) => x.devSessionId === id);
    if (s === undefined)
      throw new ConnectError("dev session not found", Code.NotFound);
    if (s.ownerUserId !== userId)
      throw new ConnectError(
        `only the session owner can ${verb} a dev session`,
        Code.PermissionDenied,
      );
    return s;
  };
  const setDevSessionState = (
    org: OrgState,
    s: DevSession,
    state: RequestState,
  ) => {
    s.state = state;
    if (state === RequestState.PAUSED) s.pausedAt = ts();
    if (PAUSE_TRANSITION_STATES.has(state)) {
      settlingPauses.set(s.devSessionId, 1);
    } else {
      settlingPauses.delete(s.devSessionId);
      s.resumeQueuedAt = undefined;
    }
    const r = org.requests.find((x) => x.requestId === s.devSessionId);
    if (r === undefined) return;
    r.state = state;
    publish(org, { event: { case: "request", value: r } });
  };
  /** Finishes each pause and resume after one read showed it in progress. */
  const settlePauses = (org: OrgState) => {
    for (const s of org.devSessions) {
      const reads = settlingPauses.get(s.devSessionId);
      if (reads === undefined) continue;
      if (!PAUSE_TRANSITION_STATES.has(s.state)) {
        settlingPauses.delete(s.devSessionId);
      } else if (reads > 0) {
        settlingPauses.set(s.devSessionId, reads - 1);
      } else {
        setDevSessionState(
          org,
          s,
          s.state === RequestState.PAUSING
            ? RequestState.PAUSED
            : RequestState.RUNNING,
        );
      }
    }
  };
  const auditPause = (org: OrgState, s: DevSession, action: AuditAction) =>
    audit(
      org,
      action,
      AuditTargetKind.DEV_SESSION,
      s.devSessionId,
      s.ownerUserId,
    );
  const endRunner = (org: OrgState, r: Runner, reason: RunnerEndReason) => {
    r.state = RunnerState.DELETED;
    r.endReason = reason;
    r.endedAt = ts();
    publish(org, { event: { case: "runner", value: r } });
  };
  const credentialStates = (
    vendor: AgentVendor,
    req: Pick<CreateAgentIntegrationRequest, "credentials">,
    previous?: AgentIntegration["credentials"],
  ): AgentIntegration["credentials"] => {
    const c = req.credentials;
    if (c.case === undefined) {
      throw new ConnectError("credentials are required", Code.InvalidArgument);
    }
    if (c.case !== VENDOR_CREDENTIAL_CASE[vendor]) {
      throw new ConnectError(
        "credentials do not match the vendor",
        Code.InvalidArgument,
      );
    }
    const supplied: [AgentCredential, string][] = [];
    switch (c.case) {
      case "cursorCredentials":
        supplied.push([
          AgentCredential.SERVICE_ACCOUNT_API_KEY,
          c.value.serviceAccountApiKey,
        ]);
        break;
      case "openaiCodexCredentials":
        supplied.push(
          [AgentCredential.ENVIRONMENT_KEY, c.value.environmentKey],
          [AgentCredential.WEBHOOK_SECRET, c.value.webhookSecret],
          [AgentCredential.API_KEY, c.value.apiKey],
        );
        break;
      case "devinCredentials":
        supplied.push(
          [AgentCredential.API_TOKEN, c.value.apiToken],
          [AgentCredential.OUTPOST_TOKEN, c.value.outpostToken],
        );
        break;
    }
    if (previous !== undefined && supplied.every(([, value]) => value === "")) {
      throw new ConnectError(
        "invalid credentials: set at least one credential to replace",
        Code.InvalidArgument,
      );
    }
    const states: AgentIntegration["credentials"] = supplied.map(
      ([credential, value]) => {
        const old = previous?.find((p) => p.credential === credential);
        if (value !== "") {
          return {
            $typeName: "delino.sandrun.v1.AgentCredentialState",
            credential,
            credentialSet: true,
            credentialSetAt: ts(),
          };
        }
        if (old === undefined || !old.credentialSet) {
          throw new ConnectError(
            "every credential of the vendor is required",
            Code.InvalidArgument,
          );
        }
        return old;
      },
    );
    // Like the control plane, check the value after the required credentials.
    if (c.case === "openaiCodexCredentials") {
      requireValidWebhookSecret(c.value.webhookSecret);
    }
    return states;
  };

  keepLeadingByteOrderMark();
  return createRouterTransport((router) => {
    router.service(OrganizationService, {
      createOrganization(req) {
        const name = trimDisplayName(req.name);
        requireValidDisplayName(name, ORGANIZATION_NAME_LIMIT);
        const id = uuidV7();
        const org = emptyOrg(id, name);
        // Production records the owner with the organization's creation instant.
        org.members.push(
          newMembership(
            id,
            userId,
            Role.OWNER,
            "Mina Kim",
            org.organization.createTime,
          ),
        );
        orgs.set(id, org);
        audit(
          org,
          AuditAction.ORGANIZATION_CREATED,
          AuditTargetKind.ORGANIZATION,
          id,
        );
        return { organization: withRole(org, Role.OWNER) };
      },
      getOrganization(req) {
        const { org, role } = membership(req.organizationId);
        return { organization: withRole(org, role) };
      },
      listOrganizations(req) {
        const mine = [...orgs.values()].flatMap((org) => {
          const m = org.members.find((x) => x.member.userId === userId)?.member;
          return m === undefined ? [] : [withRole(org, m.role)];
        });
        const p = idCursorPage(mine, req, (o) => o.organizationId);
        return { organizations: p.items, nextPageToken: p.nextPageToken };
      },
      deleteOrganization(req) {
        const { org, role } = membership(req.organizationId);
        requireOwner(role);
        orgs.delete(org.organization.organizationId);
        wakeWatchers(org);
        return {};
      },
      transferOwnership(req) {
        const { org, role } = membership(req.organizationId);
        requireOwner(role);
        requireMembershipTargetUserId(req.userId);
        if (req.userId === userId) {
          throw new ConnectError(
            "invalid user_id: the caller is already the owner",
            Code.InvalidArgument,
          );
        }
        // User IDs match exactly, so a wrong-case ID is not a member.
        const target = org.members.find((m) => m.member.userId === req.userId);
        if (target === undefined)
          throw new ConnectError("member not found", Code.NotFound);
        target.member.role = Role.OWNER;
        org.members.find((m) => m.member.userId === userId)!.member.role =
          Role.ADMIN;
        audit(
          org,
          AuditAction.OWNERSHIP_TRANSFERRED,
          AuditTargetKind.MEMBERSHIP,
          target.membershipId,
          req.userId,
        );
        return {};
      },
      updateOrganizationSettings(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const paths = req.updateMask?.paths;
        if (!paths?.length) {
          throw new ConnectError(
            "invalid update_mask: must name at least one path",
            Code.InvalidArgument,
          );
        }
        for (const path of paths) {
          if (path !== "max_dev_sessions_per_user") {
            throw new ConnectError(
              `invalid update_mask: unknown path ${JSON.stringify(path)}`,
              Code.InvalidArgument,
            );
          }
        }
        const value = req.settings?.maxDevSessionsPerUser;
        if (value !== undefined && value <= 0) {
          throw new ConnectError(
            "invalid settings.max_dev_sessions_per_user: must be greater than zero, or unset for no limit",
            Code.InvalidArgument,
          );
        }
        if (value !== org.organization.settings?.maxDevSessionsPerUser) {
          org.organization.settings = create(OrganizationSettingsSchema, {
            maxDevSessionsPerUser: value,
          });
          org.organization.settingsRevision += 1n;
          audit(
            org,
            AuditAction.ORGANIZATION_SETTINGS_CHANGED,
            AuditTargetKind.ORGANIZATION,
            org.organization.organizationId,
          );
        }
        return { organization: withRole(org, role) };
      },
    });

    router.service(MemberService, {
      createInvitation(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        if (req.role !== Role.ADMIN && req.role !== Role.MEMBER)
          throw new ConnectError(
            "role must be ADMIN or MEMBER",
            Code.InvalidArgument,
          );
        const value =
          options.createCredentialSecret?.("invitation") ?? secret("sri");
        // Read the clock once so createTime and expireTime come from one instant.
        const createdAtMs = now();
        const invitation = Object.assign(
          create(InvitationSchema, {
            invitationId: uuidV7(),
            organizationId: org.organization.organizationId,
            role: req.role,
            state: InvitationState.PENDING,
            createdByUserId: userId,
            createTime: timestampFromMs(createdAtMs),
            expireTime: timestampFromMs(createdAtMs + 7 * 86400 * 1000),
            secretPrefix: value.slice(0, 8),
          }),
          { secret: value },
        );
        org.invitations.push(invitation);
        audit(
          org,
          AuditAction.INVITATION_CREATED,
          AuditTargetKind.INVITATION,
          invitation.invitationId,
        );
        const { secret: _secret, ...rest } = invitation;
        return { invitation: rest, invitationSecret: value };
      },
      listInvitations(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const at = now();
        const eligible = org.invitations.filter((i) =>
          isEligibleInvitation(i, at),
        );
        const p = idCursorPage(eligible, req, (i) => i.invitationId);
        return {
          invitations: p.items.map(({ secret: _s, ...rest }) => rest),
          nextPageToken: p.nextPageToken,
        };
      },
      revokeInvitation(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const i = org.invitations.find(
          (x) => x.invitationId === req.invitationId,
        );
        if (i === undefined)
          throw new ConnectError("invitation not found", Code.NotFound);
        const at = now();
        if (!isEligibleInvitation(i, at))
          throw new ConnectError(
            "only a pending invitation can be revoked",
            Code.FailedPrecondition,
          );
        revokeInvitation(org, i, timestampFromMs(at));
        const { secret: _s, ...rest } = i;
        return { invitation: rest };
      },
      acceptInvitation(req, context) {
        const acceptorId = options.invitationAcceptor?.(context) ?? userId;
        const at = now();
        for (const org of orgs.values()) {
          const i = org.invitations.find(
            (x) =>
              x.secret === req.invitationSecret && isEligibleInvitation(x, at),
          );
          if (i === undefined) continue;
          if (org.members.some((m) => m.member.userId === acceptorId))
            throw new ConnectError(
              "you are already a member",
              Code.AlreadyExists,
            );
          i.state = InvitationState.ACCEPTED;
          const joinTime = timestampFromMs(at);
          const joined = newMembership(
            org.organization.organizationId,
            acceptorId,
            i.role,
            "Mina Kim",
            joinTime,
          );
          org.members.push(joined);
          audit(
            org,
            AuditAction.MEMBER_JOINED,
            AuditTargetKind.MEMBERSHIP,
            joined.membershipId,
            acceptorId,
            joinTime,
            acceptorId,
          );
          return { organization: withRole(org, i.role), member: joined.member };
        }
        throw new ConnectError(
          "invitation not found or no longer valid",
          Code.NotFound,
        );
      },
      listMembers(req) {
        const { org } = membership(req.organizationId);
        // A full page can be followed by an empty terminal page.
        const { items, nextPageToken } = idCursorPage(
          org.members,
          req,
          (m) => m.membershipId,
        );
        if (
          org.organization.organizationId === MOCK_IDS.acme &&
          req.pageToken !== "" &&
          failAcmeContinuation
        ) {
          // Let the browser fixture exercise the manual retry of a later page.
          failAcmeContinuation = false;
          throw new ConnectError("mock member page failure", Code.Internal);
        }
        return { members: items.map(({ member }) => member), nextPageToken };
      },
      updateMemberRole(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireMembershipTargetUserId(req.userId);
        const target = org.members.find((x) => x.member.userId === req.userId);
        if (target === undefined)
          throw new ConnectError("member not found", Code.NotFound);
        const { member: m, membershipId } = target;
        if (m.role === Role.OWNER)
          throw new ConnectError(
            "cannot change this role",
            Code.PermissionDenied,
          );
        if (req.role !== Role.ADMIN && req.role !== Role.MEMBER)
          throw new ConnectError(
            "role must be ADMIN or MEMBER",
            Code.InvalidArgument,
          );
        if (
          can(m.role, Permission.ManageMembers) &&
          !can(req.role, Permission.ManageMembers)
        ) {
          revokeInvitationsByCreator(org, m.userId);
        }
        // Like the API, record an audit event only when the role changes. The
        // invitation revocation above already needs a role change, because it
        // requires the role to lose member-management permission.
        if (m.role !== req.role) {
          m.role = req.role;
          audit(
            org,
            AuditAction.MEMBER_ROLE_CHANGED,
            AuditTargetKind.MEMBERSHIP,
            membershipId,
            m.userId,
          );
        }
        return { member: m };
      },
      removeMember(req) {
        const { org, role } = membership(req.organizationId);
        // A self-removal is a leave, which any member may do; the API
        // authorizes it before it validates the target.
        const leaving = req.userId !== "" && req.userId === userId;
        if (leaving) {
          if (role === Role.OWNER)
            throw new ConnectError(
              "the owner must transfer ownership before leaving",
              Code.FailedPrecondition,
            );
        } else {
          requireAdmin(role);
        }
        requireMembershipTargetUserId(req.userId);
        const target = org.members.find((x) => x.member.userId === req.userId);
        if (target === undefined)
          throw new ConnectError("member not found", Code.NotFound);
        const { member: m, membershipId } = target;
        if (m.role === Role.OWNER)
          throw new ConnectError(
            "the owner cannot be removed",
            Code.PermissionDenied,
          );
        revokeInvitationsByCreator(org, m.userId);
        org.members = org.members.filter((x) => x.member.userId !== req.userId);
        wakeWatchers(org);
        for (const key of org.apiKeys) {
          if (key.userId === m.userId) revokePersonalKey(org, key);
        }
        for (const r of org.requests) {
          if (r.kind !== WorkloadKind.DEV_SESSION || r.ownerUserId !== m.userId)
            continue;
          if (r.state === RequestState.QUEUED) {
            endRequest(
              org,
              r,
              RequestState.CANCELED,
              RequestEndReason.MEMBER_REMOVED,
            );
          } else if (!TERMINAL_REQUEST_STATES.has(r.state)) {
            // The control plane deletes the sandbox of a started session, so
            // the session ends and its open runner is deleted with it.
            const session = org.devSessions.find(
              (s) => s.devSessionId === r.requestId,
            );
            const runnerId = r.runnerId || session?.runnerId;
            const runner = runnerId
              ? org.runners.find(
                  (x) =>
                    x.runnerId === runnerId && OPEN_RUNNER_STATES.has(x.state),
                )
              : undefined;
            endRequest(
              org,
              r,
              RequestState.ENDED,
              RequestEndReason.MEMBER_REMOVED,
            );
            if (runner !== undefined)
              endRunner(org, runner, RunnerEndReason.DELETED_BY_USER);
          }
        }
        // Dev sessions seeded through workFixtures need no paired request.
        // The loop above cannot reach them, so end them here by the same
        // rules. A session that has a paired request is already handled above.
        for (const s of org.devSessions) {
          if (
            s.ownerUserId !== m.userId ||
            TERMINAL_REQUEST_STATES.has(s.state) ||
            org.requests.some((r) => r.requestId === s.devSessionId)
          )
            continue;
          const queued = s.state === RequestState.QUEUED;
          const runner = s.runnerId
            ? org.runners.find(
                (x) =>
                  x.runnerId === s.runnerId && OPEN_RUNNER_STATES.has(x.state),
              )
            : undefined;
          s.state = queued ? RequestState.CANCELED : RequestState.ENDED;
          s.endReason = RequestEndReason.MEMBER_REMOVED;
          s.endedAt = ts();
          if (runner !== undefined)
            endRunner(org, runner, RunnerEndReason.DELETED_BY_USER);
        }
        audit(
          org,
          AuditAction.MEMBER_REMOVED,
          AuditTargetKind.MEMBERSHIP,
          membershipId,
          m.userId,
        );
        return {};
      },
    });

    function requireExpectedOwnSandLink(
      expected: string | undefined,
      link: OwnSandLink | undefined,
    ) {
      if (expected === undefined) return;
      const expectedId = expected.toLowerCase();
      if (!isUuidV7(expectedId))
        throw new ConnectError(
          "invalid expected_ownsand_link_id: must be a UUID v7",
          Code.InvalidArgument,
        );
      if (link?.ownsandLinkId !== expectedId)
        throw new ConnectError(
          "the OwnSand link changed; refresh and try again",
          Code.FailedPrecondition,
        );
    }

    router.service(OwnSandLinkService, {
      setOwnSandLink(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        if (req.ownsandOrganizationId === "" || req.ownsandApiKey === "")
          throw new ConnectError(
            "ownsand_organization_id and ownsand_api_key are required",
            Code.InvalidArgument,
          );
        // The control plane stores the canonical lowercase form of a valid
        // UUID v7. Other values pass through so non-UUID fixture IDs still work.
        const lowered = req.ownsandOrganizationId.toLowerCase();
        const ownsandOrganizationId = isUuidV7(lowered)
          ? lowered
          : req.ownsandOrganizationId;
        if (!req.ownsandApiKey.startsWith("osk_"))
          throw new ConnectError(
            "OwnSand rejected the API key",
            Code.InvalidArgument,
          );
        if (req.createOnly) {
          if (req.expectedOwnsandLinkId !== undefined)
            throw new ConnectError(
              "create_only cannot be combined with expected_ownsand_link_id",
              Code.InvalidArgument,
            );
          // Like the control plane, a competing link stays unchanged and
          // writes no audit event.
          if (org.link !== undefined)
            throw new ConnectError(
              "the organization already has an OwnSand link; replace its key instead",
              Code.FailedPrecondition,
              undefined,
              [{ desc: OwnSandLinkAlreadyExistsSchema, value: {} }],
            );
        }
        requireExpectedOwnSandLink(req.expectedOwnsandLinkId, org.link);
        if (
          org.link !== undefined &&
          org.link.ownsandOrganizationId !== ownsandOrganizationId
        )
          throw new ConnectError(
            "remove the link before you link another OwnSand organization",
            Code.FailedPrecondition,
          );
        for (const other of orgs.values()) {
          if (
            other !== org &&
            other.link?.ownsandOrganizationId === ownsandOrganizationId
          )
            throw new ConnectError(
              "another SandRun organization links this OwnSand organization",
              Code.AlreadyExists,
            );
        }
        org.link = create(OwnSandLinkSchema, {
          organizationId: org.organization.organizationId,
          ownsandOrganizationId,
          state: OwnSandLinkState.ACTIVE,
          credentialSet: true,
          credentialSetAt: ts(),
          ownsandLinkId: org.link?.ownsandLinkId ?? uuidV7(),
          createTime: org.link?.createTime ?? ts(),
        });
        audit(
          org,
          AuditAction.OWNSAND_LINK_SET,
          AuditTargetKind.OWNSAND_LINK,
          org.link.ownsandLinkId,
        );
        return { link: org.link };
      },
      getOwnSandLink(req) {
        const { org } = membership(req.organizationId);
        return { link: org.link };
      },
      removeOwnSandLink(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        requireExpectedOwnSandLink(req.expectedOwnsandLinkId, org.link);
        if (org.link === undefined)
          throw new ConnectError("OwnSand link not found", Code.NotFound);
        const { ownsandLinkId } = org.link;
        const requestsOnNewlyDeletedRunners = new Set<string>();
        for (const runner of org.runners) {
          if (TERMINAL_RUNNER_STATES.has(runner.state)) continue;
          const alreadyDeleting = runner.state === RunnerState.DELETING;
          // Finishing an existing deletion does not apply the runner-specific request outcome again.
          if (!alreadyDeleting && runner.requestId !== "") {
            requestsOnNewlyDeletedRunners.add(runner.requestId);
          }
          endRunner(
            org,
            runner,
            alreadyDeleting ? runner.endReason : RunnerEndReason.CLEAN_UP,
          );
        }
        for (const r of org.requests) {
          if (r.state === RequestState.QUEUED) {
            endRequest(
              org,
              r,
              RequestState.CANCELED,
              RequestEndReason.INTEGRATION_REMOVED,
            );
          } else if (!TERMINAL_REQUEST_STATES.has(r.state)) {
            const runnerDeleted = requestsOnNewlyDeletedRunners.has(
              r.requestId,
            );
            if (runnerDeleted && r.kind === WorkloadKind.DEV_SESSION) {
              endRequest(
                org,
                r,
                RequestState.ENDED,
                RequestEndReason.SESSION_DELETED,
              );
            } else {
              endRequest(
                org,
                r,
                RequestState.FAILED,
                runnerDeleted && r.kind === WorkloadKind.AGENT_SESSION
                  ? RequestEndReason.RUNNER_LOST
                  : RequestEndReason.INTEGRATION_REMOVED,
              );
            }
          }
        }
        org.link = undefined;
        audit(
          org,
          AuditAction.OWNSAND_LINK_REMOVED,
          AuditTargetKind.OWNSAND_LINK,
          ownsandLinkId,
        );
        return {};
      },
    });

    router.service(GitHubService, {
      createGitHubInstallUrl(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const state = secret("state");
        const expiresAtMs = now() + 600_000;
        // Store the canonical ID so either spelling of the organization can
        // redeem the state.
        issuedStates.set(state, {
          organizationId: org.organization.organizationId,
          expiresAtMs,
        });
        return {
          url: `https://github.com/apps/sandrun/installations/new?state=${encodeURIComponent(state)}`,
          expireTime: timestampFromMs(expiresAtMs),
        };
      },
      linkGitHubInstallation(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        if (req.code === "" || req.state === "")
          throw new ConnectError(
            "code and state are required",
            Code.InvalidArgument,
          );
        // Like the control plane, reject malformed callback values before the
        // state lookup so an invalid request never consumes an issued state.
        if (req.githubInstallationId <= 0n)
          throw new ConnectError(
            "invalid github_installation_id: must be positive",
            Code.InvalidArgument,
          );
        if (new TextEncoder().encode(req.code).length > MAX_CALLBACK_CODE_BYTES)
          throw new ConnectError(
            "invalid code: must be the code of the GitHub callback",
            Code.InvalidArgument,
          );
        // The development server and the e2e suite can use the fixed
        // "mock-state" fixture. Issued states are single-use. Like the
        // control plane, every rejected state fails with invalid_argument and
        // stays unconsumed; only the issuer who can still manage integrations
        // receives the typed organization-mismatch detail.
        const issued = issuedStates.get(req.state);
        if (req.state !== "mock-state") {
          const invalidState =
            "the installation state is not valid or has expired";
          if (issued === undefined || now() >= issued.expiresAtMs) {
            throw new ConnectError(invalidState, Code.InvalidArgument);
          }
          if (issued.organizationId !== org.organization.organizationId) {
            const issuerRole = orgs
              .get(issued.organizationId)
              ?.members.find((x) => x.member.userId === userId)?.member.role;
            if (can(issuerRole, Permission.ManageIntegrations)) {
              throw new ConnectError(
                invalidState,
                Code.InvalidArgument,
                undefined,
                [{ desc: GitHubInstallOrganizationMismatchSchema, value: {} }],
              );
            }
            throw new ConnectError(invalidState, Code.InvalidArgument);
          }
        }
        issuedStates.delete(req.state);
        for (const linkedOrg of orgs.values()) {
          if (
            linkedOrg.installations.some(
              (i) => i.githubInstallationId === req.githubInstallationId,
            )
          )
            throw new ConnectError(
              "the installation is already linked",
              Code.AlreadyExists,
            );
        }
        const installation = create(GitHubInstallationSchema, {
          installationId: uuidV7(),
          organizationId: org.organization.organizationId,
          githubInstallationId: req.githubInstallationId,
          githubAccountLogin: `github-org-${req.githubInstallationId}`,
          githubAccountId: mockGitHubAccountId(req.githubInstallationId),
          state: GitHubInstallationState.ACTIVE,
          githubRunnerGroupId: 1n,
          runnerGroupName: "Default",
          createTime: ts(),
        });
        org.installations.push(installation);
        audit(
          org,
          AuditAction.GITHUB_INSTALLATION_LINKED,
          AuditTargetKind.GITHUB_INSTALLATION,
          installation.installationId,
        );
        return { installation };
      },
      listGitHubInstallations(req) {
        const { org } = membership(req.organizationId);
        const p = page(org.installations, req);
        return { installations: p.items, nextPageToken: p.nextPageToken };
      },
      listGitHubRunnerGroups(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        findInstallation(org, req.installationId);
        return {
          runnerGroups: [
            {
              githubRunnerGroupId: 1n,
              name: "Default",
              visibility: "all",
              isDefault: true,
            },
            {
              githubRunnerGroupId: 7n,
              name: "sandrun-private",
              visibility: "selected",
              isDefault: false,
            },
          ],
        };
      },
      updateGitHubInstallation(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const i = findInstallation(org, req.installationId);
        const name =
          req.githubRunnerGroupId === 1n
            ? "Default"
            : req.githubRunnerGroupId === 7n
              ? "sandrun-private"
              : undefined;
        if (name === undefined)
          throw new ConnectError("runner group not found", Code.NotFound);
        i.githubRunnerGroupId = req.githubRunnerGroupId;
        i.runnerGroupName = name;
        audit(
          org,
          AuditAction.GITHUB_INSTALLATION_UPDATED,
          AuditTargetKind.GITHUB_INSTALLATION,
          i.installationId,
        );
        return { installation: i };
      },
      unlinkGitHubInstallation(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const i = findInstallation(org, req.installationId);
        org.installations = org.installations.filter((x) => x !== i);
        for (const r of org.requests) {
          if (r.githubJob?.githubInstallationId !== i.githubInstallationId)
            continue;
          if (r.state === RequestState.QUEUED) {
            endRequest(
              org,
              r,
              RequestState.CANCELED,
              RequestEndReason.INTEGRATION_REMOVED,
            );
          } else if (!TERMINAL_REQUEST_STATES.has(r.state)) {
            endRequest(
              org,
              r,
              RequestState.ENDED,
              RequestEndReason.INTEGRATION_REMOVED,
            );
          }
        }
        for (const r of org.runners) {
          if (
            r.kind === WorkloadKind.GITHUB_JOB &&
            r.githubInstallationId === i.githubInstallationId &&
            r.requestId === "" &&
            IDLE_GITHUB_RUNNER_STATES.has(r.state)
          ) {
            endRunner(org, r, RunnerEndReason.CLEAN_UP);
          }
        }
        audit(
          org,
          AuditAction.GITHUB_INSTALLATION_UNLINKED,
          AuditTargetKind.GITHUB_INSTALLATION,
          i.installationId,
        );
        return {};
      },
    });

    router.service(AgentIntegrationService, {
      createAgentIntegration(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const name = trimDisplayName(req.name);
        requireValidDisplayName(name, AGENT_INTEGRATION_NAME_LIMIT);
        if (org.integrations.some((i) => i.name === name))
          throw new ConnectError(
            "an agent integration with this name exists",
            Code.AlreadyExists,
          );
        if (
          req.vendor === AgentVendor.UNSPECIFIED ||
          req.vendor === AgentVendor.CLAUDE_CODE
        )
          throw new ConnectError(
            "invalid vendor: must be one of CURSOR, OPENAI_CODEX and DEVIN",
            Code.InvalidArgument,
          );
        // Mirror the production service: settings must be present and match
        // the vendor (an explicit empty OpenAI Codex member is valid).
        if (
          req.settings.case === undefined ||
          req.settings.case !== VENDOR_SETTINGS_CASE[req.vendor]
        )
          throw new ConnectError(
            `invalid settings: must be the settings of ${AgentVendor[req.vendor]}`,
            Code.InvalidArgument,
          );
        requireValidCursorPoolName(req.settings);
        requireValidDevinOutpostName(req.settings);
        const id = uuidV7();
        const integration = create(AgentIntegrationSchema, {
          agentIntegrationId: id,
          organizationId: org.organization.organizationId,
          vendor: req.vendor,
          name,
          settings: req.settings,
          credentials: credentialStates(req.vendor, req),
          webhookUrl:
            req.vendor === AgentVendor.OPENAI_CODEX
              ? `${MOCK_API_ORIGIN}/webhooks/openai/${id}`
              : "",
          createTime: ts(),
          updateTime: ts(),
        });
        org.integrations.push(integration);
        audit(
          org,
          AuditAction.AGENT_INTEGRATION_CREATED,
          AuditTargetKind.AGENT_INTEGRATION,
          id,
        );
        return { integration };
      },
      getAgentIntegration(req) {
        const { org } = membership(req.organizationId);
        return { integration: findIntegration(org, req.agentIntegrationId) };
      },
      listAgentIntegrations(req) {
        const { org } = membership(req.organizationId);
        const p = page(org.integrations, {
          pageToken: req.pageToken,
          pageSize:
            req.pageSize === 200
              ? (options.agentIntegrationPageSize ?? req.pageSize)
              : req.pageSize,
        });
        return { integrations: p.items, nextPageToken: p.nextPageToken };
      },
      updateAgentIntegration(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const paths = req.updateMask?.paths;
        if (!paths?.length) {
          throw new ConnectError(
            "invalid update_mask: must name at least one path",
            Code.InvalidArgument,
          );
        }
        const i = findIntegration(org, req.agentIntegrationId);
        if (i.vendor === AgentVendor.CLAUDE_CODE) {
          throw new ConnectError(
            "SandRun no longer runs Claude Code sessions; delete this agent integration",
            Code.FailedPrecondition,
          );
        }
        let updateName = false;
        let updateSettings = false;
        let replaceCredentials = false;
        for (const path of paths) {
          switch (path) {
            case "name":
              updateName = true;
              break;
            case "settings":
              updateSettings = true;
              break;
            case "credentials":
              replaceCredentials = true;
              break;
            default: {
              const field = UpdateAgentIntegrationRequestSchema.fields.find(
                (field) => field.name === path,
              );
              const group = field?.oneof?.localName;
              if (
                field === undefined ||
                (group !== "settings" && group !== "credentials")
              ) {
                throw new ConnectError(
                  `invalid update_mask: unknown path ${JSON.stringify(path)}`,
                  Code.InvalidArgument,
                );
              }
              if (req[group].case !== field.localName) {
                throw new ConnectError(
                  `invalid update_mask: path ${JSON.stringify(path)} must match the request ${group}`,
                  Code.InvalidArgument,
                );
              }
              if (group === "settings") updateSettings = true;
              else replaceCredentials = true;
            }
          }
        }
        let name = i.name;
        if (updateName) {
          name = trimDisplayName(req.name);
          requireValidDisplayName(name, AGENT_INTEGRATION_NAME_LIMIT);
          if (
            org.integrations.some((other) => other !== i && other.name === name)
          )
            throw new ConnectError(
              "an agent integration with this name exists",
              Code.AlreadyExists,
            );
        }
        if (
          updateSettings &&
          (req.settings.case === undefined ||
            req.settings.case !== VENDOR_SETTINGS_CASE[i.vendor])
        ) {
          throw new ConnectError(
            `invalid settings: must be the settings of ${AgentVendor[i.vendor]}`,
            Code.InvalidArgument,
          );
        }
        if (updateSettings) {
          requireValidCursorPoolName(req.settings);
          requireValidDevinOutpostName(req.settings);
        }
        const settings = updateSettings ? req.settings : i.settings;
        const credentials = replaceCredentials
          ? credentialStates(i.vendor, req, i.credentials)
          : i.credentials;

        Object.assign(i, { name, settings, credentials });
        if (replaceCredentials) {
          audit(
            org,
            AuditAction.AGENT_INTEGRATION_CREDENTIALS_REPLACED,
            AuditTargetKind.AGENT_INTEGRATION,
            i.agentIntegrationId,
          );
        }
        i.updateTime = ts();
        if (updateName || updateSettings) {
          audit(
            org,
            AuditAction.AGENT_INTEGRATION_UPDATED,
            AuditTargetKind.AGENT_INTEGRATION,
            i.agentIntegrationId,
          );
        }
        return { integration: i };
      },
      deleteAgentIntegration(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const i = findIntegration(org, req.agentIntegrationId);
        if (
          org.profiles.some(
            (p) => p.agentIntegrationId === i.agentIntegrationId,
          )
        )
          throw new ConnectError(
            "a runner profile names this integration; delete the profile first",
            Code.FailedPrecondition,
          );
        org.integrations = org.integrations.filter((x) => x !== i);
        audit(
          org,
          AuditAction.AGENT_INTEGRATION_DELETED,
          AuditTargetKind.AGENT_INTEGRATION,
          i.agentIntegrationId,
        );
        return {};
      },
    });

    router.service(RunnerProfileService, {
      createRunnerProfile(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const input = req.profile;
        if (input === undefined)
          throw new ConnectError("profile is required", Code.InvalidArgument);
        const priority =
          input.priority === Priority.UNSPECIFIED
            ? input.workloadKind === WorkloadKind.GITHUB_JOB
              ? Priority.HIGH
              : Priority.NORMAL
            : input.priority;
        const source = validateProfile(
          { ...input, priority },
          (id) => findIntegration(org, id).vendor,
        );
        if (org.profiles.some((p) => p.name === input.name))
          throw new ConnectError(
            "a runner profile with this name exists",
            Code.AlreadyExists,
          );
        if (input.workloadKind === WorkloadKind.AGENT_SESSION)
          findIntegration(org, input.agentIntegrationId);
        const p = profile(org.organization.organizationId, {
          ...input,
          source,
          runnerProfileId: uuidV7(),
          priority,
          createTime: ts(),
          updateTime: ts(),
        });
        // profile() gives seeded profiles a default maximum lifetime. A created
        // profile without one has no maximum lifetime.
        p.maxTtl = input.maxTtl;
        org.profiles.push(p);
        audit(
          org,
          AuditAction.RUNNER_PROFILE_CREATED,
          AuditTargetKind.RUNNER_PROFILE,
          p.runnerProfileId,
        );
        return { profile: p };
      },
      getRunnerProfile(req) {
        const { org } = membership(req.organizationId);
        return { profile: findProfile(org, req.runnerProfileId) };
      },
      listRunnerProfiles(req) {
        const { org } = membership(req.organizationId);
        validateListFilter("workload_kind", WorkloadKindSchema, [
          req.workloadKind,
        ]);
        const items = org.profiles.filter(
          (p) =>
            req.workloadKind === WorkloadKind.UNSPECIFIED ||
            p.workloadKind === req.workloadKind,
        );
        const p = idCursorPage(items, req, (x) => x.runnerProfileId);
        return { profiles: p.items, nextPageToken: p.nextPageToken };
      },
      updateRunnerProfile(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const p = findProfile(org, req.runnerProfileId);
        const input = req.profile;
        const paths = req.updateMask?.paths ?? [];
        if (paths.length === 0)
          throw new ConnectError(
            "invalid update_mask: must name at least one path",
            Code.InvalidArgument,
          );
        if (input === undefined)
          throw new ConnectError("profile is required", Code.InvalidArgument);
        // Mirrors applyUpdate of sandrun-api: the guest OS that the update
        // would leave is checked before the mask is applied.
        checkGuestOs(paths.includes("guest_os") ? input.guestOs : p.guestOs);
        if (
          paths.includes("workload_kind") ||
          paths.includes("agent_integration_id")
        )
          throw new ConnectError(
            "workload_kind and agent_integration_id cannot change",
            Code.InvalidArgument,
          );
        const next = create(RunnerProfileSchema, { ...p });
        for (const path of paths) {
          switch (path) {
            case "name":
              next.name = input.name;
              break;
            case "workspace_path":
              next.workspacePath = input.workspacePath;
              break;
            case "guest_os":
              next.guestOs = input.guestOs;
              break;
            case "source":
            case "base_image":
            case "ownsand_template_id":
              // Validate and apply the source paths together below.
              break;
            case "resources":
              next.resources = input.resources;
              break;
            case "resources.vcpu_count":
              next.resources = {
                ...(next.resources ?? create(ResourcesSchema)),
                vcpuCount: input.resources?.vcpuCount ?? 0,
              };
              break;
            case "resources.memory_mib":
              next.resources = {
                ...(next.resources ?? create(ResourcesSchema)),
                memoryMib: input.resources?.memoryMib ?? 0n,
              };
              break;
            case "resources.disk_gib":
              next.resources = {
                ...(next.resources ?? create(ResourcesSchema)),
                diskGib: input.resources?.diskGib ?? 0n,
              };
              break;
            case "network_mode":
              next.networkMode = input.networkMode;
              break;
            case "idle_ttl":
              next.idleTtl = input.idleTtl;
              break;
            case "max_ttl":
              next.maxTtl = input.maxTtl;
              break;
            case "priority":
              next.priority = input.priority;
              break;
            case "max_queue_wait":
              next.maxQueueWait = input.maxQueueWait;
              break;
            case "warm_count":
              next.warmCount = input.warmCount;
              break;
            default:
              throw new ConnectError(
                `unknown mask path ${path}`,
                Code.InvalidArgument,
              );
          }
        }
        const updateBaseImage = paths.includes("base_image");
        const updateTemplate = paths.includes("ownsand_template_id");
        if (
          (updateBaseImage || updateTemplate) &&
          !(
            (updateBaseImage && input.source.case === "baseImage") ||
            (updateTemplate && input.source.case === "ownsandTemplateId")
          )
        )
          throw new ConnectError(
            "invalid update_mask: source must select a named oneof member",
            Code.InvalidArgument,
          );
        if (updateBaseImage || updateTemplate || paths.includes("source"))
          next.source = input.source;
        next.source = validateProfile(
          next,
          (id) => findIntegration(org, id).vendor,
        );
        if (
          org.profiles.some(
            (other) =>
              other.runnerProfileId !== p.runnerProfileId &&
              other.name === next.name,
          )
        )
          throw new ConnectError(
            "a runner profile with this name exists",
            Code.AlreadyExists,
          );
        if (next.workloadKind === WorkloadKind.GITHUB_JOB)
          next.githubLabel = `sandrun-${next.name}`;
        next.updateTime = ts();
        org.profiles = org.profiles.map((x) => (x === p ? next : x));
        audit(
          org,
          AuditAction.RUNNER_PROFILE_UPDATED,
          AuditTargetKind.RUNNER_PROFILE,
          p.runnerProfileId,
        );
        return { profile: next };
      },
      deleteRunnerProfile(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const p = findProfile(org, req.runnerProfileId);
        org.profiles = org.profiles.filter((x) => x !== p);
        for (const r of org.requests) {
          if (
            r.runnerProfileId === p.runnerProfileId &&
            r.state === RequestState.QUEUED
          )
            endRequest(
              org,
              r,
              RequestState.CANCELED,
              RequestEndReason.PROFILE_DELETED,
            );
        }
        for (const r of org.runners) {
          // A runner already in DELETING is included, bound or not, so that the
          // removal finishes its cleanup as the control plane does on a retry.
          const alreadyDeleting = r.state === RunnerState.DELETING;
          if (
            r.runnerProfileId === p.runnerProfileId &&
            (alreadyDeleting ||
              r.state === RunnerState.WAITING_FOR_WORK ||
              (r.requestId === "" &&
                (r.state === RunnerState.CREATING ||
                  r.state === RunnerState.PREPARING ||
                  r.state === RunnerState.WARM)))
          )
            // Finishing an existing deletion keeps its end reason.
            endRunner(
              org,
              r,
              alreadyDeleting ? r.endReason : RunnerEndReason.CLEAN_UP,
            );
        }
        audit(
          org,
          AuditAction.RUNNER_PROFILE_DELETED,
          AuditTargetKind.RUNNER_PROFILE,
          p.runnerProfileId,
        );
        return {};
      },
    });

    router.service(WorkService, {
      listRequests(req) {
        const { org } = membership(req.organizationId);
        validateListFilter("kind", WorkloadKindSchema, [req.kind]);
        validateListFilter("states", RequestStateSchema, req.states);
        const hasStateFilter = req.states.length > 0;
        const includeEnded = includesEnded(
          req.states,
          req.includeEnded,
          TERMINAL_REQUEST_STATES,
        );
        const active = org.requests
          .filter((r) => !TERMINAL_REQUEST_STATES.has(r.state))
          .sort(compareQueueOrder);
        const ended = includeEnded
          ? org.requests
              .filter((r) => TERMINAL_REQUEST_STATES.has(r.state))
              .sort(compareEndedOrder)
          : [];
        const runnerProfileId = normalizeRunnerProfileFilter(
          req.runnerProfileId,
        );
        const items = [...active, ...ended].filter(
          (r) =>
            (runnerProfileId === "" || r.runnerProfileId === runnerProfileId) &&
            (req.kind === WorkloadKind.UNSPECIFIED || r.kind === req.kind) &&
            (!hasStateFilter || req.states.includes(r.state)),
        );
        const mixed =
          !hasStateFilter ||
          req.states.some((state) => !TERMINAL_REQUEST_STATES.has(state));
        const p = !includeEnded
          ? activeRequestPage(items, req)
          : mixed
            ? mixedRequestPage(items, req)
            : page(items, req);
        return { requests: p.items, nextPageToken: p.nextPageToken };
      },
      getRequest(req) {
        const { org } = membership(req.organizationId);
        const r = org.requests.find((x) => x.requestId === req.requestId);
        if (r === undefined)
          throw new ConnectError("request not found", Code.NotFound);
        return { request: r };
      },
      cancelRequest(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const r = org.requests.find((x) => x.requestId === req.requestId);
        if (r === undefined)
          throw new ConnectError("request not found", Code.NotFound);
        if (r.state !== RequestState.QUEUED)
          throw new ConnectError(
            "only a queued request can be canceled",
            Code.FailedPrecondition,
          );
        // Mirror the server: a requeue increments the count, so a mismatch
        // means the confirmation targeted an earlier attempt.
        if (
          req.expectedStartAttempts !== undefined &&
          req.expectedStartAttempts !== r.startAttempts
        )
          throw new ConnectError(
            "the request start attempts changed since the confirmation",
            Code.FailedPrecondition,
          );
        endRequest(
          org,
          r,
          RequestState.CANCELED,
          RequestEndReason.CANCELED_BY_USER,
        );
        audit(
          org,
          AuditAction.REQUEST_CANCELED,
          AuditTargetKind.REQUEST,
          r.requestId,
        );
        return { request: r };
      },
      listRunners(req) {
        const { org } = membership(req.organizationId);
        validateListFilter("states", RunnerStateSchema, req.states);
        const runnerProfileId = normalizeRunnerProfileFilter(
          req.runnerProfileId,
        );
        const items = org.runners.filter(
          (r) =>
            (runnerProfileId === "" || r.runnerProfileId === runnerProfileId) &&
            (req.states.length > 0
              ? req.states.includes(r.state)
              : req.includeEnded || !TERMINAL_RUNNER_STATES.has(r.state)),
        );
        const includeEnded = includesEnded(
          req.states,
          req.includeEnded,
          TERMINAL_RUNNER_STATES,
        );
        const p = includeEnded
          ? page(items, req)
          : activeRunnerPage(items, req);
        return { runners: p.items, nextPageToken: p.nextPageToken };
      },
      getRunner(req) {
        const { org } = membership(req.organizationId);
        const r = org.runners.find((x) => x.runnerId === req.runnerId);
        if (r === undefined)
          throw new ConnectError("runner not found", Code.NotFound);
        return { runner: r };
      },
      deleteRunner(req) {
        const { org, role } = membership(req.organizationId);
        requireAdmin(role);
        const r = org.runners.find((x) => x.runnerId === req.runnerId);
        if (r === undefined)
          throw new ConnectError("runner not found", Code.NotFound);
        if (
          r.state === RunnerState.DELETING ||
          TERMINAL_RUNNER_STATES.has(r.state)
        ) {
          return { runner: r };
        }
        endRunner(org, r, RunnerEndReason.DELETED_BY_USER);
        const request =
          r.requestId === ""
            ? undefined
            : org.requests.find((x) => x.requestId === r.requestId);
        if (
          request !== undefined &&
          !TERMINAL_REQUEST_STATES.has(request.state)
        ) {
          if (request.kind === WorkloadKind.DEV_SESSION) {
            endRequest(
              org,
              request,
              RequestState.ENDED,
              RequestEndReason.SESSION_DELETED,
            );
          } else if (request.kind === WorkloadKind.AGENT_SESSION) {
            endRequest(
              org,
              request,
              RequestState.FAILED,
              RequestEndReason.RUNNER_LOST,
            );
          }
        }
        audit(
          org,
          AuditAction.RUNNER_DELETED,
          AuditTargetKind.RUNNER,
          r.runnerId,
        );
        return { runner: r };
      },
      getCapacity(req) {
        const { org } = membership(req.organizationId);
        if (org.link === undefined)
          throw new ConnectError(
            "the organization has no OwnSand link",
            Code.FailedPrecondition,
          );
        if (org.link.state !== OwnSandLinkState.ACTIVE)
          throw new ConnectError(
            "the OwnSand link is invalid; an admin must set a new OwnSand API key",
            Code.FailedPrecondition,
          );
        const countsByDevice = new Map<string, Map<RunnerState, number>>();
        for (const { ownsandDeviceId, state } of org.runners) {
          if (ownsandDeviceId === "" || !OPEN_RUNNER_STATES.has(state)) {
            continue;
          }
          const counts = countsByDevice.get(ownsandDeviceId) ?? new Map();
          counts.set(state, (counts.get(state) ?? 0) + 1);
          countsByDevice.set(ownsandDeviceId, counts);
        }
        const devices = devicePools.get(org.link.ownsandOrganizationId) ?? [];
        return {
          devices: devices.map((device) => ({
            ...device,
            runners: Array.from(
              countsByDevice.get(device.ownsandDeviceId) ?? [],
            )
              .sort(([a], [b]) => a - b)
              .map(([state, count]) =>
                create(RunnerStateCountSchema, { state, count }),
              ),
          })),
        };
      },
      async *watchQueue(req, ctx: HandlerContext) {
        const { org } = membership(req.organizationId);
        const { signal } = ctx;
        // The stream belongs to this membership. A removed member who rejoins
        // gets a new membership object and has to open a new stream.
        const original = org.members.find((x) => x.member.userId === userId);
        const stillMember = () =>
          orgs.get(org.organization.organizationId) === org &&
          org.members.includes(original!);
        const requireMembership = () => {
          if (!stillMember())
            throw new ConnectError("organization not found", Code.NotFound);
        };
        const queue: MessageInitShape<typeof WatchQueueResponseSchema>[] = [];
        let wake: (() => void) | undefined;
        const watcher: Watcher = (event) => {
          if (event !== undefined) queue.push(event);
          wake?.();
        };
        // Register under the stored canonical ID that `publish` uses, not the
        // request spelling.
        const watcherKey = org.organization.organizationId;
        const set = watchers.get(watcherKey) ?? new Set<Watcher>();
        watchers.set(watcherKey, set);
        set.add(watcher);
        try {
          // Capture both collections before a yield lets another RPC mutate them.
          const requests = org.requests
            .filter((r) => !TERMINAL_REQUEST_STATES.has(r.state))
            .map((r) => clone(RequestSchema, r));
          const runners = org.runners
            .filter((r) => !TERMINAL_RUNNER_STATES.has(r.state))
            .map((r) => clone(RunnerSchema, r));
          for (const request of requests) {
            requireMembership();
            yield { event: { case: "request", value: request } };
          }
          for (const runner of runners) {
            requireMembership();
            yield { event: { case: "runner", value: runner } };
          }
          requireMembership();
          yield { event: { case: "snapshotComplete", value: {} } };
          const endAt =
            options.watchQueueEndsAfterMs === undefined
              ? undefined
              : now() + options.watchQueueEndsAfterMs;
          for (;;) {
            requireMembership();
            // The server starts no further event after the rotation deadline,
            // including the rest of a buffered batch, so end the stream
            // cleanly instead of delivering what queued up before the check.
            while (queue.length > 0) {
              if (endAt !== undefined && now() >= endAt) return;
              yield queue.shift()!;
              requireMembership();
            }
            const remaining = endAt === undefined ? 10_000 : endAt - now();
            if (remaining <= 0 || signal.aborted) return;
            await new Promise<void>((resolve) => {
              const finish = () => {
                clearTimeout(timer);
                signal.removeEventListener("abort", finish);
                wake = undefined;
                resolve();
              };
              const timer = setTimeout(finish, Math.min(remaining, 10_000));
              wake = finish;
              signal.addEventListener("abort", finish);
            });
            if (signal.aborted) return;
            requireMembership();
            if (queue.length === 0 && (endAt === undefined || now() < endAt)) {
              yield { event: { case: "keepalive", value: {} } };
            }
          }
        } finally {
          set.delete(watcher);
          // Release the organization bucket with its last watcher, so a mock
          // that creates and deletes organizations does not keep an empty set
          // for every organization ID it has seen. Compare the set first: only
          // the bucket this stream registered may be released.
          if (set.size === 0 && watchers.get(watcherKey) === set)
            watchers.delete(watcherKey);
        }
      },
    });

    router.service(ApiKeyService, {
      createApiKey(req) {
        const { org } = membership(req.organizationId);
        const name = trimDisplayName(req.name);
        requireValidDisplayName(name, API_KEY_NAME_LIMIT);
        // The production API rejects an invalid Timestamp (protobuf
        // `CheckValid`) before it truncates the supplied expiry to whole
        // microseconds, validates and stores it; mirror that order here.
        if (
          req.expiresAt !== undefined &&
          (req.expiresAt.seconds < TIMESTAMP_MIN_SECONDS ||
            req.expiresAt.seconds > TIMESTAMP_MAX_SECONDS ||
            req.expiresAt.nanos < 0 ||
            req.expiresAt.nanos > TIMESTAMP_MAX_NANOS)
        )
          throw new ConnectError(
            "invalid expires_at: timestamp is not valid",
            Code.InvalidArgument,
          );
        const expiresAt =
          req.expiresAt === undefined
            ? undefined
            : create(TimestampSchema, {
                seconds: req.expiresAt.seconds,
                nanos: req.expiresAt.nanos - (req.expiresAt.nanos % 1000),
              });
        if (
          expiresAt !== undefined &&
          compareTimestamps(expiresAt, timestampFromMs(now())) <= 0
        )
          throw new ConnectError(
            "expires_at must be in the future",
            Code.InvalidArgument,
          );
        const value =
          options.createCredentialSecret?.("apiKey") ?? secret("sandrun");
        const key = Object.assign(
          create(ApiKeySchema, {
            apiKeyId: uuidV7(),
            organizationId: org.organization.organizationId,
            name,
            displayPrefix: value.slice(0, API_KEY_DISPLAY_PREFIX_LENGTH),
            state: ApiKeyState.ACTIVE,
            createdAt: ts(),
            expiresAt,
          }),
          { userId },
        );
        org.apiKeys.push(key);
        audit(
          org,
          AuditAction.API_KEY_CREATED,
          AuditTargetKind.API_KEY,
          key.apiKeyId,
          userId,
        );
        const { userId: _u, ...apiKey } = key;
        return { apiKey, secret: value };
      },
      listApiKeys(req) {
        const { org } = membership(req.organizationId);
        const p = page(
          org.apiKeys.filter((k) => k.userId === userId),
          req,
        );
        const listedAt = ts();
        return {
          apiKeys: p.items.map(({ userId: _u, ...key }) => {
            if (key.state !== ApiKeyState.REVOKED) {
              const expired =
                key.expiresAt !== undefined &&
                compareTimestamps(key.expiresAt, listedAt) <= 0;
              key.state = expired ? ApiKeyState.EXPIRED : ApiKeyState.ACTIVE;
            }
            return key;
          }),
          nextPageToken: p.nextPageToken,
        };
      },
      revokeApiKey(req) {
        const { org } = membership(req.organizationId);
        const k = org.apiKeys.find(
          (x) => x.apiKeyId === req.apiKeyId && x.userId === userId,
        );
        if (k === undefined)
          throw new ConnectError("API key not found", Code.NotFound);
        revokePersonalKey(org, k);
        const { userId: _u, ...apiKey } = k;
        return { apiKey };
      },
    });

    router.service(DevSessionService, {
      listDevSessionProfiles(req) {
        const { org } = membership(req.organizationId);
        const items = org.profiles.filter(
          (p) => p.workloadKind === WorkloadKind.DEV_SESSION,
        );
        const p = page(items, req);
        return {
          profiles: p.items.map((x) => ({
            runnerProfileId: x.runnerProfileId,
            name: x.name,
            guestOs: x.guestOs,
            resources: x.resources,
            workspacePath: x.workspacePath,
            idleTtl: x.idleTtl,
            maxTtl: x.maxTtl,
            maxQueueWait: x.maxQueueWait,
          })),
          nextPageToken: p.nextPageToken,
        };
      },
      createDevSession() {
        throw new ConnectError(
          "the mock API does not create dev sessions",
          Code.Unimplemented,
        );
      },
      getDevSession(req) {
        const { org } = membership(req.organizationId);
        const s = org.devSessions.find(
          (x) => x.devSessionId === req.devSessionId,
        );
        if (s === undefined)
          throw new ConnectError("dev session not found", Code.NotFound);
        settlePauses(org);
        return { devSession: devSessionWithProfileName(org, s) };
      },
      listDevSessions(req) {
        const { org } = membership(req.organizationId);
        settlePauses(org);
        validateListFilter("states", RequestStateSchema, req.states);
        if (req.owner.case === "ownerUserId")
          requireOwnerUserIdFilter(req.owner.value);
        const runnerProfileId = normalizeRunnerProfileFilter(
          req.runnerProfileId,
        );
        const items = org.devSessions.filter(
          (s) =>
            (req.owner.case !== "ownedByCaller" ||
              !req.owner.value ||
              s.ownerUserId === userId) &&
            (req.owner.case !== "ownerUserId" ||
              s.ownerUserId === req.owner.value) &&
            (runnerProfileId === "" || s.runnerProfileId === runnerProfileId) &&
            (req.states.length > 0
              ? req.states.includes(s.state)
              : req.includeEnded || !TERMINAL_REQUEST_STATES.has(s.state)),
        );
        // Page by the last returned ID, as the production API does, so deleting
        // a listed session cannot skip a surviving one on the next page.
        const p = idCursorPage(items, req, (s) => s.devSessionId);
        return {
          devSessions: p.items.map((s) => devSessionWithProfileName(org, s)),
          nextPageToken: p.nextPageToken,
        };
      },
      pauseDevSession(req) {
        const { org } = membership(req.organizationId);
        const s = ownedDevSession(org, req.devSessionId, "pause");
        if (
          s.state !== RequestState.PAUSING &&
          s.state !== RequestState.PAUSED
        ) {
          if (s.state !== RequestState.RUNNING)
            throw new ConnectError(
              "only a RUNNING dev session can be paused",
              Code.FailedPrecondition,
            );
          setDevSessionState(org, s, RequestState.PAUSING);
          auditPause(org, s, AuditAction.DEV_SESSION_PAUSED);
        }
        return { devSession: devSessionWithProfileName(org, s) };
      },
      resumeDevSession(req) {
        const { org } = membership(req.organizationId);
        const s = ownedDevSession(org, req.devSessionId, "resume");
        if (
          s.state !== RequestState.RESUME_QUEUED &&
          s.state !== RequestState.RESUMING &&
          s.state !== RequestState.RUNNING
        ) {
          if (s.state !== RequestState.PAUSED)
            throw new ConnectError(
              "only a PAUSED dev session can be resumed",
              Code.FailedPrecondition,
            );
          s.resumeQueuedAt = ts();
          setDevSessionState(org, s, RequestState.RESUME_QUEUED);
          auditPause(org, s, AuditAction.DEV_SESSION_RESUMED);
        }
        return { devSession: devSessionWithProfileName(org, s) };
      },
      deleteDevSession(req) {
        const { org, role } = membership(req.organizationId);
        const s = org.devSessions.find(
          (x) => x.devSessionId === req.devSessionId,
        );
        if (s === undefined)
          throw new ConnectError("dev session not found", Code.NotFound);
        if (s.ownerUserId !== userId) requireAdmin(role);
        if (TERMINAL_REQUEST_STATES.has(s.state))
          return { devSession: devSessionWithProfileName(org, s) };
        const queued = s.state === RequestState.QUEUED;
        const r = org.requests.find((x) => x.requestId === s.devSessionId);
        const runnerId = s.runnerId || r?.runnerId;
        const runner =
          !queued && runnerId
            ? org.runners.find(
                (x) =>
                  x.runnerId === runnerId && OPEN_RUNNER_STATES.has(x.state),
              )
            : undefined;
        const state = queued ? RequestState.CANCELED : RequestState.ENDED;
        const reason = queued
          ? RequestEndReason.CANCELED_BY_USER
          : RequestEndReason.SESSION_DELETED;
        if (r !== undefined) endRequest(org, r, state, reason);
        else {
          s.state = state;
          s.endReason = reason;
          s.endedAt = ts();
        }
        if (runner !== undefined)
          endRunner(org, runner, RunnerEndReason.DELETED_BY_USER);
        audit(
          org,
          AuditAction.DEV_SESSION_DELETED,
          AuditTargetKind.DEV_SESSION,
          s.devSessionId,
          s.ownerUserId,
        );
        return { devSession: devSessionWithProfileName(org, s) };
      },
      // The console never runs commands or transfers files.
      execDevSession() {
        throw new ConnectError(
          "not available in the mock API",
          Code.Unimplemented,
        );
      },
      attachDevSessionExec() {
        throw new ConnectError(
          "not available in the mock API",
          Code.Unimplemented,
        );
      },
      readDevSessionFile() {
        throw new ConnectError(
          "not available in the mock API",
          Code.Unimplemented,
        );
      },
      writeDevSessionFile() {
        throw new ConnectError(
          "not available in the mock API",
          Code.Unimplemented,
        );
      },
    });

    router.service(AuditService, {
      listAuditEvents(req) {
        const { org } = membership(req.organizationId);
        const size = listPageSize(req.pageSize);
        const events = org.audit.toSorted(
          (a, b) =>
            compareTimestamps(b.createTime, a.createTime) ||
            b.auditEventId.localeCompare(a.auditEventId),
        );
        let start = 0;
        if (req.pageToken !== "") {
          const index = events.findIndex(
            (event) => event.auditEventId === req.pageToken,
          );
          if (index === -1) {
            throw new ConnectError("invalid page_token", Code.InvalidArgument);
          }
          start = index + 1;
        }
        // As in the production API, a full page always returns the last event
        // ID, even when no further event exists, so the following page can be
        // empty. A short or empty page ends the list.
        const pageEvents = events.slice(start, start + size);
        return {
          events: pageEvents,
          nextPageToken:
            pageEvents.length === size
              ? pageEvents[pageEvents.length - 1].auditEventId
              : "",
        };
      },
    });
  });
}

// Workaround: Protobuf-ES decodes binary strings with a default `TextDecoder`,
// which drops a leading U+FEFF. The router transport of the mock decodes each
// request that way, so a handler would not see the string that the API receives
// and stores. Scope: every Protobuf string that is decoded after a mock
// transport is created, which only mock builds and tests do. Remove this when
// Protobuf-ES keeps a leading U+FEFF.
function keepLeadingByteOrderMark(): void {
  const options = { ignoreBOM: true };
  const decoder = new TextDecoder("utf-8", options);
  const strictDecoder = new TextDecoder("utf-8", { ...options, fatal: true });
  configureTextEncoding({
    ...getTextEncoding(),
    decodeUtf8: (bytes, strict) =>
      (strict ? strictDecoder : decoder).decode(bytes),
  });
}

// Mirrors the production service: a Cursor pool name is interpolated into a
// quoted selector, so it must not contain a double quote. `api.ValidateName`
// then rejects a blank name (Unicode `White_Space` trimming, as Go
// `strings.TrimSpace` does, only detects a blank name), limits the
// length in Unicode code points, not UTF-16 code units, and rejects a C0 or C1
// control character. The control-character check runs on the raw name so a
// surrounding control character cannot disappear before validation.
function requireValidCursorPoolName(settings: {
  case: string | undefined;
  value?: unknown;
}): void {
  if (settings.case !== "cursor") return;
  const poolName = (settings.value as { poolName?: string }).poolName ?? "";
  if (poolName.includes('"'))
    throw new ConnectError(
      "invalid settings.cursor.pool_name: must not contain a double quote",
      Code.InvalidArgument,
    );
  if (trimDisplayName(poolName) === "")
    throw new ConnectError(
      "invalid settings.cursor.pool_name: is required",
      Code.InvalidArgument,
    );
  if ([...poolName].length > MAX_CURSOR_POOL_NAME_CHARS)
    throw new ConnectError(
      `invalid settings.cursor.pool_name: must be at most ${MAX_CURSOR_POOL_NAME_CHARS} characters`,
      Code.InvalidArgument,
    );
  if (/[\u0000-\u001f\u007f-\u009f]/.test(poolName))
    throw new ConnectError(
      "invalid settings.cursor.pool_name: must not contain control characters",
      Code.InvalidArgument,
    );
}

// Mirrors the production service, which passes the Devin outpost name to
// `api.ValidateName`: a blank name is rejected and so is a nonblank name with a
// C0 or C1 control character. Unicode `White_Space` trimming, as Go
// `strings.TrimSpace` does, only detects a blank name; `String.trim` would also
// remove U+FEFF, which the API keeps. The control-character check runs on the
// raw name so a surrounding control character cannot disappear before
// validation. The mock leaves the length and UTF-8 rules unchecked.
function requireValidDevinOutpostName(settings: {
  case: string | undefined;
  value?: unknown;
}): void {
  if (settings.case !== "devin") return;
  const outpostName =
    (settings.value as { outpostName?: string }).outpostName ?? "";
  if (trimDisplayName(outpostName) === "")
    throw new ConnectError(
      "invalid settings.devin.outpost_name: is required",
      Code.InvalidArgument,
    );
  if (/[\u0000-\u001f\u007f-\u009f]/.test(outpostName))
    throw new ConnectError(
      "invalid settings.devin.outpost_name: must not contain control characters",
      Code.InvalidArgument,
    );
}

// Standard base64 with padding and zero trailing bits, and at least one byte.
const STRICT_BASE64 =
  /^(?=.)(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/][AQgw]==|[A-Za-z0-9+/]{2}[AEIMQUYcgkosw048]=)?$/;

// Mirrors `webhook.StandardWebhookKey` of the control plane: the value after
// `whsec_` must be standard base64. A secret without the prefix is used as its
// bytes, and an omitted (empty) secret keeps the stored credential.
function requireValidWebhookSecret(secret: string): void {
  const prefix = "whsec_";
  if (!secret.startsWith(prefix)) return;
  if (!STRICT_BASE64.test(secret.slice(prefix.length)))
    throw new ConnectError(
      "invalid openai_codex_credentials.webhook_secret: whsec_ must be followed by a non-empty standard base64 value",
      Code.InvalidArgument,
    );
}

const VENDOR_SETTINGS_CASE: Record<
  AgentVendor,
  AgentIntegration["settings"]["case"]
> = {
  [AgentVendor.UNSPECIFIED]: undefined,
  [AgentVendor.CLAUDE_CODE]: undefined,
  [AgentVendor.CURSOR]: "cursor",
  [AgentVendor.OPENAI_CODEX]: "openaiCodex",
  [AgentVendor.DEVIN]: "devin",
};

const VENDOR_CREDENTIAL_CASE: Record<
  AgentVendor,
  CreateAgentIntegrationRequest["credentials"]["case"]
> = {
  [AgentVendor.UNSPECIFIED]: undefined,
  [AgentVendor.CLAUDE_CODE]: undefined,
  [AgentVendor.CURSOR]: "cursorCredentials",
  [AgentVendor.OPENAI_CODEX]: "openaiCodexCredentials",
  [AgentVendor.DEVIN]: "devinCredentials",
};

/** The message of sandrun-api for a WINDOWS runner profile. */
export const WINDOWS_PROFILE_MESSAGE =
  "invalid guest_os: WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. Select LINUX or MACOS and a matching source.";

/**
 * Mirrors Rules.CheckGuestOS of sandrun-api, which runs before every other
 * field check. OwnSand Windows guests require NONE networking and SandRun
 * requires OUTBOUND, so a Windows profile can never start. Remove this check
 * when sandrun-api accepts WINDOWS profiles again.
 */
function checkGuestOs(guestOs: GuestOs): void {
  if (guestOs === GuestOs.WINDOWS)
    throw new ConnectError(WINDOWS_PROFILE_MESSAGE, Code.InvalidArgument);
}

/**
 * The guest OSes that an AGENT_SESSION profile of a vendor may use. It mirrors
 * Rules.AgentGuestOSes of sandrun-api; the OpenAI Codex list is the verified
 * list that the forms read too.
 */
function agentGuestOses(vendor: AgentVendor): readonly GuestOs[] {
  switch (vendor) {
    case AgentVendor.CURSOR:
    case AgentVendor.DEVIN:
      return [GuestOs.LINUX, GuestOs.MACOS, GuestOs.WINDOWS];
    case AgentVendor.OPENAI_CODEX:
      return getVerifiedCodexGuestOses();
    default:
      return [];
  }
}

/**
 * The runner profile rules of the control plane contract. vendorOf returns
 * the vendor of the stored integration of an AGENT_SESSION profile; it throws
 * when the integration does not exist.
 */
function validateProfile(
  p: RunnerProfile,
  vendorOf: (agentIntegrationId: string) => AgentVendor,
): RunnerProfile["source"] {
  function fail(message: string): never {
    throw new ConnectError(message, Code.InvalidArgument);
  }

  function durationMilliseconds(
    field: string,
    duration: Duration | undefined,
  ): bigint {
    if (
      duration === undefined ||
      duration.seconds < 0n ||
      duration.seconds > 315_576_000_000n ||
      duration.nanos < 0 ||
      duration.nanos >= 1_000_000_000 ||
      (duration.seconds === 0n && duration.nanos === 0)
    )
      fail(`${field} must be a valid positive duration`);
    if (duration.nanos % 1_000_000 !== 0)
      fail(`${field} must be a whole number of milliseconds`);

    return duration.seconds * 1_000n + BigInt(duration.nanos / 1_000_000);
  }

  checkGuestOs(p.guestOs);
  if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(p.name) || p.name.length > 40)
    fail("name must be lowercase kebab-case with 1 to 40 characters");
  if (p.workloadKind === WorkloadKind.UNSPECIFIED)
    fail("workload_kind is required");
  if (WorkloadKindSchema.value[p.workloadKind] === undefined)
    fail(
      "invalid workload_kind: must be GITHUB_JOB, AGENT_SESSION or DEV_SESSION",
    );
  if (
    p.workloadKind === WorkloadKind.AGENT_SESSION &&
    p.agentIntegrationId === ""
  )
    fail("agent_integration_id is required for AGENT_SESSION");
  // Mirrors Rules.Validate: only an AGENT_SESSION profile carries an agent
  // integration.
  if (
    p.workloadKind !== WorkloadKind.AGENT_SESSION &&
    p.agentIntegrationId !== ""
  )
    fail(
      `invalid agent_integration_id: must be absent for ${WorkloadKindSchema.value[p.workloadKind]?.name}`,
    );
  if (p.workloadKind === WorkloadKind.DEV_SESSION && p.workspacePath === "")
    fail("workspace_path is required for DEV_SESSION");
  if (p.workloadKind !== WorkloadKind.DEV_SESSION && p.workspacePath !== "")
    fail("workspace_path is only for DEV_SESSION");
  if (p.guestOs === GuestOs.UNSPECIFIED) fail("guest_os is required");
  if (GuestOsSchema.value[p.guestOs] === undefined)
    fail("invalid guest_os: must be LINUX, MACOS or WINDOWS");
  let vendor: AgentVendor | undefined;
  if (p.workloadKind === WorkloadKind.AGENT_SESSION) {
    // Mirrors Rules.Validate: an AGENT_SESSION profile may use only a guest OS
    // of the vendor of its integration.
    vendor = vendorOf(p.agentIntegrationId);
    if (!agentGuestOses(vendor).includes(p.guestOs)) {
      const guestName = GuestOsSchema.value[p.guestOs]?.name;
      if (vendor === AgentVendor.OPENAI_CODEX) {
        fail(
          getVerifiedCodexGuestOses().length === 0
            ? "invalid guest_os: no guest OS is verified for OPENAI_CODEX yet"
            : `invalid guest_os: ${guestName} is not verified for OPENAI_CODEX`,
        );
      }
      fail(
        `invalid guest_os: ${AgentVendorSchema.value[vendor]?.name} does not support ${guestName}`,
      );
    }
  }
  if (
    p.workloadKind === WorkloadKind.DEV_SESSION &&
    workspacePathIssue(p.guestOs, p.workspacePath) !== undefined
  )
    // Mirrors Rules.Validate, which names the macOS total limit.
    fail(
      p.guestOs === GuestOs.MACOS
        ? `invalid workspace_path: must be a valid absolute path for guest_os, at most ${MAX_MACOS_WORKSPACE_PATH_BYTES} UTF-8 bytes in total on MACOS`
        : "invalid workspace_path: must be a valid absolute path for guest_os",
    );
  if (![Priority.HIGH, Priority.NORMAL, Priority.LOW].includes(p.priority))
    fail("invalid priority: must be HIGH, NORMAL or LOW");
  let source = p.source;
  if (source.case === "baseImage" && source.value !== p.guestOs)
    fail("the base image must be of guest_os");
  if (source.case === undefined) fail("source is required");
  if (source.case === "ownsandTemplateId") {
    const value = source.value.toLowerCase();
    if (!isUuidV7(value))
      fail("invalid ownsand_template_id: must be a UUID v7");
    source = { case: "ownsandTemplateId", value };
  }
  if (p.networkMode !== NetworkMode.OUTBOUND)
    fail("network_mode must be OUTBOUND");
  const r = p.resources;
  if (
    r === undefined ||
    r.vcpuCount <= 0 ||
    r.memoryMib <= 0n ||
    r.diskGib <= 0n
  )
    fail("resources must be greater than zero");
  if (r.vcpuCount > MAX_VCPU_COUNT)
    fail(`invalid resources.vcpu_count: must be at most ${MAX_VCPU_COUNT}`);
  if (r.memoryMib > BigInt(MAX_MEMORY_MIB))
    fail(`invalid resources.memory_mib: must be at most ${MAX_MEMORY_MIB}`);
  if (r.diskGib > BigInt(MAX_DISK_GIB))
    fail(`invalid resources.disk_gib: must be at most ${MAX_DISK_GIB}`);

  const idleTtl = durationMilliseconds("idle_ttl", p.idleTtl);
  if (p.maxTtl === undefined && p.workloadKind === WorkloadKind.DEV_SESSION) {
    // The dev sessions of the profile have no maximum lifetime.
    if (idleTtl > BigInt(MAX_TTL_MS))
      fail(
        "invalid ttl: invalid idle_ttl: must be at most 7 days without max_ttl",
      );
  } else {
    const maxTtl = durationMilliseconds("max_ttl", p.maxTtl);
    if (maxTtl > BigInt(MAX_TTL_MS)) fail("max_ttl must be at most 7 days");
    if (idleTtl > maxTtl)
      fail("invalid ttl: invalid idle_ttl: must not be greater than max_ttl");
  }

  const maxQueueWait = durationMilliseconds("max_queue_wait", p.maxQueueWait);
  // Mirrors Rules.Validate: an OPENAI_CODEX profile has a shorter queue wait
  // ceiling than the general 24 hours.
  if (
    vendor === AgentVendor.OPENAI_CODEX &&
    maxQueueWait > BigInt(OPENAI_MAX_QUEUE_WAIT_MS)
  )
    fail("max_queue_wait must be at most 5 minutes");
  if (maxQueueWait > BigInt(MAX_QUEUE_WAIT_MS))
    fail("max_queue_wait must be at most 24 hours");
  if (p.warmCount < 0 || p.warmCount > 10) fail("warm_count must be 0 to 10");
  return source;
}
