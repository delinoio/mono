// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { FieldMaskSchema } from "@bufbuild/protobuf/wkt";
import {
  callUnaryMethod,
  createInfiniteQueryOptions,
  createQueryOptions,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { PasswordInput } from "delino-ui/password-input";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import {
  AgentCredential,
  type AgentIntegration,
  AgentIntegrationService,
  type CreateAgentIntegrationRequestSchema,
  type ListAgentIntegrationsResponse,
  type UpdateAgentIntegrationRequestSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import {
  AgentVendor,
  GitHubInstallationState,
  OwnSandLinkState,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type GitHubInstallation,
  GitHubService,
  type ListGitHubInstallationsResponse,
  type ListGitHubRunnerGroupsResponse,
} from "@delino/sandrun-protos/v1/github_pb";
import {
  type GetOwnSandLinkResponse,
  type OwnSandLink,
  OwnSandLinkAlreadyExistsSchema,
  OwnSandLinkRemovalInProgressSchema,
  OwnSandLinkService,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  invalidateServices,
  isAgentIntegrationAbsent,
  MAX_PAGE_SIZE,
  refreshWorkSource,
  resetOrganizationInfiniteList,
  resetOrganizationWorkLists,
  useAgentIntegrations,
} from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  CopyValue,
  Detail,
  Empty,
  ErrorNotice,
  FormDialog,
  ListPagination,
  Loading,
  PageHeader,
  QueryBoundary,
  StateBadge,
  showsFullError,
  usableQueryData,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { ownsandDevicesUrl } from "../config.ts";
import { enumLabel, formatTime, labels, vendorName } from "../format.ts";
import {
  type Localizer,
  type MessageKey,
  type Translate,
  useI18n,
} from "../i18n.ts";
import {
  AGENT_INTEGRATION_NAME_LIMIT,
  DisplayNameError,
  trimDisplayName,
  validateDisplayName,
} from "../name.ts";
import { externalNavigation } from "../navigation.ts";
import { can, Permission } from "../roles.ts";
import { useRouter } from "../router.tsx";
import { useOpenerFocus } from "../use-opener-focus.ts";

enum IntegrationTab {
  All = "all",
  OwnSand = "ownsand",
  GitHub = "github",
  Agents = "agents",
}

function readIntegrationTab(search: string): IntegrationTab {
  const value = new URLSearchParams(search).get("tab");
  if (
    value === IntegrationTab.OwnSand ||
    value === IntegrationTab.GitHub ||
    value === IntegrationTab.Agents
  ) {
    return value;
  }
  return IntegrationTab.All;
}

/** Route `integrations`: the OwnSand link, GitHub and agent integrations. */
export function IntegrationsPage() {
  const { t, plural } = useI18n();
  const { organizationId, role } = useOrg();
  const { search, navigate } = useRouter();
  const transport = useTransport();
  const admin = can(role, Permission.ManageIntegrations);
  const tab = readIntegrationTab(search);

  const selectTab = (next: IntegrationTab) => {
    const url = new URL(window.location.href);
    if (next === IntegrationTab.All) {
      url.searchParams.delete("tab");
    } else {
      url.searchParams.set("tab", next);
    }
    navigate(url.pathname + url.search + url.hash, {
      replace: true,
      preserveScroll: true,
    });
  };

  // Share the exact query keys of the three sections below so the summary
  // strip adds zero extra RPCs.
  const linkQuery = useQuery(OwnSandLinkService.method.getOwnSandLink, {
    organizationId,
  });
  const githubQuery = useInfiniteQuery(
    createInfiniteQueryOptions(
      GitHubService.method.listGitHubInstallations,
      { organizationId, pageSize: MAX_PAGE_SIZE, pageToken: "" },
      {
        transport,
        pageParamKey: "pageToken",
        getNextPageParam: (page) => page.nextPageToken || undefined,
      },
    ),
  );
  const agents = useAgentIntegrations(organizationId);

  const ownSandLink = usableQueryData(linkQuery)?.link;
  const githubData = usableQueryData(githubQuery);
  const githubInstallations = useMemo(() => {
    const unique = new Map<string, GitHubInstallation>();
    for (const page of githubData?.pages ?? []) {
      for (const installation of page.installations) {
        unique.set(installation.installationId, installation);
      }
    }
    return unique;
  }, [githubData]);
  const hasMoreGitHub = Boolean(githubData?.pages.at(-1)?.nextPageToken);
  const githubSummary = useMemo(() => {
    let active = 0;
    let suspended = 0;
    let deleted = 0;
    for (const installation of githubInstallations.values()) {
      switch (installation.state) {
        case GitHubInstallationState.ACTIVE:
          active += 1;
          break;
        case GitHubInstallationState.SUSPENDED:
          suspended += 1;
          break;
        case GitHubInstallationState.DELETED:
          deleted += 1;
          break;
      }
    }
    return {
      total: githubInstallations.size,
      active,
      suspended,
      deleted,
    };
  }, [githubInstallations]);
  const agentCount = agents.integrations.length;

  const ownSandTone =
    ownSandLink?.state === OwnSandLinkState.ACTIVE
      ? BadgeVariant.Success
      : ownSandLink?.state === OwnSandLinkState.INVALID
        ? BadgeVariant.DangerSubtle
        : BadgeVariant.Neutral;
  const ownSandStatusText =
    ownSandLink === undefined
      ? t("integrations.summary.notLinked")
      : t(enumLabel(labels.ownSandLinkState, ownSandLink.state));

  const githubStatusText =
    githubSummary.active > 0
      ? t("integrations.summary.connected")
      : githubSummary.total === 0
        ? t("integrations.summary.notConnected")
        : !hasMoreGitHub && githubSummary.suspended === githubSummary.total
          ? t(labels.gitHubInstallationState[GitHubInstallationState.SUSPENDED])
          : !hasMoreGitHub && githubSummary.deleted === githubSummary.total
            ? t(labels.gitHubInstallationState[GitHubInstallationState.DELETED])
            : !hasMoreGitHub &&
                githubSummary.suspended === 0 &&
                githubSummary.deleted === 0
              ? t(
                  labels.gitHubInstallationState[
                    GitHubInstallationState.UNSPECIFIED
                  ],
                )
              : t("overview.live.disconnected");
  const githubTone =
    githubSummary.active > 0
      ? BadgeVariant.Success
      : githubSummary.total === 0
        ? BadgeVariant.Neutral
        : !hasMoreGitHub && githubSummary.deleted === githubSummary.total
          ? BadgeVariant.DangerSubtle
          : !hasMoreGitHub &&
              githubSummary.suspended === 0 &&
              githubSummary.deleted === 0
            ? BadgeVariant.Neutral
            : BadgeVariant.Warning;

  return (
    <>
      <PageHeader
        title={t("integrations.title")}
        description={t("integrations.description")}
      />
      <div
        className="integration-summary-grid"
        role="region"
        aria-label={t("integrations.summary.region")}
      >
        <button
          type="button"
          className="integration-summary-card"
          data-selected={tab === IntegrationTab.OwnSand}
          onClick={() =>
            selectTab(
              tab === IntegrationTab.OwnSand
                ? IntegrationTab.All
                : IntegrationTab.OwnSand,
            )
          }
        >
          <span className="integration-summary-head">
            <span className="integration-summary-name">
              {t("integrations.tabs.ownSand")}
            </span>
            <StateBadge text={ownSandStatusText} tone={ownSandTone} />
          </span>
          <span className="muted integration-summary-meta">
            {ownSandLink === undefined
              ? t("integrations.summary.ownSandEmpty")
              : ownSandLink.state === OwnSandLinkState.INVALID
                ? t("integrations.summary.ownSandInvalid")
                : t("integrations.summary.ownSandActive")}
          </span>
        </button>
        <button
          type="button"
          className="integration-summary-card"
          data-selected={tab === IntegrationTab.GitHub}
          onClick={() =>
            selectTab(
              tab === IntegrationTab.GitHub
                ? IntegrationTab.All
                : IntegrationTab.GitHub,
            )
          }
        >
          <span className="integration-summary-head">
            <span className="integration-summary-name">GitHub</span>
            <StateBadge text={githubStatusText} tone={githubTone} />
          </span>
          <span className="muted integration-summary-meta">
            {plural("integrations.summary.githubCount", githubSummary.total)}
          </span>
        </button>
        <button
          type="button"
          className="integration-summary-card"
          data-selected={tab === IntegrationTab.Agents}
          onClick={() =>
            selectTab(
              tab === IntegrationTab.Agents
                ? IntegrationTab.All
                : IntegrationTab.Agents,
            )
          }
        >
          <span className="integration-summary-head">
            <span className="integration-summary-name">
              {t("integrations.tabs.agents")}
            </span>
            <StateBadge
              text={
                agentCount > 0
                  ? t("integrations.summary.configured")
                  : t("integrations.summary.notConfigured")
              }
              tone={
                agentCount > 0
                  ? BadgeVariant.AccentSubtle
                  : BadgeVariant.Neutral
              }
            />
          </span>
          <span className="muted integration-summary-meta">
            {plural("integrations.summary.agentCount", agentCount)}
          </span>
        </button>
      </div>
      <div className="tabs-toolbar">
        <SegmentedControl
          aria-label={t("integrations.tabs.label")}
          value={tab}
          onValueChange={(value) => {
            if (value) selectTab(value as IntegrationTab);
          }}
        >
          <SegmentedControlItem value={IntegrationTab.All}>
            {t("integrations.tabs.all")}
          </SegmentedControlItem>
          <SegmentedControlItem value={IntegrationTab.OwnSand}>
            {t("integrations.tabs.ownSand")}
          </SegmentedControlItem>
          <SegmentedControlItem value={IntegrationTab.GitHub}>
            GitHub
          </SegmentedControlItem>
          <SegmentedControlItem value={IntegrationTab.Agents}>
            {t("integrations.tabs.agents")}
          </SegmentedControlItem>
        </SegmentedControl>
      </div>
      {tab === IntegrationTab.All || tab === IntegrationTab.OwnSand ? (
        <OwnSandLinkSection admin={admin} />
      ) : null}
      {tab === IntegrationTab.All || tab === IntegrationTab.GitHub ? (
        <GitHubSection admin={admin} />
      ) : null}
      {tab === IntegrationTab.All || tab === IntegrationTab.Agents ? (
        <AgentIntegrationsSection admin={admin} />
      ) : null}
    </>
  );
}

/** "Set at <time>" for a credential that SandRun stores and never shows. */
function credentialText(
  set: boolean,
  at: Parameters<typeof formatTime>[0],
  { lang, t }: Localizer,
) {
  return set
    ? t("integrations.credential.setAt", { time: formatTime(at, lang) })
    : t("integrations.credential.notSet");
}

/**
 * The OwnSand key dialog. The last three kinds are read-only outcomes of a
 * conflict: the key is cleared, the form is disabled and the dialog explains
 * why, while the link query refreshes behind it.
 */
type OwnSandLinkDialog =
  | {
      kind: "link" | "stale-replacement" | "removal-blocked" | "existing-link";
    }
  | { kind: "replace"; target: OwnSandLinkIdentity };

type OwnSandLinkIdentity = Pick<
  OwnSandLink,
  "organizationId" | "ownsandOrganizationId" | "ownsandLinkId"
>;

function isSameOwnSandLink(
  target: OwnSandLinkIdentity | undefined,
  current: OwnSandLink | undefined,
): boolean {
  return (
    target !== undefined &&
    current !== undefined &&
    target.organizationId === current.organizationId &&
    target.ownsandOrganizationId === current.ownsandOrganizationId &&
    target.ownsandLinkId === current.ownsandLinkId
  );
}

function OwnSandLinkSection({ admin }: { admin: boolean }) {
  const i18n = useI18n();
  const { t } = i18n;
  const { organizationId } = useOrg();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const refreshAfterLinkChange = async (
    _response: unknown,
    { organizationId }: { organizationId?: string },
    issuingTransport: typeof transport,
  ) => {
    const resets: Promise<unknown>[] = [];
    if (organizationId !== undefined) {
      const { queryKey } = createQueryOptions(
        WorkService.method.getCapacity,
        { organizationId },
        { transport: issuingTransport },
      );
      // Reset drops the former pool and cancels any in-flight capacity request.
      resets.push(queryClient.resetQueries({ queryKey, exact: true }));
    }
    await Promise.all([
      ...resets,
      invalidateServices(queryClient, OwnSandLinkService),
    ]);
  };
  const getLink = OwnSandLinkService.method.getOwnSandLink;
  const link = useQuery(getLink, { organizationId });
  const removeLink = useMutation(OwnSandLinkService.method.removeOwnSandLink, {
    onMutate: () => transport,
    onSuccess: async (response, variables, issuingTransport) => {
      // Clear rows that can still offer actions for work the removal ended.
      const reset = variables.organizationId
        ? resetOrganizationWorkLists(
            queryClient,
            variables.organizationId,
            issuingTransport,
          )
        : undefined;
      await Promise.all([
        reset,
        refreshAfterLinkChange(response, variables, issuingTransport),
      ]);
    },
  });
  const [dialog, setDialog] = useState<OwnSandLinkDialog>();
  const [ownsandOrg, setOwnsandOrg] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [errors, setErrors] = useState<{
    org?: MessageKey;
    key?: MessageKey;
  }>({});
  const [removalTarget, setRemovalTarget] = useState<string>();
  const { queryKey: linkQueryKey } = createQueryOptions(
    getLink,
    { organizationId },
    { transport },
  );
  const getCachedLink = () =>
    queryClient.getQueryData<GetOwnSandLinkResponse>(linkQueryKey)?.link;
  const showConflict = (
    kind: "stale-replacement" | "removal-blocked" | "existing-link",
  ) => {
    setDialog({ kind });
    setApiKey("");
    setErrors({});
  };
  const markReplacementStale = () => showConflict("stale-replacement");
  const close = () => {
    setDialog(undefined);
    // Credential inputs are cleared, so the value exists only until it is sent.
    setApiKey("");
    setOwnsandOrg("");
    setErrors({});
  };
  const current = link.data?.link;
  if (
    removalTarget !== undefined &&
    (!admin ||
      (link.data !== undefined && removalTarget !== current?.ownsandLinkId))
  ) {
    setRemovalTarget(undefined);
  }
  if (!admin && dialog !== undefined) {
    close();
  } else if (
    // Only a returned link result can invalidate a replacement target.
    dialog?.kind === "replace" &&
    link.data !== undefined &&
    !isSameOwnSandLink(dialog.target, current)
  ) {
    markReplacementStale();
  }
  const conflictNotice: MessageKey | undefined =
    dialog?.kind === "stale-replacement"
      ? "integrations.ownSand.dialog.stale"
      : dialog?.kind === "removal-blocked"
        ? "integrations.ownSand.dialog.removalBlocked"
        : dialog?.kind === "existing-link"
          ? "integrations.ownSand.dialog.linkExists"
          : undefined;
  const replacementUnavailable = conflictNotice !== undefined;
  const replacing =
    dialog?.kind === "replace" ||
    dialog?.kind === "stale-replacement" ||
    dialog?.kind === "removal-blocked";

  return (
    <section className="section" aria-labelledby="ownsand-title">
      <div className="section-header">
        <h2 id="ownsand-title">{t("integrations.ownSand.title")}</h2>
      </div>
      <QueryBoundary query={link} loading={t("integrations.ownSand.loading")}>
        {() =>
          current === undefined ? (
            <div className="empty">
              <p className="empty-title">
                {t("integrations.ownSand.empty.title")}
              </p>
              <p className="muted">
                {t("integrations.ownSand.empty.description")}
              </p>
              {admin ? (
                <Button onClick={() => setDialog({ kind: "link" })}>
                  {t("integrations.ownSand.link")}
                </Button>
              ) : (
                <p className="muted">
                  {t("integrations.ownSand.empty.member")}
                </p>
              )}
            </div>
          ) : (
            <>
              <dl className="details details-flat">
                <Detail term={t("integrations.ownSand.organization")}>
                  <code>{current.ownsandOrganizationId}</code>
                </Detail>
                <Detail term={t("common.column.state")}>
                  <StateBadge
                    text={t(enumLabel(labels.ownSandLinkState, current.state))}
                    tone={
                      current.state === OwnSandLinkState.INVALID
                        ? BadgeVariant.DangerSubtle
                        : BadgeVariant.Success
                    }
                  />
                </Detail>
                <Detail term={t("integrations.ownSand.apiKey")}>
                  {credentialText(
                    current.credentialSet,
                    current.credentialSetAt,
                    i18n,
                  )}
                </Detail>
                <Detail term={t("integrations.ownSand.devices")}>
                  <a
                    href={ownsandDevicesUrl(current.ownsandOrganizationId)}
                    target="_blank"
                    rel="noreferrer"
                  >
                    {t("integrations.ownSand.manageDevices")}
                  </a>
                </Detail>
              </dl>
              {admin ? (
                <div className="actions">
                  <Button
                    variant={ButtonVariant.Secondary}
                    disabled={current.ownsandLinkId === ""}
                    onClick={() =>
                      setDialog({
                        kind: "replace",
                        target: current,
                      })
                    }
                  >
                    {t("integrations.ownSand.replaceKey")}
                  </Button>
                  <Button
                    variant={ButtonVariant.Danger}
                    disabled={current.ownsandLinkId === ""}
                    onClick={() => setRemovalTarget(current.ownsandLinkId)}
                  >
                    {t("integrations.ownSand.removeLink")}
                  </Button>
                </div>
              ) : null}
            </>
          )
        }
      </QueryBoundary>
      <FormDialog
        open={admin && dialog !== undefined}
        onOpenChange={(open) => !open && close()}
        title={
          replacing
            ? t("integrations.ownSand.dialog.replaceTitle")
            : t("integrations.ownSand.link")
        }
        description={t("integrations.ownSand.dialog.description")}
        submitLabel={
          replacing
            ? t("integrations.ownSand.dialog.replaceSubmit")
            : t("integrations.ownSand.dialog.linkSubmit")
        }
        submitDisabled={replacementUnavailable}
        onSubmit={async (opening) => {
          if (!admin || dialog === undefined || replacementUnavailable) return;
          // A refresh may update the cache before React displays the result.
          if (
            dialog.kind === "replace" &&
            !isSameOwnSandLink(dialog.target, getCachedLink())
          ) {
            markReplacementStale();
            return;
          }
          const org =
            dialog.kind === "replace"
              ? dialog.target.ownsandOrganizationId
              : ownsandOrg.trim();
          const found: typeof errors = {};
          if (org === "") found.org = "integrations.ownSand.dialog.orgRequired";
          if (apiKey === "")
            found.key = "integrations.ownSand.dialog.keyRequired";
          if (found.org || found.key) {
            setErrors(found);
            return;
          }
          const key = apiKey;
          setApiKey("");
          try {
            // Send the key outside TanStack Query: a mutation keeps its
            // variables in the shared mutation cache after it settles, and
            // the console never stores the key secret.
            const issuingTransport = transport;
            const response = await callUnaryMethod(
              issuingTransport,
              OwnSandLinkService.method.setOwnSandLink,
              {
                organizationId,
                ownsandOrganizationId: org,
                ownsandApiKey: key,
                expectedOwnsandLinkId:
                  dialog.kind === "replace"
                    ? dialog.target.ownsandLinkId
                    : undefined,
                // The first link must not replace a link that another admin
                // committed after this form opened. An older server ignores
                // the field and keeps its create-or-replace behavior.
                createOnly: dialog.kind === "link",
              },
            );
            await refreshAfterLinkChange(
              response,
              { organizationId },
              issuingTransport,
            );
          } catch (err) {
            const failure = ConnectError.from(err);
            if (failure.code !== Code.FailedPrecondition) throw err;
            let conflict:
              | "stale-replacement"
              | "removal-blocked"
              | "existing-link"
              | undefined;
            if (dialog.kind === "replace") {
              // Only the typed detail separates a removal in progress from a
              // missing or different link; both use failed_precondition.
              conflict =
                failure.findDetails(OwnSandLinkRemovalInProgressSchema).length >
                0
                  ? "removal-blocked"
                  : "stale-replacement";
            } else if (
              dialog.kind === "link" &&
              failure.findDetails(OwnSandLinkAlreadyExistsSchema).length > 0
            ) {
              conflict = "existing-link";
            }
            if (conflict === undefined) throw err;
            if (opening.isCurrent()) showConflict(conflict);
            await queryClient.invalidateQueries({
              queryKey: linkQueryKey,
              exact: true,
            });
            return;
          }
          if (opening.isCurrent()) close();
        }}
      >
        {conflictNotice !== undefined ? (
          <div className="notice notice-error" role="alert">
            <p>{t(conflictNotice)}</p>
          </div>
        ) : null}
        {dialog?.kind === "link" ? (
          <TextField
            label={t("integrations.ownSand.dialog.orgLabel")}
            value={ownsandOrg}
            onValueChange={(v) => {
              setOwnsandOrg(v);
              setErrors((e) => ({ ...e, org: undefined }));
            }}
            error={errors.org && t(errors.org)}
            autoFocus
            autoComplete="off"
          />
        ) : null}
        <PasswordInput
          label={t("integrations.ownSand.dialog.keyLabel")}
          toggleLabel={t("integrations.showApiKey")}
          value={apiKey}
          onValueChange={(v: string) => {
            setApiKey(v);
            setErrors((e) => ({ ...e, key: undefined }));
          }}
          error={errors.key && t(errors.key)}
          disabled={replacementUnavailable}
          autoFocus={dialog?.kind === "replace"}
          autoComplete="off"
        />
      </FormDialog>
      <ConfirmDialog
        open={admin && removalTarget !== undefined}
        onOpenChange={(open) => {
          if (!open) setRemovalTarget(undefined);
        }}
        title={t("integrations.ownSand.removeDialog.title")}
        description={t("integrations.ownSand.removeDialog.description")}
        confirmLabel={t("integrations.ownSand.removeLink")}
        onConfirm={async () => {
          if (!admin || removalTarget === undefined) return;
          // A refresh may update the cache before React displays the result.
          if (removalTarget !== getCachedLink()?.ownsandLinkId) {
            setRemovalTarget(undefined);
            return;
          }
          await removeLink.mutateAsync({
            organizationId,
            expectedOwnsandLinkId: removalTarget,
          });
        }}
      />
    </section>
  );
}

function GitHubSection({ admin }: { admin: boolean }) {
  const { lang, t } = useI18n();
  const { organizationId } = useOrg();
  const { isCurrentVisit } = useRouter();
  const { signInError, reportActionError } = useActionSignInNotice();
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const queryClient = useQueryClient();
  const transport = useTransport();
  const refresh = () => invalidateServices(queryClient, GitHubService);
  const listOptions = createInfiniteQueryOptions(
    GitHubService.method.listGitHubInstallations,
    { organizationId, pageSize: MAX_PAGE_SIZE, pageToken: "" },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: (page) => page.nextPageToken || undefined,
    },
  );
  const list = useInfiniteQuery(listOptions);
  const installUrl = useMutation(GitHubService.method.createGitHubInstallUrl);
  const unlink = useMutation(GitHubService.method.unlinkGitHubInstallation, {
    onMutate: () => transport,
    onSuccess: async (_response, { organizationId }, issuingTransport) => {
      if (!organizationId) return refresh();
      await Promise.all([
        refresh(),
        resetOrganizationInfiniteList(
          queryClient,
          WorkService.method.listRequests,
          organizationId,
          issuingTransport,
        ),
        resetOrganizationInfiniteList(
          queryClient,
          WorkService.method.listRunners,
          organizationId,
          issuingTransport,
        ),
      ]);
    },
  });
  const [unlinking, setUnlinking] = useState<GitHubInstallation>();
  const [grouping, setGrouping] = useState<{
    installation: GitHubInstallation;
    trigger: HTMLElement;
  }>();
  const availableInstallations = usableQueryData(list);
  const findInstallation = (
    data: InfiniteData<ListGitHubInstallationsResponse> | undefined,
    id: string,
  ) =>
    data?.pages
      .flatMap((page) => page.installations)
      .findLast((installation) => installation.installationId === id);
  const canUnlink =
    admin &&
    unlinking !== undefined &&
    findInstallation(availableInstallations, unlinking.installationId) !==
      undefined;
  const canChangeGroup =
    admin &&
    grouping !== undefined &&
    findInstallation(
      availableInstallations,
      grouping.installation.installationId,
    )?.state === GitHubInstallationState.ACTIVE;
  if (unlinking !== undefined && !canUnlink) {
    setUnlinking(undefined);
  }
  if (grouping !== undefined && !canChangeGroup) {
    setGrouping(undefined);
  }
  const currentInstallation = (id: string) =>
    findInstallation(
      usableQueryData(queryClient.getQueryState(listOptions.queryKey)),
      id,
    );

  const connect = async () => {
    try {
      const res = await installUrl.mutateAsync({ organizationId });
      if (mounted.current && isCurrentVisit()) {
        externalNavigation.assign(res.url);
      }
    } catch (error) {
      if (mounted.current && isCurrentVisit()) {
        reportActionError(error);
      }
    }
  };

  return (
    <section className="section" aria-labelledby="github-title">
      <div className="section-header">
        <h2 id="github-title">GitHub</h2>
        {admin ? (
          <Button
            variant={ButtonVariant.Secondary}
            onClick={() => void connect()}
            disabled={installUrl.isPending}
          >
            {t("integrations.github.connect")}
          </Button>
        ) : null}
      </div>
      <p className="muted">
        {t("integrations.github.description", { label: "runs-on" })}
      </p>
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <QueryBoundary query={list} loading={t("integrations.github.loading")}>
        {(data) => {
          const installations = new Map<string, GitHubInstallation>();
          for (const page of data.pages) {
            for (const installation of page.installations) {
              installations.set(installation.installationId, installation);
            }
          }
          return installations.size === 0 ? (
            <Empty title={t("integrations.github.empty.title")}>
              {admin
                ? t("integrations.github.empty.admin")
                : t("integrations.github.empty.member")}
            </Empty>
          ) : (
            <ul
              className="list"
              aria-label={t("integrations.github.listLabel")}
            >
              {Array.from(installations.values(), (i) => (
                <li
                  key={i.installationId}
                  className="list-row github-installation-row"
                >
                  <div className="list-main">
                    <span className="list-title github-installation-title">
                      {i.githubAccountLogin} ·{" "}
                      {t(enumLabel(labels.gitHubInstallationState, i.state))}
                    </span>
                    <span className="muted">
                      {t("integrations.github.runnerGroup", {
                        name:
                          i.runnerGroupName ||
                          t("integrations.github.defaultGroup"),
                      })}{" "}
                      ·{" "}
                      {t("integrations.github.linked", {
                        time: formatTime(i.createTime, lang),
                      })}
                    </span>
                  </div>
                  {admin ? (
                    <div className="list-actions">
                      {i.state === GitHubInstallationState.ACTIVE ? (
                        <Button
                          variant={ButtonVariant.Secondary}
                          size={ButtonSize.Small}
                          onClick={(event) =>
                            setGrouping({
                              installation: i,
                              trigger: event.currentTarget,
                            })
                          }
                        >
                          {t("integrations.github.changeGroup")}
                        </Button>
                      ) : null}
                      <Button
                        variant={ButtonVariant.Danger}
                        size={ButtonSize.Small}
                        onClick={() => setUnlinking(i)}
                      >
                        {t("integrations.github.unlink")}
                      </Button>
                    </div>
                  ) : null}
                </li>
              ))}
            </ul>
          );
        }}
      </QueryBoundary>
      <ListPagination query={list} />
      {canChangeGroup && grouping !== undefined ? (
        <RunnerGroupDialog
          installation={grouping.installation}
          canSubmit={() =>
            admin &&
            currentInstallation(grouping.installation.installationId)?.state ===
              GitHubInstallationState.ACTIVE
          }
          onClose={() => {
            const { trigger } = grouping;
            setGrouping(undefined);
            // The dialog unmounts on close. Restore focus after its modal layer is gone.
            requestAnimationFrame(() => {
              const { activeElement, body } = trigger.ownerDocument;
              if (trigger.isConnected && activeElement === body)
                trigger.focus();
            });
          }}
        />
      ) : null}
      <ConfirmDialog
        open={canUnlink}
        onOpenChange={(open) => !open && setUnlinking(undefined)}
        title={
          unlinking === undefined
            ? t("integrations.github.unlinkDialog.titleUnnamed")
            : t("integrations.github.unlinkDialog.title", {
                name: unlinking.githubAccountLogin,
              })
        }
        description={t("integrations.github.unlinkDialog.description")}
        confirmLabel={t("integrations.github.unlink")}
        onConfirm={async () => {
          if (
            !admin ||
            unlinking === undefined ||
            currentInstallation(unlinking.installationId) === undefined
          ) {
            return;
          }
          await unlink.mutateAsync({
            organizationId,
            installationId: unlinking.installationId,
          });
        }}
      />
    </section>
  );
}

function RunnerGroupDialog({
  installation,
  canSubmit,
  onClose,
}: {
  installation: GitHubInstallation;
  canSubmit: () => boolean;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const groupsInput = {
    organizationId,
    installationId: installation.installationId,
  };
  const groups = useQuery(
    GitHubService.method.listGitHubRunnerGroups,
    groupsInput,
  );
  const { queryKey: groupsQueryKey } = createQueryOptions(
    GitHubService.method.listGitHubRunnerGroups,
    groupsInput,
    { transport },
  );
  const update = useMutation(GitHubService.method.updateGitHubInstallation, {
    onSuccess: () => invalidateServices(queryClient, GitHubService),
  });
  const [groupId, setGroupId] = useState<string | null>(
    String(installation.githubRunnerGroupId),
  );
  const hasFocusedPicker = useRef(false);
  const focusPicker = useCallback((field: HTMLDivElement | null) => {
    if (field === null || hasFocusedPicker.current) return;
    // Let the dialog capture its opener and focus a cached picker first.
    const frame = requestAnimationFrame(() => {
      if (!hasFocusedPicker.current) {
        field.querySelector<HTMLElement>('[role="combobox"]')?.focus();
      }
    });
    return () => cancelAnimationFrame(frame);
  }, []);
  const selectedGroup = groups.data?.runnerGroups.find(
    (group) => String(group.githubRunnerGroupId) === groupId,
  );
  const submitDisabled = selectedGroup === undefined || showsFullError(groups);
  if (
    groupId !== null &&
    groups.data !== undefined &&
    selectedGroup === undefined
  ) {
    setGroupId(null);
  }

  return (
    <FormDialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("integrations.github.groupDialog.title")}
      description={t("integrations.github.groupDialog.description")}
      submitLabel={t("common.save")}
      submitDisabled={submitDisabled}
      onSubmit={async (opening) => {
        // Validate against the latest group list in the query cache, not the
        // render-time result: a refresh can write a list without the selected
        // group before React commits it. The helper keeps the last valid list
        // through transient errors and drops it after a terminal error.
        const latestGroup = usableQueryData(
          queryClient.getQueryState<ListGitHubRunnerGroupsResponse>(
            groupsQueryKey,
          ),
        )?.runnerGroups.find(
          (group) => String(group.githubRunnerGroupId) === groupId,
        );
        if (
          !can(role, Permission.ManageIntegrations) ||
          !canSubmit() ||
          submitDisabled ||
          latestGroup === undefined
        ) {
          return;
        }
        await update.mutateAsync({
          organizationId,
          installationId: installation.installationId,
          githubRunnerGroupId: latestGroup.githubRunnerGroupId,
        });
        if (opening.isCurrent()) onClose();
      }}
    >
      <QueryBoundary
        query={groups}
        loading={t("integrations.github.groupDialog.loading")}
      >
        {(data) => (
          <div
            ref={focusPicker}
            onFocus={() => {
              hasFocusedPicker.current = true;
            }}
          >
            <Select
              label={t("integrations.github.groupDialog.label")}
              placeholder={t("integrations.github.groupDialog.placeholder")}
              value={selectedGroup === undefined ? null : groupId}
              onValueChange={setGroupId}
            >
              {data.runnerGroups.map((g) => (
                <SelectOption
                  key={String(g.githubRunnerGroupId)}
                  value={String(g.githubRunnerGroupId)}
                >
                  {t(
                    g.isDefault
                      ? "integrations.github.groupDialog.defaultOption"
                      : "integrations.github.groupDialog.option",
                    { name: g.name, visibility: g.visibility },
                  )}
                </SelectOption>
              ))}
            </Select>
          </div>
        )}
      </QueryBoundary>
    </FormDialog>
  );
}

const VENDORS = [
  AgentVendor.CLAUDE_CODE,
  AgentVendor.CURSOR,
  AgentVendor.OPENAI_CODEX,
  AgentVendor.DEVIN,
];

/** The credential fields of each vendor, in the order of the protos contract. */
export const VENDOR_CREDENTIALS: Record<
  AgentVendor,
  readonly {
    key: CredentialKey;
    credential: AgentCredential;
    /** The catalog key of the field label; `{scope}` names an API scope. */
    label: MessageKey;
    /** The catalog key of the accessible name of the show toggle. */
    show: MessageKey;
    /** The catalog key of the error of an empty field. */
    required: MessageKey;
  }[]
> = {
  [AgentVendor.UNSPECIFIED]: [],
  [AgentVendor.CLAUDE_CODE]: [
    {
      key: "environmentKey",
      credential: AgentCredential.ENVIRONMENT_KEY,
      label: "integrations.agent.credential.environmentKey",
      show: "integrations.agent.credential.environmentKeyShow",
      required: "integrations.agent.credential.environmentKeyRequired",
    },
  ],
  [AgentVendor.CURSOR]: [
    {
      key: "serviceAccountApiKey",
      credential: AgentCredential.SERVICE_ACCOUNT_API_KEY,
      label: "integrations.agent.credential.serviceAccountApiKey",
      show: "integrations.agent.credential.serviceAccountApiKeyShow",
      required: "integrations.agent.credential.serviceAccountApiKeyRequired",
    },
  ],
  [AgentVendor.OPENAI_CODEX]: [
    {
      key: "environmentKey",
      credential: AgentCredential.ENVIRONMENT_KEY,
      label: "integrations.agent.credential.environmentKey",
      show: "integrations.agent.credential.environmentKeyShow",
      required: "integrations.agent.credential.environmentKeyRequired",
    },
    {
      key: "webhookSecret",
      credential: AgentCredential.WEBHOOK_SECRET,
      label: "integrations.agent.credential.webhookSecret",
      show: "integrations.agent.credential.webhookSecretShow",
      required: "integrations.agent.credential.webhookSecretRequired",
    },
    {
      key: "apiKey",
      credential: AgentCredential.API_KEY,
      label: "integrations.agent.credential.openAiApiKey",
      show: "integrations.agent.credential.openAiApiKeyShow",
      required: "integrations.agent.credential.openAiApiKeyRequired",
    },
  ],
  [AgentVendor.DEVIN]: [
    {
      key: "apiToken",
      credential: AgentCredential.API_TOKEN,
      label: "integrations.agent.credential.apiToken",
      show: "integrations.agent.credential.apiTokenShow",
      required: "integrations.agent.credential.apiTokenRequired",
    },
    {
      key: "outpostToken",
      credential: AgentCredential.OUTPOST_TOKEN,
      label: "integrations.agent.credential.outpostToken",
      show: "integrations.agent.credential.outpostTokenShow",
      required: "integrations.agent.credential.outpostTokenRequired",
    },
  ],
};

type CredentialKey =
  | "environmentKey"
  | "serviceAccountApiKey"
  | "webhookSecret"
  | "apiKey"
  | "apiToken"
  | "outpostToken";

type CredentialValues = Partial<Record<CredentialKey, string>>;

type Settings = MessageInitShape<
  typeof CreateAgentIntegrationRequestSchema
>["settings"];
type Credentials = MessageInitShape<
  typeof CreateAgentIntegrationRequestSchema
>["credentials"];

/** The settings oneof of a vendor. */
export function vendorSettings(
  vendor: AgentVendor,
  settingName: string,
): Settings {
  switch (vendor) {
    case AgentVendor.CLAUDE_CODE:
      return { case: "claudeCode", value: {} };
    case AgentVendor.CURSOR:
      return { case: "cursor", value: { poolName: settingName } };
    case AgentVendor.OPENAI_CODEX:
      return { case: "openaiCodex", value: {} };
    case AgentVendor.DEVIN:
      return { case: "devin", value: { outpostName: settingName } };
    default:
      return undefined;
  }
}

/** The credentials oneof of a vendor. Empty values stay empty. */
export function vendorCredentials(
  vendor: AgentVendor,
  values: CredentialValues,
): Credentials {
  switch (vendor) {
    case AgentVendor.CLAUDE_CODE:
      return {
        case: "claudeCodeCredentials",
        value: { environmentKey: values.environmentKey ?? "" },
      };
    case AgentVendor.CURSOR:
      return {
        case: "cursorCredentials",
        value: { serviceAccountApiKey: values.serviceAccountApiKey ?? "" },
      };
    case AgentVendor.OPENAI_CODEX:
      return {
        case: "openaiCodexCredentials",
        value: {
          environmentKey: values.environmentKey ?? "",
          webhookSecret: values.webhookSecret ?? "",
          apiKey: values.apiKey ?? "",
        },
      };
    case AgentVendor.DEVIN:
      return {
        case: "devinCredentials",
        value: {
          apiToken: values.apiToken ?? "",
          outpostToken: values.outpostToken ?? "",
        },
      };
    default:
      return undefined;
  }
}

/**
 * The catalog key of the vendor setting (pool or outpost name) of a vendor,
 * if it has one.
 */
function settingLabel(vendor: AgentVendor): MessageKey | undefined {
  if (vendor === AgentVendor.CURSOR) return "integrations.agent.cursorPool";
  if (vendor === AgentVendor.DEVIN) return "integrations.agent.devinOutpost";
  return undefined;
}

/** The OpenAI API key scope that the Codex integration needs. */
const OPENAI_API_KEY_SCOPE = "api.agents.read";

function settingValue(i: AgentIntegration): string {
  if (i.settings.case === "cursor") return i.settings.value.poolName;
  if (i.settings.case === "devin") return i.settings.value.outpostName;
  return "";
}

function AgentIntegrationsSection({ admin }: { admin: boolean }) {
  const i18n = useI18n();
  const { t, rich } = i18n;
  const { organizationId } = useOrg();
  const queryClient = useQueryClient();
  const {
    integrations,
    hasNextPage,
    hasTokenCycle,
    isLoadingMore,
    query,
    queryKey,
  } = useAgentIntegrations(organizationId);
  const remove = useMutation(
    AgentIntegrationService.method.deleteAgentIntegration,
    {
      onSuccess: () => invalidateServices(queryClient, AgentIntegrationService),
    },
  );
  const [editing, setEditing] = useState<AgentIntegration | "new">();
  const [deleting, setDeleting] = useState<AgentIntegration>();
  const listAvailable = usableQueryData(query) !== undefined;
  // A partial page, a page load in progress and a token cycle never prove that
  // a record is gone, so only a complete list may close a dialog by absence.
  const listComplete =
    listAvailable && !hasNextPage && !isLoadingMore && !hasTokenCycle;
  const isAbsent = (integration: AgentIntegration) =>
    listComplete &&
    !integrations.some(
      (current) =>
        current.agentIntegrationId === integration.agentIntegrationId,
    );
  const editOpen =
    admin &&
    editing !== undefined &&
    (editing === "new" || (listAvailable && !isAbsent(editing)));
  const deleteOpen =
    admin && deleting !== undefined && listAvailable && !isAbsent(deleting);
  if (editing !== undefined && !editOpen) {
    setEditing(undefined);
  }
  if (deleting !== undefined && !deleteOpen) {
    setDeleting(undefined);
  }
  const setFormOpener = useOpenerFocus(editOpen);
  const openForm = (target: AgentIntegration | "new", opener: HTMLElement) => {
    setFormOpener(opener);
    setEditing(target);
  };
  // Submit handlers read the query cache, not the render closure, so a refresh
  // that lands before React re-renders still stops a stale mutation.
  const canSubmitExisting = (integration: AgentIntegration) => {
    const data = usableQueryData(
      queryClient.getQueryState<InfiniteData<ListAgentIntegrationsResponse>>(
        queryKey,
      ),
    );
    return (
      data !== undefined &&
      !isAgentIntegrationAbsent(data, integration.agentIntegrationId)
    );
  };

  return (
    <section className="section" aria-labelledby="agents-title">
      <div className="section-header">
        <h2 id="agents-title">{t("integrations.agent.title")}</h2>
        {admin ? (
          <Button
            variant={ButtonVariant.Secondary}
            onClick={(event) => openForm("new", event.currentTarget)}
          >
            {t("integrations.agent.create")}
          </Button>
        ) : null}
      </div>
      <p className="muted">{t("integrations.agent.description")}</p>
      <QueryBoundary query={query} loading={t("profiles.loadingIntegrations")}>
        {() => (
          <>
            {isLoadingMore ? (
              <Loading label={t("profiles.loadingIntegrations")} />
            ) : null}
            {integrations.length === 0 && !hasNextPage && !hasTokenCycle ? (
              <Empty title={t("integrations.agent.empty.title")}>
                {admin
                  ? t("integrations.agent.empty.admin")
                  : t("integrations.agent.empty.member")}
              </Empty>
            ) : integrations.length > 0 ? (
              <ul className="list" aria-label={t("integrations.agent.title")}>
                {integrations.map((i) => {
                  const settingKey = settingLabel(i.vendor);
                  return (
                    <li key={i.agentIntegrationId} className="list-row">
                      <div className="list-main">
                        <span className="list-title agent-integration-title">
                          {i.name} · {vendorName(i.vendor, t)}
                        </span>
                        {settingKey !== undefined ? (
                          <span className="muted">
                            {t("integrations.agent.settingValue", {
                              label: t(settingKey),
                              value: settingValue(i),
                            })}
                          </span>
                        ) : null}
                        {i.credentials.map((c) => (
                          <span className="muted" key={c.credential}>
                            {t("integrations.agent.credentialState", {
                              credential: t(
                                enumLabel(labels.credential, c.credential),
                              ),
                              state: credentialText(
                                c.credentialSet,
                                c.credentialSetAt,
                                i18n,
                              ),
                            })}
                          </span>
                        ))}
                        {i.vendor === AgentVendor.OPENAI_CODEX &&
                        i.webhookUrl !== "" ? (
                          <span>
                            {rich("integrations.agent.webhookUrl", {
                              value: (
                                <CopyValue
                                  label={t(
                                    "integrations.agent.webhookUrlLabel",
                                    {
                                      name: i.name,
                                    },
                                  )}
                                  value={i.webhookUrl}
                                />
                              ),
                            })}
                          </span>
                        ) : null}
                      </div>
                      {admin ? (
                        <div className="list-actions">
                          {/* An unrecognized vendor has no credential form, so it can only be deleted. */}
                          {VENDORS.includes(i.vendor) ? (
                            <Button
                              variant={ButtonVariant.Secondary}
                              size={ButtonSize.Small}
                              onClick={(event) =>
                                openForm(i, event.currentTarget)
                              }
                            >
                              {t("profiles.edit")}
                            </Button>
                          ) : null}
                          <Button
                            variant={ButtonVariant.Danger}
                            size={ButtonSize.Small}
                            onClick={() => setDeleting(i)}
                          >
                            {t("common.delete")}
                          </Button>
                        </div>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            ) : null}
          </>
        )}
      </QueryBoundary>
      {editOpen ? (
        <IntegrationDialog
          integration={editing === "new" ? undefined : editing}
          canSubmitExisting={canSubmitExisting}
          onClose={() => setEditing(undefined)}
        />
      ) : null}
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={(open) => !open && setDeleting(undefined)}
        title={
          deleting === undefined
            ? t("integrations.agent.deleteDialog.titleUnnamed")
            : t("integrations.agent.deleteDialog.title", {
                name: deleting.name,
              })
        }
        description={t("integrations.agent.deleteDialog.description")}
        confirmLabel={t("integrations.agent.deleteDialog.confirm")}
        onConfirm={async () => {
          if (!admin || deleting === undefined || !canSubmitExisting(deleting))
            return;
          await remove.mutateAsync({
            organizationId,
            agentIntegrationId: deleting.agentIntegrationId,
          });
        }}
      />
    </section>
  );
}

/**
 * A validation error of the agent integration form: a catalog key with its
 * values, untranslated, so the visible text follows the selected language
 * without another validation.
 */
type IntegrationFormError = Parameters<Translate>;

function IntegrationDialog({
  integration,
  canSubmitExisting,
  onClose,
}: {
  integration: AgentIntegration | undefined;
  canSubmitExisting: (integration: AgentIntegration) => boolean;
  onClose: () => void;
}) {
  const i18n = useI18n();
  const { t } = i18n;
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const creating = integration === undefined;
  const [vendor, setVendor] = useState(
    integration?.vendor ?? AgentVendor.CLAUDE_CODE,
  );
  const [name, setName] = useState(integration?.name ?? "");
  const initialSetting =
    integration === undefined ? "" : settingValue(integration);
  const [setting, setSetting] = useState(initialSetting);
  const [secrets, setSecrets] = useState<CredentialValues>({});
  const [failedReplacementFields, setFailedReplacementFields] = useState<
    CredentialKey[]
  >([]);
  const [errors, setErrors] = useState<
    Record<string, IntegrationFormError | undefined>
  >({});
  // Translate at render so an open form follows a language change.
  const errorText = (field: string): string | undefined => {
    const error = errors[field];
    return error === undefined ? undefined : t(...error);
  };
  const fields = VENDOR_CREDENTIALS[vendor];
  const missingReplacements = failedReplacementFields.filter(
    (key) => (secrets[key] ?? "") === "",
  );
  const label = settingLabel(vendor);

  return (
    <FormDialog
      open
      onOpenChange={(open) => {
        if (!open) {
          setSecrets({});
          onClose();
        }
      }}
      title={
        creating
          ? t("integrations.agent.dialog.createTitle")
          : t("profiles.dialog.editTitle", { name: integration.name })
      }
      description={
        creating
          ? t("integrations.agent.dialog.createDescription")
          : t("integrations.agent.dialog.editDescription")
      }
      submitLabel={
        creating
          ? t("integrations.agent.dialog.createSubmit")
          : t("common.saveChanges")
      }
      onSubmit={async (opening) => {
        if (
          !can(role, Permission.ManageIntegrations) ||
          (!creating && !canSubmitExisting(integration))
        )
          return;
        const found: Record<string, IntegrationFormError> = {};
        const trimmedName = trimDisplayName(name);
        const nameError = validateDisplayName(
          trimmedName,
          AGENT_INTEGRATION_NAME_LIMIT,
        );
        if (nameError !== undefined) {
          found.name =
            nameError === DisplayNameError.ControlCharacter
              ? ["common.nameControlCharacter"]
              : [
                  "integrations.agent.dialog.nameInvalid",
                  { max: AGENT_INTEGRATION_NAME_LIMIT },
                ];
        }
        if (label !== undefined && setting.trim() === "") {
          found.setting = [
            vendor === AgentVendor.CURSOR
              ? "integrations.agent.cursorPoolRequired"
              : "integrations.agent.devinOutpostRequired",
          ];
        }
        if (creating) {
          for (const f of fields) {
            if ((secrets[f.key] ?? "") === "") {
              found[f.key] = [f.required];
            }
          }
        }
        if (Object.keys(found).length > 0 || missingReplacements.length > 0) {
          setErrors(found);
          return;
        }
        const values = secrets;
        // Clear the inputs before the request: the values exist only in
        // this submission.
        setSecrets({});
        if (creating) {
          await callUnaryMethod(
            transport,
            AgentIntegrationService.method.createAgentIntegration,
            {
              organizationId,
              vendor,
              name: trimmedName,
              settings: vendorSettings(vendor, setting.trim()),
              credentials: vendorCredentials(vendor, values),
            },
          );
          await refreshWorkSource(
            queryClient,
            AgentIntegrationService.method.listAgentIntegrations,
            organizationId,
          );
        } else {
          const paths: string[] = [];
          if (trimmedName !== integration.name) paths.push("name");
          if (label !== undefined && setting.trim() !== initialSetting) {
            paths.push("settings");
          }
          const replacedFields = fields
            .map((field) => field.key)
            .filter((key) => (values[key] ?? "") !== "");
          const replaced = replacedFields.length > 0;
          if (replaced) paths.push("credentials");
          if (paths.length > 0) {
            const request: MessageInitShape<
              typeof UpdateAgentIntegrationRequestSchema
            > = {
              organizationId,
              agentIntegrationId: integration.agentIntegrationId,
              name: trimmedName,
              settings: vendorSettings(vendor, setting.trim()),
              credentials: replaced
                ? vendorCredentials(vendor, values)
                : undefined,
              updateMask: create(FieldMaskSchema, { paths }),
            };
            try {
              await callUnaryMethod(
                transport,
                AgentIntegrationService.method.updateAgentIntegration,
                request,
              );
            } catch (error) {
              if (opening.isCurrent()) {
                setFailedReplacementFields(replacedFields);
              }
              throw error;
            }
            await invalidateServices(queryClient, AgentIntegrationService);
          }
        }
        if (opening.isCurrent()) onClose();
      }}
    >
      {creating ? (
        <Select
          label={t("integrations.agent.dialog.vendor")}
          value={String(vendor)}
          onValueChange={(v) => {
            if (!v || v === String(vendor)) return;
            setVendor(Number(v) as AgentVendor);
            setSetting("");
            setSecrets({});
            setErrors({});
          }}
        >
          {VENDORS.map((v) => (
            <SelectOption key={v} value={String(v)}>
              {vendorName(v, t)}
            </SelectOption>
          ))}
        </Select>
      ) : (
        <p className="muted">
          {t("integrations.agent.dialog.vendorValue", {
            vendor: vendorName(vendor, t),
          })}
        </p>
      )}
      <TextField
        label={t("profiles.dialog.name")}
        value={name}
        onValueChange={(v) => {
          setName(v);
          setErrors((e) => ({ ...e, name: undefined }));
        }}
        error={errorText("name")}
        autoFocus
        autoComplete="off"
      />
      {label !== undefined ? (
        <TextField
          label={t(label)}
          value={setting}
          onValueChange={(v) => {
            setSetting(v);
            setErrors((e) => ({ ...e, setting: undefined }));
          }}
          error={errorText("setting")}
          autoComplete="off"
        />
      ) : null}
      {fields.map((f) => {
        const state = integration?.credentials.find(
          (c) => c.credential === f.credential,
        );
        return (
          <PasswordInput
            key={f.key}
            label={t(f.label, { scope: OPENAI_API_KEY_SCOPE })}
            toggleLabel={t(f.show)}
            description={
              state === undefined
                ? undefined
                : t("integrations.agent.dialog.replaceHint", {
                    state: credentialText(
                      state.credentialSet,
                      state.credentialSetAt,
                      i18n,
                    ),
                  })
            }
            value={secrets[f.key] ?? ""}
            onValueChange={(v: string) => {
              setSecrets((s) => ({ ...s, [f.key]: v }));
              setErrors((e) => ({ ...e, [f.key]: undefined }));
            }}
            error={
              missingReplacements.includes(f.key)
                ? t("integrations.agent.dialog.reenterCredential")
                : errorText(f.key)
            }
            autoComplete="off"
          />
        );
      })}
    </FormDialog>
  );
}
