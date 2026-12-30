// SPDX-License-Identifier: Apache-2.0
import {
  createInfiniteQueryOptions,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { useInfiniteQuery } from "@tanstack/react-query";
import { BadgeVariant } from "delino-ui/badge";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import {
  GitHubInstallationState,
  OwnSandLinkState,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type GitHubInstallation,
  GitHubService,
} from "@delino/sandrun-protos/v1/github_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { useMemo } from "react";
import { MAX_PAGE_SIZE } from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  PageHeader,
  StateBadge,
  usableQueryData,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { enumLabel, labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { can, Permission } from "../roles.ts";
import { Link, useRouter } from "../router.tsx";
import { GitHubSection } from "./integrations-github.tsx";
import { OwnSandLinkSection } from "./integrations-ownsand-link.tsx";

enum IntegrationTab {
  All = "all",
  OwnSand = "ownsand",
  GitHub = "github",
}

function parseIntegrationTab(value: string | null): IntegrationTab {
  if (value === IntegrationTab.OwnSand || value === IntegrationTab.GitHub) {
    return value;
  }
  return IntegrationTab.All;
}

function useIntegrationTab() {
  const { search, navigate } = useRouter();
  const tab = parseIntegrationTab(new URLSearchParams(search).get("tab"));

  function selectTab(next: IntegrationTab) {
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
  }

  return { tab, selectTab };
}

function IntegrationTabPicker({
  tab,
  selectTab,
  ownSandLabel,
}: {
  tab: IntegrationTab;
  selectTab: (tab: IntegrationTab) => void;
  ownSandLabel: string;
}) {
  const { t } = useI18n();
  return (
    <div className="tabs-toolbar">
      <SegmentedControl
        aria-label={t("integrations.tabs.label")}
        value={tab}
        onValueChange={(value) => {
          if (value) selectTab(parseIntegrationTab(value));
        }}
      >
        <SegmentedControlItem value={IntegrationTab.All}>
          {t("integrations.tabs.all")}
        </SegmentedControlItem>
        <SegmentedControlItem value={IntegrationTab.OwnSand}>
          {ownSandLabel}
        </SegmentedControlItem>
        <SegmentedControlItem value={IntegrationTab.GitHub}>
          GitHub
        </SegmentedControlItem>
      </SegmentedControl>
    </div>
  );
}

/** Route `integrations`: the OwnSand link and GitHub installations. */
export function IntegrationsPage() {
  const { mount } = useRouter();
  if (!mount) return <ManualIntegrations />;
  return <MountedIntegrations organizationPath={mount.organizationPath} />;
}

function MountedIntegrations({
  organizationPath,
}: {
  organizationPath: string;
}) {
  const { role } = useOrg();
  const { t } = useI18n();
  const { tab, selectTab } = useIntegrationTab();
  const gitHubNotice = useActionSignInNotice();
  return (
    <>
      <PageHeader title={t("integrations.title")} />
      <IntegrationTabPicker
        tab={tab}
        selectTab={selectTab}
        ownSandLabel={t("overview.devices.title")}
      />
      {tab === IntegrationTab.All || tab === IntegrationTab.OwnSand ? (
        <section className="section">
          <h2>{t("overview.devices.title")}</h2>
          <Link to={`${organizationPath}/ownsand/devices`}>
            {t("overview.devices.manage")}
          </Link>
        </section>
      ) : null}
      {tab === IntegrationTab.All || tab === IntegrationTab.GitHub ? (
        <GitHubSection
          admin={can(role, Permission.ManageIntegrations)}
          notice={gitHubNotice}
        />
      ) : null}
    </>
  );
}

function ManualIntegrations() {
  const { t, plural } = useI18n();
  const { organizationId, role } = useOrg();
  const transport = useTransport();
  const admin = can(role, Permission.ManageIntegrations);
  const { tab, selectTab } = useIntegrationTab();
  const gitHubNotice = useActionSignInNotice();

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
      </div>
      <IntegrationTabPicker
        tab={tab}
        selectTab={selectTab}
        ownSandLabel={t("integrations.tabs.ownSand")}
      />
      {tab === IntegrationTab.All || tab === IntegrationTab.OwnSand ? (
        <OwnSandLinkSection admin={admin} />
      ) : null}
      {tab === IntegrationTab.All || tab === IntegrationTab.GitHub ? (
        <GitHubSection admin={admin} notice={gitHubNotice} />
      ) : null}
    </>
  );
}
