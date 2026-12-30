// SPDX-License-Identifier: Apache-2.0
import gatewayStyles from "@apps/gateway/console.css?inline";
import { setHost, Workspace } from "@apps/gateway/embed";
import { useHostLanguage } from "delino-i18n/react";
import { useEffect, useRef, useState } from "react";
import { HOSTED_ACTIONS } from "./actions.ts";
import { ACCOUNTS_URL } from "./config.ts";
import { LanguageProvider, loadInitialLanguage, useI18n } from "./i18n.tsx";
import { InstallationsPage } from "./installations.tsx";
import styles from "./embed.css?inline";

type Props = {
  organizationId: string;
  origin: string;
  token(): Promise<string | undefined>;
  onSignOut(): void;
  onReset(): void;
  lang: string;
};

const session = { ID: "hosted" };

function Pages({ lang, onSignOut, onReset }: Props) {
  const language = useI18n();
  const host = useHostLanguage(language, lang);
  const failedLabel = language.locales.find(
    (item) => item.lang === lang,
  )?.label;
  return (
    <>
      {host.failed && (
        <div className="notice host-language-failed" role="alert">
          <span>
            {language.t("common.languageLoadFailed", {
              language: failedLabel ?? lang,
            })}
          </span>
          <button
            type="button"
            className="host-language-retry"
            onClick={() => void host.retry()}
          >
            {language.t("accounts.retry")}
          </button>
        </div>
      )}
      <Workspace session={session} onReset={onReset} onSignOut={onSignOut} />
    </>
  );
}

export default function GatewayCloud(props: Props) {
  const current = useRef(props);
  current.current = props;
  const [initial, setInitial] =
    useState<Awaited<ReturnType<typeof loadInitialLanguage>>>();
  const { organizationId, origin } = props;
  useEffect(() => {
    let mounted = true;
    setHost({
      organizationId,
      origin,
      token: () => current.current.token(),
      actions: HOSTED_ACTIONS,
      accountUrl: ACCOUNTS_URL,
      onDirectoryFailure: () => current.current.onReset(),
      installations: (refreshDirectory) => (
        <InstallationsPage
          apiOrigin={origin}
          refreshDirectory={refreshDirectory}
        />
      ),
    });
    void loadInitialLanguage().then(
      (value) => {
        if (mounted) setInitial(value);
      },
      () => {
        if (mounted) current.current.onReset();
      },
    );
    return () => {
      mounted = false;
      setHost(undefined);
    };
  }, [organizationId, origin]);
  return initial ? (
    <LanguageProvider initial={initial}>
      <style>{gatewayStyles}</style>
      <style>{styles}</style>
      <Pages {...props} />
    </LanguageProvider>
  ) : null;
}
