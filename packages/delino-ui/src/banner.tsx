// SPDX-License-Identifier: Apache-2.0
import type * as React from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

export enum BannerVariant {
  Info = "info",
  Warning = "warning",
  Danger = "danger",
}

export type BannerProps = Omit<React.ComponentProps<"section">, "title"> & {
  variant?: BannerVariant;
  title?: React.ReactNode;
  actions?: React.ReactNode;
};

/** Compact inline status or alert banner with optional title and actions. */
export function Banner({
  variant = BannerVariant.Info,
  title,
  actions,
  children,
  className,
  ...props
}: BannerProps) {
  return (
    <section
      data-variant={variant}
      className={joinClassName("dui-banner", className)}
      {...props}
    >
      <div className="dui-banner-body">
        {title ? <h2 className="dui-banner-title">{title}</h2> : null}
        <div className="dui-banner-content">{children}</div>
      </div>
      {actions ? <div className="dui-banner-actions">{actions}</div> : null}
    </section>
  );
}
