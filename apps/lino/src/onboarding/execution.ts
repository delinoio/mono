// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import { LinoService, Vendor } from "@delino/lino-protos/v1/lino_pb";
import {
  GuestOs,
  NetworkMode,
  OwnSandLinkState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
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

export async function linkedPool(transport: Transport, organizationId: string) {
  const { link } = await createClient(
    OwnSandLinkService,
    transport,
  ).getOwnSandLink({ organizationId });
  if (!link?.ownsandOrganizationId || link.state !== OwnSandLinkState.ACTIVE)
    throw "configuration";
  return link.ownsandOrganizationId;
}

export async function configuredPool(transport: Transport) {
  const { execution } = await createClient(LinoService, transport).getHome({});
  if (!execution?.organizationId) return;
  return {
    poolId: await linkedPool(transport, execution.organizationId),
    runnerOrganizationId: execution.organizationId,
  };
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
  organizationId: string,
  configured: boolean,
) {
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
  if (!vendor) return false;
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
      return true;
    return false;
  }
  if (configured) throw "configuration";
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
  return true;
}
