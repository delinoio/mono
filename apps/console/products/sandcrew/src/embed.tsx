// SPDX-License-Identifier: Apache-2.0
import { useHostLanguage } from "delino-i18n/react";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { ToastRegion } from "delino-ui/toast";
import { useEffect, useMemo, useState } from "react";
import { AnswerRetryProvider } from "./answer-retry.tsx";
import { OrgPage } from "./App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "./auth.tsx";
import { OrgShell } from "./components/shell.tsx";
import { PageHeader } from "./components/ui.tsx";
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
  if (!("organizationId" in route) && route.id !== RouteId.NotFound)
    return <p role="alert">{language.t("notFound.title")}</p>;
  if (route.id === RouteId.NotFound) {
    return (
      <>
        {host.failed && (
          <Banner
            variant={BannerVariant.Danger}
            role="alert"
            className="host-language-failed"
            actions={
              <Button
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                pendingAnnouncement={language.t("common.loading")}
                onClick={host.retry}
              >
                {language.t("common.tryAgain")}
              </Button>
            }
          >
            {language.t("language.failed")}
          </Banner>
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
        <Banner
          variant={BannerVariant.Danger}
          role="alert"
          className="host-language-failed"
          actions={
            <Button
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              pendingAnnouncement={language.t("common.loading")}
              onClick={host.retry}
            >
              {language.t("common.tryAgain")}
            </Button>
          }
        >
          {language.t("language.failed")}
        </Banner>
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
  const [initial, setInitial] =
    useState<Awaited<ReturnType<typeof loadInitialLanguage>>>();
  useEffect(() => {
    void loadInitialLanguage().then(setInitial, onReset);
  }, [onReset]);
  return initial ? (
    <I18nProvider initial={initial}>
      <style>{styles}</style>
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
          <NewSessionDraftProvider>
            <RouterProvider mount={mount}>
              <Pages {...props} />
            </RouterProvider>
          </NewSessionDraftProvider>
        </AnswerRetryProvider>
      </AuthContextProvider>
    </I18nProvider>
  ) : null;
}
