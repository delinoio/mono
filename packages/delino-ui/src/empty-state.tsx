// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

/** Visual container style for an `EmptyState`. */
export enum EmptyStateVariant {
  /** Standalone elevated card container. */
  Default = "default",
  /** Dashed inset container for use inside an existing card or section. */
  Inset = "inset",
}

export interface EmptyStateProps {
  icon?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
  variant?: EmptyStateVariant;
  className?: string;
}

/** Centered empty-state container with title, optional explanation, and CTA. */
export function EmptyState({
  icon,
  title,
  description,
  action,
  variant = EmptyStateVariant.Default,
  className,
}: EmptyStateProps) {
  return (
    <div
      data-variant={variant !== EmptyStateVariant.Default ? variant : undefined}
      className={joinClassName("dui-empty-state", className)}
    >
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
