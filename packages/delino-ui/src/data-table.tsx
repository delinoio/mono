// SPDX-License-Identifier: Apache-2.0
import type * as React from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

export type DataTableRegionProps = React.ComponentProps<"div">;

/**
 * Keyboard-focusable horizontal scroll region for data tables (`role="region"`,
 * `tabIndex={0}`). Consumers supply `aria-label` or `aria-labelledby`.
 */
export function DataTableRegion({
  className,
  role = "region",
  tabIndex = 0,
  ...props
}: DataTableRegionProps) {
  return (
    <div
      role={role}
      tabIndex={tabIndex}
      className={joinClassName("dui-table-region", className)}
      {...props}
    />
  );
}
