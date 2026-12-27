// SPDX-License-Identifier: Apache-2.0
import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import {
  OrganizationKind,
  OrganizationRole,
  OrganizationService,
  Product as AccountsProduct,
  ProductRole,
} from "@delino/accounts-protos/v1/organization_pb";
import {
  AgentVendor,
  CredentialScope,
  ProfileIneligibility,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  CredentialService,
  SessionSecretWriteMode,
} from "@delino/sandcrew-protos/v1/credential_pb";
import { OrganizationService as SandCrewOrgService } from "@delino/sandcrew-protos/v1/organization_pb";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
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
import { Select, SelectOption } from "delino-ui/select";
import { Switch } from "delino-ui/switch";
import { Tabs, TabsList, TabsPanel, TabsTab } from "delino-ui/tabs";
import { TextField } from "delino-ui/text-field";
import { Textarea } from "delino-ui/textarea";
import { toast } from "delino-ui/toast";
import { useEffect, useMemo, useState } from "react";
import { formatTimestamp, pages } from "../api.ts";
import { useI18n } from "../i18n.ts";
import { hrefOf, Link } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { LoadingList, SectionCard } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";
import { AllowedFoldersCard } from "./local-agents.tsx";

enum AdminTab {
  Members = "members",
  Credentials = "credentials",
  Settings = "settings",
  Local = "local",
}

enum RetentionMode {
  Duration = "duration",
  Unlimited = "unlimited",
}

const ALL_PRODUCTS: Array<{ product: AccountsProduct; label: string }> = [
  { product: AccountsProduct.SANDCREW, label: "SandCrew" },
  { product: AccountsProduct.SANDRUN, label: "SandRun" },
  { product: AccountsProduct.OWNSAND, label: "OwnSand" },
  { product: AccountsProduct.SANDFLOW, label: "SandFlow" },
  { product: AccountsProduct.GATEWAY, label: "Gateway" },
];

