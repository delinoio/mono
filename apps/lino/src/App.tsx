// SPDX-License-Identifier: Apache-2.0
import { TransportProvider, useQuery } from "@connectrpc/connect-query";
import {
  LinoService,
  type GetHomeResponse,
  type Memory,
} from "@delino/lino-protos/v1/lino_pb";
import {
  QueryClient,
  QueryClientProvider,
  useQueryClient,
} from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { Progress } from "delino-ui/progress";
import { Separator } from "delino-ui/separator";
import { useEffect, useMemo, useRef, useState } from "react";
import { Chat } from "./Chat.tsx";
import { Computer } from "./Computer.tsx";
import { useI18n, type MessageKey } from "./i18n.ts";
import { expired, linoTransport, native, type Session } from "./ipc.ts";
import { Memories } from "./Memories.tsx";
import { useOnboarding } from "./onboarding/index.ts";
import { Failure, Icon, IconName, LanguageMenu } from "./shared.tsx";
import { Briefing, Settings, Tasks } from "./Work.tsx";

enum ComputerTone {
  Ready = "ready",
  Attention = "attention",
  Offline = "offline",
}

export function App() {
  const { t } = useI18n();
  const [session, setSession] = useState<Session>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<MessageKey>();
  const [code, setCode] = useState("");
  const generation = useRef(0);
  useEffect(() => {
    if (native.available())
      void native
        .tray({
          open: t("common.open"),
          quit: t("tray.quit"),
          computer: t("nav.computer"),
          ready: t("setup.ready"),
          working: t("setup.running"),
          paused: t("setup.paused"),
          offline: t("setup.offline"),
          setup: t("setup.error"),
        })
        .catch(() => console.warn("lino_tray_unavailable"));
  }, [t]);

  async function run(operation: (current: number) => Promise<Session>) {
    const current = ++generation.current;
    setBusy(true);
    setError(undefined);
    setCode("");
    try {
      const result = await operation(current);
      if (current === generation.current) setSession(result);
    } catch (e) {
      if (current === generation.current && e !== "sign_in_canceled")
        setError("auth.failed");
    } finally {
      if (current === generation.current) {
        setBusy(false);
        setCode("");
      }
    }
  }

  useEffect(() => {
    if (native.available()) void run(native.status);
    return () => {
      generation.current++;
    };
  }, []);
  useEffect(() => {
    const expire = (event: Event) => {
      if (
        session?.sessionId &&
        (event as CustomEvent).detail === session.sessionId
      ) {
        generation.current++;
        setBusy(false);
        setSession({ configured: true, sessionId: null });
        setError("auth.expired");
      }
    };
    expired.addEventListener("expired", expire);
    return () => expired.removeEventListener("expired", expire);
  }, [session]);

  const signOut = () =>
    run(async () => {
      setSession({ configured: true, sessionId: null });
      await native.signOut();
      return { configured: true, sessionId: null };
    });
  const signIn = () =>
    run(async (current) => {
      const sessionId = await native.signIn((next) => {
        if (current === generation.current) setCode(next);
      });
      return { configured: true, sessionId };
    });

  if (session?.sessionId)
    return (
      <Workspace
        key={session.sessionId}
        sessionId={session.sessionId}
        signOut={signOut}
      />
    );

  const highlights: Array<{
    icon: IconName;
    title: MessageKey;
    desc: MessageKey;
  }> = [
    {
      icon: IconName.Memory,
      title: "nav.memory",
      desc: "memory.empty",
    },
    {
      icon: IconName.Tasks,
      title: "nav.tasks",
      desc: "task.empty",
    },
    {
      icon: IconName.Briefing,
      title: "nav.briefing",
      desc: "brief.empty",
    },
  ];

  return (
    <main className="lino-welcome">
      <div className="lino-welcome-corner">
        <LanguageMenu compact />
      </div>
      <Card className="lino-welcome-card" aria-label={t("auth.welcome")}>
        <img
          src="/icon.svg"
          alt=""
          width="72"
          height="72"
          className="lino-welcome-logo"
        />
        <div className="lino-welcome-head">
          <h1>{t("auth.welcome")}</h1>
          <p className="lino-muted">{t("auth.intro")}</p>
        </div>
        <ul className="lino-welcome-highlights">
          {highlights.map((item) => (
            <li key={item.title}>
              <span className="lino-highlight-icon" aria-hidden="true">
                <Icon name={item.icon} size={18} />
              </span>
              <div>
                <strong>{t(item.title)}</strong>
                <p>{t(item.desc)}</p>
              </div>
            </li>
          ))}
        </ul>
        {!native.available() ? (
          <Banner variant={BannerVariant.Info}>{t("app.browser")}</Banner>
        ) : session?.configured === false ? (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("auth.disabled")}
          </Banner>
        ) : busy ? (
          <div className="lino-auth-pending" role="status">
            {code ? (
              <div className="lino-code-box">
                <p>{t("auth.code")}</p>
                <strong className="lino-code">{code}</strong>
              </div>
            ) : (
              <Progress label={t("common.loading")} value={null} />
            )}
            {session && (
              <Button
                type="button"
                variant={ButtonVariant.Secondary}
                fullWidth
                onClick={signOut}
              >
                {t("common.cancel")}
              </Button>
            )}
          </div>
        ) : (
          <Button
            type="button"
            variant={ButtonVariant.Primary}
            size={ButtonSize.Large}
            fullWidth
            onClick={session ? signIn : () => run(native.status)}
          >
            {t(session ? "auth.signIn" : "common.retry")}
          </Button>
        )}
        {error && (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t(error)}
          </Banner>
        )}
      </Card>
    </main>
  );
}

