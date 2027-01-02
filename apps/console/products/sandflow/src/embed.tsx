// SPDX-License-Identifier: Apache-2.0
import { useHostLanguage } from "delino-i18n/react";
import { AppShellSkeleton, HostLanguageBanner } from "delino-ui/app-shell";
import { useEffect, useState } from "react";
import source from "../i18n/messages/en.json";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { Workflows } from "./Workflows.tsx";
import styles from "./index.css?inline";

type Props = {
  organizationId: string;
  organizationName?: string;
  organizationPath?: string;
  lang: string;
};

function Workspace({
  organizationId,
  organizationName,
  organizationPath,
  lang,
}: Props) {
  const language = useI18n();
  const host = useHostLanguage(language, lang);
  return (
    <div className="sandflow-root" lang={language.lang}>
      {host.failed && (
        <HostLanguageBanner
          className="sandflow-host-language"
          message={language.t("failed")}
          retryLabel={language.t("retry")}
          pendingAnnouncement={language.t("loading")}
          onRetry={host.retry}
        />
      )}
      <Workflows
        organizationId={organizationId}
        organizationName={organizationName}
        organizationPath={organizationPath}
      />
    </div>
  );
}

export default function SandFlow(props: Props) {
  const [initial, setInitial] =
    useState<Awaited<ReturnType<typeof loadInitialLanguage>>>();
  useEffect(() => {
    void loadInitialLanguage().then(setInitial);
  }, []);
  return (
    <>
      <style>{styles}</style>
      {initial ? (
        <I18nProvider initial={initial}>
          <Workspace {...props} />
        </I18nProvider>
      ) : (
        <AppShellSkeleton label={source.loading} />
      )}
    </>
  );
}
