// SPDX-License-Identifier: Apache-2.0
import type * as React from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

/** Visual container style for a `DetailList`. */
export enum DetailListVariant {
  /** Elevated card surface with a border and padding. */
  Surface = "surface",
  /** Neutral background without a border. */
  Subtle = "subtle",
  /** Plain unpadded list for use inside an existing card or section. */
  Flat = "flat",
}

/** Arrangement of term/value pairs inside a `DetailList`. */
export enum DetailListLayout {
  /** Responsive multi-column grid of stacked term/value pairs. */
  Grid = "grid",
  /** Single-column rows with dividers between items. */
  Rows = "rows",
}

export type DetailListProps = React.ComponentProps<"dl"> & {
  variant?: DetailListVariant;
  layout?: DetailListLayout;
};

/**
 * Static definition list (`<dl>`) for displaying structured metadata pairs.
 * Has no interactive behavior and requires no UI SDK part.
 */
export function DetailList({
  variant = DetailListVariant.Surface,
  layout = DetailListLayout.Grid,
  className,
  ...props
}: DetailListProps) {
  return (
    <dl
      data-variant={variant}
      data-layout={layout}
      className={joinClassName("dui-detail-list", className)}
      {...props}
    />
  );
}

export type DetailItemProps = Omit<React.ComponentProps<"div">, "children"> & {
  term: React.ReactNode;
  children: React.ReactNode;
};

/** One term and value pair inside a `DetailList`. */
export function DetailItem({
  term,
  children,
  className,
  ...props
}: DetailItemProps) {
  return (
    <div className={joinClassName("dui-detail-item", className)} {...props}>
      <dt>{term}</dt>
      <dd>{children}</dd>
    </div>
  );
}
