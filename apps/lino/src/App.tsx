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
import { useEffect, useMemo, useRef, useState } from "react";
import { useI18n, type MessageKey } from "./i18n.ts";
import { expired, linoTransport, native, type Session } from "./ipc.ts";
import { Failure, LanguageMenu } from "./shared.tsx";
import { Chat } from "./Chat.tsx";
import { Memories } from "./Memories.tsx";
import { Tasks, Briefing, Settings } from "./Work.tsx";
import { Computer } from "./Computer.tsx";
import { useOnboarding } from "./onboarding/index.ts";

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
  return (
    <main className="welcome">
      <div className="corner">
        <LanguageMenu />
      </div>
      <section>
        <img src="/icon.svg" alt="" width="82" height="82" />
        <h1>{t("auth.welcome")}</h1>
        <p>{t("auth.intro")}</p>
        {!native.available() ? (
          <p>{t("app.browser")}</p>
        ) : session?.configured === false ? (
          <p role="alert">{t("auth.disabled")}</p>
        ) : busy ? (
          <div role="status">
            {code ? (
              <>
                <p>{t("auth.code")}</p>
                <strong className="code">{code}</strong>
              </>
            ) : (
              t("common.loading")
            )}
            {session && <button onClick={signOut}>{t("common.cancel")}</button>}
          </div>
        ) : (
          <button
            className="primary"
            onClick={session ? signIn : () => run(native.status)}
          >
            {t(session ? "auth.signIn" : "common.retry")}
          </button>
        )}
        {error && <p role="alert">{t(error)}</p>}
      </section>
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

const icons = {
  chat: "M20 12a8 8 0 0 1-11 7.4L4 21l1.6-5A8 8 0 1 1 20 12Z M9 11h.1m3 0h.1m3 0h.1",
  memory: "M4 6l8-3 8 3-8 3-8-3Zm0 6 8 3 8-3M4 18l8 3 8-3",
  tasks: "M4 4h16v16H4z M8 12l3 3 5-6",
  briefing: "M5 17h14l-1-3v-4a6 6 0 0 0-12 0v4l-1 3Zm5 3q2 2 4 0",
  computer: "M3 4h18v13H3z M12 17v3m-5 0h10",
  settings:
    "M4 7h4m4 0h8M4 17h9m4 0h3M8 7a2 2 0 1 0 4 0 2 2 0 1 0-4 0 M13 17a2 2 0 1 0 4 0 2 2 0 1 0-4 0",
};
type Page = keyof typeof icons;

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
      <main className="welcome">
        <section>
          {home.isError ? (
            <Failure retry={home.refetch} />
          ) : (
            <p role="status">{t("common.loading")}</p>
          )}
          <button onClick={signOut}>{t("auth.signOut")}</button>
        </section>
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

  return (
    <div className="workspace">
      <aside>
        <div className="brand">
          <img src="/icon.svg" width="34" height="34" alt="" />
          Lino
        </div>
        <nav aria-label={t("app.navigation")}>
          {(Object.keys(icons) as Page[]).map((id) => (
            <button
              key={id}
              aria-current={id === current ? "page" : undefined}
              onClick={() => navigate(id)}
            >
              <svg width="22" height="22" viewBox="0 0 24 24" aria-hidden>
                <path d={icons[id]} />
              </svg>
              {t(`nav.${id}`)}
              {id === "briefing" && unread > 0 && (
                <strong className="count">{unread.toLocaleString(lang)}</strong>
              )}
            </button>
          ))}
        </nav>
        <div className="account">
          <LanguageMenu />
          <button onClick={signOut}>{t("auth.signOut")}</button>
        </div>
      </aside>
      <main>
        <header>
          <h1>{t(`nav.${current}`)}</h1>
          <button onClick={refresh}>{t("common.refresh")}</button>
        </header>
        {stale && (
          <p className="notice" role="alert">
            {t("common.stale")}
          </p>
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
