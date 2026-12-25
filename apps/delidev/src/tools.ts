// SPDX-License-Identifier: Apache-2.0
import type { MessageKey } from "./i18n.ts";
import { hrefOf } from "./router.tsx";

/** The first route segment of each tool. */
export enum ToolId {
  AnyDash = "anydash",
}

interface Tool {
  id: ToolId;
  /** The product name, which no language translates. */
  name: string;
  /** What the tool does. */
  summary: MessageKey;
}

/** The tools of the app, in the order of the home screen and the sidebar. */
export const tools: readonly Tool[] = [
  { id: ToolId.AnyDash, name: "AnyDash", summary: "tool.anydash" },
];

/** A route inside AnyDash. */
export function anyDashHref(...segments: string[]): string {
  return hrefOf(ToolId.AnyDash, ...segments);
}
