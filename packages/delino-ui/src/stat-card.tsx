// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

export enum StatTone {
  Default = "default",
  Accent = "accent",
  Success = "success",
  Warning = "warning",
  Danger = "danger",
}

export interface StatGridProps {
  children: ReactNode;
  className?: string;
}

/** Responsive grid of `StatCard` panels. */
export function StatGrid({ children, className }: StatGridProps) {
  return (
    <div className={joinClassName("dui-stat-grid", className)}>{children}</div>
  );
}

export interface StatCardProps {
  label: ReactNode;
  value: ReactNode;
  detail?: ReactNode;
  badge?: ReactNode;
  tone?: StatTone;
  meter?: ReactNode;
  className?: string;
}

/** Compact KPI summary card with tabular numeral formatting. */
export function StatCard({
  label,
  value,
  detail,
  badge,
  tone = StatTone.Default,
  meter,
  className,
}: StatCardProps) {
  return (
    <div data-tone={tone} className={joinClassName("dui-stat-card", className)}>
      <div className="dui-stat-header">
        <span className="dui-stat-label">{label}</span>
        {badge ? <span className="dui-stat-badge">{badge}</span> : null}
      </div>
      <div className="dui-stat-value">{value}</div>
      {meter ? <div className="dui-stat-meter">{meter}</div> : null}
      {detail ? <div className="dui-stat-detail">{detail}</div> : null}
    </div>
  );
}
