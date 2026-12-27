// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { TransportProvider, useTransport } from "@connectrpc/connect-query";
import { OrganizationService as Own } from "@delino/ownsand-protos/v1/organization_pb";
import { OrganizationService as Crew } from "@delino/sandcrew-protos/v1/organization_pb";
import { OrganizationService as Run } from "@delino/sandrun-protos/v1/organization_pb";
import {
  QueryClientProvider,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Channel } from "@tauri-apps/api/core";
import { DelinoLogoMark } from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { Skeleton } from "delino-ui/skeleton";
import { toast } from "delino-ui/toast";
import { type ReactNode, useMemo, useRef, useState } from "react";
import { pages, sandTransport } from "./api.ts";
import { type MessageKey, useI18n } from "./i18n.ts";
import { call, ErrorCode, failedWith } from "./ipc.ts";
import { createQueryClient } from "./queries.ts";
import { hrefOf, Link, navigate } from "./router.tsx";
import { Chat, NewSession, Sessions } from "./screens/sessions.tsx";
import { Environments, Runs } from "./screens/work.tsx";
import { ErrorBoundary } from "./ui/error-boundary.tsx";
import { Failure } from "./ui/failure.tsx";
import {
  ChevronIcon,
  LoadingList,
  NavSection,
  ShellFrame,
} from "./ui/screen.tsx";

export enum Tab {
  Sessions = "sessions",
  Runs = "runs",
  Environments = "environments",
  Inbox = "inbox",
}

enum Product {
  Crew = "SandCrew",
  Run = "SandRun",
  Own = "OwnSand",
}

interface Section {
  id: Tab;
  nav: NavSection;
  title: MessageKey;
  product: Product;
  intro: MessageKey;
}

export const tabs: Section[] = [
  {
    id: Tab.Sessions,
    nav: NavSection.Sessions,
    title: "nav.sessions",
    product: Product.Crew,
    intro: "auth.intro",
  },
  {
    id: Tab.Runs,
    nav: NavSection.Runs,
    title: "nav.runs",
    product: Product.Run,
    intro: "signIn.tagline",
  },
  {
    id: Tab.Environments,
    nav: NavSection.Environments,
    title: "nav.environments",
    product: Product.Own,
    intro: "environments.intro",
  },
  {
    id: Tab.Inbox,
    nav: NavSection.Inbox,
    title: "nav.inbox",
    product: Product.Crew,
    intro: "inbox.intro",
  },
];

const statusKey = ["sand-status"];

interface Status {
  configured: boolean;
  session: string | null;
}

