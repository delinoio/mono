// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  type AuditAction,
  AuditService,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  GitHubInstallationState,
  RequestEndReason,
  RequestState,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  RunnerProfileService,
  type UpdateRunnerProfileRequest,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { createQueryClient, PAGE_SIZE } from "../src/api.ts";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";
import {
  API_KEY_DISPLAY_FIXTURE,
  apiKeyDisplayFixtures,
} from "./api-key-display-fixture.ts";
import {
  API_KEY_REVOKE_FIXTURE,
  apiKeyRevokeFixtures,
  withApiKeyCollision,
} from "./api-key-revoke-fixture.ts";
import {
  COMPLETE_LIST_FIXTURE,
  completeListFixture,
} from "./complete-list-fixture.ts";
import {
  DEV_SESSION_DELETION_FIXTURE,
  devSessionDeletionFixtures,
} from "./dev-session-deletion-fixture.ts";
import {
  DEV_SESSION_OFFLINE_FIXTURE,
  devSessionOfflineFixture,
} from "./dev-session-offline-fixture.ts";
import {
  DEV_SESSION_REFRESH_FIXTURE,
  devSessionRefreshFixture,
} from "./dev-session-refresh-fixture.ts";
import {
  GITHUB_INSTALLATION_LAYOUT_FIXTURE,
  githubInstallationLayoutFixture,
} from "./github-installation-layout-fixture.ts";
import {
  INTEGRATION_PERMISSION_FIXTURE,
  integrationPermissionFixture,
} from "./integration-permission-fixture.ts";
import {
  organizationCreationFixture,
  OrganizationCreationMode,
  ORGANIZATION_CREATION_FIXTURE,
} from "./organization-creation-fixture.ts";
import {
  OMIT_ORGANIZATION_FIXTURE,
  omitOrganizationResponse,
} from "./organization-response-fixture.ts";
import {
  MEMBER_IDENTITY_FIXTURE,
  memberIdentityFixture,
} from "./member-identity-fixture.ts";
import {
  MEMBER_PAGINATION_FIXTURE,
  MemberPaginationMode,
  memberPaginationFixture,
} from "./member-pagination-fixture.ts";
import {
  LEAVE_WORK_LISTS_FIXTURE,
  leaveWorkListsFixture,
} from "./leave-work-lists-fixture.ts";
import {
  MEMBERSHIP_INVITATION_FIXTURE,
  membershipInvitation,
} from "./membership-invitation-fixture.ts";
import {
  MEMBER_REMOVAL_FIXTURE,
  memberRemovalFixture,
} from "./member-removal-fixture.ts";
import {
  ownSandRemovalFixture,
  OWNSAND_REMOVAL_FIXTURE,
} from "./ownsand-removal-fixture.ts";
import {
  REQUEST_CANCELLATION_FIXTURE,
  REQUEST_CANCELLATION_LONG_LIST_FIXTURE,
  type RequestCancellationLongListFixture,
  requestCancellationFixture,
  requestCancellationLongListFixture,
} from "./request-cancellation-fixture.ts";
import {
  AUDIT_DELEGATED_FIXTURE,
  delegatedAuditTransport,
} from "./audit-delegated-fixture.ts";
import {
  AUDIT_LONG_LIST_FIXTURE,
  auditLongListTransport,
} from "./audit-long-list-fixture.ts";
import {
  REQUEST_HISTORY_ORDER_FIXTURE,
  requestHistoryOrderFixtures,
} from "./request-history-order-fixture.ts";
import { observeDisplayNameWrites } from "./display-name-fixture.ts";
import {
  OWN_SAND_CAPACITY_FIXTURE,
  ownSandCapacityFixture,
} from "./ownsand-capacity-fixture.ts";
import {
  OVERVIEW_METER_USAGE_FIXTURE,
  overviewMeterUsageFixture,
} from "./overview-meter-usage-fixture.ts";
import {
  OVERVIEW_NUMBERS_FIXTURE,
  overviewNumbersFixture,
} from "./overview-numbers-fixture.ts";
import {
  OVERVIEW_RUNNING_FIXTURE,
  overviewRunningFixture,
  OverviewRunningScenario,
} from "./overview-running-fixture.ts";
import { createMockTransport as createSettingsMock } from "./settings-mock.ts";
import { DEV_SESSION_PROFILE_RENAME_FRESHNESS_FIXTURE } from "./dev-session-profile-rename-fixture.ts";
import { GITHUB_UNLINK_FRESHNESS_FIXTURE } from "./github-unlink-fixture.ts";
import {
  CONTRASTING_RUNNER_FIXTURE,
  contrastingRunnerFixtures,
} from "./profile-filter-fixture.ts";
import {
  PROFILE_DELETION_FIXTURE,
  profileDeletionFixture,
} from "./profile-deletion-fixture.ts";
import {
  PROFILE_SAVE_FIXTURE,
  recordProfileSaves,
} from "./profile-integration-fixture.ts";
import {
  PROFILE_RENAME_REFRESH_FIXTURE,
  profileRenameRefreshFixture,
} from "./profile-rename-refresh-fixture.ts";
import {
  linkedSetupTransport,
  SETUP_GUIDANCE_FIXTURE,
  SetupGitHubRefresh,
  setupWithGitHubInstallations,
  setupWithGitHubRefresh,
  setupWithLinkRefresh,
} from "./setup-guidance-fixture.ts";

