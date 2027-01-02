// SPDX-License-Identifier: Apache-2.0
import {
  type FocusEvent,
  type KeyboardEvent,
  type ReactNode,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { BadgeTone } from "./format";
import { t } from "./i18n";
import { display } from "./operations";

export function Badge({
  children,
  tone = BadgeTone.Neutral,
  dot = false,
  mono = false,
  status = false,
}: {
  children: ReactNode;
  tone?: BadgeTone;
  dot?: boolean;
  mono?: boolean;
  /** Exposes the badge as a polite status live region. */
  status?: boolean;
}) {
  const classes = ["badge"];
  if (tone !== BadgeTone.Neutral) classes.push(`badge-${tone}`);
  if (mono) classes.push("mono");
  return (
    <span
      className={classes.join(" ")}
      role={status ? "status" : undefined}
      aria-live={status ? "polite" : undefined}
    >
      {dot && <span className="badge-dot" aria-hidden="true" />}
      {children}
    </span>
  );
}

function scrollTabIntoView(button: Element) {
  button.scrollIntoView({ block: "nearest", inline: "nearest" });
}

export interface TabItem<T extends string> {
  id: T;
  label: string;
  badge?: string | number;
  badgeTone?: BadgeTone;
}

export function pageTabs<T extends string>(
  requested: string | undefined,
  tabs: TabItem<T>[],
) {
  const active = tabs.find((item) => item.id === requested) ?? tabs[0];
  return { tabs, active: active.id };
}

// The tab list and the panel of its selected tab, with manual activation: the
// arrow, Home and End keys only move focus, so that they add no history entry.
export function SubTabs<T extends string>({
  tabs,
  active,
  onChange,
  label,
  hideSingle = false,
  children,
}: {
  tabs: TabItem<T>[];
  active: T;
  onChange: (id: T) => void;
  label: string;
  /** Shows the content of a lone tab without a tab list and panel. */
  hideSingle?: boolean;
  children: ReactNode;
}) {
  const baseId = useId();
  const panelId = `${baseId}-panel`;
  const tabId = (id: T) => `${baseId}-tab-${id}`;
  const buttons = useRef<(HTMLButtonElement | null)[]>([]);
  const selectedButton = useRef<HTMLButtonElement | null>(null);
  // While focus is in the list, the tab stop follows it. Otherwise the Tab key
  // would move from an unselected tab to the selected tab after it.
  const [focused, setFocused] = useState<T>();
  const tabStop = tabs.some((tab) => tab.id === focused) ? focused : active;

  useLayoutEffect(() => {
    if (selectedButton.current) scrollTabIntoView(selectedButton.current);
  }, [active]);

  if (hideSingle && tabs.length < 2) return <>{children}</>;

  function moveFocus(event: KeyboardEvent, index: number) {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey)
      return;
    let next: number;
    switch (event.key) {
      case "ArrowRight":
        next = (index + 1) % tabs.length;
        break;
      case "ArrowLeft":
        next = (index + tabs.length - 1) % tabs.length;
        break;
      case "Home":
        next = 0;
        break;
      case "End":
        next = tabs.length - 1;
        break;
      default:
        return;
    }
    event.preventDefault();
    buttons.current[next]?.focus();
  }

  function leaveList(event: FocusEvent<HTMLDivElement>) {
    if (!event.currentTarget.contains(event.relatedTarget)) {
      setFocused(undefined);
    }
  }

  function focusTab(event: FocusEvent<HTMLButtonElement>, id: T) {
    setFocused(id);
    scrollTabIntoView(event.currentTarget);
  }

  return (
    <>
      <div
        className="subtabs"
        role="tablist"
        aria-label={label}
        onBlur={leaveList}
      >
        {tabs.map((tab, index) => {
          const selected = tab.id === active;
          return (
            <button
              key={tab.id}
              ref={(button) => {
                buttons.current[index] = button;
                if (selected) selectedButton.current = button;
              }}
              type="button"
              role="tab"
              id={tabId(tab.id)}
              aria-selected={selected}
              aria-controls={panelId}
              tabIndex={tab.id === tabStop ? 0 : -1}
              className={selected ? "subtab subtab-active" : "subtab"}
              onClick={() => onChange(tab.id)}
              onFocus={(event) => focusTab(event, tab.id)}
              onKeyDown={(event) => moveFocus(event, index)}
            >
              <span>{tab.label}</span>
              {tab.badge !== undefined && tab.badge !== "" && (
                <Badge tone={tab.badgeTone ?? BadgeTone.Neutral}>
                  {tab.badge}
                </Badge>
              )}
            </button>
          );
        })}
      </div>
      <div
        className="subtab-panel"
        role="tabpanel"
        id={panelId}
        aria-labelledby={tabId(active)}
        tabIndex={0}
      >
        {children}
      </div>
    </>
  );
}

export function KpiCard({
  label,
  value,
  caption,
  tone = BadgeTone.Neutral,
}: {
  label: string;
  value: string;
  caption?: string;
  icon?: string;
  tone?: BadgeTone;
}) {
  return (
    <article
      className="kpi-card"
      data-tone={tone !== BadgeTone.Neutral ? tone : undefined}
    >
      <div className="kpi-head">
        <span className="kpi-label">{label}</span>
      </div>
      <strong className="value">{value}</strong>
      {caption && <span className="kpi-caption">{caption}</span>}
    </article>
  );
}

export function EmptyState({
  title,
  description,
  action,
}: {
  title: string;
  description: string;
  action?: ReactNode;
}) {
  return (
    <article className="empty-state">
      <span className="empty-icon" aria-hidden="true">
        <svg className="icon" viewBox="0 0 24 24">
          <path d="M4 6h16M4 12h16M4 18h10" />
        </svg>
      </span>
      <h2>{title}</h2>
      <p>{description}</p>
      {action && <div className="empty-action">{action}</div>}
    </article>
  );
}

export function FilterPills<T extends string>({
  options,
  value,
  onChange,
  label,
}: {
  options: { value: T; label: string }[];
  value: T;
  onChange: (value: T) => void;
  label: string;
}) {
  return (
    <div className="filter-pills" role="group" aria-label={label}>
      {options.map((opt) => (
        <button
          key={opt.value}
          type="button"
          className={
            opt.value === value
              ? "filter-pill filter-pill-active"
              : "filter-pill"
          }
          aria-pressed={opt.value === value}
          onClick={() => onChange(opt.value)}
        >
          {opt.label}
        </button>
      ))}
    </div>
  );
}

export function SearchInput({
  id,
  label,
  placeholder,
  value,
  onChange,
}: {
  id: string;
  label: string;
  placeholder: string;
  value: string;
  onChange: (next: string) => void;
}) {
  return (
    <div className="search-field">
      <label className="search-field-label" htmlFor={id}>
        {label}
      </label>
      <svg className="icon search-icon" viewBox="0 0 24 24" aria-hidden="true">
        <path d="M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16ZM21 21l-4.35-4.35" />
      </svg>
      <input
        id={id}
        type="search"
        placeholder={placeholder}
        value={value}
        onChange={(event) => onChange(event.target.value)}
      />
    </div>
  );
}

export function RawJsonDetails({
  value,
  summary = t("common.rawJson"),
}: {
  value: unknown;
  summary?: string;
}) {
  return (
    <details className="raw-details">
      <summary>{summary}</summary>
      <pre className="code-block">{display(value)}</pre>
    </details>
  );
}
