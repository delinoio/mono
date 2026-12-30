// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { Workflows } from "./Workflows.tsx";
import styles from "./index.css?inline";

type Props = { organizationId: string; lang: string };

function Workspace({ organizationId, lang }: Props) {
  const language = useI18n();
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
    if (language.lang !== lang)
      void language.setLanguage(lang).catch(() => setFailed(true));
  }, [lang, language.lang, language.setLanguage]);
  return (
    <div className="sandflow-root">
      {failed && <p role="alert">{language.t("failed")}</p>}
      <Workflows organizationId={organizationId} />
    </div>
  );
}

export default function SandFlow(props: Props) {
  const [initial, setInitial] =
    useState<Awaited<ReturnType<typeof loadInitialLanguage>>>();
  useEffect(() => {
    void loadInitialLanguage().then(setInitial);
  }, []);
  return initial ? (
    <I18nProvider initial={initial}>
      <style>{styles}</style>
      <Workspace {...props} />
    </I18nProvider>
  ) : null;
}