function Workspace({
  sessionId,
  signOut,
}: {
  sessionId: string;
  signOut: () => void;
}) {
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: { retry: false, networkMode: "always" },
          mutations: { retry: false, networkMode: "always" },
        },
      }),
  );
  const transport = useMemo(() => linoTransport(sessionId), [sessionId]);
  useEffect(() => () => client.clear(), [client]);
  return (
    <QueryClientProvider client={client}>
      <TransportProvider transport={transport}>
        <Home sessionId={sessionId} signOut={signOut} />
      </TransportProvider>
    </QueryClientProvider>
  );
}

const navItems = {
  primary: [
    { id: "chat", icon: IconName.Chat },
    { id: "memory", icon: IconName.Memory },
    { id: "tasks", icon: IconName.Tasks },
    { id: "briefing", icon: IconName.Briefing },
  ],
  system: [
    { id: "computer", icon: IconName.Computer },
    { id: "settings", icon: IconName.Settings },
  ],
} as const;

type Page =
  | (typeof navItems.primary)[number]["id"]
  | (typeof navItems.system)[number]["id"];

function Home({
  sessionId,
  signOut,
}: {
  sessionId: string;
  signOut: () => void;
}) {
  const { t } = useI18n();
  const cache = useQueryClient();
  const home = useQuery(
    LinoService.method.getHome,
    {},
    {
      refetchInterval: 10000,
      refetchIntervalInBackground: true,
    },
  );
  useEffect(() => {
    // An unchanged response can share its data object with the previous poll.
    if (home.data)
      notifyUrgent(home.data, t("nav.briefing") + " · " + t("brief.urgent"));
  }, [home.data, home.dataUpdatedAt, t]);
  if (!home.data)
    return (
      <main className="lino-welcome">
        <Card className="lino-welcome-card lino-loading-card">
          <img
            src="/icon.svg"
            alt=""
            width="56"
            height="56"
            className="lino-welcome-logo"
          />
          {home.isError ? (
            <Failure retry={home.refetch} />
          ) : (
            <div className="lino-loading-status" role="status">
              <Progress label={t("common.loading")} value={null} />
            </div>
          )}
          <Button
            type="button"
            variant={ButtonVariant.Secondary}
            onClick={signOut}
          >
            {t("auth.signOut")}
          </Button>
        </Card>
      </main>
    );
  return (
    <Assistant
      data={home.data}
      sessionId={sessionId}
      stale={home.isError}
      signOut={signOut}
      refresh={() => void cache.invalidateQueries()}
    />
  );
}

const notified = new Set<string>();
export function notifyUrgent(data: GetHomeResponse, body: string) {
  for (const item of data.briefings) {
    if (!item.urgent || item.read) continue;
    const key = JSON.stringify(["lino.notified", data.userId, item.briefingId]);
    if (notified.has(key)) continue;
    try {
      if (localStorage.getItem(key)) continue;
    } catch {
      /* In-memory deduplication still works. */
    }
    notified.add(key);
    void native
      .notify(body)
      .then(() => {
        try {
          localStorage.setItem(key, "1");
        } catch {
          /* Storage may be disabled. */
        }
      })
      .catch(() => {
        notified.delete(key);
        console.warn("lino_notification_unavailable");
      });
  }
}

