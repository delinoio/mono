// SPDX-License-Identifier: Apache-2.0
import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  AgentVersionPolicyMode,
  ApiKeyState,
  BaseImage,
  DeviceState,
  EnrollmentTokenState,
  HostOs,
  NetworkMode,
  SandboxState,
  SnapshotExportState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceService,
} from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  type Snapshot,
  SnapshotService,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { EmptyState } from "delino-ui/empty-state";
import { NumberInput } from "delino-ui/number-input";
import { PageHeader } from "delino-ui/page-header";
import { Progress } from "delino-ui/progress";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { Tabs, TabsList, TabsPanel, TabsTab } from "delino-ui/tabs";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useEffect, useMemo, useRef, useState } from "react";
import { formatTimestamp, pages, useRequestIds } from "../api.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { Failure } from "../ui/failure.tsx";
import { LoadingList, SectionCard } from "../ui/screen.tsx";

export enum EnvTab {
  Sandboxes = "sandboxes",
  Devices = "devices",
  Snapshots = "snapshots",
  Tokens = "tokens",
  ApiKeys = "api-keys",
}

const deviceLabels: MessageKey[] = [
  "enum.unknown",
  "labels.deviceState.online",
  "labels.deviceState.offline",
  "labels.deviceState.removed",
];

const sandboxLabels: MessageKey[] = [
  "enum.unknown",
  "labels.sandboxState.creating",
  "labels.sandboxState.running",
  "labels.sandboxState.paused",
  "labels.sandboxState.deleting",
  "labels.sandboxState.deleted",
  "labels.sandboxState.failed",
  "labels.sandboxState.unreachable",
];

const osNames: Record<number, string> = {
  [HostOs.LINUX]: "Linux",
  [HostOs.MACOS]: "macOS",
  [HostOs.WINDOWS]: "Windows",
};

function sandboxStateTone(state: SandboxState): BadgeVariant {
  if (state === SandboxState.RUNNING) return BadgeVariant.Success;
  if (state === SandboxState.CREATING) return BadgeVariant.AccentSubtle;
  if (state === SandboxState.PAUSED) return BadgeVariant.Warning;
  if (state === SandboxState.FAILED || state === SandboxState.UNREACHABLE) {
    return BadgeVariant.DangerSubtle;
  }
  return BadgeVariant.Neutral;
}

function enrollmentCommand(token: string): string {
  // ownsand-agent enroll reads the token from stdin or --token-file, never as a flag.
  return `printf '%s\\n' '${token.replaceAll("'", "'\\''")}' | ownsand-agent enroll`;
}

function sandboxExecCommand(sandboxId: string): string {
  return `delino ownsand sandbox exec ${sandboxId} -- sh`;
}

function isSnapshotPending(snapshot: {
  state: SnapshotState;
  exportState: SnapshotExportState;
}): boolean {
  return (
    snapshot.state === SnapshotState.CREATING ||
    snapshot.state === SnapshotState.DELETING ||
    snapshot.exportState === SnapshotExportState.EXPORTING
  );
}

