// SPDX-License-Identifier: Apache-2.0
import { useHostLanguage } from "delino-i18n/react";
import { AppShellSkeleton, HostLanguageBanner } from "delino-ui/app-shell";
import { ToastRegion } from "delino-ui/toast";
import { useMemo } from "react";
import { AnswerRetryProvider } from "./answer-retry.tsx";
import { ChatSubmissionProvider } from "./chat-submission.tsx";
import { MessageRetryProvider } from "./message-retry.tsx";
import { OrgPage } from "./App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "./auth.tsx";
import { OrgShell } from "./components/shell.tsx";
import { PageHeader } from "./components/ui.tsx";
import { useSandCrewDocumentTitle } from "./document-title.ts";
import { useInitialLanguage } from "../../../src/shared/use-initial-language.ts";
import source from "../i18n/messages/en.json";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { NewSessionDraftProvider } from "./new-session-draft.tsx";
import {
  Link,
  type Mount,
  RouteId,
  RouterProvider,
  useRouter,
} from "./router.tsx";
import styles from "./index.css?inline";

type Props = Mount & {
  userId: string;
  lang: string;
  token(): Promise<string | undefined>;
  onSignOut(): Promise<void>;
  onReset(): void;
};

function Pages({ lang, organizationPath, organizationId }: Props) {
  const { route } = useRouter();
  const language = useI18n();
  const host = useHostLanguage(language, lang);
  useSandCrewDocumentTitle(route);
  if (!("organizationId" in route) && route.id !== RouteId.NotFound)
    return <p role="alert">{language.t("notFound.title")}</p>;
  if (route.id === RouteId.NotFound) {
    return (
      <>
        {host.failed && (
          <HostLanguageBanner
            message={language.t("language.failed")}
            retryLabel={language.t("common.tryAgain")}
            pendingAnnouncement={language.t("common.loading")}
            onRetry={host.retry}
          />
        )}
        <ToastRegion aria-label={language.t("common.notifications")} />
        <OrgShell organizationId={organizationId}>
          <div className="content content-narrow">
            <PageHeader title={language.t("notFound.title")} />
            <Link to={`${organizationPath}/sandcrew`}>
              {language.t("nav.sessions")}
            </Link>
          </div>
        </OrgShell>
      </>
    );
  }
  return (
    <>
      {host.failed && (
        <HostLanguageBanner
          message={language.t("language.failed")}
          retryLabel={language.t("common.tryAgain")}
          pendingAnnouncement={language.t("common.loading")}
          onRetry={host.retry}
        />
      )}
      <ToastRegion aria-label={language.t("common.notifications")} />
      <OrgShell organizationId={route.organizationId}>
        <OrgPage route={route} />
      </OrgShell>
    </>
  );
}

export default function SandCrew(props: Props) {
  const {
    organizationPath,
    organizationId,
    userId,
    token,
    onSignOut,
    onReset,
  } = props;
  const mount = useMemo(
    () => ({ organizationPath, organizationId }),
    [organizationPath, organizationId],
  );
  const initial = useInitialLanguage(loadInitialLanguage, onReset);
  return (
    <>
      <style>{styles}</style>
      {initial ? (
        <I18nProvider initial={initial}>
          <AuthContextProvider
            value={{
              ...NOT_CONFIGURED,
              isAuthenticated: true,
              userId,
              getAccessToken: token,
              signIn: async () => onReset(),
              signOut: onSignOut,
            }}
          >
            <AnswerRetryProvider>
              <MessageRetryProvider>
                <ChatSubmissionProvider>
                  <NewSessionDraftProvider>
                    <RouterProvider mount={mount}>
                      <Pages {...props} />
                    </RouterProvider>
                  </NewSessionDraftProvider>
                </ChatSubmissionProvider>
              </MessageRetryProvider>
            </AnswerRetryProvider>
          </AuthContextProvider>
        </I18nProvider>
      ) : (
        <AppShellSkeleton label={source["common.loading"]} />
      )}
    </>
  );
}
