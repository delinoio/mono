// SPDX-License-Identifier: Apache-2.0
import {
  createClient,
  Code,
  ConnectError,
  type Transport,
} from "@connectrpc/connect";
import { LinoService, Vendor } from "@delino/lino-protos/v1/lino_pb";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  GuestOs,
  NetworkMode,
  OwnSandLinkState,
  Role,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  AgentVendor,
  CredentialScope,
} from "@delino/sandcrew-protos/v1/common_pb";
import { CredentialService } from "@delino/sandcrew-protos/v1/credential_pb";
import { OrganizationService as CrewService } from "@delino/sandcrew-protos/v1/organization_pb";
import { minimum, pages, resources } from "./types.ts";

const name = "lino-assistant";

export async function configuredPool(transport: Transport) {
  const { execution } = await createClient(LinoService, transport).getHome({});
  if (!execution?.organizationId) return;
  const { link } = await createClient(
    OwnSandLinkService,
    transport,
  ).getOwnSandLink({ organizationId: execution.organizationId });
  if (!link?.ownsandOrganizationId || link.state !== OwnSandLinkState.ACTIVE)
    throw "configuration";
  return link.ownsandOrganizationId;
}

async function runnerOrganization(
  transport: Transport,
  ownsandOrganizationId: string,
) {
  const organizations = createClient(OrganizationService, transport);
  const links = createClient(OwnSandLinkService, transport);
  const keys = createClient(ApiKeyService, transport);
  const all = await pages(async (pageToken) => {
    const { organizations: items, nextPageToken } =
      await organizations.listOrganizations({ pageToken, pageSize: 200 });
    return { items, nextPageToken };
  });

  // A link is unique across SandRun. A retry can also find a private
  // organization created just before the connection was lost.
  const personalName = "Lino " + ownsandOrganizationId;
  let pending: string | undefined;
  for (const org of all) {
    const { organizationId } = org;
    const { link } = await links.getOwnSandLink({ organizationId });
    if (link?.ownsandOrganizationId === ownsandOrganizationId) {
      if (link.state !== OwnSandLinkState.ACTIVE) throw "configuration";
      return organizationId;
    }
    if (!link && org.name === personalName && org.callerRole === Role.OWNER) {
      const { members, nextPageToken } = await createClient(
        MemberService,
        transport,
      ).listMembers({ organizationId, pageSize: 2 });
      if (members.length === 1 && !nextPageToken) pending = organizationId;
    }
  }
  const organizationId =
    pending ??
    (await organizations.createOrganization({ name: personalName }))
      .organization?.organizationId;
  if (!organizationId) throw "configuration";
  const { apiKey, apiKeySecret } = await keys.createApiKey({
    organizationId: ownsandOrganizationId,
    name: "Lino · SandRun",
  });
  if (!apiKey?.apiKeyId || !apiKeySecret) throw "configuration";
  try {
    const { link } = await links.setOwnSandLink({
      organizationId,
      ownsandOrganizationId,
      ownsandApiKey: apiKeySecret,
      createOnly: true,
    });
    if (
      link?.ownsandOrganizationId !== ownsandOrganizationId ||
      link.state !== OwnSandLinkState.ACTIVE
    )
      throw "configuration";
  } catch (error) {
    // A transport failure may hide a committed link. Never revoke its key
    // unless SandRun definitively rejected the command or has no such link.
    const definite =
      error instanceof ConnectError &&
      [
        Code.InvalidArgument,
        Code.AlreadyExists,
        Code.FailedPrecondition,
        Code.PermissionDenied,
        Code.NotFound,
      ].includes(error.code);
    if (
      definite ||
      (await links.getOwnSandLink({ organizationId })).link
        ?.ownsandOrganizationId !== ownsandOrganizationId
    ) {
      await keys.revokeApiKey({
        organizationId: ownsandOrganizationId,
        apiKeyId: apiKey.apiKeyId,
      });
    }
    throw error;
  }
  return organizationId;
}

