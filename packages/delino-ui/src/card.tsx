// SPDX-License-Identifier: Apache-2.0
import type * as React from "react";

import { Badge, BadgeVariant } from "./badge.tsx";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

/** Visual emphasis of a `Card`. */
export enum CardVariant {
  Default = "default",
  /** Danger-zone container for destructive actions. */
  Danger = "danger",
}

/** Heading level rendered by `CardHeader`. */
export enum CardHeadingLevel {
  H2 = "h2",
  H3 = "h3",
  H4 = "h4",
  H5 = "h5",
  H6 = "h6",
}

export type CardProps = React.ComponentProps<"section"> & {
  variant?: CardVariant;
};

/**
 * A rounded surface that groups related content. It renders a `section`;
 * name it with a `CardHeader` or `CardTitle` and `aria-labelledby`, or with
 * `aria-label`. It is a static container with no behavior, so it needs no UI
 * SDK part.
 */
export function Card({
  variant = CardVariant.Default,
  className,
  ...props
}: CardProps) {
  return (
    <section
      data-variant={variant !== CardVariant.Default ? variant : undefined}
      className={joinClassName("dui-card", className)}
      {...props}
    />
  );
}

export interface CardHeaderProps {
  title: React.ReactNode;
  /** Optional count badge shown beside the title. */
  count?: number | string;
  description?: React.ReactNode;
  action?: React.ReactNode;
  headingLevel?: CardHeadingLevel;
  titleId?: string;
  className?: string;
}

/** Header row of a card with a title, optional count badge, description and actions. */
export function CardHeader({
  title,
  count,
  description,
  action,
  headingLevel = CardHeadingLevel.H2,
  titleId,
  className,
}: CardHeaderProps) {
  const Heading = headingLevel;
  return (
    <div className={joinClassName("dui-card-header", className)}>
      <div className="dui-card-header-main">
        <div className="dui-card-header-title-row">
          <Heading id={titleId} className="dui-card-header-title">
            {title}
          </Heading>
          {count !== undefined ? (
            <Badge variant={BadgeVariant.Neutral}>{count}</Badge>
          ) : null}
        </div>
        {description ? (
          <p className="dui-card-description">{description}</p>
        ) : null}
      </div>
      {action ? <div className="dui-card-header-actions">{action}</div> : null}
    </div>
  );
}

export type CardRowProps = React.ComponentProps<"div">;

/** Flex row inside a card that aligns descriptive copy opposite an action control. */
export function CardRow({ className, ...props }: CardRowProps) {
  return (
    <div className={joinClassName("dui-card-row", className)} {...props} />
  );
}

export type CardTitleProps = React.ComponentProps<"h3">;

/** The title of a card. A level 3 heading. */
export function CardTitle({ className, ...props }: CardTitleProps) {
  return (
    <h3 className={joinClassName("dui-card-title", className)} {...props} />
  );
}

export type CardDescriptionProps = React.ComponentProps<"p">;

/** Text that describes the card. */
export function CardDescription({ className, ...props }: CardDescriptionProps) {
  return (
    <p
      className={joinClassName("dui-card-description", className)}
      {...props}
    />
  );
}

export type CardActionsProps = React.ComponentProps<"div">;

/** The row of buttons at the bottom of the card. */
export function CardActions({ className, ...props }: CardActionsProps) {
  return (
    <div className={joinClassName("dui-card-actions", className)} {...props} />
  );
}
