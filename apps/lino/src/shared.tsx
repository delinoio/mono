// SPDX-License-Identifier: Apache-2.0
import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import { LinoService } from "@delino/lino-protos/v1/lino_pb";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { useI18n } from "./i18n.ts";
import { native } from "./ipc.ts";

export function useLino() {
  const transport = useTransport();
  return useMemo(() => createClient(LinoService, transport), [transport]);
}

export function useAction() {
  const cache = useQueryClient();
  return useMutation({
    mutationFn: (run: () => Promise<unknown>) => run(),
    onSuccess: () => cache.invalidateQueries(),
  });
}

export function LanguageMenu() {
  const { t, lang, setLanguage, locales, switching } = useI18n();
  const [failed, setFailed] = useState(false);
  return (
    <>
      <select
        aria-label={t("app.language")}
        disabled={switching}
        value={lang}
        onChange={(e) => {
          setFailed(false);
          void setLanguage(e.target.value).catch(() => setFailed(true));
        }}
      >
        {locales.map(({ lang, label }) => (
          <option key={lang} value={lang} lang={lang}>
            {label}
          </option>
        ))}
      </select>
      {failed && <p role="alert">{t("app.languageFailed")}</p>}
    </>
  );
}

export function DateTime({ at }: { at?: Timestamp }) {
  const { lang } = useI18n();
  if (!at) return null;
  const date = timestampDate(at);
  return (
    <time dateTime={date.toISOString()}>
      {new Intl.DateTimeFormat(lang, {
        dateStyle: "medium",
        timeStyle: "short",
      }).format(date)}
    </time>
  );
}

export function httpsUrl(text: string) {
  if (/\s/.test(text)) return;
  try {
    const url = new URL(text);
    if (url.protocol === "https:" && !url.username && !url.password)
      return url.href;
  } catch {
    return;
  }
}

export function External({ url, label }: { url: string; label?: string }) {
  const { t } = useI18n();
  const [error, setError] = useState(false);
  const safe = httpsUrl(url);
  if (!safe) return <span>{url}</span>;
  return (
    <>
      <button
        type="button"
        className="link"
        title={safe}
        onClick={() => {
          setError(false);
          void native.open(safe).catch(() => setError(true));
        }}
      >
        {label || url} <span aria-hidden>↗</span>
      </button>
      {error && <p role="alert">{t("common.failed")}</p>}
    </>
  );
}

export function RichText({ text }: { text: string }) {
  return (
    <p className="copy">
      {text
        .split(/(https:\/\/[^\s<>\])"]+)/g)
        .map((part, i) => (i % 2 ? <External key={i} url={part} /> : part))}
    </p>
  );
}

export function Failure({ retry }: { retry?: () => unknown }) {
  const { t } = useI18n();
  return (
    <div className="line" role="alert">
      {t("common.failed")}
      {retry && (
        <button type="button" onClick={retry}>
          {t("common.retry")}
        </button>
      )}
    </div>
  );
}

export function Confirm({
  title,
  action,
  close,
  confirm,
}: {
  title: string;
  action: string;
  close: () => void;
  confirm: () => void;
}) {
  const { t } = useI18n();
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);
  return (
    <dialog ref={ref} aria-label={title} onCancel={close}>
      <h2>{title}</h2>
      <div className="line">
        <button type="button" autoFocus onClick={close}>
          {t("common.cancel")}
        </button>
        <button
          type="button"
          className="danger"
          onClick={() => {
            close();
            confirm();
          }}
        >
          {action}
        </button>
      </div>
    </dialog>
  );
}
