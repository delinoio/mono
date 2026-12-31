// SPDX-License-Identifier: Apache-2.0
import type * as React from "react";
import { joinClassNames } from "./class-name.ts";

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
      className={joinClassNames("dui-table-region", className)}
      {...props}
    />
  );
}

export type DataTableProps = React.ComponentProps<"table">;

/** Styled data table for use inside `DataTableRegion`. */
export function DataTable({ className, ...props }: DataTableProps) {
  return (
    <table className={joinClassNames("dui-table", className)} {...props} />
  );
}
