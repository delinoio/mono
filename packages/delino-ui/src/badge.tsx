// SPDX-License-Identifier: Apache-2.0
import type * as React from "react";

/** The color of a badge. */
export enum BadgeVariant {
  /** A plain label, such as a count or a category. */
  Neutral = "neutral",
  /** A highlighted label, such as "New". */
  Accent = "accent",
  /** A soft blue label, such as an owner role or primary category. */
  AccentSubtle = "accent-subtle",
  /** A positive status label, such as "Active" or "Online". */
  Success = "success",
  /** A caution status label, such as "Needs limits" or "Waiting for input". */
  Warning = "warning",
  /** A warning or failure, such as "Overdue". */
  Danger = "danger",
  /** A soft danger status label, such as "Blocked" or "Suspended". */
  DangerSubtle = "danger-subtle",
}

export type BadgeProps = React.ComponentProps<"span"> & {
  variant?: BadgeVariant;
  /** Renders a decorative leading status dot before the label text. */
  dot?: boolean;
};

/**
 * A short status or count label. It is static text with no behavior, so it
 * needs no UI SDK part. Do not use color alone to carry meaning: the text
 * must say it too.
 */
export function Badge({
  variant = BadgeVariant.Neutral,
  dot = false,
  className,
  children,
  ...props
}: BadgeProps) {
  return (
    <span
      data-variant={variant}
      className={className ? `dui-badge ${className}` : "dui-badge"}
      {...props}
    >
      {dot ? <span className="dui-badge-dot" aria-hidden="true" /> : null}
      {children}
    </span>
  );
}