import {
  WORK_DIALOG_PERMISSION_FIXTURE,
  workDialogPermissionFixture,
} from "./work-dialog-permission-fixture.ts";

declare global {
  interface Window {
    sandrunProfileSaveFixture?: Omit<
      ReturnType<typeof recordProfileSaves>,
      "transport"
    >;
    sandrunCompleteList?: ReturnType<typeof completeListFixture>["state"];
    sandrunProfileDeletionFixture?: ReturnType<
      typeof profileDeletionFixture
    >["fixture"];
    sandrunAuditPaginationHead?: { action: AuditAction; targetId: string };
    sandrunDevSessionReads?: boolean[];
    sandrunDevSessionRefresh?: ReturnType<
      typeof devSessionRefreshFixture
    >["control"];
    sandrunProfileUpdates?: {
      paths: string[];
      source: { case: string; value: string | number } | null;
    }[];
    sandrunLeaveWorkLists?: Omit<
      ReturnType<typeof leaveWorkListsFixture>,
      "transport"
    >;
    sandrunMemberRemovalFixture?: Omit<
      ReturnType<typeof memberRemovalFixture>,
      "transport"
    >;
    sandrunOwnSandRemovalFixture?: Omit<
      ReturnType<typeof ownSandRemovalFixture>,
      "transport"
    >;
    sandrunWorkDialogPermissionFixture?: Omit<
      ReturnType<typeof workDialogPermissionFixture>,
      "transport"
    >;
    sandrunRequestCancellationFixture?: Omit<
      ReturnType<typeof requestCancellationFixture>,
      "transport"
    >;
    sandrunRequestCancellationLongListFixture?: RequestCancellationLongListFixture;
    sandrunOwnSandCapacityFixture?: Omit<
      ReturnType<typeof ownSandCapacityFixture>,
      "transport"
    >;
    sandrunOrganizationCreationFixture?: Omit<
      ReturnType<typeof organizationCreationFixture>,
      "transport"
    >;
    sandrunIntegrationPermissionFixture?: Omit<
      ReturnType<typeof integrationPermissionFixture>,
      "transport"
    >;
  }
}

/**
 * Replaces the mock build's query client. The fixtures below assert exact read
 * counts across mutations, so cached reads must stay fresh for as long as a
 * slow browser takes; only an invalidation may make them stale. The console
 * default stale time still applies to every other e2e case. Remove this
 * override once those assertions no longer depend on cache age.
 */
export function createMockQueryClient() {
  const controlsFreshness = [
    LEAVE_WORK_LISTS_FIXTURE,
    MEMBER_REMOVAL_FIXTURE,
    DEV_SESSION_REFRESH_FIXTURE,
    DEV_SESSION_PROFILE_RENAME_FRESHNESS_FIXTURE,
    PROFILE_DELETION_FIXTURE,
    OWNSAND_REMOVAL_FIXTURE,
    GITHUB_UNLINK_FRESHNESS_FIXTURE,
  ].some((key) => sessionStorage.getItem(key) !== null);
  return controlsFreshness ? createQueryClient(Infinity) : createQueryClient();
}