export function Sand({
  tab,
  parts,
  routeKey,
}: {
  tab: Section;
  parts: string[];
  routeKey: string;
}) {
  const { t } = useI18n();
  const client = useQueryClient();
  const status = useQuery<Status | null>({
    queryKey: statusKey,
    queryFn: () => call<Status>("sand_status"),
    staleTime: 0,
  });
  const session = status.data?.session;
  const transport = useMemo(
    () =>
      session
        ? sandTransport(session, () => {
            client.setQueryData<Status | null>(statusKey, (old) =>
              old?.session === session ? { ...old, session: null } : old,
            );
          })
        : null,
    [session, client],
  );
  const cache = useMemo(() => createQueryClient(), [session]);
  const [busy, setBusy] = useState(false);
  const [code, setCode] = useState("");
  const attempt = useRef(0);
  const error = () => toast.error(t("error.internal"));

  async function signIn() {
    const id = ++attempt.current;
    setBusy(true);
    const channel = new Channel<string>((value) => {
      if (attempt.current === id) setCode(value);
    });
    try {
      const nextSession = await call<string>("sand_sign_in", { code: channel });
      if (id === attempt.current)
        client.setQueryData(statusKey, {
          configured: true,
          session: nextSession,
        });
    } catch (e) {
      if (id === attempt.current && !failedWith(e, ErrorCode.SignInCanceled))
        toast.error(t("auth.signInFailed"));
    } finally {
      if (attempt.current === id) {
        setCode("");
        setBusy(false);
      }
    }
  }

  async function signOut() {
    ++attempt.current;
    cache.clear();
    void client.cancelQueries({ queryKey: statusKey });
    // Keep both the workspace and sign-in hidden until storage is settled.
    client.setQueryData(statusKey, null);
    navigate(hrefOf(tab.id), { replace: true });
    try {
      await call("sand_sign_out");
      client.setQueryData(statusKey, { configured: true, session: null });
    } catch {
      // Native status retries pending deletion. A failure shows Try again.
      await status.refetch();
    } finally {
      setBusy(false);
      setCode("");
    }
  }

  const openConsole = () => {
    void call("sand_console", {
      product: tab.product.toLowerCase(),
      organizationId: session ? parts[0] : undefined,
    }).catch(error);
  };

  if (!transport || !session) {
    return (
      <ShellFrame active={tab.nav} narrow>
        <ErrorBoundary route={routeKey}>
          <div className="centered-stage">
            <section className="sign-in-card" aria-labelledby="sign-in-title">
              <div className="card-brand-header">
                <DelinoLogoMark
                  product={tab.product}
                  className="card-brand-logo"
                />
                <h1
                  id="sign-in-title"
                  className="card-brand-title"
                  tabIndex={-1}
                  data-screen-title=""
                >
                  {t(tab.title)}
                </h1>
                <Badge variant={BadgeVariant.AccentSubtle}>{tab.product}</Badge>
              </div>
              <p className="card-lead">{t(tab.intro)}</p>
              {status.isError ? (
                <Failure error={status.error} retry={status.refetch} />
              ) : !status.data ? (
                <div className="loading-stack" aria-busy="true">
                  <span className="sr-only">{t("common.loading")}</span>
                  <Skeleton height="44px" />
                </div>
              ) : !status.data.configured ? (
                <Banner variant={BannerVariant.Info} role="status">
                  {t("signIn.notConfigured")}
                </Banner>
              ) : busy ? (
                <>
                  {code ? (
                    <div className="device-code-panel">
                      <p className="muted">{t("auth.verify")}</p>
                      <code className="device-code">{code}</code>
                    </div>
                  ) : (
                    <div className="loading-stack" aria-busy="true">
                      <span className="sr-only">{t("common.loading")}</span>
                      <Skeleton height="72px" />
                    </div>
                  )}
                  <Button
                    variant={ButtonVariant.Secondary}
                    fullWidth
                    onClick={signOut}
                  >
                    {t("common.cancel")}
                  </Button>
                </>
              ) : (
                <Button fullWidth size={ButtonSize.Large} onClick={signIn}>
                  {t("auth.signIn")}
                </Button>
              )}
              <div className="card-divider" aria-hidden="true" />
              <button
                type="button"
                className="console-link-btn"
                onClick={openConsole}
              >
                {t("console.open", { product: tab.product })} ↗
              </button>
            </section>
          </div>
        </ErrorBoundary>
      </ShellFrame>
    );
  }

  return (
    <QueryClientProvider client={cache}>
      <TransportProvider transport={transport}>
        <Workspace
          key={JSON.stringify([session, tab.id, ...parts])}
          tab={tab}
          parts={parts}
          routeKey={routeKey}
          topBarActions={
            <>
              <button
                type="button"
                className="topbar-console-btn"
                onClick={openConsole}
              >
                {t("console.open", { product: tab.product })} ↗
              </button>
              <Button
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                onClick={signOut}
              >
                {t("shell.signOut")}
              </Button>
            </>
          }
          onOpenConsole={openConsole}
        />
      </TransportProvider>
    </QueryClientProvider>
  );
}

