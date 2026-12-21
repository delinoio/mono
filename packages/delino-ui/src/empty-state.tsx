// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

export interface EmptyStateProps {
  icon?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
  className?: string;
}

/** Centered empty-state container with title, optional explanation, and CTA. */
export function EmptyState({
  icon,
  title,
  description,
  action,
  className,
}: EmptyStateProps) {
  return (
    <div className={joinClassName("dui-empty-state", className)}>
      {icon ? (
        <div className="dui-empty-state-icon" aria-hidden="true">
          {icon}
        </div>
      ) : null}
      <p className="dui-empty-state-title">{title}</p>
      {description ? (
        <div className="dui-empty-state-description">{description}</div>
      ) : null}
      {action ? <div className="dui-empty-state-action">{action}</div> : null}
    </div>
  );
}
