// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  AuditAction,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  GuestOs,
  Priority,
  RequestEndReason,
  RequestState,
  ResourcesSchema,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { MOCK_IDS, MOCK_USER } from "../src/mock/mock-api.ts";

export const LOCALIZED_READ_LABELS_FIXTURE =
  "sandrun-e2e-localized-read-labels";

export function localizedReadLabelsFixture(base: Transport): Transport {
  const profiles = createClient(RunnerProfileService, base);
  const fixture = createRouterTransport((router) => {
    router.service(DevSessionService, {
      listDevSessions({ organizationId, includeEnded }) {
        const sessions = [
          { label: "future-state", state: 99 as RequestState },
          { label: "unspecified-state", state: RequestState.UNSPECIFIED },
          { label: "running-state", state: RequestState.RUNNING },
        ];
        return {
          devSessions: [
            ...sessions,
            ...(includeEnded
              ? [
                  {
                    label: "ended-state",
                    state: RequestState.ENDED,
                    endReason: 99 as RequestEndReason,
                  },
                ]
              : []),
          ].map((session) => ({
            ...session,
            devSessionId: session.label,
            organizationId,
            ownerUserId: MOCK_USER,
            runnerProfileName: "windows-dev",
            guestOs: GuestOs.WINDOWS,
          })),
        };
      },
    });
    router.service(AuditService, {
      listAuditEvents({ organizationId }) {
        const actions = [
          { auditEventId: "future-action", action: 99 as AuditAction },
          {
            auditEventId: "known-action",
            action: AuditAction.ORGANIZATION_CREATED,
          },
        ];
        return {
          events: actions.map((event) => ({
            ...event,
            organizationId,
            targetKind: AuditTargetKind.ORGANIZATION,
            subjectUserId: event.auditEventId,
          })),
        };
      },
    });
    router.service(RunnerProfileService, {
      async listRunnerProfiles(request, { signal }) {
        const page = await profiles.listRunnerProfiles(request, { signal });
        return {
          ...page,
          profiles: page.profiles.flatMap((profile) => {
            if (profile.runnerProfileId !== MOCK_IDS.linuxProfile) {
              return [profile];
            }
            return [
              {
                ...profile,
                resources: create(ResourcesSchema, {
                  vcpuCount: 1024,
                  memoryMib: 16_777_216n,
                  diskGib: 1_048_576n,
                }),
                warmCount: 10,
              },
              {
                ...profile,
                runnerProfileId: "legacy-precise-resources",
                name: "legacy-precise-resources",
                priority: 99 as Priority,
                resources: create(ResourcesSchema, {
                  vcpuCount: 4,
                  memoryMib: 4096n,
                  diskGib: 9_007_199_254_740_993n,
                }),
              },
            ];
          }),
        };
      },
    });
  });

  return {
    ...base,
    unary: (method, ...args) =>
      ((method.parent === DevSessionService &&
        method.name === DevSessionService.method.listDevSessions.name) ||
      (method.parent === AuditService &&
        method.name === AuditService.method.listAuditEvents.name) ||
      (method.parent === RunnerProfileService &&
        method.name === RunnerProfileService.method.listRunnerProfiles.name)
        ? fixture
        : base
      ).unary(method, ...args),
  };
}
