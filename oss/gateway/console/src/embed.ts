// SPDX-License-Identifier: Apache-2.0

// The parts of the console that a hosted service embeds. Call `setHost` before
// the first render of `Workspace`.
export { CopyState, useCopyState } from "./clipboard";
export {
  BadgeTone,
  formatDateTime,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
} from "./format";
export {
  ConsoleLanguage,
  loadMessages,
  type MessageKey,
  registry,
  source,
} from "./i18n";
export { type Host, setHost } from "./operations";
export { Badge, EmptyState } from "./ui";
export { SignInTopBar } from "./welcome";
export { Workspace } from "./workspace";
