// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";
import { useI18n } from "../i18n.ts";
import { hrefOf, Link } from "../router.tsx";

/** A screen with its title bar. */
export function Screen({
  title,
  back,
  actions,
  children,
}: {
  title: string;
  /**
   * The screen above this one. `narrowOnly` hides the link when the sidebar
   * shows the way back.
   */
  back?: { to: string; narrowOnly?: boolean };
  actions?: ReactNode;
  children: ReactNode;
}) {
  const { t } = useI18n();
  return (
    <div className="screen">
      <header className="screen-bar">
        {back ? (
          <Link
            to={back.to}
            className="icon-link"
            data-narrow-only={back.narrowOnly ? "" : undefined}
            aria-label={t("common.back")}
          >
            <svg viewBox="0 0 20 20" aria-hidden="true">
              <path d="M12.5 4 6.5 10l6 6" />
            </svg>
          </Link>
        ) : null}
        <h1 tabIndex={-1} data-screen-title="">
          {title}
        </h1>
        {actions ? <div className="screen-actions">{actions}</div> : null}
      </header>
      <div className="screen-body">{children}</div>
    </div>
  );
}

/** The way to the settings without the sidebar. */
export function SettingsLink() {
  const { t } = useI18n();
  return (
    <Link to={hrefOf("settings")} className="text-link" data-narrow-only="">
      {t("settings.title")}
    </Link>
  );
}

/**
 * A list with the selected item. A wide window shows both side by side, and a
 * narrow one shows only one of them.
 */
export function ListDetail({
  list,
  detail,
  detailLabel,
}: {
  list: ReactNode;
  /** `null` when nothing is selected. */
  detail: ReactNode | null;
  detailLabel: string;
}) {
  const { t } = useI18n();
  return (
    <div className="list-detail" data-open={detail === null ? undefined : ""}>
      <div className="list-pane">{list}</div>
      <section
        className="detail-pane"
        aria-label={detailLabel}
        tabIndex={-1}
        data-screen-title={detail === null ? undefined : ""}
      >
        {detail ?? <p className="muted">{t("common.selectItem")}</p>}
      </section>
    </div>
  );
}

export function Section({
  title,
  action,
  children,
}: {
  title: string;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="section">
      <div className="section-head">
        <h2>{title}</h2>
        {action}
      </div>
      {children}
    </section>
  );
}

export function List({
  label,
  children,
}: {
  label?: string;
  children: ReactNode;
}) {
  return (
    <ul className="list" aria-label={label}>
      {children}
    </ul>
  );
}

export enum Tone {
  Neutral = "neutral",
  Good = "good",
  Bad = "bad",
}

/** One entry of a list. With `to`, the complete row is a link. */
export function Row({
  title,
  detail,
  end,
  tone = Tone.Neutral,
  to,
  selected = false,
  children,
}: {
  title: ReactNode;
  detail?: ReactNode;
  end?: ReactNode;
  tone?: Tone;
  to?: string;
  selected?: boolean;
  /** Controls below the text of the row. */
  children?: ReactNode;
}) {
  const content = (
    <>
      <span className="row-text">
        <span className="row-title">{title}</span>
        {detail ? <span className="row-detail">{detail}</span> : null}
      </span>
      {end ? (
        <span className="row-end" data-tone={tone}>
          {end}
        </span>
      ) : null}
    </>
  );
  return (
    <li>
      {to ? (
        <Link
          to={to}
          className="row"
          aria-current={selected ? "true" : undefined}
        >
          {content}
        </Link>
      ) : (
        <div className="row">{content}</div>
      )}
      {children ? <div className="row-controls">{children}</div> : null}
    </li>
  );
}

/** Names and values of one item. */
export function Facts({
  items,
}: {
  items: readonly (readonly [name: string, value: ReactNode])[];
}) {
  return (
    <dl className="facts">
      {items
        .filter(([, value]) => value !== null && value !== undefined)
        .map(([name, value]) => (
          <div key={name}>
            <dt>{name}</dt>
            <dd>{value}</dd>
          </div>
        ))}
    </dl>
  );
}