export function AdminWorkspace({
  organizationId,
  organizationName,
}: {
  organizationId: string;
  organizationName: string;
}) {
  const { t, lang } = useI18n();
  const transport = useTransport();
  const workspace = useWorkspace();
  const [tab, setTab] = useState<AdminTab>(AdminTab.Members);
  const [inviteOpen, setInviteOpen] = useState(false);
  const [lastInvitationId, setLastInvitationId] = useState<string | null>(null);
  const [vendorCredOpen, setVendorCredOpen] = useState(false);
  const [secretOpen, setSecretOpen] = useState(false);
  const [deleteOrgOpen, setDeleteOrgOpen] = useState(false);
  const [renameDraft, setRenameDraft] = useState(organizationName);

  useEffect(() => {
    setRenameDraft(organizationName);
  }, [organizationName]);

  const orgService = useMemo(
    () => createClient(OrganizationService, transport),
    [transport],
  );
  const credService = useMemo(
    () => createClient(CredentialService, transport),
    [transport],
  );
  const sandcrewOrg = useMemo(
    () => createClient(SandCrewOrgService, transport),
    [transport],
  );

  const isTeam = workspace.selectedOrg?.kind === OrganizationKind.TEAM;
  const isOrgOwner = workspace.orgRole === OrganizationRole.OWNER;
  const isOwnerOrAdmin =
    isOrgOwner || workspace.orgRole === OrganizationRole.ADMIN;

  const members = useQuery({
    queryKey: ["org-members", organizationId],
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await orgService.listOrganizationMembers(
          { organizationId, pageSize: 200, pageToken },
          { signal },
        );
        return { items: res.members, nextPageToken: res.nextPageToken };
      }),
  });

  const vendorCredentials = useQuery({
    queryKey: ["vendor-credentials", organizationId],
    enabled: tab === AdminTab.Credentials,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await credService.listVendorCredentials(
          { organizationId, pageToken },
          { signal },
        );
        return { items: res.credentials, nextPageToken: res.nextPageToken };
      }),
  });

  const sessionSecrets = useQuery({
    queryKey: ["session-secrets", organizationId],
    enabled: tab === AdminTab.Credentials,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await credService.listSessionSecrets(
          { organizationId, pageToken },
          { signal },
        );
        return { items: res.secrets, nextPageToken: res.nextPageToken };
      }),
  });

  const sandcrewSettings = useQuery({
    queryKey: ["sandcrew-org-settings", organizationId],
    enabled: tab === AdminTab.Settings,
    queryFn: async ({ signal }) => {
      const res = await sandcrewOrg.getOrganizationSettings(
        { organizationId },
        { signal },
      );
      return { organizationId, settings: res.settings ?? null };
    },
  });

  const runnerProfiles = useQuery({
    queryKey: ["sandcrew-admin-profiles", organizationId],
    enabled: tab === AdminTab.Settings,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await sandcrewOrg.listRunnerProfiles(
          { organizationId, pageToken },
          { signal },
        );
        return { items: res.profiles, nextPageToken: res.nextPageToken };
      }),
  });

  const setOrgRole = useMutation({
    mutationFn: ({
      membershipId,
      role,
    }: {
      membershipId: string;
      role: OrganizationRole;
    }) =>
      orgService.setOrganizationRole({ organizationId, membershipId, role }),
    onSuccess: () => {
      toast.success(t("admin.roleUpdated"));
      void members.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const setProductRole = useMutation({
    mutationFn: async ({
      membershipId,
      product,
      role,
    }: {
      membershipId: string;
      product: AccountsProduct;
      role: ProductRole;
    }) => {
      if (role === ProductRole.UNSPECIFIED) {
        await orgService.revokeProductAccess({
          organizationId,
          membershipId,
          product,
        });
      } else {
        await orgService.setProductAccess({
          organizationId,
          membershipId,
          grant: { product, role },
        });
      }
    },
    onSuccess: () => {
      toast.success(t("admin.accessUpdated"));
      void members.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const removeMember = useMutation({
    mutationFn: (membershipId: string) =>
      orgService.removeOrganizationMember({ organizationId, membershipId }),
    onSuccess: () => {
      toast.success(t("admin.memberRemoved"));
      void members.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const revokeInvite = useMutation({
    mutationFn: (invitationId: string) =>
      orgService.revokeOrganizationInvitation({ organizationId, invitationId }),
    onSuccess: () => {
      setLastInvitationId(null);
      toast.success(t("admin.inviteRevoked"));
    },
    onError: () => toast.error(t("error.internal")),
  });

  const renameOrg = useMutation({
    mutationFn: () =>
      orgService.renameOrganization({
        organizationId,
        name: renameDraft.trim(),
      }),
    onSuccess: () => {
      toast.success(t("admin.orgRenamed"));
      workspace.retryOrganizations();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const deleteOrg = useMutation({
    mutationFn: () => orgService.deleteOrganization({ organizationId }),
    onSuccess: () => {
      setDeleteOrgOpen(false);
      toast.success(t("admin.orgDeleted"));
      workspace.retryOrganizations();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const deleteVendorCred = useMutation({
    mutationFn: (vendorCredentialId: string) =>
      credService.deleteVendorCredential({
        organizationId,
        vendorCredentialId,
      }),
    onSuccess: () => {
      toast.success(t("admin.credentialDeleted"));
      void vendorCredentials.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const deleteSecret = useMutation({
    mutationFn: (sessionSecretId: string) =>
      credService.deleteSessionSecret({ organizationId, sessionSecretId }),
    onSuccess: () => {
      toast.success(t("admin.secretDeleted"));
      void sessionSecrets.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const [settingsOrgId, setSettingsOrgId] = useState<string | null>(null);
  const [allowedProfiles, setAllowedProfiles] = useState<string[]>([]);
  const [pauseMinutes, setPauseMinutes] = useState<number | null>(30);
  const [loadedPauseDelaySeconds, setLoadedPauseDelaySeconds] = useState<
    bigint | null
  >(null);
  const [pauseDelayEdited, setPauseDelayEdited] = useState(false);
  const [retentionMode, setRetentionMode] = useState<RetentionMode>(
    RetentionMode.Duration,
  );
  const [retentionDays, setRetentionDays] = useState<number | null>(14);

  useEffect(() => {
    const entry = sandcrewSettings.data;
    if (!entry || entry.organizationId !== organizationId || !entry.settings) {
      setSettingsOrgId(null);
      setLoadedPauseDelaySeconds(null);
      setPauseDelayEdited(false);
      return;
    }
    const s = entry.settings;
    setAllowedProfiles([...s.allowedRunnerProfileIds]);
    if (s.pauseDelay?.seconds) {
      setLoadedPauseDelaySeconds(s.pauseDelay.seconds);
      setPauseMinutes(
        Math.max(1, Math.round(Number(s.pauseDelay.seconds) / 60)),
      );
    } else {
      setLoadedPauseDelaySeconds(null);
    }
    setPauseDelayEdited(false);
    if (s.pausedSessionRetention?.retention.case === "unlimited") {
      setRetentionMode(RetentionMode.Unlimited);
    } else if (s.pausedSessionRetention?.retention.case === "duration") {
      setRetentionMode(RetentionMode.Duration);
      setRetentionDays(
        Math.max(
          1,
          Math.round(
            Number(s.pausedSessionRetention.retention.value.seconds) / 86_400,
          ),
        ),
      );
    }
    setSettingsOrgId(organizationId);
  }, [organizationId, sandcrewSettings.data]);

  const sandcrewSettingsReady =
    settingsOrgId === organizationId &&
    sandcrewSettings.isSuccess &&
    !sandcrewSettings.isFetching &&
    Boolean(sandcrewSettings.data?.settings);

  const saveSandCrewSettings = useMutation({
    mutationFn: () => {
      const paths = ["allowed_runner_profile_ids", "paused_session_retention"];
      const pauseDelay =
        pauseDelayEdited || loadedPauseDelaySeconds === null
          ? durationFromMs((pauseMinutes ?? 30) * 60_000)
          : durationFromMs(Number(loadedPauseDelaySeconds) * 1000);
      if (pauseDelayEdited) {
        paths.push("pause_delay");
      }
      return sandcrewOrg.updateOrganizationSettings({
        organizationId,
        settings: {
          organizationId,
          allowedRunnerProfileIds: allowedProfiles,
          pauseDelay,
          pausedSessionRetention: {
            retention:
              retentionMode === RetentionMode.Unlimited
                ? { case: "unlimited", value: true }
                : {
                    case: "duration",
                    value: durationFromMs((retentionDays ?? 14) * 86_400_000),
                  },
          },
        },
        updateMask: { paths },
      });
    },
    onSuccess: () => {
      toast.success(t("admin.settingsSaved"));
      void sandcrewSettings.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>{t("nav.admin")}</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.admin")}
        description={t("admin.intro")}
        meta={
          <Badge variant={BadgeVariant.Neutral}>
            {isTeam ? t("organizations.team") : t("organizations.personal")}
          </Badge>
        }
        action={
          isOwnerOrAdmin ? (
            <Button onClick={() => setInviteOpen(true)}>
              + {t("admin.inviteMember")}
            </Button>
          ) : undefined
        }
      />

      {lastInvitationId ? (
        <Banner
          variant={BannerVariant.Info}
          actions={
            <div className="header-action-row">
              <Button
                size={ButtonSize.Small}
                variant={ButtonVariant.Secondary}
                onClick={() => {
                  void navigator.clipboard?.writeText(lastInvitationId);
                  toast.success(t("common.copied"));
                }}
              >
                {t("common.copy")}
              </Button>
              <Button
                size={ButtonSize.Small}
                variant={ButtonVariant.Danger}
                onClick={() => revokeInvite.mutate(lastInvitationId)}
              >
                {t("common.revoke")}
              </Button>
            </div>
          }
        >
          <strong>{t("admin.inviteCreated")}</strong>{" "}
          <code className="mono">{lastInvitationId}</code>
        </Banner>
      ) : null}

      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (value) setTab(value as AdminTab);
        }}
      >
        <TabsList aria-label={t("nav.admin")}>
          <TabsTab value={AdminTab.Members}>
            {t("admin.tab.members")} ({(members.data ?? []).length})
          </TabsTab>
          <TabsTab value={AdminTab.Credentials}>
            {t("admin.tab.credentials")}
          </TabsTab>
          <TabsTab value={AdminTab.Settings}>
            {t("admin.tab.sandcrewSettings")}
          </TabsTab>
          {workspace.isDesktop ? (
            <TabsTab value={AdminTab.Local}>{t("nav.localAgents")}</TabsTab>
          ) : null}
        </TabsList>

        <TabsPanel value={AdminTab.Members}>
          <div className="section-stack">
            <SectionCard
              title={t("admin.tab.members")}
              count={members.data?.length}
              action={
                isOwnerOrAdmin ? (
                  <Button
                    size={ButtonSize.Small}
                    onClick={() => setInviteOpen(true)}
                  >
                    + {t("admin.inviteMember")}
                  </Button>
                ) : undefined
              }
            >
              {members.isError ? (
                <Failure error={members.error} retry={members.refetch} />
              ) : !members.data ? (
                <LoadingList rows={3} />
              ) : members.data.length === 0 ? (
                <EmptyState title={t("admin.noMembers")} />
              ) : (
                <div className="section-stack">
                  {members.data.map((member) => {
                    const isOwner = member.role === OrganizationRole.OWNER;
                    return (
                      <div key={member.membershipId} className="section">
                        <div className="section-header">
                          <div className="list-main">
                            <span className="list-title mono">
                              {member.userId}
                            </span>
                            <span className="list-sub">
                              {OrganizationRole[member.role]}
                            </span>
                          </div>
                          <div className="list-end">
                            {isOwner ? (
                              <Badge variant={BadgeVariant.AccentSubtle}>
                                Owner
                              </Badge>
                            ) : isOwnerOrAdmin ? (
                              <>
                                {isOrgOwner ? (
                                  <Select
                                    label={t("admin.orgRole")}
                                    value={String(member.role)}
                                    onValueChange={(value) => {
                                      if (value) {
                                        setOrgRole.mutate({
                                          membershipId: member.membershipId,
                                          role: Number(
                                            value,
                                          ) as OrganizationRole,
                                        });
                                      }
                                    }}
                                  >
                                    <SelectOption
                                      value={String(OrganizationRole.ADMIN)}
                                    >
                                      Admin
                                    </SelectOption>
                                    <SelectOption
                                      value={String(OrganizationRole.MEMBER)}
                                    >
                                      Member
                                    </SelectOption>
                                  </Select>
                                ) : null}
                                <Button
                                  size={ButtonSize.Small}
                                  variant={ButtonVariant.Danger}
                                  onClick={() =>
                                    removeMember.mutate(member.membershipId)
                                  }
                                >
                                  {t("common.remove")}
                                </Button>
                              </>
                            ) : null}
                          </div>
                        </div>

                        <div className="field-row">
                          {ALL_PRODUCTS.map(({ product, label }) => {
                            const currentGrant = member.grants.find(
                              (g) => g.product === product,
                            );
                            const currentRole = isOwner
                              ? ProductRole.ADMIN
                              : (currentGrant?.role ?? ProductRole.UNSPECIFIED);
                            return (
                              <Select
                                key={label}
                                label={`${label} (${member.userId})`}
                                value={String(currentRole)}
                                disabled={isOwner || !isOrgOwner}
                                onValueChange={(value) => {
                                  if (value !== null) {
                                    setProductRole.mutate({
                                      membershipId: member.membershipId,
                                      product,
                                      role: Number(value) as ProductRole,
                                    });
                                  }
                                }}
                              >
                                <SelectOption
                                  value={String(ProductRole.UNSPECIFIED)}
                                >
                                  {t("admin.access.none")}
                                </SelectOption>
                                <SelectOption
                                  value={String(ProductRole.MEMBER)}
                                >
                                  Member
                                </SelectOption>
                                <SelectOption value={String(ProductRole.ADMIN)}>
                                  Admin
                                </SelectOption>
                              </Select>
                            );
                          })}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </SectionCard>

            {isTeam && isOwnerOrAdmin ? (
              <SectionCard title={t("admin.teamSettings")}>
                <div className="inline-form">
                  <TextField
                    label={t("organizations.name")}
                    value={renameDraft}
                    onValueChange={setRenameDraft}
                  />
                  <Button
                    disabled={
                      !renameDraft.trim() ||
                      renameDraft.trim() === organizationName ||
                      renameOrg.isPending
                    }
                    onClick={() => renameOrg.mutate()}
                  >
                    {t("common.save")}
                  </Button>
                </div>
                {isOrgOwner ? (
                  <div className="form-actions">
                    <Button
                      variant={ButtonVariant.Danger}
                      onClick={() => setDeleteOrgOpen(true)}
                    >
                      {t("admin.deleteOrg")}
                    </Button>
                  </div>
                ) : null}
              </SectionCard>
            ) : null}
          </div>
        </TabsPanel>

        <TabsPanel value={AdminTab.Credentials}>
          <div className="two-col-grid">
            <SectionCard
              title={t("admin.vendorCredentials")}
              count={vendorCredentials.data?.length}
              action={
                <Button
                  size={ButtonSize.Small}
                  onClick={() => setVendorCredOpen(true)}
                >
                  + {t("admin.addCredential")}
                </Button>
              }
            >
              {vendorCredentials.isError ? (
                <Failure
                  error={vendorCredentials.error}
                  retry={vendorCredentials.refetch}
                />
              ) : !vendorCredentials.data ? (
                <LoadingList rows={2} />
              ) : vendorCredentials.data.length === 0 ? (
                <EmptyState title={t("admin.noCredentials")} />
              ) : (
                <ul className="list">
                  {vendorCredentials.data.map((cred) => (
                    <li key={cred.vendorCredentialId} className="list-row">
                      <div className="list-main">
                        <span className="list-title">
                          {cred.vendor === AgentVendor.CLAUDE_CODE
                            ? "Claude Code"
                            : "OpenAI Codex"}{" "}
                          · {VendorCredentialKind[cred.kind]}
                        </span>
                        <span className="list-sub">
                          {cred.scope === CredentialScope.ORGANIZATION
                            ? t("admin.scope.org")
                            : t("admin.scope.user")}{" "}
                          · {formatTimestamp(cred.valueSetAt, lang)}
                        </span>
                      </div>
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        onClick={() =>
                          deleteVendorCred.mutate(cred.vendorCredentialId)
                        }
                      >
                        {t("common.delete")}
                      </Button>
                    </li>
                  ))}
                </ul>
              )}
            </SectionCard>

            <SectionCard
              title={t("sessions.inspector.secrets")}
              count={sessionSecrets.data?.length}
              action={
                <Button
                  size={ButtonSize.Small}
                  onClick={() => setSecretOpen(true)}
                >
                  + {t("admin.addSecret")}
                </Button>
              }
            >
              {sessionSecrets.isError ? (
                <Failure
                  error={sessionSecrets.error}
                  retry={sessionSecrets.refetch}
                />
              ) : !sessionSecrets.data ? (
                <LoadingList rows={2} />
              ) : sessionSecrets.data.length === 0 ? (
                <EmptyState title={t("sessions.inspector.noSecrets")} />
              ) : (
                <ul className="list">
                  {sessionSecrets.data.map((sec) => (
                    <li key={sec.sessionSecretId} className="list-row">
                      <div className="list-main">
                        <span className="list-title mono">{sec.name}</span>
                        <span className="list-sub">
                          {formatTimestamp(sec.valueSetAt, lang)}
                        </span>
                      </div>
                      <Button
                        size={ButtonSize.Small}
                        variant={ButtonVariant.Danger}
                        onClick={() => deleteSecret.mutate(sec.sessionSecretId)}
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

        <TabsPanel value={AdminTab.Settings}>
          <SectionCard title={t("admin.tab.sandcrewSettings")}>
            {sandcrewSettings.isError ? (
              <Failure
                error={sandcrewSettings.error}
                retry={sandcrewSettings.refetch}
              />
            ) : (
              <div className="form">
                <Switch
                  checked={retentionMode === RetentionMode.Unlimited}
                  onCheckedChange={(checked) =>
                    setRetentionMode(
                      checked
                        ? RetentionMode.Unlimited
                        : RetentionMode.Duration,
                    )
                  }
                  label={t("admin.retentionUnlimited")}
                />
                <div className="field-row">
                  <NumberInput
                    label={t("admin.pauseDelayMinutes")}
                    value={pauseMinutes}
                    onValueChange={(next) => {
                      setPauseMinutes(next);
                      setPauseDelayEdited(true);
                    }}
                    description={
                      !pauseDelayEdited &&
                      loadedPauseDelaySeconds !== null &&
                      loadedPauseDelaySeconds % 60n !== 0n
                        ? `${loadedPauseDelaySeconds.toString()}s`
                        : undefined
                    }
                    min={1}
                    max={1440}
                  />
                  {retentionMode === RetentionMode.Duration ? (
                    <NumberInput
                      label={t("admin.retentionDays")}
                      value={retentionDays}
                      onValueChange={setRetentionDays}
                      min={1}
                      max={365}
                    />
                  ) : null}
                </div>
                {(runnerProfiles.data ?? []).length > 0 ? (
                  <div className="section-stack">
                    <span className="list-title">
                      {t("admin.allowedProfiles")}
                    </span>
                    {runnerProfiles.data!.map((prof) => {
                      const checked = allowedProfiles.includes(
                        prof.runnerProfileId,
                      );
                      const ineligibilityReasons = prof.ineligibility.map(
                        (reason) => {
                          switch (reason) {
                            case ProfileIneligibility.HAS_MAXIMUM_LIFETIME:
                              return t("admin.profileIneligible.maxLifetime");
                            case ProfileIneligibility.NETWORK_NOT_OUTBOUND:
                              return t("admin.profileIneligible.network");
                            case ProfileIneligibility.GUEST_OS_UNSUPPORTED:
                              return t("admin.profileIneligible.guestOs");
                            default:
                              return t("admin.profileIneligible.generic");
                          }
                        },
                      );
                      const description =
                        ineligibilityReasons.length > 0
                          ? ineligibilityReasons.join(" · ")
                          : !prof.selectable
                            ? t("admin.profileIneligible.generic")
                            : undefined;
                      return (
                        <Checkbox
                          key={prof.runnerProfileId}
                          checked={checked}
                          disabled={!prof.selectable && !checked}
                          description={description}
                          onCheckedChange={(next) => {
                            if (next && !prof.selectable) return;
                            setAllowedProfiles((prev) =>
                              next
                                ? [...new Set([...prev, prof.runnerProfileId])]
                                : prev.filter(
                                    (id) => id !== prof.runnerProfileId,
                                  ),
                            );
                          }}
                          label={`${prof.name} (${prof.vcpuCount} vCPU)`}
                        />
                      );
                    })}
                  </div>
                ) : null}
                <div className="form-actions">
                  <Button
                    disabled={
                      !sandcrewSettingsReady || saveSandCrewSettings.isPending
                    }
                    onClick={() => {
                      if (!sandcrewSettingsReady) return;
                      saveSandCrewSettings.mutate();
                    }}
                  >
                    {t("common.save")}
                  </Button>
                </div>
              </div>
            )}
          </SectionCard>
        </TabsPanel>

        {workspace.isDesktop ? (
          <TabsPanel value={AdminTab.Local}>
            <div className="section-stack">
              <AllowedFoldersCard />
              <div className="form-actions">
                <Link
                  to={hrefOf("sessions", "local")}
                  className="dui-button"
                  data-variant="primary"
                  data-size="medium"
                >
                  {t("sessions.openLocalAgents")}
                </Link>
              </div>
            </div>
          </TabsPanel>
        ) : null}
      </Tabs>

      <InviteMemberDialog
        open={inviteOpen}
        onOpenChange={setInviteOpen}
        orgService={orgService}
        organizationId={organizationId}
        onInvited={(id) => setLastInvitationId(id)}
      />
      <AddVendorCredentialDialog
        open={vendorCredOpen}
        onOpenChange={setVendorCredOpen}
        credService={credService}
        organizationId={organizationId}
        onSaved={() => void vendorCredentials.refetch()}
      />
      <AddSessionSecretDialog
        open={secretOpen}
        onOpenChange={setSecretOpen}
        credService={credService}
        organizationId={organizationId}
        onSaved={() => void sessionSecrets.refetch()}
      />

      <AlertDialog open={deleteOrgOpen} onOpenChange={setDeleteOrgOpen}>
        <AlertDialogContent>
          <AlertDialogTitle>{t("admin.deleteOrgTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("admin.deleteOrgDescription")}
          </AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose variant={ButtonVariant.Secondary}>
              {t("common.cancel")}
            </AlertDialogClose>
            <Button
              variant={ButtonVariant.Danger}
              disabled={deleteOrg.isPending}
              onClick={() => deleteOrg.mutate()}
            >
              {t("admin.deleteOrg")}
            </Button>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

function InviteMemberDialog({
  open,
  onOpenChange,
  orgService,
  organizationId,
  onInvited,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  orgService: ReturnType<typeof createClient<typeof OrganizationService>>;
  organizationId: string;
  onInvited: (invitationId: string) => void;
}) {
  const { t } = useI18n();
  const [email, setEmail] = useState("");

  const invite = useMutation({
    mutationFn: () =>
      orgService.inviteOrganizationMember({
        organizationId,
        email: email.trim(),
      }),
    onSuccess: (res) => {
      setEmail("");
      onOpenChange(false);
      onInvited(res.invitationId);
      toast.success(t("admin.inviteCreated"));
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("admin.inviteMember")}</DialogTitle>
        <DialogDescription>{t("admin.inviteMemberHelp")}</DialogDescription>
        <TextField
          label={t("admin.email")}
          type="email"
          value={email}
          onValueChange={setEmail}
          placeholder="teammate@company.com"
        />
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={!email.trim() || invite.isPending}
            onClick={() => invite.mutate()}
          >
            {t("admin.sendInvite")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}

function AddVendorCredentialDialog({
  open,
  onOpenChange,
  credService,
  organizationId,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  credService: ReturnType<typeof createClient<typeof CredentialService>>;
  organizationId: string;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [scope, setScope] = useState<CredentialScope>(CredentialScope.USER);
  const [vendor, setVendor] = useState<AgentVendor>(AgentVendor.CLAUDE_CODE);
  const [value, setValue] = useState("");

  const kind = VendorCredentialKind.API_KEY;

  const save = useMutation({
    mutationFn: () =>
      credService.setVendorCredential({
        organizationId,
        scope,
        vendor,
        kind,
        value: new TextEncoder().encode(value),
      }),
    onSuccess: () => {
      setValue("");
      onOpenChange(false);
      toast.success(t("admin.credentialSaved"));
      onSaved();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("admin.addCredential")}</DialogTitle>
        <DialogDescription>{t("admin.addCredentialHelp")}</DialogDescription>
        <div className="form">
          <div className="field-row">
            <Select
              label={t("admin.scope")}
              value={String(scope)}
              onValueChange={(v) => {
                if (v) setScope(Number(v) as CredentialScope);
              }}
            >
              <SelectOption value={String(CredentialScope.USER)}>
                {t("admin.scope.user")}
              </SelectOption>
              <SelectOption value={String(CredentialScope.ORGANIZATION)}>
                {t("admin.scope.org")}
              </SelectOption>
            </Select>
            <Select
              label={t("sessions.vendor")}
              value={String(vendor)}
              onValueChange={(v) => {
                if (v) setVendor(Number(v) as AgentVendor);
              }}
            >
              <SelectOption value={String(AgentVendor.CLAUDE_CODE)}>
                Claude Code
              </SelectOption>
              <SelectOption value={String(AgentVendor.OPENAI_CODEX)}>
                OpenAI Codex
              </SelectOption>
            </Select>
          </div>
          <TextField
            label={t("admin.secretValue")}
            type="password"
            value={value}
            onValueChange={setValue}
          />
        </div>
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={!value.trim() || save.isPending}
            onClick={() => save.mutate()}
          >
            {t("common.save")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}

function AddSessionSecretDialog({
  open,
  onOpenChange,
  credService,
  organizationId,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  credService: ReturnType<typeof createClient<typeof CredentialService>>;
  organizationId: string;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [nameError, setNameError] = useState<string | undefined>(undefined);

  const save = useMutation({
    mutationFn: () =>
      credService.setSessionSecret({
        organizationId,
        name: name.trim(),
        value,
        writeMode: SessionSecretWriteMode.CREATE,
      }),
    onSuccess: () => {
      setName("");
      setValue("");
      setNameError(undefined);
      onOpenChange(false);
      toast.success(t("admin.secretSaved"));
      onSaved();
    },
    onError: (err) => {
      if (err instanceof ConnectError && err.code === Code.AlreadyExists) {
        const message = t("admin.secretAlreadyExists");
        setNameError(message);
        toast.error(message);
        return;
      }
      toast.error(t("error.internal"));
    },
  });

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) setNameError(undefined);
        onOpenChange(next);
      }}
    >
      <DialogContent>
        <DialogTitle>{t("admin.addSecret")}</DialogTitle>
        <DialogDescription>{t("admin.addSecretHelp")}</DialogDescription>
        <div className="form">
          <TextField
            label={t("admin.secretName")}
            value={name}
            onValueChange={(next) => {
              setName(next);
              if (nameError) setNameError(undefined);
            }}
            error={nameError}
            placeholder="GITHUB_TOKEN"
          />
          <Textarea
            label={t("admin.secretValue")}
            rows={3}
            value={value}
            onValueChange={setValue}
          />
        </div>
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={!name.trim() || !value || save.isPending}
            onClick={() => save.mutate()}
          >
            {t("common.save")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}
