// SPDX-License-Identifier: Apache-2.0
import type { DialogView } from "../dialog";
import type { Directory, Page, Session } from "../operations";

export interface PageNavigateOptions {
  tab?: string;
  requestId?: string;
  runId?: string;
  alias?: string;
  keyId?: string;
}

export interface PageContext {
  page: Page;
  session: Session;
  directory: Directory;
  permissions: string[];
  data: unknown;
  requestedTab?: string;
  setTab: (tab: string) => void;
  initialOptions?: PageNavigateOptions;
  navigate: (next: Page, options?: PageNavigateOptions) => void;
  open: (view: DialogView) => void;
  refresh: () => void;
  onReset: (message?: string) => void;
}
