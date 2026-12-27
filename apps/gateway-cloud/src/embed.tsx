// SPDX-License-Identifier: Apache-2.0
import "@apps/gateway/console.css";
import { setHost, Workspace } from "@apps/gateway/embed";
import { useEffect, useRef, useState } from "react";
import { HOSTED_ACTIONS } from "./actions.ts";
import { ACCOUNTS_URL } from "./config.ts";
import { LanguageProvider, loadInitialLanguage, useI18n } from "./i18n.tsx";
import { InstallationsPage } from "./installations.tsx";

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
  useEffect(() => {
    if (language.lang !== lang) void language.setLanguage(lang).catch(onReset);
  }, [lang, language.lang, language.setLanguage, onReset]);
  return (
    <Workspace session={session} onReset={onReset} onSignOut={onSignOut} />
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
      installations: (refreshed) => (
        <InstallationsPage apiOrigin={origin} refreshed={refreshed} />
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
      <Pages {...props} />
    </LanguageProvider>
  ) : null;
}
