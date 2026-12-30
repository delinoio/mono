// SPDX-License-Identifier: Apache-2.0
import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import { LinoService } from "@delino/lino-protos/v1/lino_pb";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  type ChangeEvent,
  type ReactNode,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { useI18n } from "./i18n.ts";
import { isRateLimited, native } from "./ipc.ts";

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

export enum IconName {
  Chat = "chat",
  Memory = "memory",
  Tasks = "tasks",
  Briefing = "briefing",
  Computer = "computer",
  Settings = "settings",
  Refresh = "refresh",
  Paperclip = "paperclip",
  Bookmark = "bookmark",
  Shield = "shield",
  Sparkle = "sparkle",
  Search = "search",
  Check = "check",
  SignOut = "signOut",
  ArrowLeft = "arrowLeft",
  Download = "download",
  Clock = "clock",
  Plus = "plus",
  Minus = "minus",
}

const iconPaths: Record<IconName, string> = {
  [IconName.Chat]:
    "M20 12a8 8 0 0 1-11 7.4L4 21l1.6-5A8 8 0 1 1 20 12Z M9 11h.1m3 0h.1m3 0h.1",
  [IconName.Memory]: "M4 6l8-3 8 3-8 3-8-3Zm0 6 8 3 8-3M4 18l8 3 8-3",
  [IconName.Tasks]: "M4 5h16v14H4z M8 12l2.5 2.5L16 9",
  [IconName.Briefing]: "M5 17h14l-1-3v-4a6 6 0 0 0-12 0v4l-1 3Zm5 3q2 2 4 0",
  [IconName.Computer]: "M3 4h18v12H3z M12 16v4m-4 0h8",
  [IconName.Settings]:
    "M4 7h4m4 0h8M4 17h9m4 0h3M8 7a2 2 0 1 0 4 0 2 2 0 1 0-4 0 M13 17a2 2 0 1 0 4 0 2 2 0 1 0-4 0",
  [IconName.Refresh]: "M20 12a8 8 0 1 1-2.3-5.6L20 8.5M20 4v4.5h-4.5",
  [IconName.Paperclip]:
    "M21 11.5l-8.5 8.5a5 5 0 0 1-7.1-7.1l9.2-9.2a3.5 3.5 0 0 1 5 5l-9.2 9.2a2 2 0 1 1-2.8-2.8l8.5-8.5",
  [IconName.Bookmark]: "M6 4h12v17l-6-4-6 4V4Z",
  [IconName.Shield]: "M12 3l7 3v5c0 4.5-3 8.5-7 10-4-1.5-7-5.5-7-10V6l7-3Z",
  [IconName.Sparkle]:
    "M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8L12 3Z",
  [IconName.Search]: "M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14Zm5 12 4 4",
  [IconName.Check]: "M5 12.5l4.5 4.5L19 7.5",
  [IconName.SignOut]: "M9 4H5v16h4M16 16l4-4-4-4M20 12H9",
  [IconName.ArrowLeft]: "M19 12H5M11 6l-6 6 6 6",
  [IconName.Download]: "M12 4v11m0 0-4-4m4 4 4-4M5 19h14",
  [IconName.Clock]: "M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16Zm0 4v4l3 2",
  [IconName.Plus]: "M12 5v14M5 12h14",
  [IconName.Minus]: "M5 12h14",
};

export function Icon({
  name,
  size = 18,
  className,
}: {
  name: IconName;
  size?: number;
  className?: string;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      className={className ? `lino-icon ${className}` : "lino-icon"}
      aria-hidden="true"
    >
      <path d={iconPaths[name]} />
    </svg>
  );
}

export function LanguageMenu({ compact = false }: { compact?: boolean }) {
  const { t, lang, setLanguage, locales, switching } = useI18n();
  const [failed, setFailed] = useState(false);
  return (
    <div className={compact ? "lino-lang compact" : "lino-lang"}>
      <select
        className="lino-select"
        aria-label={t("app.language")}
        disabled={switching}
        value={lang}
        onChange={(e) => {
          setFailed(false);
          void setLanguage(e.target.value).catch(() => setFailed(true));
        }}
      >
        {locales.map(({ lang: code, label }) => (
          <option key={code} value={code} lang={code}>
            {label}
          </option>
        ))}
      </select>
      {failed && (
        <p className="lino-error-text" role="alert">
          {t("app.languageFailed")}
        </p>
      )}
    </div>
  );
}