function Assistant({
  data,
  sessionId,
  stale,
  signOut,
  refresh,
}: {
  data: GetHomeResponse;
  sessionId: string;
  stale: boolean;
  signOut: () => void;
  refresh: () => void;
}) {
  const { t, lang } = useI18n();
  const auth = useMemo(
    () => ({ sessionId, userId: data.userId }),
    [sessionId, data.userId],
  );
  const setup = useOnboarding(auth);
  const [page, setPage] = useState<Page>();
  const [references, setReferences] = useState<Memory[]>([]);
  const [memoryId, setMemoryId] = useState("");
  const [taskId, setTaskId] = useState("");
  const current =
    page ??
    (setup.state.step === "ready" && setup.state.mode !== "worker"
      ? "chat"
      : "computer");
  const unread = data.briefings.filter((b) => !b.read).length;

  const { step, mode, device, organizations, organizationId } = setup.state;
  const managed =
    mode !== "chat" &&
    !!device?.deviceId &&
    !!organizationId &&
    device.organizationId === organizationId;
  const computerStatusKey: MessageKey =
    step === "ready" && device && managed
      ? !device.connected
        ? "setup.offline"
        : device.newWorkPaused
          ? "setup.paused"
          : device.sandboxes
            ? "setup.running"
            : "setup.ready"
      : step === "ready"
        ? "setup.ready"
        : step === "conflict" || step === "unsupported" || step === "error"
          ? "setup.error"
          : "nav.computer";
  const computerTone: ComputerTone =
    step === "ready" &&
    (!managed || (device?.connected && !device.newWorkPaused))
      ? ComputerTone.Ready
      : step === "error" || (managed && device && !device.connected)
        ? ComputerTone.Offline
        : ComputerTone.Attention;
  const workspaceName = organizations.find(
    (o) => o.id === organizationId,
  )?.name;

  function navigate(next: Page) {
    setMemoryId("");
    setTaskId("");
    setPage(next);
  }
  function openMemory(id: string) {
    navigate("memory");
    setMemoryId(id);
  }
  useEffect(() => {
    const listener = native.onComputer(() => navigate("computer"));
    return () => {
      void listener.then((off) => off()).catch(() => {});
    };
  }, []);
  useEffect(() => {
    if (setup.state.step === "ready") refresh();
  }, [setup.state.step]);

  function renderNavButton(item: { id: Page; icon: IconName }) {
    const active = item.id === current;
    return (
      <button
        key={item.id}
        type="button"
        className="lino-nav-item"
        aria-current={active ? "page" : undefined}
        onClick={() => navigate(item.id)}
      >
        <Icon name={item.icon} size={20} />
        <span className="lino-nav-label">{t(`nav.${item.id}`)}</span>
        {item.id === "briefing" && unread > 0 && (
          <Badge variant={BadgeVariant.Accent} className="lino-nav-count">
            {unread.toLocaleString(lang)}
          </Badge>
        )}
        {item.id === "computer" && (
          <span
            className="lino-status-dot"
            data-tone={computerTone}
            aria-hidden="true"
          />
        )}
      </button>
    );
  }

  return (
    <div className="lino-workspace">
      <aside className="lino-sidebar">
        <div className="lino-brand">
          <img src="/icon.svg" width="32" height="32" alt="" />
          <span>Lino</span>
        </div>
        <nav className="lino-nav" aria-label={t("app.navigation")}>
          <div className="lino-nav-group">
            {navItems.primary.map(renderNavButton)}
          </div>
          <Separator className="lino-nav-divider" />
          <div className="lino-nav-group">
            {navItems.system.map(renderNavButton)}
          </div>
        </nav>
        <div className="lino-sidebar-footer">
          <button
            type="button"
            className="lino-computer-pill"
            onClick={() => navigate("computer")}
          >
            <span className="lino-computer-pill-head">
              <span
                className="lino-status-dot"
                data-tone={computerTone}
                aria-hidden="true"
              />
              <span className="lino-computer-pill-status">
                {t(computerStatusKey)}
              </span>
            </span>
            {workspaceName && (
              <span className="lino-computer-pill-sub">{workspaceName}</span>
            )}
          </button>
          <div className="lino-account-row">
            <LanguageMenu compact />
            <button
              type="button"
              className="lino-signout-btn"
              onClick={signOut}
            >
              {t("auth.signOut")}
            </button>
          </div>
        </div>
      </aside>
      <main className="lino-main">
        <header className="lino-header">
          <div className="lino-header-title">
            <h1>{t(`nav.${current}`)}</h1>
            {current === "briefing" && unread > 0 && (
              <Badge variant={BadgeVariant.AccentSubtle}>
                {unread.toLocaleString(lang)}
              </Badge>
            )}
          </div>
          <Button
            type="button"
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            className="lino-refresh-btn"
            onClick={refresh}
          >
            <Icon name={IconName.Refresh} size={15} />
            {t("common.refresh")}
          </Button>
        </header>
        {stale && (
          <div className="lino-global-banner">
            <Banner variant={BannerVariant.Warning} role="alert">
              {t("common.stale")}
            </Banner>
          </div>
        )}
        <Chat
          active={current === "chat"}
          data={data}
          references={references}
          removeReference={(id) =>
            setReferences((list) => list.filter((m) => m.memoryId !== id))
          }
          openMemory={openMemory}
          setup={() => navigate("computer")}
        />
        {current === "memory" && (
          <Memories
            selected={memoryId}
            select={setMemoryId}
            useMemory={(memory) => {
              setReferences((list) =>
                list.some((m) => m.memoryId === memory.memoryId)
                  ? list
                  : [...list, memory],
              );
              navigate("chat");
            }}
          />
        )}
        {current === "tasks" && (
          <Tasks data={data} selected={taskId} openMemory={openMemory} />
        )}
        {current === "briefing" && (
          <Briefing
            items={data.briefings}
            openMemory={openMemory}
            openTask={(id) => {
              navigate("tasks");
              setTaskId(id);
            }}
          />
        )}
        {current === "settings" && data.settings && (
          <Settings settings={data.settings} signOut={signOut} />
        )}
        {current === "computer" && (
          <Computer setup={setup} chat={() => navigate("chat")} />
        )}
      </main>
    </div>
  );
}