async function ensureProfile(transport: Transport, organizationId: string) {
  const profiles = createClient(RunnerProfileService, transport);
  const crew = createClient(CrewService, transport);
  const all = await pages(async (pageToken) => {
    const { profiles: items, nextPageToken } =
      await profiles.listRunnerProfiles({
        organizationId,
        pageToken,
        pageSize: 200,
      });
    return { items, nextPageToken };
  });
  const profile =
    all.find((p) => p.name === name) ??
    (
      await profiles.createRunnerProfile({
        organizationId,
        profile: {
          name,
          workloadKind: WorkloadKind.DEV_SESSION,
          workspacePath: "/workspace",
          guestOs: GuestOs.LINUX,
          source: { case: "baseImage", value: GuestOs.LINUX },
          resources: resources(minimum),
          networkMode: NetworkMode.OUTBOUND,
          idleTtl: { seconds: 3600n },
          maxQueueWait: { seconds: 86400n },
        },
      })
    ).profile;
  if (
    !profile?.runnerProfileId ||
    profile.workloadKind !== WorkloadKind.DEV_SESSION ||
    profile.maxTtl ||
    profile.source.case !== "baseImage" ||
    profile.source.value !== GuestOs.LINUX ||
    profile.networkMode !== NetworkMode.OUTBOUND ||
    profile.workspacePath !== "/workspace" ||
    profile.guestOs !== GuestOs.LINUX ||
    profile.resources?.vcpuCount !== minimum.vcpuCount ||
    profile.resources.memoryMib !== BigInt(minimum.memoryMib) ||
    profile.resources.diskGib !== BigInt(minimum.diskGib)
  )
    throw "configuration";
  const runnerProfileId = profile.runnerProfileId;
  const { settings } = await crew.getOrganizationSettings({ organizationId });
  if (!settings) throw "configuration";
  if (!settings.allowedRunnerProfileIds.includes(runnerProfileId)) {
    await crew.updateOrganizationSettings({
      organizationId,
      settings: {
        allowedRunnerProfileIds: [
          ...settings.allowedRunnerProfileIds,
          runnerProfileId,
        ],
      },
      updateMask: { paths: ["allowed_runner_profile_ids"] },
    });
  }
  const available = await pages(async (pageToken) => {
    const { profiles: items, nextPageToken } = await crew.listRunnerProfiles({
      organizationId,
      pageToken,
      pageSize: 200,
    });
    return { items, nextPageToken };
  });
  if (
    !available.some(
      (p) => p.runnerProfileId === runnerProfileId && p.selectable && p.allowed,
    )
  )
    throw "configuration";
  return runnerProfileId;
}

export async function connectAssistant(
  transport: Transport,
  ownsandOrganizationId: string,
) {
  const organizationId = await runnerOrganization(
    transport,
    ownsandOrganizationId,
  );
  const runnerProfileId = await ensureProfile(transport, organizationId);
  const credentials = createClient(CredentialService, transport);
  const available = await pages(async (pageToken) => {
    const { credentials: items, nextPageToken } =
      await credentials.listVendorCredentials({
        organizationId,
        pageToken,
        pageSize: 200,
      });
    return { items, nextPageToken };
  });
  const vendors = available
    .filter((c) => c.scope === CredentialScope.USER)
    .map((c) => c.vendor);
  const vendor = vendors.includes(AgentVendor.OPENAI_CODEX)
    ? Vendor.CODEX
    : vendors.includes(AgentVendor.CLAUDE_CODE)
      ? Vendor.CLAUDE
      : undefined;
  if (!vendor) return { organizationId, ready: false };
  const lino = createClient(LinoService, transport);
  const { execution } = await lino.getHome({});
  if (execution?.organizationId) {
    // Adding a computer must not reroute work that belongs to another pool.
    if (
      execution.organizationId !== organizationId ||
      execution.runnerProfileId !== runnerProfileId
    )
      throw "configuration";
    if (
      (execution.vendor === Vendor.CLAUDE &&
        vendors.includes(AgentVendor.CLAUDE_CODE)) ||
      (execution.vendor === Vendor.CODEX &&
        vendors.includes(AgentVendor.OPENAI_CODEX))
    )
      return { organizationId, ready: true };
    return { organizationId, ready: false };
  }
  const result = await lino.configureExecution({
    organizationId,
    runnerProfileId,
    vendor,
  });
  if (
    result.execution?.runnerProfileId !== runnerProfileId ||
    result.execution.organizationId !== organizationId ||
    result.execution.vendor !== vendor
  )
    throw "configuration";
  return { organizationId, ready: true };
}
