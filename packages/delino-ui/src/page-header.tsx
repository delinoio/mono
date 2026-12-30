// SPDX-License-Identifier: Apache-2.0
import type { ReactNode, Ref } from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

export interface PageHeaderProps {
  title: ReactNode;
  description?: ReactNode;
  breadcrumb?: ReactNode;
  meta?: ReactNode;
  action?: ReactNode;
  headingTabIndex?: number;
  headingRef?: Ref<HTMLHeadingElement>;
  className?: string;
}

/**
 * Standard top header of a console page: optional breadcrumb, level-1 heading
 * (with `tabIndex={-1}` by default for programmatic focus after dialog close),
 * muted description, optional metadata badges, and end-aligned primary action.
 */
export function PageHeader({
  title,
  description,
  breadcrumb,
  meta,
  action,
  headingTabIndex = -1,
  headingRef,
  className,
}: PageHeaderProps) {
  return (
    <header className={joinClassName("dui-page-header", className)}>
      <div className="dui-page-header-main">
        {breadcrumb ? (
          <div className="dui-page-breadcrumb">{breadcrumb}</div>
        ) : null}
        <h1
          ref={headingRef}
          tabIndex={headingTabIndex}
          className="dui-page-title"
        >
          {title}
        </h1>
        {description ? (
          <p className="dui-page-description">{description}</p>
        ) : null}
        {meta ? <div className="dui-page-meta">{meta}</div> : null}
      </div>
      {action ? <div className="dui-page-actions">{action}</div> : null}
    </header>
  );
}
