// SPDX-License-Identifier: Apache-2.0
import type { DialogView } from "../dialog";
import type { Page } from "../navigation";
import type { Directory, Session } from "../operations";
import type { UsageQuery, UsageReport } from "../usage-report";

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
  // The page data request is pending for the current refresh.
  dataPending?: boolean;
  // The page data request failed; an earlier result may remain in `data`.
  dataFailed?: boolean;
  dataError?: string;
  usage?: {
    report?: UsageReport;
    loading: boolean;
    submit: (query: UsageQuery) => void;
  };
  requestedTab?: string;
  setTab: (tab: string) => void;
  initialOptions?: PageNavigateOptions;
  navigate: (next: Page, options?: PageNavigateOptions) => void;
  open: (view: DialogView) => void;
  refresh: () => void;
  onReset: (message?: string) => void;
}
