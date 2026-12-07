// SPDX-License-Identifier: Apache-2.0
import { clone, equals, type MessageInitShape } from "@bufbuild/protobuf";
import { ConnectError, createClient } from "@connectrpc/connect";
import {
  AuditAction,
  AuditService,
  AuditTargetKind,
  ListAuditEventsResponseSchema,
} from "@delino/sandrun-protos/v1/audit_pb";
import { GuestOs, Priority } from "@delino/sandrun-protos/v1/common_pb";
import {
  GetRunnerProfileResponseSchema,
  RunnerProfileSchema,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

async function checkRunnerProfileUpdateMasks() {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const audit = createClient(AuditService, transport);
  const org = { organizationId: MOCK_IDS.acme };
  const id = { ...org, runnerProfileId: MOCK_IDS.linuxProfile };
  const read = () => profiles.getRunnerProfile(id);
  const history = () => audit.listAuditEvents(org);
  const name = "linux-build-new";
  const request = { ...id, profile: { name } };

  async function checkRejection(mask: { updateMask?: { paths: string[] } }) {
    const before = structuredClone(await read());
    const auditBefore = structuredClone(await history());
    const error = await profiles
      .updateRunnerProfile({ ...request, ...mask })
      .then(
        () => undefined,
        (cause: unknown) => ConnectError.from(cause),
      );
    return {
      errorCode: error?.code ?? null,
      errorMessage: error?.rawMessage ?? null,
      unchangedProfile: equals(
        GetRunnerProfileResponseSchema,
        await read(),
        before,
      ),
      unchangedAudit: equals(
        ListAuditEventsResponseSchema,
        await history(),
        auditBefore,
      ),
    };
  }

  const omitted = await checkRejection({});
  const empty = await checkRejection({ updateMask: { paths: [] } });
  const seeded = (await read()).profile;
  const auditBefore = structuredClone(await history());
  const { profile } = await profiles.updateRunnerProfile({
    ...request,
    updateMask: { paths: ["name"] },
  });
  const stored = await read();
  const after = await history();
  const [updated, ...events] = after.events;
  // A name-only mask changes the name and the GitHub label derived from it, and
  // refreshes the update time. Every other writable field must keep its seeded
  // value, which the omitted request fields (such as warm_count) must not
  // overwrite.
  const withoutNameChange = (value: typeof seeded) => {
    if (value === undefined) return undefined;
    const copy = clone(RunnerProfileSchema, value);
    copy.name = "";
    copy.githubLabel = "";
    copy.updateTime = undefined;
    return copy;
  };
  const seededWithoutName = withoutNameChange(seeded);
  const storedWithoutName = withoutNameChange(stored.profile);

  return {
    omitted,
    empty,
    name: stored.profile?.name,
    githubLabel: stored.profile?.githubLabel,
    preservedUnmaskedFields:
      seededWithoutName !== undefined &&
      storedWithoutName !== undefined &&
      equals(RunnerProfileSchema, storedWithoutName, seededWithoutName),
    responseMatchesStored: equals(
      GetRunnerProfileResponseSchema,
      { ...stored, profile },
      stored,
    ),
    addedOneUpdateEvent:
      updated?.action === AuditAction.RUNNER_PROFILE_UPDATED &&
      updated.targetKind === AuditTargetKind.RUNNER_PROFILE &&
      updated.targetId === id.runnerProfileId &&
      equals(ListAuditEventsResponseSchema, { ...after, events }, auditBefore),
  };
}

async function checkRunnerProfileValidation() {
  const legacyPath = "C:\\work\\nul.txt";
  const validPath = "/projects";
  const transport = createMockTransport({ acmeDevWorkspacePath: legacyPath });
  const profiles = createClient(RunnerProfileService, transport);
  const audit = createClient(AuditService, transport);
  const org = { organizationId: MOCK_IDS.acme };
  const id = { ...org, runnerProfileId: MOCK_IDS.devProfile };
  const read = () => profiles.getRunnerProfile(id);
  const readAudit = () => audit.listAuditEvents(org);
  const before = structuredClone(await read());
  const auditBefore = structuredClone(await readAudit());
  const template = {
    case: "ownsandTemplateId",
    value: "0193a000-0000-7000-8000-0000000000ca",
  } as const;
  const workspacePath = { workspacePath: validPath };
  // The seeded profile is a legacy Windows profile. The API rejects every save
  // that keeps the Windows guest, so each update moves it to Linux and the
  // checks below reach their own validation rules.
  const supportedGuest = { guestOs: GuestOs.LINUX };

  async function tryUpdate(
    profile: MessageInitShape<typeof RunnerProfileSchema>,
    paths: string[],
  ) {
    return profiles
      .updateRunnerProfile({ ...id, profile, updateMask: { paths } })
      .then(
        () => undefined,
        (error: unknown) => ConnectError.from(error),
      );
  }

  // The seeded legacy path is invalid too, so the workspace-path rule would
  // also reject this update with InvalidArgument if the Windows guest check were
  // gone. Only the rejection message tells the two rules apart.
  const keptWindows = await tryUpdate({ warmCount: 1 }, ["warm_count"]);
  const relativePath = await tryUpdate(
    { ...supportedGuest, workspacePath: "work" },
    ["workspace_path", "guest_os"],
  );
  const unknownPriority = await tryUpdate(
    { ...supportedGuest, ...workspacePath, priority: 99 as Priority },
    ["workspace_path", "guest_os", "priority"],
  );
  const mismatchedSource = await tryUpdate(
    { ...supportedGuest, ...workspacePath, source: template },
    ["workspace_path", "guest_os", "source", "base_image"],
  );
  const profileUnchanged = equals(
    GetRunnerProfileResponseSchema,
    await read(),
    before,
  );
  const auditUnchanged = equals(
    ListAuditEventsResponseSchema,
    await readAudit(),
    auditBefore,
  );

  const { profile } = await profiles.updateRunnerProfile({
    ...id,
    profile: {
      ...supportedGuest,
      ...workspacePath,
      priority: Priority.LOW,
      source: template,
    },
    updateMask: {
      paths: [
        "workspace_path",
        "guest_os",
        "priority",
        "ownsand_template_id",
        "source",
      ],
    },
  });
  const saved = await read();
  const after = await readAudit();
  const [updated, ...events] = after.events;

  return {
    seededLegacyPath: before.profile?.workspacePath,
    seededGuestOs: before.profile?.guestOs,
    keptWindows: {
      code: keptWindows?.code ?? null,
      message: keptWindows?.rawMessage ?? null,
    },
    relativePath: relativePath?.code ?? null,
    unknownPriority: unknownPriority?.code ?? null,
    mismatchedSource: mismatchedSource?.code ?? null,
    profileUnchanged,
    auditUnchanged,
    saved: {
      workspacePath: saved.profile?.workspacePath,
      guestOs: saved.profile?.guestOs,
      priority: saved.profile?.priority,
      source: saved.profile?.source,
    },
    responseMatchesStored: equals(
      GetRunnerProfileResponseSchema,
      { ...saved, profile },
      saved,
    ),
    addedOneUpdateEvent:
      updated?.action === AuditAction.RUNNER_PROFILE_UPDATED &&
      updated.targetId === id.runnerProfileId &&
      equals(ListAuditEventsResponseSchema, { ...after, events }, auditBefore),
  };
}

const output = document.createElement("output");
output.id = "masks";
document.body.append(output);
void checkRunnerProfileUpdateMasks().then(
  (result) => {
    output.textContent = JSON.stringify(result);
  },
  () => {
    output.textContent = "Runner profile update mask fixture failed";
  },
);

const validation = document.createElement("output");
validation.id = "validation";
document.body.append(validation);
void checkRunnerProfileValidation().then(
  (result) => {
    validation.textContent = JSON.stringify(result);
  },
  () => {
    validation.textContent = "Runner profile validation fixture failed";
  },
);