export function createMockTransport(options?: MockTransportOptions): Transport {
  if (sessionStorage.getItem(API_KEY_DISPLAY_FIXTURE) === "enabled") {
    return createSettingsMock({
      ...options,
      apiKeyFixtures: apiKeyDisplayFixtures(),
    });
  }

  if (sessionStorage.getItem(DEV_SESSION_OFFLINE_FIXTURE) === "enabled") {
    return devSessionOfflineFixture(createSettingsMock, options);
  }

  if (sessionStorage.getItem(API_KEY_REVOKE_FIXTURE) === "enabled") {
    return withApiKeyCollision(
      createSettingsMock({
        ...options,
        apiKeyFixtures: apiKeyRevokeFixtures(),
      }),
    );
  }

  const completeListMode = sessionStorage.getItem(COMPLETE_LIST_FIXTURE);
  if (
    completeListMode === "repeat-organization" ||
    completeListMode === "paged"
  ) {
    const invitation = membershipInvitation();
    const { transport, state } = completeListFixture(
      createSettingsMock({
        ...options,
        fillAcmeRoster: false,
        invitationFixtures: [
          {
            ...invitation,
            secret: "fixture-first",
            secretPrefix: "first-page",
          },
          {
            ...invitation,
            invitationId: "0193b000-0000-7000-8000-000000000093",
            secret: "fixture-second",
            secretPrefix: "second-page",
          },
        ],
      }),
      completeListMode === "repeat-organization",
    );
    window.sandrunCompleteList = state;
    return transport;
  }

  const memberPaginationMode = sessionStorage.getItem(
    MEMBER_PAGINATION_FIXTURE,
  );
  if (
    memberPaginationMode === MemberPaginationMode.Repeat ||
    memberPaginationMode === MemberPaginationMode.Cycle
  ) {
    return memberPaginationFixture(
      createSettingsMock(options),
      memberPaginationMode,
    );
  }

  const memberIdentityMode = sessionStorage.getItem(MEMBER_IDENTITY_FIXTURE);
  if (memberIdentityMode !== null) {
    const { transport, ...fixture } = memberIdentityFixture(
      createSettingsMock({ ...options, fillAcmeRoster: false }),
      memberIdentityMode === "hold",
    );
    window.sandrunMemberIdentity = fixture;
    return transport;
  }

  if (sessionStorage.getItem(LEAVE_WORK_LISTS_FIXTURE) === "enabled") {
    const { transport, ...fixture } = leaveWorkListsFixture(
      createSettingsMock,
      {
        ...options,
        invitationFixtures: [
          ...(options?.invitationFixtures ?? []),
          membershipInvitation(),
        ],
      },
    );
    window.sandrunLeaveWorkLists = fixture;
    return transport;
  }

  if (sessionStorage.getItem(MEMBERSHIP_INVITATION_FIXTURE) === "enabled") {
    return createSettingsMock({
      ...options,
      invitationFixtures: [
        ...(options?.invitationFixtures ?? []),
        membershipInvitation(),
      ],
    });
  }

  const memberRemovalMode = sessionStorage.getItem(MEMBER_REMOVAL_FIXTURE);
  if (memberRemovalMode === "success" || memberRemovalMode === "rejected") {
    const { transport, ...fixture } = memberRemovalFixture(
      createSettingsMock,
      memberRemovalMode === "rejected",
      options,
    );
    window.sandrunMemberRemovalFixture = fixture;
    return transport;
  }

  const removalMode = sessionStorage.getItem(OWNSAND_REMOVAL_FIXTURE);
  if (removalMode === "success" || removalMode === "rejected") {
    const { transport, ...fixture } = ownSandRemovalFixture(
      createSettingsMock,
      removalMode === "rejected",
      options,
    );
    window.sandrunOwnSandRemovalFixture = fixture;
    return transport;
  }

  if (sessionStorage.getItem("sandrun.audit-pagination") === "enabled") {
    const base = createSettingsMock(options);
    const audit = createClient(AuditService, base);
    const work = createClient(WorkService, base);
    let inserted = false;
    const pages = createRouterTransport((router) => {
      router.service(AuditService, {
        async listAuditEvents(request, { signal }) {
          if (request.pageToken !== "" && !inserted) {
            inserted = true;
            await work.cancelRequest({
              organizationId: request.organizationId,
              requestId: MOCK_IDS.queuedJob,
            });
            // The continuation pages do not change when the new event is
            // missing, so record the head of a fresh first page for the test.
            const {
              events: [head],
            } = await audit.listAuditEvents(
              { ...request, pageToken: "", pageSize: 1 },
              { signal },
            );
            window.sandrunAuditPaginationHead = head && {
              action: head.action,
              targetId: head.targetId,
            };
          }
          return audit.listAuditEvents({ ...request, pageSize: 1 }, { signal });
        },
      });
    });
    return {
      ...base,
      unary: (method, ...args) =>
        (method.name === AuditService.method.listAuditEvents.name
          ? pages
          : base
        ).unary(method, ...args),
    };
  }

  if (sessionStorage.getItem("sandrun.profile-update") === "enabled") {
    const base = createSettingsMock(options);
    const updates: NonNullable<Window["sandrunProfileUpdates"]> = [];
    window.sandrunProfileUpdates = updates;
    return {
      ...base,
      unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          const request = args[3] as UpdateRunnerProfileRequest;
          const source = request.profile?.source;
          updates.push({
            paths: request.updateMask?.paths ?? [],
            source: source?.case === undefined ? null : source,
          });
        }
        return base.unary(method, ...args);
      },
    };
  }

  if (sessionStorage.getItem(PROFILE_RENAME_REFRESH_FIXTURE) === "enabled") {
    return profileRenameRefreshFixture(createSettingsMock(options));
  }

  const profileDeletionMode = sessionStorage.getItem(PROFILE_DELETION_FIXTURE);
  if (profileDeletionMode === "success" || profileDeletionMode === "reject") {
    const { transport, fixture } = profileDeletionFixture(
      createSettingsMock,
      options,
    );
    fixture.rejectDeletion = profileDeletionMode === "reject";
    window.sandrunProfileDeletionFixture = fixture;
    return transport;
  }

  if (
    sessionStorage.getItem("sandrun.dev-session-profile-rename") === "enabled"
  ) {
    return createSettingsMock({
      ...options,
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          devSessions: [
            {
              devSessionId: "other-profile-session",
              runnerProfileId: MOCK_IDS.linuxProfile,
              runnerProfileName: "linux-build",
              label: "other profile session",
              state: RequestState.ENDED,
            },
          ],
        },
      ],
    });
  }

  if (sessionStorage.getItem(CONTRASTING_RUNNER_FIXTURE) === "enabled") {
    return createSettingsMock({
      ...options,
      workFixtures: contrastingRunnerFixtures(),
    });
  }

  const deletionMode = sessionStorage.getItem(DEV_SESSION_DELETION_FIXTURE);
  if (deletionMode === "starting" || deletionMode === "running") {
    return createSettingsMock({
      ...options,
      workFixtures: devSessionDeletionFixtures(deletionMode),
    });
  }

  const refreshMode = sessionStorage.getItem(DEV_SESSION_REFRESH_FIXTURE);
  if (
    refreshMode === "success" ||
    refreshMode === "fail-cancel" ||
    refreshMode === "fail-delete" ||
    refreshMode === "hold-read" ||
    refreshMode === "fail-read" ||
    refreshMode === "failed-runner"
  ) {
    const { transport, reads, control } = devSessionRefreshFixture(
      createSettingsMock,
      refreshMode,
      options,
    );
    window.sandrunDevSessionReads = reads;
    window.sandrunDevSessionRefresh = control;
    return transport;
  }

  if (sessionStorage.getItem(REQUEST_CANCELLATION_FIXTURE) === "enabled") {
    const { transport, ...fixture } = requestCancellationFixture(
      createSettingsMock,
      options,
    );
    window.sandrunRequestCancellationFixture = fixture;
    return transport;
  }

  if (
    sessionStorage.getItem(REQUEST_CANCELLATION_LONG_LIST_FIXTURE) === "enabled"
  ) {
    const { transport, ...fixture } = requestCancellationLongListFixture(
      createSettingsMock,
      options,
    );
    window.sandrunRequestCancellationLongListFixture = fixture;
    return transport;
  }

  if (sessionStorage.getItem(AUDIT_DELEGATED_FIXTURE) === "enabled") {
    return delegatedAuditTransport(createSettingsMock(options));
  }

  if (sessionStorage.getItem(AUDIT_LONG_LIST_FIXTURE) === "enabled") {
    return auditLongListTransport(createSettingsMock(options));
  }

  if (sessionStorage.getItem(REQUEST_HISTORY_ORDER_FIXTURE) === "enabled") {
    return createSettingsMock({
      ...options,
      workFixtures: requestHistoryOrderFixtures(),
    });
  }

  const requestPagination = sessionStorage.getItem(
    "sandrun.request-pagination",
  );
  if (
    requestPagination === "enabled" ||
    requestPagination === "terminal-overlap"
  ) {
    const base = createSettingsMock(options);
    const continuation = "opaque-queue-boundary";
    const afterOverlap = "opaque-after-overlap";
    const TERMINAL_REPLACEMENT_NUMBER = 25;
    const request = (number: number) => ({
      requestId: `fixture-${number}`,
      sourceKey: `request-${number}`,
      state: RequestState.QUEUED,
    });
    const pages = createRouterTransport((router) => {
      router.service(WorkService, {
        listRequests({ includeEnded, pageSize, pageToken }) {
          if (pageSize !== PAGE_SIZE) {
            throw new ConnectError(
              "Unexpected request page size",
              Code.InvalidArgument,
            );
          }
          if (pageToken === "") {
            return {
              requests: Array.from({ length: PAGE_SIZE }, (_, i) =>
                request(i + 1),
              ),
              nextPageToken: continuation,
            };
          }
          if (pageToken === continuation && requestPagination === "enabled") {
            return {
              requests: [request(PAGE_SIZE + 1), request(PAGE_SIZE + 2)],
            };
          }
          if (requestPagination === "terminal-overlap" && includeEnded) {
            if (pageToken === continuation) {
              const queuedAt = Date.UTC(2026, 0, 1);
              return {
                requests: [
                  {
                    // An interior row, so moving the terminal copy to the end
                    // of the list is observable.
                    ...request(TERMINAL_REPLACEMENT_NUMBER),
                    state: RequestState.EXPIRED,
                    endReason: RequestEndReason.MAX_QUEUE_WAIT,
                    queuedAt: timestampFromMs(queuedAt),
                    endedAt: timestampFromMs(queuedAt + 2 * 60_000),
                  },
                ],
                nextPageToken: afterOverlap,
              };
            }
            if (pageToken === afterOverlap) {
              return {
                requests: [
                  {
                    ...request(PAGE_SIZE - 1),
                    sourceKey: "changed queued source",
                  },
                  request(PAGE_SIZE + 1),
                ],
              };
            }
          }
          throw new ConnectError(
            "Unexpected request page",
            Code.InvalidArgument,
          );
        },
      });
    });
    return {
      ...base,
      unary: (method, ...args) =>
        (method.name === WorkService.method.listRequests.name
          ? pages
          : base
        ).unary(method, ...args),
    };
  }

  if (
    sessionStorage.getItem(GITHUB_INSTALLATION_LAYOUT_FIXTURE) === "enabled"
  ) {
    return githubInstallationLayoutFixture(createSettingsMock(options));
  }

  if (sessionStorage.getItem(OVERVIEW_NUMBERS_FIXTURE) === "enabled") {
    return overviewNumbersFixture(createSettingsMock(options));
  }

  if (sessionStorage.getItem(OVERVIEW_METER_USAGE_FIXTURE) === "enabled") {
    return overviewMeterUsageFixture(createSettingsMock(options));
  }

  const runningScenario = sessionStorage.getItem(OVERVIEW_RUNNING_FIXTURE);
  if (
    runningScenario === OverviewRunningScenario.Paused ||
    runningScenario === OverviewRunningScenario.ResumeQueued ||
    runningScenario === OverviewRunningScenario.Mixed
  ) {
    return overviewRunningFixture(createSettingsMock(options), runningScenario);
  }
  if (sessionStorage.getItem(OWN_SAND_CAPACITY_FIXTURE) === "enabled") {
    const { transport, ...fixture } = ownSandCapacityFixture(
      createSettingsMock(options),
    );
    window.sandrunOwnSandCapacityFixture = fixture;
    return transport;
  }
  const storedCreateMode = sessionStorage.getItem(
    ORGANIZATION_CREATION_FIXTURE,
  );
  const createMode = Object.values(OrganizationCreationMode).find(
    (mode) => mode === storedCreateMode,
  );
  if (createMode !== undefined) {
    const { transport, ...fixture } = organizationCreationFixture(
      createSettingsMock(options),
      createMode,
    );
    window.sandrunOrganizationCreationFixture = fixture;
    return transport;
  }

  const setup = sessionStorage.getItem(SETUP_GUIDANCE_FIXTURE);
  if (setup === "with-work-source") {
    return linkedSetupTransport(createSettingsMock(options), [
      "ListRunnerProfiles",
    ]);
  }
  if (setup === "without-work-sources") {
    return linkedSetupTransport(createSettingsMock(options), [
      "ListGitHubInstallations",
      "ListRunnerProfiles",
    ]);
  }

  switch (setup) {
    case SetupGitHubRefresh.Empty:
    case SetupGitHubRefresh.Active: {
      const { transport, ...fixture } = setupWithGitHubRefresh(
        createSettingsMock(options),
        setup,
      );
      window.sandrunSetupGitHubRefreshFixture = fixture;
      return transport;
    }
    case "link-refresh": {
      const { transport, ...fixture } = setupWithLinkRefresh(
        createSettingsMock(options),
      );
      window.sandrunSetupLinkRefreshFixture = fixture;
      return transport;
    }
    case "inactive-github":
      return setupWithGitHubInstallations(createSettingsMock(options), {
        continuation: GitHubInstallationState.DELETED,
      });
    case "inactive-github-with-profile":
      return setupWithGitHubInstallations(createSettingsMock(options), {
        firstState: GitHubInstallationState.DELETED,
        existingProfile: true,
      });
    case "active-github-continuation":
      return setupWithGitHubInstallations(createSettingsMock(options), {
        continuation: GitHubInstallationState.ACTIVE,
      });
    case "failed-github-continuation":
      return setupWithGitHubInstallations(createSettingsMock(options), {
        continuation: "fail",
      });
  }

  if (sessionStorage.getItem(WORK_DIALOG_PERMISSION_FIXTURE) === "enabled") {
    const { transport, ...fixture } = workDialogPermissionFixture(
      createSettingsMock(options),
    );
    window.sandrunWorkDialogPermissionFixture = fixture;
    return transport;
  }

  const permission = sessionStorage.getItem(INTEGRATION_PERMISSION_FIXTURE);
  if (permission === "linked" || permission === "unlinked") {
    const { transport, ...fixture } = integrationPermissionFixture(
      createSettingsMock(options),
      permission === "unlinked",
    );
    window.sandrunIntegrationPermissionFixture = fixture;
    return transport;
  }

  const profileSaveMode = sessionStorage.getItem(PROFILE_SAVE_FIXTURE);
  if (profileSaveMode === "enabled" || profileSaveMode === "fail-update") {
    const { transport, ...fixture } = recordProfileSaves(
      createSettingsMock(options),
      profileSaveMode === "fail-update",
    );
    window.sandrunProfileSaveFixture = fixture;
    return transport;
  }

  return omitOrganizationResponse(
    observeDisplayNameWrites(createSettingsMock(options)),
    () => sessionStorage.getItem(OMIT_ORGANIZATION_FIXTURE) === "true",
  );
}
