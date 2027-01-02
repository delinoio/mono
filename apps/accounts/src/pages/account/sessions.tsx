// SPDX-License-Identifier: Apache-2.0
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { toast } from "delino-ui/toast";
import {
  Fragment,
  type ReactNode,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import {
  ConfirmDialog,
  Empty,
  ErrorNotice,
  Loading,
  PageHeader,
  RefetchNotice,
} from "../../components/ui.tsx";
import { adjacentRowControl, isHoldingFocus } from "../../focus.ts";
import { formatIsoDateTime } from "../../format.ts";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import {
  AccountCenterPath,
  LogtoAccountApiError,
  type LogtoAuthorizedApp,
  type LogtoSession,
  authorizedAppDisplayName,
  SessionDeviceKind,
  sessionDeviceLabel,
  useLogtoAccountClient,
} from "../../logto-account.tsx";
import { AccountSection, RouteId, routePath } from "../../router.tsx";

const SESSIONS_QUERY_KEY = ["logto-account", "sessions"] as const;

function MetaLine({ parts }: { parts: readonly ReactNode[] }) {
  const shown = parts.filter(Boolean);
  if (shown.length === 0) return null;
  return (
    <span className="muted">
      {shown.map((part, index) => (
        <Fragment key={index}>
          {index === 0 ? null : " · "}
          {part}
        </Fragment>
      ))}
    </span>
  );
}

function DeviceIcon({
  kind,
  current,
}: {
  kind: SessionDeviceKind;
  current: boolean;
}) {
  const cls = current
    ? "service-card-icon icon-tile-accent"
    : "service-card-icon";
  if (kind === SessionDeviceKind.Mobile) {
    return (
      <span className={cls} aria-hidden="true">
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <rect x="6" y="2.5" width="8" height="15" rx="1.8" />
          <path d="M9.5 14.5h1" />
        </svg>
      </span>
    );
  }
  if (kind === SessionDeviceKind.DeviceAuth) {
    return (
      <span className={cls} aria-hidden="true">
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <rect x="2.5" y="3.5" width="15" height="13" rx="2" />
          <path d="m6 8 2.5 2L6 12M10.5 12H14" />
        </svg>
      </span>
    );
  }
  return (
    <span className={cls} aria-hidden="true">
      <svg
        viewBox="0 0 20 20"
        width="18"
        height="18"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.7"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <rect x="3" y="4" width="14" height="9.5" rx="1.5" />
        <path d="M2 16h16" />
      </svg>
    </span>
  );
}

export function SessionsSection() {
  const rowPrefix = useId();
  const client = useLogtoAccountClient();
  const queryClient = useQueryClient();
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { lang, t, rich } = i18n;
  const returnPath = routePath({
    id: RouteId.Account,
    section: AccountSection.Sessions,
  });

  const query = useQuery({
    queryKey: SESSIONS_QUERY_KEY,
    queryFn: () => client.getSessions(),
  });

  const [revokingSession, setRevokingSession] = useState<LogtoSession>();
  const [confirmSignOutOthers, setConfirmSignOutOthers] = useState(false);
  const [revokingApp, setRevokingApp] = useState<LogtoAuthorizedApp>();
  const activeSessionsListRef = useRef<HTMLUListElement>(null);
  const activeSessionsHeadingRef = useRef<HTMLHeadingElement>(null);
  const focusedSessionRef = useRef<{ id: string; index: number } | null>(null);
  const previousSessionsRef = useRef<string | undefined>(undefined);
  const previousApiAvailableRef = useRef<boolean | undefined>(undefined);
  const fallbackFocusLostRef = useRef(false);
  const [sessionUpdateVersion, setSessionUpdateVersion] = useState(0);

  const openSecurityCenter = () => {
    const url = client.accountCenterUrl(AccountCenterPath.Security, {
      returnPath,
      lang,
    });
    if (url) client.openAccountCenter(url);
  };

  const data = query.data;
  const sessions = data?.sessions ?? [];
  const otherSessionCount = sessions.filter((s) => !s.current).length;
  const authorizedApps = data?.authorizedApps ?? [];

  // A background refresh can remove the row whose action has the keyboard
  // focus, which drops the focus to the page body. Move it to a surviving
  // row action, or to the list heading when no row control remains, and
  // announce that the device list changed. When the fallback notice clears,
  // announce the restored list and move focus to its heading if the notice
  // action had focus.
  useLayoutEffect(() => {
    if (data === undefined) {
      previousApiAvailableRef.current = undefined;
      return;
    }
    const wasFallback = previousApiAvailableRef.current === false;
    previousApiAvailableRef.current = data.apiAvailable;
    if (!data.apiAvailable) {
      focusedSessionRef.current = null;
      setSessionUpdateVersion((version) => (version === 0 ? version : 0));
      return;
    }
    const serialized = JSON.stringify(sessions);
    const previous = previousSessionsRef.current;
    previousSessionsRef.current = serialized;
    if (wasFallback || (previous !== undefined && previous !== serialized)) {
      setSessionUpdateVersion((version) => version + 1);
    }
    if (wasFallback) {
      const lostFocus = fallbackFocusLostRef.current;
      fallbackFocusLostRef.current = false;
      if (lostFocus && !isHoldingFocus(document.activeElement)) {
        activeSessionsHeadingRef.current?.focus({ preventScroll: true });
      }
    }
    const focused = focusedSessionRef.current;
    if (focused === null) return;
    const remainingIndex = sessions.findIndex(
      (session) => session.id === focused.id,
    );
    if (remainingIndex !== -1) {
      focusedSessionRef.current = { id: focused.id, index: remainingIndex };
      return;
    }
    focusedSessionRef.current = null;
    if (isHoldingFocus(document.activeElement)) return;
    const target =
      adjacentRowControl(activeSessionsListRef.current, focused.index, null) ??
      activeSessionsHeadingRef.current;
    target?.focus({ preventScroll: true });
  }, [data, sessions]);

  return (
    <>
      <PageHeader
        title={t("account.sessions.title")}
        description={t("account.sessions.description")}
        action={
          otherSessionCount > 0 ? (
            <Button
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              onClick={() => setConfirmSignOutOthers(true)}
            >
              {t("account.sessions.signOutOthers")}
            </Button>
          ) : null
        }
      />
      <RefetchNotice
        error={query.isRefetchError ? query.error : undefined}
        onRetry={() => query.refetch()}
      />
      <p className="visually-hidden" role="status" aria-live="polite">
        {sessionUpdateVersion > 0 ? (
          <span key={sessionUpdateVersion}>
            {t("account.sessions.updated")}
          </span>
        ) : null}
      </p>
      {query.isPending ? (
        <Loading label={t("account.sessions.loading")} />
      ) : query.error && data === undefined ? (
        <ErrorNotice error={query.error} onRetry={() => query.refetch()} />
      ) : data && !data.apiAvailable ? (
        <div className="notice" role="status">
          <p>{t("account.sessions.fallbackNotice")}</p>
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onFocus={() => {
              fallbackFocusLostRef.current = true;
            }}
            onClick={openSecurityCenter}
          >
            {t("account.security.openSignInSettings")}
          </Button>
        </div>
      ) : (
        <div className="stack">
          <section className="section" aria-labelledby="sessions-active-title">
            <h2
              id="sessions-active-title"
              ref={activeSessionsHeadingRef}
              tabIndex={-1}
            >
              {t("account.sessions.activeTitle")}
            </h2>
            <p className="muted">{t("account.sessions.activeDescription")}</p>
            {sessions.length === 0 ? (
              <Empty title={t("account.sessions.activeEmpty")} />
            ) : (
              <ul
                className="list"
                role="list"
                aria-label={t("account.sessions.activeList")}
                ref={activeSessionsListRef}
              >
                {sessions.map((session, index) => {
                  const titleId = `${rowPrefix}-session-${index}-name`;
                  const actionId = `${rowPrefix}-session-${index}-action`;
                  return (
                    <li key={session.id} className="list-row">
                      <div className="list-row-lead">
                        <DeviceIcon
                          kind={session.kind}
                          current={session.current}
                        />
                        <div className="list-main">
                          <div className="list-title-row">
                            <span className="list-title" id={titleId}>
                              {sessionDeviceLabel(session.device, i18n)}
                            </span>
                            {session.current ? (
                              <Badge variant={BadgeVariant.Success}>
                                {t("account.sessions.currentBadge")}
                              </Badge>
                            ) : null}
                            {session.kind === SessionDeviceKind.DeviceAuth ? (
                              <Badge variant={BadgeVariant.Neutral}>
                                {t("account.sessions.deviceAuthBadge")}
                              </Badge>
                            ) : null}
                          </div>
                          <MetaLine
                            parts={[
                              session.location,
                              session.ip,
                              session.current
                                ? t("account.sessions.activeNow")
                                : session.lastActiveAt
                                  ? rich("account.sessions.lastActive", {
                                      date: (
                                        <time dateTime={session.lastActiveAt}>
                                          {formatIsoDateTime(
                                            session.lastActiveAt,
                                            lang,
                                          )}
                                        </time>
                                      ),
                                    })
                                  : undefined,
                            ]}
                          />
                        </div>
                      </div>
                      <div className="list-actions">
                        {session.current ? (
                          <span className="muted">
                            {t("account.sessions.thisDevice")}
                          </span>
                        ) : (
                          <Button
                            id={actionId}
                            aria-labelledby={`${actionId} ${titleId}`}
                            variant={ButtonVariant.Secondary}
                            size={ButtonSize.Small}
                            onFocus={() => {
                              focusedSessionRef.current = {
                                id: session.id,
                                index,
                              };
                            }}
                            onClick={() => setRevokingSession(session)}
                          >
                            {session.kind === SessionDeviceKind.DeviceAuth
                              ? t("account.sessions.revoke")
                              : t("account.sessions.signOut")}
                          </Button>
                        )}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </section>

          <section className="section" aria-labelledby="sessions-apps-title">
            <h2 id="sessions-apps-title">{t("account.sessions.appsTitle")}</h2>
            <p className="muted">{t("account.sessions.appsDescription")}</p>
            {authorizedApps.length === 0 ? (
              <Empty title={t("account.sessions.appsEmpty")} />
            ) : (
              <ul
                className="list"
                role="list"
                aria-label={t("account.sessions.appsList")}
              >
                {authorizedApps.map((app, index) => {
                  const titleId = `${rowPrefix}-app-${index}-name`;
                  const actionId = `${rowPrefix}-app-${index}-action`;
                  return (
                    <li key={app.id} className="list-row">
                      <div className="list-main">
                        <span className="list-title" id={titleId}>
                          {authorizedAppDisplayName(app, i18n)}
                        </span>
                        <MetaLine
                          parts={[
                            app.scopes,
                            app.authorizedAt
                              ? rich("account.sessions.authorizedOn", {
                                  date: (
                                    <time dateTime={app.authorizedAt}>
                                      {formatIsoDateTime(
                                        app.authorizedAt,
                                        lang,
                                      )}
                                    </time>
                                  ),
                                })
                              : undefined,
                          ]}
                        />
                      </div>
                      <div className="list-actions">
                        <Button
                          id={actionId}
                          aria-labelledby={`${actionId} ${titleId}`}
                          variant={ButtonVariant.Secondary}
                          size={ButtonSize.Small}
                          onClick={() => setRevokingApp(app)}
                        >
                          {t("account.sessions.revokeAccess")}
                        </Button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </section>
        </div>
      )}

      <ConfirmDialog
        open={confirmSignOutOthers}
        onOpenChange={setConfirmSignOutOthers}
        target="others"
        title={t("account.sessions.signOutOthersTitle")}
        description={t("account.sessions.signOutOthersDescription")}
        confirmLabel={t("account.sessions.signOutOthersConfirm")}
        onConfirm={async () => {
          try {
            await client.revokeOtherSessions();
          } catch (error) {
            if (
              error instanceof LogtoAccountApiError &&
              error.requiresVerification
            ) {
              toast.info(
                currentI18n.current.t("account.security.verificationRequired"),
              );
              openSecurityCenter();
              return;
            }
            throw error;
          } finally {
            await queryClient.invalidateQueries({
              queryKey: SESSIONS_QUERY_KEY,
            });
          }
          toast.success(
            currentI18n.current.t("account.sessions.signedOutOthers"),
          );
        }}
      />

      <ConfirmDialog
        open={revokingSession !== undefined}
        onOpenChange={(open) => {
          if (!open) setRevokingSession(undefined);
        }}
        target={revokingSession?.id}
        title={t("account.sessions.revokeTitle", {
          device: revokingSession
            ? sessionDeviceLabel(revokingSession.device, i18n)
            : "",
        })}
        description={t("account.sessions.revokeDescription")}
        confirmLabel={t("account.sessions.revokeConfirm")}
        onConfirm={async () => {
          if (!revokingSession) return;
          try {
            await client.revokeSession(revokingSession.id);
          } catch (error) {
            if (
              error instanceof LogtoAccountApiError &&
              error.requiresVerification
            ) {
              toast.info(
                currentI18n.current.t("account.security.verificationRequired"),
              );
              openSecurityCenter();
              return;
            }
            throw error;
          }
          await queryClient.invalidateQueries({ queryKey: SESSIONS_QUERY_KEY });
          toast.success(currentI18n.current.t("account.sessions.revoked"));
        }}
      />

      <ConfirmDialog
        open={revokingApp !== undefined}
        onOpenChange={(open) => {
          if (!open) setRevokingApp(undefined);
        }}
        target={revokingApp?.id}
        title={t("account.sessions.revokeAppTitle", {
          app: revokingApp ? authorizedAppDisplayName(revokingApp, i18n) : "",
        })}
        description={t("account.sessions.revokeAppDescription")}
        confirmLabel={t("account.sessions.revokeAppConfirm")}
        onConfirm={async () => {
          if (!revokingApp) return;
          try {
            await client.revokeAuthorizedApp(revokingApp.id);
          } catch (error) {
            if (
              error instanceof LogtoAccountApiError &&
              error.requiresVerification
            ) {
              toast.info(
                currentI18n.current.t("account.security.verificationRequired"),
              );
              openSecurityCenter();
              return;
            }
            throw error;
          }
          await queryClient.invalidateQueries({ queryKey: SESSIONS_QUERY_KEY });
          toast.success(currentI18n.current.t("account.sessions.appRevoked"));
        }}
      />
    </>
  );
}
