// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";
import { BadgeTone } from "./format";
import { display } from "./operations";

export function Badge({
  children,
  tone = BadgeTone.Neutral,
  dot = false,
  mono = false,
}: {
  children: ReactNode;
  tone?: BadgeTone;
  dot?: boolean;
  mono?: boolean;
}) {
  const classes = ["badge"];
  if (tone !== BadgeTone.Neutral) classes.push(`badge-${tone}`);
  if (mono) classes.push("mono");
  return (
    <span className={classes.join(" ")}>
      {dot && <span className="badge-dot" aria-hidden="true" />}
      {children}
    </span>
  );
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

export function SubTabs<T extends string>({
  tabs,
  active,
  onChange,
  label,
}: {
  tabs: TabItem<T>[];
  active: T;
  onChange: (id: T) => void;
  label: string;
}) {
  return (
    <div className="subtabs" role="tablist" aria-label={label}>
      {tabs.map((tab) => {
        const selected = tab.id === active;
        return (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={selected}
            className={selected ? "subtab subtab-active" : "subtab"}
            onClick={() => onChange(tab.id)}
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
  );
}

export function KpiCard({
  label,
  value,
  caption,
  icon,
  tone = BadgeTone.Accent,
}: {
  label: string;
  value: string;
  caption?: string;
  icon?: string;
  tone?: BadgeTone;
}) {
  return (
    <article className="kpi-card">
      <div className="kpi-head">
        <span className="kpi-label">{label}</span>
        {icon && (
          <span className={`kpi-icon kpi-icon-${tone}`} aria-hidden="true">
            <svg className="icon" viewBox="0 0 24 24">
              <path d={icon} />
            </svg>
          </span>
        )}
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
  summary = "Raw JSON",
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
