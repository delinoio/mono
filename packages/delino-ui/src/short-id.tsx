// SPDX-License-Identifier: Apache-2.0
import { useState } from "react";

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

/**
 * Shortens an identifier longer than 13 characters to its first 8 and last 4
 * characters separated by an ellipsis (`…`). Shorter identifiers stay intact.
 */
export function shortIdText(id: string): string {
  return id.length <= 13 ? id : `${id.slice(0, 8)}…${id.slice(-4)}`;
}

export interface ShortIdProps {
  /** The full identifier to display. */
  id: string;
  /**
   * Renders a native `<details>` disclosure when `id` is shortened so keyboard
   * and touch users can inspect the full identifier. Keep `false` inside links
   * or other interactive controls to avoid nested interactive elements.
   */
  expandable?: boolean;
  className?: string;
}

/**
 * Displays a monospace identifier shortened for dense tables and metadata rows,
 * keeping the full value in `title` and optionally in a keyboard-accessible
 * disclosure.
 */
export function ShortId({ id, expandable = false, className }: ShortIdProps) {
  const [expanded, setExpanded] = useState(false);
  const shortId = shortIdText(id);

  if (!expandable || id.length <= 13) {
    return (
      <code
        className={joinClassName("dui-short-id-code", className)}
        title={id}
      >
        {shortId}
      </code>
    );
  }

  return (
    <details
      className={joinClassName("dui-short-id", className)}
      onToggle={(event) => setExpanded(event.currentTarget.open)}
    >
      <summary aria-label={id}>
        <code className="dui-short-id-code" title={id}>
          {shortId}
        </code>
      </summary>
      {expanded ? <code className="dui-short-id-full">{id}</code> : null}
    </details>
  );
}