export function EnvironmentsWorkspace({
  organizationId,
  organizationName,
  initialTab,
}: {
  organizationId: string;
  organizationName: string;
  initialTab?: string;
}) {
  const { t, lang } = useI18n();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const currentOrgRef = useRef(organizationId);
  currentOrgRef.current = organizationId;
  const validTab = Object.values(EnvTab).includes(initialTab as EnvTab)
    ? (initialTab as EnvTab)
    : EnvTab.Sandboxes;
  const [tab, setTab] = useState<EnvTab>(validTab);
  const [selectedSandboxId, setSelectedSandboxId] = useState("");
  const [createSandboxOpen, setCreateSandboxOpen] = useState(false);
  const [editingLimits, setEditingLimits] = useState<Device>();
  const [templateTarget, setTemplateTarget] = useState<string>();
  const [templateName, setTemplateName] = useState("");
  const [createdToken, setCreatedToken] = useState<{
    organizationId: string;
    value: string;
  }>();
  const [newKeyName, setNewKeyName] = useState("");
  const [createdKey, setCreatedKey] = useState<{
    organizationId: string;
    value: string;
  }>();
  const newTokenSecret =
    createdToken?.organizationId === organizationId ? createdToken.value : "";
  const newKeySecret =
    createdKey?.organizationId === organizationId ? createdKey.value : "";

  useEffect(() => {
    setCreatedToken(undefined);
    setCreatedKey(undefined);
    setNewKeyName("");
  }, [organizationId]);

  const deviceService = useMemo(
    () => createClient(DeviceService, transport),
    [transport],
  );
  const sandboxService = useMemo(
    () => createClient(SandboxService, transport),
    [transport],
  );
  const snapshotService = useMemo(
    () => createClient(SnapshotService, transport),
    [transport],
  );
  const apiKeyService = useMemo(
    () => createClient(ApiKeyService, transport),
    [transport],
  );

  const devices = useQuery({
    queryKey: ["devices", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { devices: items, nextPageToken } =
          await deviceService.listDevices(
            { organizationId, pageToken },
            { signal },
          );
        return { items, nextPageToken };
      }),
  });

  const sandboxes = useQuery({
    queryKey: ["sandboxes", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { sandboxes: items, nextPageToken } =
          await sandboxService.listSandboxes(
            { organizationId, pageToken },
            { signal },
          );
        return { items, nextPageToken };
      }),
  });

  const snapshots = useQuery<Snapshot[]>({
    queryKey: ["snapshots", organizationId],
    refetchInterval: (query) =>
      (query.state.data ?? []).some(isSnapshotPending) ? 3000 : false,
    queryFn: async ({ signal }) => {
      try {
        return await pages(signal, async (pageToken) => {
          const { snapshots: items, nextPageToken } =
            await snapshotService.listSnapshots(
              { organizationId, pageToken },
              { signal },
            );
          return { items, nextPageToken };
        });
      } catch {
        return [];
      }
    },
  });

  const templates = useQuery({
    queryKey: ["templates", organizationId],
    enabled: tab === EnvTab.Snapshots,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { templates: items, nextPageToken } =
          await snapshotService.listTemplates(
            { organizationId, pageToken },
            { signal },
          );
        return { items, nextPageToken };
      }),
  });

  const tokens = useQuery({
    queryKey: ["enrollment-tokens", organizationId],
    enabled: tab === EnvTab.Tokens,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { tokens: items, nextPageToken } =
          await deviceService.listEnrollmentTokens(
            { organizationId, pageToken },
            { signal },
          );
        return { items, nextPageToken };
      }),
  });

  const versionPolicy = useQuery({
    queryKey: ["agent-version-policy", organizationId],
    enabled: tab === EnvTab.Devices,
    queryFn: async ({ signal }) => {
      try {
        const { policy } = await deviceService.getAgentVersionPolicy(
          { organizationId },
          { signal },
        );
        return policy ?? null;
      } catch {
        return null;
      }
    },
  });

  const apiKeys = useQuery({
    queryKey: ["ownsand-api-keys", organizationId],
    enabled: tab === EnvTab.ApiKeys,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { apiKeys: items, nextPageToken } =
          await apiKeyService.listApiKeys(
            { organizationId, pageToken },
            { signal },
          );
        return { items, nextPageToken };
      }),
  });

  const sandboxAction = useMutation({
    mutationFn: async ({
      sandboxId,
      kind,
    }: {
      sandboxId: string;
      kind: "pause" | "resume" | "delete" | "snapshot";
    }) => {
      if (kind === "pause") {
        await sandboxService.pauseSandbox({ organizationId, sandboxId });
      } else if (kind === "resume") {
        await sandboxService.resumeSandbox({ organizationId, sandboxId });
      } else if (kind === "delete") {
        await sandboxService.deleteSandbox({ organizationId, sandboxId });
      } else {
        await snapshotService.createSnapshot({ organizationId, sandboxId });
      }
    },
    onSuccess: (_, { kind }) => {
      if (kind === "snapshot") {
        toast.success(t("environments.snapshotStarted"));
        void snapshots.refetch();
      } else {
        void sandboxes.refetch();
      }
    },
  });

  const createToken = useMutation({
    mutationFn: async () => {
      const targetOrgId = organizationId;
      const res = await deviceService.createEnrollmentToken({
        organizationId: targetOrgId,
        ttl: durationFromMs(24 * 3600_000),
      });
      return {
        organizationId: targetOrgId,
        enrollmentToken: res.enrollmentToken,
      };
    },
    onSuccess: (res) => {
      void queryClient.invalidateQueries({
        queryKey: ["enrollment-tokens", res.organizationId],
      });
      if (currentOrgRef.current !== res.organizationId) return;
      setCreatedToken({
        organizationId: res.organizationId,
        value: res.enrollmentToken,
      });
      setTab(EnvTab.Tokens);
    },
  });

  const revokeToken = useMutation({
    mutationFn: (enrollmentTokenId: string) =>
      deviceService.revokeEnrollmentToken({
        organizationId,
        enrollmentTokenId,
      }),
    onSuccess: () => void tokens.refetch(),
  });

  const removeDevice = useMutation({
    mutationFn: (deviceId: string) =>
      deviceService.removeDevice({ organizationId, deviceId }),
    onSuccess: () => void devices.refetch(),
  });

  const updatePolicy = useMutation({
    mutationFn: (mode: AgentVersionPolicyMode) =>
      deviceService.updateAgentVersionPolicy({
        organizationId,
        mode,
        pinnedVersion: "",
      }),
    onSuccess: () => {
      toast.success(t("environments.policySaved"));
      void versionPolicy.refetch();
    },
  });

  const exportSnapshot = useMutation({
    mutationFn: (snapshotId: string) =>
      snapshotService.exportSnapshot({ organizationId, snapshotId }),
    onSuccess: () => void snapshots.refetch(),
  });

  const deleteSnapshot = useMutation({
    mutationFn: (snapshotId: string) =>
      snapshotService.deleteSnapshot({ organizationId, snapshotId }),
    onSuccess: () => void snapshots.refetch(),
  });

  const createTemplate = useMutation({
    mutationFn: () =>
      snapshotService.createTemplate({
        organizationId,
        snapshotId: templateTarget!,
        name: templateName.trim(),
      }),
    onSuccess: () => {
      setTemplateTarget(undefined);
      setTemplateName("");
      toast.success(t("environments.templateCreated"));
      void templates.refetch();
    },
  });

  const deleteTemplate = useMutation({
    mutationFn: (templateId: string) =>
      snapshotService.deleteTemplate({ organizationId, templateId }),
    onSuccess: () => void templates.refetch(),
  });

  const createApiKey = useMutation({
    mutationFn: async () => {
      const targetOrgId = organizationId;
      const res = await apiKeyService.createApiKey({
        organizationId: targetOrgId,
        name: newKeyName.trim(),
      });
      return {
        organizationId: targetOrgId,
        apiKeySecret: res.apiKeySecret,
      };
    },
    onSuccess: (res) => {
      void queryClient.invalidateQueries({
        queryKey: ["ownsand-api-keys", res.organizationId],
      });
      if (currentOrgRef.current !== res.organizationId) return;
      setNewKeyName("");
      setCreatedKey({
        organizationId: res.organizationId,
        value: res.apiKeySecret,
      });
    },
  });

  const revokeApiKey = useMutation({
    mutationFn: (apiKeyId: string) =>
      apiKeyService.revokeApiKey({ organizationId, apiKeyId }),
    onSuccess: () => void apiKeys.refetch(),
  });

  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );

  const summary = useMemo(() => {
    const onlineDevices = (devices.data ?? []).filter(
      (d) => d.state === DeviceState.ONLINE,
    ).length;
    const running = (sandboxes.data ?? []).filter(
      (s) => s.state === SandboxState.RUNNING,
    ).length;
    const paused = (sandboxes.data ?? []).filter(
      (s) => s.state === SandboxState.PAUSED,
    ).length;
    return {
      onlineDevices,
      totalDevices: (devices.data ?? []).length,
      running,
      paused,
      snapshots: (snapshots.data ?? []).length,
    };
  }, [devices.data, sandboxes.data, snapshots.data]);

  const selectedSandbox =
    (sandboxes.data ?? []).find((s) => s.sandboxId === selectedSandboxId) ??
    sandboxes.data?.[0];

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>OwnSand</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.environments")}
        description={t("environments.intro")}
        meta={<Badge variant={BadgeVariant.Neutral}>OwnSand</Badge>}
        action={
          <div className="header-action-row">
            <Button onClick={() => setCreateSandboxOpen(true)}>
              + {t("environments.createSandbox")}
            </Button>
            <Button
              variant={ButtonVariant.Secondary}
              disabled={createToken.isPending}
              onClick={() => createToken.mutate()}
            >
              + {t("environments.enrollDevice")}
            </Button>
          </div>
        }
      />

      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (value) setTab(value as EnvTab);
        }}
      >
        <TabsList aria-label={t("nav.environments")}>
          <TabsTab value={EnvTab.Sandboxes}>
            {t("nav.sandboxes")} ({(sandboxes.data ?? []).length})
          </TabsTab>
          <TabsTab value={EnvTab.Devices}>
            {t("nav.devices")} ({(devices.data ?? []).length})
          </TabsTab>
          <TabsTab value={EnvTab.Snapshots}>
            {t("environments.tab.snapshots")}
          </TabsTab>
          <TabsTab value={EnvTab.Tokens}>
            {t("environments.tab.tokens")}
          </TabsTab>
          <TabsTab value={EnvTab.ApiKeys}>{t("compute.tab.apiKeys")}</TabsTab>
        </TabsList>

        <TabsPanel value={EnvTab.Sandboxes}>
          <div className="section-stack">
            <StatGrid className="kpi-grid">
              <StatCard
                label={t("devices.kpi.online")}
                value={`${formatNumber(summary.onlineDevices)} / ${formatNumber(summary.totalDevices)}`}
                tone={
                  summary.onlineDevices > 0
                    ? StatTone.Success
                    : StatTone.Default
                }
              />
              <StatCard
                label={t("sandboxes.kpi.running")}
                value={formatNumber(summary.running)}
                tone={summary.running > 0 ? StatTone.Accent : StatTone.Default}
              />
              <StatCard
                label={t("sandboxes.kpi.paused")}
                value={formatNumber(summary.paused)}
                tone={summary.paused > 0 ? StatTone.Warning : StatTone.Default}
              />
              <StatCard
                label={t("environments.tab.snapshots")}
                value={formatNumber(summary.snapshots)}
              />
            </StatGrid>

            {sandboxAction.isError ? (
              <Failure error={sandboxAction.error} />
            ) : null}

            <div className="two-col-grid">
              <SectionCard
                title={t("nav.sandboxes")}
                count={sandboxes.data?.length}
              >
                {sandboxes.isError ? (
                  <Failure error={sandboxes.error} retry={sandboxes.refetch} />
                ) : !sandboxes.data ? (
                  <LoadingList rows={3} />
                ) : sandboxes.data.length === 0 ? (
                  <EmptyState
                    title={t("sandboxes.empty.title")}
                    action={
                      <Button onClick={() => setCreateSandboxOpen(true)}>
                        + {t("environments.createSandbox")}
                      </Button>
                    }
                  />
                ) : (
                  <ul className="list" aria-label={t("nav.sandboxes")}>
                    {sandboxes.data.map((box) => {
                      const hostName =
                        devices.data?.find((d) => d.deviceId === box.deviceId)
                          ?.name || box.deviceId;
                      const isSelected =
                        selectedSandbox?.sandboxId === box.sandboxId;
                      return (
                        <li
                          key={box.sandboxId}
                          className={
                            isSelected
                              ? "list-row inbox-card-selected"
                              : "list-row"
                          }
                        >
                          <button
                            type="button"
                            className="list-main text-select-row"
                            onClick={() => setSelectedSandboxId(box.sandboxId)}
                          >
                            <span className="list-title mono">
                              {box.sandboxId}
                            </span>
                            <span className="list-sub">
                              {[
                                osNames[box.guestOs] ?? t("enum.unknown"),
                                hostName,
                              ].join(" · ")}
                            </span>
                          </button>
                          <div className="list-end">
                            <Badge variant={sandboxStateTone(box.state)}>
                              {t(sandboxLabels[box.state] ?? "enum.unknown")}
                            </Badge>
                            {box.state === SandboxState.RUNNING ||
                            box.state === SandboxState.PAUSED ? (
                              <Button
                                variant={
                                  box.state === SandboxState.RUNNING
                                    ? ButtonVariant.Secondary
                                    : ButtonVariant.Primary
                                }
                                size={ButtonSize.Small}
                                disabled={sandboxAction.isPending}
                                onClick={() =>
                                  sandboxAction.mutate({
                                    sandboxId: box.sandboxId,
                                    kind:
                                      box.state === SandboxState.RUNNING
                                        ? "pause"
                                        : "resume",
                                  })
                                }
                              >
                                {t(
                                  box.state === SandboxState.RUNNING
                                    ? "sandbox.pause"
                                    : "sandbox.resume",
                                )}
                              </Button>
                            ) : null}
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                )}
              </SectionCard>

              {selectedSandbox ? (
                <SectionCard
                  title={selectedSandbox.sandboxId}
                  action={
                    <div className="header-action-row">
                      {selectedSandbox.state === SandboxState.RUNNING ? (
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Secondary}
                          onClick={() =>
                            sandboxAction.mutate({
                              sandboxId: selectedSandbox.sandboxId,
                              kind: "snapshot",
                            })
                          }
                        >
                          {t("environments.snapshot")}
                        </Button>
                      ) : null}
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        onClick={() =>
                          sandboxAction.mutate({
                            sandboxId: selectedSandbox.sandboxId,
                            kind: "delete",
                          })
                        }
                      >
                        {t("common.delete")}
                      </Button>
                    </div>
                  }
                >
                  <div className="section-stack">
                    <div className="inspector-kv">
                      <span className="muted">{t("environments.guestOs")}</span>
                      <span>
                        {osNames[selectedSandbox.guestOs] ?? t("enum.unknown")}
                      </span>
                    </div>
                    <Progress
                      label={`vCPU (${selectedSandbox.resources?.vcpuCount ?? 0})`}
                      value={Math.min(
                        100,
                        (selectedSandbox.resources?.vcpuCount ?? 0) * 10,
                      )}
                    />
                    <Progress
                      label={`RAM (${Math.round(Number(selectedSandbox.resources?.memoryMib ?? 0n) / 1024)} GiB)`}
                      value={Math.min(
                        100,
                        Math.round(
                          Number(selectedSandbox.resources?.memoryMib ?? 0n) /
                            256,
                        ),
                      )}
                    />
                    <div className="terminal-panel">
                      {`$ ${sandboxExecCommand(selectedSandbox.sandboxId)}\n# State: ${t(sandboxLabels[selectedSandbox.state] ?? "enum.unknown")}\n# Disk: ${selectedSandbox.resources?.diskGib ?? 0} GiB · Network: ${NetworkMode[selectedSandbox.network?.mode ?? NetworkMode.OUTBOUND]}`}
                    </div>
                    <div className="form-actions">
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Secondary}
                        onClick={() => {
                          void navigator.clipboard?.writeText(
                            sandboxExecCommand(selectedSandbox.sandboxId),
                          );
                          toast.success(t("common.copied"));
                        }}
                      >
                        {t("environments.copyExec")}
                      </Button>
                    </div>
                  </div>
                </SectionCard>
              ) : null}
            </div>
          </div>
        </TabsPanel>

        <TabsPanel value={EnvTab.Devices}>
          <div className="section-stack">
            {versionPolicy.data ? (
              <SectionCard title={t("environments.versionPolicy")}>
                <div className="inline-form">
                  <Select
                    label={t("environments.versionPolicyMode")}
                    value={String(versionPolicy.data.mode)}
                    onValueChange={(value) => {
                      if (value)
                        updatePolicy.mutate(
                          Number(value) as AgentVersionPolicyMode,
                        );
                    }}
                  >
                    <SelectOption
                      value={String(AgentVersionPolicyMode.FOLLOW_DEFAULT)}
                    >
                      {t("environments.policy.follow")}
                    </SelectOption>
                    <SelectOption value={String(AgentVersionPolicyMode.HOLD)}>
                      {t("environments.policy.hold")}
                    </SelectOption>
                  </Select>
                </div>
              </SectionCard>
            ) : null}

            <SectionCard title={t("nav.devices")} count={devices.data?.length}>
              {devices.isError ? (
                <Failure error={devices.error} retry={devices.refetch} />
              ) : !devices.data ? (
                <LoadingList rows={2} />
              ) : devices.data.length === 0 ? (
                <EmptyState title={t("devices.empty.title")} />
              ) : (
                <ul className="list" aria-label={t("nav.devices")}>
                  {devices.data.map((d) => (
                    <li key={d.deviceId} className="list-row">
                      <div className="list-main">
                        <span className="list-title">
                          {d.name || d.deviceId}
                        </span>
                        <span className="list-sub">
                          {osNames[d.hostOs] ?? t("enum.unknown")}
                          {d.agentVersion ? ` · v${d.agentVersion}` : ""} ·{" "}
                          {d.allocation?.vcpuTotalCount ?? 0n}/
                          {d.effectiveVcpuLimitCount} vCPU
                        </span>
                      </div>
                      <div className="list-end">
                        <Badge
                          variant={
                            d.state === DeviceState.ONLINE
                              ? BadgeVariant.Success
                              : BadgeVariant.Neutral
                          }
                        >
                          {t(deviceLabels[d.state] ?? "enum.unknown")}
                        </Badge>
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Secondary}
                          onClick={() => setEditingLimits(d)}
                        >
                          {t("environments.limits")}
                        </Button>
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Danger}
                          onClick={() => removeDevice.mutate(d.deviceId)}
                        >
                          {t("common.remove")}
                        </Button>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </SectionCard>
          </div>
        </TabsPanel>

        <TabsPanel value={EnvTab.Snapshots}>
          <div className="two-col-grid">
            <SectionCard
              title={t("environments.snapshots")}
              count={(snapshots.data ?? []).length}
            >
              {(snapshots.data ?? []).length === 0 ? (
                <EmptyState title={t("environments.noSnapshots")} />
              ) : (
                <ul className="list">
                  {(snapshots.data ?? []).map((snap) => (
                    <li key={snap.snapshotId} className="list-row">
                      <div className="list-main">
                        <span className="list-title mono">
                          {snap.snapshotId}
                        </span>
                        <span className="list-sub">
                          {osNames[snap.guestOs] ?? t("enum.unknown")} ·{" "}
                          {SnapshotState[snap.state] ?? t("enum.unknown")}
                        </span>
                      </div>
                      <div className="list-end">
                        {snap.exportState ===
                          SnapshotExportState.NOT_EXPORTED ||
                        snap.exportState ===
                          SnapshotExportState.EXPORT_FAILED ? (
                          <Button
                            size={ButtonSize.Small}
                            variant={ButtonVariant.Secondary}
                            onClick={() =>
                              exportSnapshot.mutate(snap.snapshotId)
                            }
                          >
                            {t("environments.export")}
                          </Button>
                        ) : null}
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Secondary}
                          onClick={() => setTemplateTarget(snap.snapshotId)}
                        >
                          {t("environments.makeTemplate")}
                        </Button>
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Danger}
                          onClick={() => deleteSnapshot.mutate(snap.snapshotId)}
                        >
                          {t("common.delete")}
                        </Button>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </SectionCard>

            <SectionCard
              title={t("environments.templates")}
              count={templates.data?.length}
            >
              {!templates.data ? (
                <LoadingList rows={2} />
              ) : templates.data.length === 0 ? (
                <EmptyState title={t("environments.noTemplates")} />
              ) : (
                <ul className="list">
                  {templates.data.map((tpl) => (
                    <li key={tpl.templateId} className="list-row">
                      <div className="list-main">
                        <span className="list-title">{tpl.name}</span>
                        <span className="list-sub mono">{tpl.snapshotId}</span>
                      </div>
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        onClick={() => deleteTemplate.mutate(tpl.templateId)}
                      >
                        {t("common.delete")}
                      </Button>
                    </li>
                  ))}
                </ul>
              )}
            </SectionCard>
          </div>
        </TabsPanel>

        <TabsPanel value={EnvTab.Tokens}>
          <SectionCard
            title={t("environments.tab.tokens")}
            count={tokens.data?.length}
            action={
              <Button
                size={ButtonSize.Small}
                disabled={createToken.isPending}
                onClick={() => createToken.mutate()}
              >
                + {t("environments.enrollDevice")}
              </Button>
            }
          >
            {newTokenSecret ? (
              <div className="callout">
                <code className="mono">
                  {enrollmentCommand(newTokenSecret)}
                </code>
                <Button
                  size={ButtonSize.Small}
                  variant={ButtonVariant.Secondary}
                  onClick={() => {
                    void navigator.clipboard?.writeText(
                      enrollmentCommand(newTokenSecret),
                    );
                    toast.success(t("common.copied"));
                  }}
                >
                  {t("common.copy")}
                </Button>
              </div>
            ) : null}
            {!tokens.data ? (
              <LoadingList rows={2} />
            ) : tokens.data.length === 0 ? (
              <EmptyState title={t("environments.noTokens")} />
            ) : (
              <ul className="list">
                {tokens.data.map((tok) => (
                  <li key={tok.enrollmentTokenId} className="list-row">
                    <div className="list-main">
                      <span className="list-title mono">
                        {tok.tokenPrefix}…
                      </span>
                      <span className="list-sub">
                        {formatTimestamp(tok.expireTime, lang)}
                      </span>
                    </div>
                    <div className="list-end">
                      <Badge
                        variant={
                          tok.state === EnrollmentTokenState.PENDING
                            ? BadgeVariant.Success
                            : BadgeVariant.Neutral
                        }
                      >
                        {EnrollmentTokenState[tok.state] ?? t("enum.unknown")}
                      </Badge>
                      {tok.state === EnrollmentTokenState.PENDING ? (
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Danger}
                          onClick={() =>
                            revokeToken.mutate(tok.enrollmentTokenId)
                          }
                        >
                          {t("common.revoke")}
                        </Button>
                      ) : null}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>

        <TabsPanel value={EnvTab.ApiKeys}>
          <SectionCard
            title={t("compute.tab.apiKeys")}
            count={apiKeys.data?.length}
          >
            <form
              className="inline-form"
              onSubmit={(event) => {
                event.preventDefault();
                if (newKeyName.trim()) createApiKey.mutate();
              }}
            >
              <TextField
                label={t("apiKeys.name")}
                value={newKeyName}
                onValueChange={setNewKeyName}
              />
              <Button
                type="submit"
                disabled={createApiKey.isPending || !newKeyName.trim()}
              >
                + {t("common.create")}
              </Button>
            </form>
            {newKeySecret ? (
              <div className="callout">
                <code className="mono">{newKeySecret}</code>
                <Button
                  size={ButtonSize.Small}
                  variant={ButtonVariant.Secondary}
                  onClick={() => {
                    void navigator.clipboard?.writeText(newKeySecret);
                    toast.success(t("common.copied"));
                  }}
                >
                  {t("common.copy")}
                </Button>
              </div>
            ) : null}
            {!apiKeys.data ? (
              <LoadingList rows={2} />
            ) : apiKeys.data.length === 0 ? (
              <EmptyState title={t("apiKeys.empty")} />
            ) : (
              <ul className="list">
                {apiKeys.data.map((key) => (
                  <li key={key.apiKeyId} className="list-row">
                    <div className="list-main">
                      <span className="list-title">{key.name}</span>
                      <span className="list-sub mono">{key.keyPrefix}…</span>
                    </div>
                    <div className="list-end">
                      <Badge
                        variant={
                          key.state === ApiKeyState.ACTIVE
                            ? BadgeVariant.Success
                            : BadgeVariant.Neutral
                        }
                      >
                        {ApiKeyState[key.state] ?? t("enum.unknown")}
                      </Badge>
                      {key.state === ApiKeyState.ACTIVE ? (
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Danger}
                          onClick={() => revokeApiKey.mutate(key.apiKeyId)}
                        >
                          {t("common.revoke")}
                        </Button>
                      ) : null}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </SectionCard>
        </TabsPanel>
      </Tabs>

      <CreateSandboxDialog
        open={createSandboxOpen}
        onOpenChange={setCreateSandboxOpen}
        organizationId={organizationId}
        devices={devices.data ?? []}
        sandboxService={sandboxService}
        onCreated={() => void sandboxes.refetch()}
      />

      {editingLimits ? (
        <DeviceLimitsDialog
          device={editingLimits}
          organizationId={organizationId}
          deviceService={deviceService}
          onClose={() => setEditingLimits(undefined)}
          onSaved={() => {
            setEditingLimits(undefined);
            void devices.refetch();
          }}
        />
      ) : null}

      <Dialog
        open={templateTarget !== undefined}
        onOpenChange={(open) => {
          if (!open) setTemplateTarget(undefined);
        }}
      >
        <DialogContent>
          <DialogTitle>{t("environments.makeTemplate")}</DialogTitle>
          <DialogDescription>
            {t("environments.makeTemplateHelp")}
          </DialogDescription>
          <form
            className="form"
            onSubmit={(event) => {
              event.preventDefault();
              if (templateName.trim()) createTemplate.mutate();
            }}
          >
            <TextField
              label={t("environments.templateName")}
              value={templateName}
              onValueChange={setTemplateName}
              required
              autoFocus
            />
            <DialogActions>
              <DialogClose variant={ButtonVariant.Secondary}>
                {t("common.cancel")}
              </DialogClose>
              <Button
                type="submit"
                disabled={createTemplate.isPending || !templateName.trim()}
              >
                {t("common.create")}
              </Button>
            </DialogActions>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function CreateSandboxDialog({
  open,
  onOpenChange,
  organizationId,
  devices,
  sandboxService,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  organizationId: string;
  devices: Device[];
  sandboxService: ReturnType<typeof createClient<typeof SandboxService>>;
  onCreated: () => void;
}) {
  const { t } = useI18n();
  const ids = useRequestIds();
  const [baseImage, setBaseImage] = useState(BaseImage.LINUX);
  const [deviceId, setDeviceId] = useState("");
  const [vcpu, setVcpu] = useState<number | null>(4);
  const [memoryGib, setMemoryGib] = useState<number | null>(8);
  const [diskGib, setDiskGib] = useState<number | null>(40);

  const create = useMutation({
    mutationFn: async () => {
      // OwnSand scheduler rejects Windows guests with OUTBOUND networking.
      const networkMode =
        baseImage === BaseImage.WINDOWS
          ? NetworkMode.NONE
          : NetworkMode.OUTBOUND;
      const payload = {
        organizationId,
        baseImage,
        deviceId,
        vcpu: vcpu ?? 4,
        memoryGib: memoryGib ?? 8,
        diskGib: diskGib ?? 40,
        networkMode,
      };
      const key = JSON.stringify(payload);
      const res = await sandboxService.createSandbox({
        organizationId,
        idempotencyKey: ids.forInput(key),
        source: { source: { case: "baseImage", value: baseImage } },
        resources: {
          vcpuCount: payload.vcpu,
          memoryMib: BigInt(payload.memoryGib * 1024),
          diskGib: BigInt(payload.diskGib),
        },
        idleTtl: durationFromMs(60 * 60_000),
        placement: deviceId ? { deviceId } : undefined,
        network: { mode: networkMode },
      });
      ids.done(key);
      return res;
    },
    onSuccess: () => {
      onOpenChange(false);
      toast.success(t("environments.sandboxCreated"));
      onCreated();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("environments.createSandbox")}</DialogTitle>
        <DialogDescription>
          {t("environments.createSandboxHelp")}
        </DialogDescription>
        <form
          className="form"
          onSubmit={(event) => {
            event.preventDefault();
            create.mutate();
          }}
        >
          <div className="field-row">
            <Select
              label={t("environments.guestOs")}
              value={String(baseImage)}
              onValueChange={(v) => {
                if (v) setBaseImage(Number(v) as BaseImage);
              }}
            >
              <SelectOption value={String(BaseImage.LINUX)}>Linux</SelectOption>
              <SelectOption value={String(BaseImage.MACOS)}>macOS</SelectOption>
              <SelectOption value={String(BaseImage.WINDOWS)}>
                Windows
              </SelectOption>
            </Select>
            <Select
              label={t("environments.targetDevice")}
              value={deviceId || "__auto__"}
              onValueChange={(v) =>
                setDeviceId(v === "__auto__" || !v ? "" : v)
              }
            >
              <SelectOption value="__auto__">
                {t("environments.autoPlace")}
              </SelectOption>
              {devices.map((d) => (
                <SelectOption
                  key={d.deviceId}
                  value={d.deviceId}
                  label={d.name || d.deviceId}
                >
                  {d.name || d.deviceId}
                </SelectOption>
              ))}
            </Select>
          </div>
          <div className="field-row">
            <NumberInput
              label="vCPU"
              value={vcpu}
              onValueChange={setVcpu}
              min={1}
              max={64}
            />
            <NumberInput
              label="RAM (GiB)"
              value={memoryGib}
              onValueChange={setMemoryGib}
              min={1}
              max={256}
            />
            <NumberInput
              label="Disk (GiB)"
              value={diskGib}
              onValueChange={setDiskGib}
              min={10}
              max={1000}
            />
          </div>
          <DialogActions>
            <DialogClose variant={ButtonVariant.Secondary}>
              {t("common.cancel")}
            </DialogClose>
            <Button type="submit" disabled={create.isPending}>
              {t("common.create")}
            </Button>
          </DialogActions>
        </form>
      </DialogContent>
    </Dialog>
  );
}

const MAX_INT64 = 9223372036854775807n;

function parseNonNegativeInt64(raw: string): bigint | null {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const value = BigInt(trimmed);
  return value <= MAX_INT64 ? value : null;
}

function DeviceLimitsDialog({
  device,
  organizationId,
  deviceService,
  onClose,
  onSaved,
}: {
  device: Device;
  organizationId: string;
  deviceService: ReturnType<typeof createClient<typeof DeviceService>>;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [vcpu, setVcpu] = useState<number | null>(
    device.limits?.vcpuCount ?? 4,
  );
  const [memoryMibText, setMemoryMibText] = useState(
    String(device.limits?.memoryMib ?? 8192n),
  );
  const [diskGib, setDiskGib] = useState<number | null>(
    Number(device.limits?.diskGib ?? 100n),
  );
  const parsedMemoryMib = parseNonNegativeInt64(memoryMibText);

  const save = useMutation({
    mutationFn: () => {
      if (parsedMemoryMib === null) {
        throw new Error("Invalid memory limit");
      }
      return deviceService.replaceDeviceLimits({
        organizationId,
        deviceId: device.deviceId,
        preserveVcpuOvercommit: true,
        limits: {
          vcpuCount: vcpu ?? 0,
          memoryMib: parsedMemoryMib,
          diskGib: BigInt(diskGib ?? 0),
        },
      });
    },
    onSuccess: () => {
      toast.success(t("environments.limitsSaved"));
      onSaved();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogTitle>
          {t("environments.limits")} · {device.name || device.deviceId}
        </DialogTitle>
        <form
          className="form"
          onSubmit={(event) => {
            event.preventDefault();
            if (parsedMemoryMib !== null) save.mutate();
          }}
        >
          <div className="field-row">
            <NumberInput
              label="vCPU"
              value={vcpu}
              onValueChange={setVcpu}
              min={0}
              max={256}
            />
            <TextField
              label="RAM (MiB)"
              inputMode="numeric"
              value={memoryMibText}
              onValueChange={setMemoryMibText}
              required
            />
            <NumberInput
              label="Disk (GiB)"
              value={diskGib}
              onValueChange={setDiskGib}
              min={0}
              max={10000}
            />
          </div>
          <DialogActions>
            <DialogClose variant={ButtonVariant.Secondary}>
              {t("common.cancel")}
            </DialogClose>
            <Button
              type="submit"
              disabled={save.isPending || parsedMemoryMib === null}
            >
              {t("common.save")}
            </Button>
          </DialogActions>
        </form>
      </DialogContent>
    </Dialog>
  );
}
