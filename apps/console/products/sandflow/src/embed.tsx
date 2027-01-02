// SPDX-License-Identifier: Apache-2.0
import { useHostLanguage } from "delino-i18n/react";
import { AppShellSkeleton, HostLanguageBanner } from "delino-ui/app-shell";
import { useEffect, useRef, useState } from "react";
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

function Workspace(props: Props) {
  const { organizationId, organizationName, organizationPath, lang } = props;
  const language = useI18n();
  const host = useHostLanguage(language, lang);
  const failed = useRef(host.failed);
  failed.current = host.failed;
  const retry = useRef(host.retry);
  retry.current = host.retry;
  const retrying = useRef(false);
  useEffect(() => {
    // Console re-renders the embedded product when the owner selects a
    // language, including a repeated selection of the failed language. The
    // host language does not change then, so useHostLanguage does not retry.
    // A new props object comes from that Console render, not from this
    // workspace's own state, so retry the failed catalog once per selection.
    if (!failed.current || retrying.current) return;
    retrying.current = true;
    void retry.current().finally(() => {
      retrying.current = false;
    });
  }, [props]);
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