function Workspace({
  tab,
  parts,
  routeKey,
  topBarActions,
  onOpenConsole,
}: {
  tab: Section;
  parts: string[];
  routeKey: string;
  topBarActions: ReactNode;
  onOpenConsole: () => void;
}) {
  const { t } = useI18n();
  const transport = useTransport();
  const [org, item] = parts;
  const organizations = useQuery({
    queryKey: ["organizations", tab.product],
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const service =
          tab.product === Product.Crew
            ? createClient(Crew, transport)
            : tab.product === Product.Run
              ? createClient(Run, transport)
              : createClient(Own, transport);
        const response = await service.listOrganizations(
          { pageToken },
          { signal },
        );
        return {
          items: response.organizations.map(({ organizationId, name }) => ({
            organizationId,
            name,
          })),
          nextPageToken: response.nextPageToken,
        };
      }),
  });

  const selected = organizations.data?.find((o) => o.organizationId === org);
  const orgSwitcher =
    selected && organizations.data && organizations.data.length > 0 ? (
      <Select
        label={t("shell.organization")}
        value={selected.organizationId}
        onValueChange={(value) => {
          if (value === null || value === selected.organizationId) return;
          navigate(hrefOf(tab.id, value));
        }}
      >
        {organizations.data.map((o) => (
          <SelectOption
            key={o.organizationId}
            value={o.organizationId}
            label={o.name}
          >
            {o.name}
          </SelectOption>
        ))}
      </Select>
    ) : undefined;

  const sidebarOrg = selected
    ? { name: selected.name, product: tab.product }
    : undefined;

  return (
    <ShellFrame
      active={tab.nav}
      orgSwitcher={orgSwitcher}
      topBarActions={topBarActions}
      sidebarOrg={sidebarOrg}
      narrow={!org}
    >
      <ErrorBoundary route={routeKey}>
        {organizations.isError ? (
          <>
            <PageHeader title={t(tab.title)} />
            <Failure
              error={organizations.error}
              retry={organizations.refetch}
            />
          </>
        ) : !organizations.data ? (
          <>
            <PageHeader title={t(tab.title)} />
            <LoadingList rows={3} />
          </>
        ) : !org ? (
          <>
            <PageHeader
              title={t(tab.title)}
              description={t("topBar.chooseOrganization")}
              meta={
                <Badge variant={BadgeVariant.AccentSubtle}>{tab.product}</Badge>
              }
            />
            {organizations.data.length ? (
              <ul className="list" aria-label={t("topBar.chooseOrganization")}>
                {organizations.data.map((o) => (
                  <li key={o.organizationId} className="list-row list-row-link">
                    <Link
                      className="list-link"
                      to={hrefOf(tab.id, o.organizationId)}
                    >
                      <span className="list-main">
                        <span className="list-title">{o.name}</span>
                        <span className="list-sub">{tab.product}</span>
                      </span>
                      <span className="list-end">
                        <Badge variant={BadgeVariant.Neutral}>
                          {tab.product}
                        </Badge>
                        <ChevronIcon />
                      </span>
                    </Link>
                  </li>
                ))}
              </ul>
            ) : (
              <EmptyState
                title={t("organizations.empty.title")}
                action={
                  <Button
                    variant={ButtonVariant.Secondary}
                    onClick={onOpenConsole}
                  >
                    {t("console.open", { product: tab.product })} ↗
                  </Button>
                }
              />
            )}
          </>
        ) : !selected ? (
          <>
            <PageHeader title={t("common.notFound")} />
            <Banner variant={BannerVariant.Danger} role="alert">
              {t("common.notFoundText")}
            </Banner>
          </>
        ) : tab.id === Tab.Runs ? (
          <Runs
            organizationId={org}
            organizationName={selected.name}
            product={tab.product}
          />
        ) : tab.id === Tab.Environments ? (
          <Environments
            organizationId={org}
            organizationName={selected.name}
            product={tab.product}
          />
        ) : item === "new" ? (
          <NewSession
            organizationId={org}
            organizationName={selected.name}
            product={tab.product}
          />
        ) : item ? (
          <Chat
            organizationId={org}
            organizationName={selected.name}
            product={tab.product}
            sessionId={item}
          />
        ) : (
          <Sessions
            organizationId={org}
            organizationName={selected.name}
            product={tab.product}
            inbox={tab.id === Tab.Inbox}
          />
        )}
      </ErrorBoundary>
    </ShellFrame>
  );
}
