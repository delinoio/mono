// SPDX-License-Identifier: Apache-2.0
import { useHostLanguage } from "delino-i18n/react";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { useEffect, useMemo, useState } from "react";
import { Console } from "./App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "./auth.tsx";
import type { GitHubCallback } from "./github-callback.ts";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { RouteId, type Mount } from "./router.tsx";
import styles from "./index.css?inline";

type Props = Mount & {
  installation?: GitHubCallback;
  userId: string;
  origin: string;
  lang: string;
  token(): Promise<string | undefined>;
  onSignOut(): Promise<void>;
  onReset(): void;
};

function Pages({
  installation,
  organizationPath,
  organizationId,
  origin,
  lang,
}: Props) {
  const mount = useMemo(
    () => ({ organizationPath, organizationId }),
    [organizationPath, organizationId],
  );
  const language = useI18n();
  const host = useHostLanguage(language, lang);
  const entry = useMemo(
    () =>
      installation && {
        id: RouteId.GitHubSetup as const,
        input: { githubCallback: installation },
        claimed: false,
      },
    [installation],
  );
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
      <Console
        initialEntry={entry}
        mount={mount}
        config={{
          apiOrigin: origin,
          authMode: AuthMode.Logto,
          logto: undefined,
        }}
      />
    </>
  );
}

export default function SandRun(props: Props) {
  const { userId, token, onSignOut, onReset } = props;
  const [initial, setInitial] =
    useState<Awaited<ReturnType<typeof loadInitialLanguage>>>();
  useEffect(() => {
    let active = true;
    void loadInitialLanguage().then(
      (value) => {
        if (active) setInitial(value);
      },
      () => {
        if (active) onReset();
      },
    );
    return () => {
      active = false;
    };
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
        <Pages {...props} />
      </AuthContextProvider>
    </I18nProvider>
  ) : null;
}
