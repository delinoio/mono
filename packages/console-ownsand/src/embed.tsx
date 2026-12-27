// SPDX-License-Identifier: Apache-2.0
import { useEffect, useMemo, useState } from "react";
import { Console } from "./App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import type { Mount } from "./router.tsx";
import "./index.css";

type Props = Mount & {
  userId: string;
  origin: string;
  lang: string;
  token(): Promise<string | undefined>;
  onSignOut(): Promise<void>;
  onReset(): void;
};

function Pages({ slug, organizationId, origin, lang, onReset }: Props) {
  const mount = useMemo(
    () => ({ slug, organizationId }),
    [slug, organizationId],
  );
  const language = useI18n();
  useEffect(() => {
    if (language.lang !== lang) void language.setLanguage(lang).catch(onReset);
  }, [lang, language.lang, language.setLanguage, onReset]);
  return (
    <Console
      mount={mount}
      config={{ apiOrigin: origin, authMode: AuthMode.Logto, logto: undefined }}
    />
  );
}

export default function OwnSand(props: Props) {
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
