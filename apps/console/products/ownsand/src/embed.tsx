// SPDX-License-Identifier: Apache-2.0
import { useHostLanguage } from "delino-i18n/react";
import { HostLanguageBanner } from "delino-ui/app-shell";
import { useMemo } from "react";
import { Console } from "./App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { useInitialLanguage } from "../../../src/shared/use-initial-language.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import type { Mount } from "./router.tsx";
import styles from "./index.css?inline";

type Props = Mount & {
  userId: string;
  origin: string;
  lang: string;
  token(): Promise<string | undefined>;
  onSignOut(): Promise<void>;
  onReset(): void;
};

function Pages({ organizationPath, organizationId, origin, lang }: Props) {
  const mount = useMemo(
    () => ({ organizationPath, organizationId }),
    [organizationPath, organizationId],
  );
  const language = useI18n();
  const host = useHostLanguage(language, lang);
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
      <Console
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

export default function OwnSand(props: Props) {
  const { userId, token, onSignOut, onReset } = props;
  const initial = useInitialLanguage(loadInitialLanguage, onReset);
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