export function DateTime({ at }: { at?: Timestamp }) {
  const { lang } = useI18n();
  if (!at) return null;
  const date = timestampDate(at);
  return (
    <time className="lino-time" dateTime={date.toISOString()}>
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

export function External({
  url,
  label,
  button = false,
}: {
  url: string;
  label?: string;
  button?: boolean;
}) {
  const { t } = useI18n();
  const [error, setError] = useState(false);
  const safe = httpsUrl(url);
  if (!safe) return <span>{url}</span>;
  const open = () => {
    setError(false);
    void native.open(safe).catch(() => setError(true));
  };
  return (
    <span className="lino-external-wrap">
      {button ? (
        <Button
          type="button"
          variant={ButtonVariant.Secondary}
          size={ButtonSize.Small}
          title={safe}
          onClick={open}
        >
          {label || url}
          <span aria-hidden="true">↗</span>
        </Button>
      ) : (
        <button type="button" className="lino-link" title={safe} onClick={open}>
          {label || url} <span aria-hidden="true">↗</span>
        </button>
      )}
      {error && (
        <span className="lino-error-text" role="alert">
          {t("common.failed")}
        </span>
      )}
    </span>
  );
}

export function RichText({ text }: { text: string }) {
  return (
    <p className="lino-copy">
      {text
        .split(/(https:\/\/[^\s<>\])"]+)/g)
        .map((part, i) => (i % 2 ? <External key={i} url={part} /> : part))}
    </p>
  );
}

export function Failure({
  error,
  retry,
}: {
  error?: unknown;
  retry?: () => unknown;
}) {
  const { t } = useI18n();
  return (
    <Banner
      variant={BannerVariant.Danger}
      role="alert"
      actions={
        retry ? (
          <Button
            type="button"
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onClick={() => void retry()}
          >
            {t("common.retry")}
          </Button>
        ) : undefined
      }
    >
      {t(isRateLimited(error) ? "common.rateLimited" : "common.failed")}
    </Banner>
  );
}

export function SwitchRow({
  name,
  label,
  description,
  checked,
  disabled,
  onChange,
}: {
  name?: string;
  label: string;
  description?: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (checked: boolean) => void;
}) {
  const id = useId();
  return (
    <label className="lino-switch-row" htmlFor={id}>
      <span className="lino-switch-copy">
        <span className="lino-switch-title">{label}</span>
        {description && <span className="lino-switch-desc">{description}</span>}
      </span>
      <input
        id={id}
        className="lino-switch-input"
        type="checkbox"
        role="switch"
        name={name}
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
      />
    </label>
  );
}

export function StepperInput({
  label,
  name,
  min,
  max,
  step = 1,
  nudgeStep = step,
  value,
  defaultValue,
  onChange,
  required = true,
  disabled = false,
}: {
  label: string;
  name: string;
  min: number;
  max?: number;
  step?: number;
  nudgeStep?: number;
  value?: string;
  defaultValue?: number;
  onChange?: (e: ChangeEvent<HTMLInputElement>) => void;
  required?: boolean;
  disabled?: boolean;
}) {
  const id = useId();
  const inputRef = useRef<HTMLInputElement>(null);

  function nudge(delta: number) {
    const el = inputRef.current;
    if (!el || el.disabled) return;
    const parsed = Number(el.value);
    const base = Number.isFinite(parsed) ? parsed : min;
    let next = base + delta;
    if (next < min) next = min;
    if (max !== undefined && next > max) next = max;
    const text = String(next);
    if (value !== undefined && onChange) {
      el.value = text;
      onChange({
        target: el,
        currentTarget: el,
      } as ChangeEvent<HTMLInputElement>);
    } else {
      el.value = text;
      el.dispatchEvent(new Event("input", { bubbles: true }));
    }
  }

  return (
    <div className="lino-field">
      <label className="lino-field-label" htmlFor={id}>
        {label}
      </label>
      <div className="lino-stepper">
        <button
          type="button"
          className="lino-stepper-btn"
          aria-label={`- ${label}`}
          disabled={disabled}
          onClick={() => nudge(-nudgeStep)}
        >
          <Icon name={IconName.Minus} size={14} />
        </button>
        <input
          ref={inputRef}
          id={id}
          type="number"
          name={name}
          min={min}
          max={max}
          step={step}
          required={required}
          disabled={disabled}
          value={value}
          defaultValue={defaultValue}
          onChange={onChange}
        />
        <button
          type="button"
          className="lino-stepper-btn"
          aria-label={`+ ${label}`}
          disabled={disabled}
          onClick={() => nudge(nudgeStep)}
        >
          <Icon name={IconName.Plus} size={14} />
        </button>
      </div>
    </div>
  );
}

export function Confirm({
  title,
  description,
  action,
  opener,
  close,
  confirm,
}: {
  title: string;
  description?: ReactNode;
  action: string;
  opener: HTMLElement;
  close: () => void;
  confirm: () => void;
}) {
  const { t } = useI18n();
  const ref = useRef<HTMLDialogElement>(null);
  const nativeModal =
    typeof HTMLDialogElement !== "undefined" &&
    typeof HTMLDialogElement.prototype.showModal === "function";
  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    dialog.showModal();
    return () => dialog.close();
  }, [nativeModal]);
  const content = (
    <>
      <h2 className="dui-dialog-title">{title}</h2>
      {description && <p className="dui-dialog-description">{description}</p>}
      <div className="dui-dialog-actions">
        <Button
          type="button"
          variant={ButtonVariant.Secondary}
          autoFocus={nativeModal}
          onClick={close}
        >
          {t("common.cancel")}
        </Button>
        <Button
          type="button"
          variant={ButtonVariant.Danger}
          onClick={() => {
            close();
            confirm();
          }}
        >
          {action}
        </Button>
      </div>
    </>
  );
  if (!nativeModal) {
    return (
      <LegacyConfirm title={title} opener={opener} close={close}>
        {content}
      </LegacyConfirm>
    );
  }
  return (
    <dialog
      ref={ref}
      className="lino-dialog"
      aria-label={title}
      onCancel={close}
    >
      {content}
    </dialog>
  );
}

// iOS 15.0 has neither showModal nor inert. Remove this fallback when the
// minimum system webview supports the native modal dialog.
function LegacyConfirm({
  title,
  opener,
  close,
  children,
}: {
  title: string;
  opener: HTMLElement;
  close: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const dialog = ref.current!;
    const doc = dialog.ownerDocument;
    const root = doc.getElementById("root");
    const hidden = root?.getAttribute("aria-hidden");
    const overflow = doc.body.style.overflow;
    const focusInside = (event: FocusEvent) => {
      if (!dialog.contains(event.target as Node))
        dialog.querySelector("button")?.focus();
    };
    dialog.querySelector("button")?.focus();
    root?.setAttribute("aria-hidden", "true");
    doc.body.style.overflow = "hidden";
    doc.addEventListener("focusin", focusInside);
    return () => {
      doc.removeEventListener("focusin", focusInside);
      doc.body.style.overflow = overflow;
      if (hidden == null) root?.removeAttribute("aria-hidden");
      else root?.setAttribute("aria-hidden", hidden);
      // WebKit can activate the opener without moving focus to it first.
      if (opener.isConnected) opener.focus();
    };
  }, [opener]);

  return createPortal(
    <div className="lino-dialog-overlay">
      <div
        ref={ref}
        className="lino-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            close();
          } else if (event.key === "Tab") {
            const dialog = event.currentTarget;
            const buttons = dialog.querySelectorAll<HTMLButtonElement>(
              "button:not(:disabled)",
            );
            const first = buttons[0];
            const last = buttons[buttons.length - 1];
            if (
              dialog.ownerDocument.activeElement ===
              (event.shiftKey ? first : last)
            ) {
              event.preventDefault();
              (event.shiftKey ? last : first)?.focus();
            }
          }
        }}
      >
        {children}
      </div>
    </div>,
    document.body,
  );
}
