// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { TransportProvider, useTransport } from "@connectrpc/connect-query";
import { OrganizationService as Crew } from "@delino/sandcrew-protos/v1/organization_pb";
import { OrganizationService as Run } from "@delino/sandrun-protos/v1/organization_pb";
import { OrganizationService as Own } from "@delino/ownsand-protos/v1/organization_pb";
import {
  useQuery,
  useQueryClient,
  QueryClientProvider,
} from "@tanstack/react-query";
import { Channel } from "@tauri-apps/api/core";
import { Button } from "delino-ui/button";
import { toast } from "delino-ui/toast";
import { useState, useRef, useMemo, type ReactNode } from "react";
import { sandTransport, pages } from "./api.ts";
import { useI18n, type MessageKey } from "./i18n.ts";
import { call, ErrorCode, failedWith } from "./ipc.ts";
import { createQueryClient } from "./queries.ts";
import { hrefOf, Link, navigate } from "./router.tsx";
import { Failure } from "./ui/failure.tsx";
import { List, Row, Screen } from "./ui/screen.tsx";
import { Sessions, Chat, NewSession } from "./screens/sessions.tsx";
import { Runs, Environments } from "./screens/work.tsx";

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
  title: MessageKey;
  product: Product;
  intro: MessageKey;
}
export const tabs: Section[] = [
  {
    id: Tab.Sessions,
    title: "nav.sessions",
    product: Product.Crew,
    intro: "auth.intro",
  },
  {
    id: Tab.Runs,
    title: "nav.runs",
    product: Product.Run,
    intro: "signIn.tagline",
  },
  {
    id: Tab.Environments,
    title: "nav.environments",
    product: Product.Own,
    intro: "environments.intro",
  },
  {
    id: Tab.Inbox,
    title: "nav.inbox",
    product: Product.Crew,
    intro: "sessions.kpi.needsInput",
  },
];
const statusKey = ["sand-status"];
interface Status {
  configured: boolean;
  session: string | null;
}

export function Sand({ tab, parts }: { tab: Section; parts: string[] }) {
  const { t } = useI18n();
  const client = useQueryClient();
  const status = useQuery({
    queryKey: statusKey,
    queryFn: () => call<Status>("sand_status"),
    staleTime: 0,
  });
  const session = status.data?.session;
  const transport = useMemo(
    () =>
      session
        ? sandTransport(session, () => {
            client.setQueryData<Status>(statusKey, (old) =>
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
      const session = await call<string>("sand_sign_in", { code: channel });
      if (id === attempt.current)
        client.setQueryData(statusKey, { configured: true, session });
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
    try {
      await call("sand_sign_out");
      cache.clear();
      client.setQueryData(statusKey, { configured: true, session: null });
      navigate(hrefOf(tab.id), { replace: true });
    } catch {
      error();
      void status.refetch();
    } finally {
      setBusy(false);
      setCode("");
    }
  }
  const open = (
    <button
      className="text-link"
      onClick={() =>
        void call("sand_console", { product: tab.product.toLowerCase() }).catch(
          error,
        )
      }
    >
      {t("console.open", { product: tab.product })} ↗
    </button>
  );
  if (!transport || !session)
    return (
      <Screen title={t(tab.title)}>
        <div className="card welcome">
          <strong>{tab.product}</strong>
          <p>{t(tab.intro)}</p>
          {status.isError ? (
            <Failure error={status.error} retry={status.refetch} />
          ) : !status.data ? (
            <p>{t("common.loading")}</p>
          ) : !status.data.configured ? (
            <p role="status">{t("signIn.notConfigured")}</p>
          ) : busy ? (
            <>
              {code ? (
                <>
                  <p>{t("auth.verify")}</p>
                  <code>{code}</code>
                </>
              ) : (
                <p>{t("common.loading")}</p>
              )}
              <Button onClick={signOut}>{t("common.cancel")}</Button>
            </>
          ) : (
            <Button onClick={signIn}>{t("auth.signIn")}</Button>
          )}
          {open}
        </div>
      </Screen>
    );
  return (
    <QueryClientProvider client={cache}>
      <TransportProvider transport={transport}>
        <Workspace
          key={JSON.stringify([session, tab.id, ...parts])}
          tab={tab}
          parts={parts}
          actions={
            <button className="text-link" onClick={signOut}>
              {t("shell.signOut")}
            </button>
          }
          consoleLink={open}
        />
      </TransportProvider>
    </QueryClientProvider>
  );
}

function Workspace({
  tab,
  parts,
  actions,
  consoleLink,
}: {
  tab: Section;
  parts: string[];
  actions: ReactNode;
  consoleLink: ReactNode;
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
  const title = item === "new" ? t("nav.newSession") : t(tab.title);
  const back = org
    ? { to: item ? hrefOf(tab.id, org) : hrefOf(tab.id) }
    : undefined;
  return (
    <Screen title={title} actions={actions} back={back}>
      {organizations.isError ? (
        <Failure error={organizations.error} retry={organizations.refetch} />
      ) : !organizations.data ? (
        <p>{t("common.loading")}</p>
      ) : !org ? (
        <>
          <h2>{t("topBar.chooseOrganization")}</h2>
          {organizations.data.length ? (
            <List>
              {organizations.data.map((o) => (
                <Row
                  key={o.organizationId}
                  title={o.name}
                  detail={tab.product}
                  to={hrefOf(tab.id, o.organizationId)}
                />
              ))}
            </List>
          ) : (
            <p>{t("organizations.empty.title")}</p>
          )}
        </>
      ) : !selected ? (
        <p role="alert">{t("common.notFoundText")}</p>
      ) : (
        <>
          <Link className="text-link" to={hrefOf(tab.id)}>
            {tab.product} / {selected.name}
          </Link>
          {tab.id === Tab.Runs ? (
            <Runs organizationId={org} />
          ) : tab.id === Tab.Environments ? (
            <Environments organizationId={org} />
          ) : item === "new" ? (
            <NewSession organizationId={org} />
          ) : item ? (
            <Chat organizationId={org} sessionId={item} />
          ) : (
            <Sessions organizationId={org} inbox={tab.id === Tab.Inbox} />
          )}
        </>
      )}
      {consoleLink}
    </Screen>
  );
}
