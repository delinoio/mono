// SPDX-License-Identifier: Apache-2.0
import {
  callUnaryMethod,
  createConnectQueryKey,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { AgentIntegrationService } from "@delino/sandrun-protos/v1/agent_integration_pb";
import {
  GitHubInstallationState,
  OwnSandLinkState,
} from "@delino/sandrun-protos/v1/common_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { useQuery as useReactQuery } from "@tanstack/react-query";
import { paginate } from "sandrun-sdk";
import { MAX_PAGE_SIZE } from "../api.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { Link, orgPath, RouteId } from "../router.tsx";
import { Empty, showsFullError, usableQueryData } from "./ui.tsx";

/** The steps of the first setup, in the order of the console contract. */
export enum SetupStep {
  LinkOwnSand = "link_ownsand",
  ConnectWorkSource = "connect_work_source",
  CreateRunnerProfile = "create_runner_profile",
  Done = "done",
}

interface SetupState {
  linkState: OwnSandLinkState | null | undefined;
  hasGitHubInstallation: boolean | undefined;
  hasAgentIntegration: boolean | undefined;
  hasRunnerProfile: boolean | undefined;
}

/** Returns the next step when its prerequisites are known. */
export function nextSetupStep(state: SetupState): SetupStep | undefined {
  if (state.linkState === undefined) return undefined;
  if (state.linkState !== OwnSandLinkState.ACTIVE) return SetupStep.LinkOwnSand;
  if (
    state.hasGitHubInstallation === false &&
    state.hasAgentIntegration === false
  ) {
    return SetupStep.ConnectWorkSource;
  }
  if (state.hasGitHubInstallation || state.hasAgentIntegration) {
    if (state.hasRunnerProfile === undefined) return undefined;
    return state.hasRunnerProfile
      ? SetupStep.Done
      : SetupStep.CreateRunnerProfile;
  }
  return undefined;
}

interface StepText {
  title: MessageKey;
  detail: MessageKey;
  /** The sentence that names the step as the next one. */
  next: MessageKey;
  route: RouteId.Integrations | RouteId.Profiles;
  action?: MessageKey;
}

const STEP_TEXT = {
  [SetupStep.LinkOwnSand]: {
    title: "setup.linkOwnSand.title",
    detail: "setup.linkOwnSand.detail",
    next: "setup.linkOwnSand.next",
    route: RouteId.Integrations,
  },
  [SetupStep.ConnectWorkSource]: {
    title: "setup.connectWorkSource.title",
    detail: "setup.connectWorkSource.detail",
    next: "setup.connectWorkSource.next",
    route: RouteId.Integrations,
  },
  [SetupStep.CreateRunnerProfile]: {
    title: "setup.createRunnerProfile.title",
    detail: "setup.createRunnerProfile.detail",
    next: "setup.createRunnerProfile.next",
    route: RouteId.Profiles,
  },
} as const satisfies Record<Exclude<SetupStep, SetupStep.Done>, StepText>;

const INVALID_LINK_TEXT: StepText = {
  ...STEP_TEXT[SetupStep.LinkOwnSand],
  action: "setup.invalidLink.action",
  detail: "setup.invalidLink.detail",
  next: "setup.invalidLink.next",
};

const ORDER = [
  SetupStep.LinkOwnSand,
  SetupStep.ConnectWorkSource,
  SetupStep.CreateRunnerProfile,
] as const;

const listGitHubInstallations = GitHubService.method.listGitHubInstallations;

function useActiveGitHubInstallation(organizationId: string) {
  const transport = useTransport();
  const query = useReactQuery({
    queryKey: [
      ...createConnectQueryKey({
        schema: listGitHubInstallations,
        input: { organizationId },
        cardinality: "finite",
        transport,
      }),
      "active-source",
    ],
    queryFn: async ({ signal }) => {
      const installations = paginate(
        listGitHubInstallations.input,
        (request, options) =>
          callUnaryMethod(transport, listGitHubInstallations, request, options),
        { organizationId, pageSize: MAX_PAGE_SIZE },
        (page) => page.installations,
        { signal },
      );
      for await (const installation of installations) {
        if (installation.state === GitHubInstallationState.ACTIVE) {
          return true;
        }
      }
      return false;
    },
  });
  // A transient refresh error keeps the last complete scan. A terminal error
  // or a first-load error makes the prerequisite unknown.
  return usableQueryData(query);
}

function useSetupGuidance(organizationId: string) {
  const link = useQuery(OwnSandLinkService.method.getOwnSandLink, {
    organizationId,
  });
  const hasGitHubInstallation = useActiveGitHubInstallation(organizationId);
  const integrations = useQuery(
    AgentIntegrationService.method.listAgentIntegrations,
    { organizationId, pageSize: 1 },
  );
  const profiles = useQuery(RunnerProfileService.method.listRunnerProfiles, {
    organizationId,
    pageSize: 1,
  });
  if (showsFullError(link)) return undefined;
  // A terminal refresh error makes a cached lookup unknown, like the link.
  const integrationsData = usableQueryData(integrations);
  const profilesData = usableQueryData(profiles);
  const linkState = link.data && (link.data.link?.state ?? null);
  const step = nextSetupStep({
    linkState,
    hasGitHubInstallation,
    hasAgentIntegration:
      integrationsData && integrationsData.integrations.length > 0,
    hasRunnerProfile: profilesData && profilesData.profiles.length > 0,
  });
  if (step === undefined || step === SetupStep.Done) return undefined;
  const text: StepText =
    linkState === OwnSandLinkState.INVALID
      ? INVALID_LINK_TEXT
      : STEP_TEXT[step];
  return { step, text };
}

/** The setup checklist of the overview, while a step is not done. */
export function SetupGuide({ organizationId }: { organizationId: string }) {
  const { t } = useI18n();
  const guidance = useSetupGuidance(organizationId);
  if (guidance === undefined) return null;
  const nextIndex = ORDER.indexOf(guidance.step);
  return (
    <section className="section setup-card" aria-labelledby="setup-title">
      <div className="section-header">
        <h2 id="setup-title">{t("setup.title")}</h2>
      </div>
      <ol className="setup-steps">
        {ORDER.map((step, index) => {
          const current = index === nextIndex;
          const text: StepText = current ? guidance.text : STEP_TEXT[step];
          const done = index < nextIndex;
          return (
            <li
              key={step}
              className="setup-step"
              data-done={done}
              data-current={current}
            >
              <span className="setup-step-badge">
                {done
                  ? t("setup.stepDone")
                  : t("setup.stepNumber", { number: index + 1 })}
              </span>
              <span className="setup-step-body">
                <span className="setup-step-title">{t(text.title)}</span>
                {current ? (
                  <>
                    <span className="muted setup-step-detail">
                      {t(text.detail)}
                    </span>
                    <Link
                      className="setup-step-cta"
                      to={orgPath(text.route, organizationId)}
                    >
                      {t(text.action ?? text.title)}
                    </Link>
                  </>
                ) : null}
              </span>
            </li>
          );
        })}
      </ol>
    </section>
  );
}

/**
 * Shows the next setup step when known and visible, or the given empty-state text.
 */
export function SetupEmpty({
  organizationId,
  title,
  hiddenStep,
  children,
}: {
  organizationId: string;
  title: string;
  hiddenStep?: Exclude<SetupStep, SetupStep.Done>;
  children?: React.ReactNode;
}) {
  const { t } = useI18n();
  const guidance = useSetupGuidance(organizationId);
  if (guidance === undefined || guidance.step === hiddenStep) {
    return <Empty title={title}>{children}</Empty>;
  }
  const { text } = guidance;
  const action = t(text.action ?? text.title);
  return (
    <div className="empty">
      <p className="empty-title">{title}</p>
      <p className="muted">
        {t(text.next)} {t(text.detail)}
      </p>
      <Link to={orgPath(text.route, organizationId)}>{action}</Link>
    </div>
  );
}
