// SPDX-License-Identifier: Apache-2.0
import type { ComponentType } from "react";
import { type Connection, ServiceId } from "../types.ts";
import {
  cloudflareList,
  CloudflareScreen,
  readCloudflareSummary,
} from "./cloudflare.tsx";
import { FirebaseScreen, readFirebaseSummary } from "./firebase.tsx";
import { GrafanaScreen, readGrafanaSummary } from "./grafana.tsx";
import { IssuesScreen, readIssueSummary } from "./issues.tsx";
import { PosthogScreen, readPosthogSummary } from "./posthog.tsx";
import {
  readSearchConsoleSummary,
  SearchConsoleScreen,
} from "./search-console.tsx";
import type { SummaryReader } from "./summary.ts";
import { readSupabaseSummary, SupabaseScreen } from "./supabase.tsx";

export interface ServiceScreenProps {
  connection: Connection;
  /** The route segments after the ID of the connection. */
  route: string[];
}

interface ServiceScreen {
  /** The content of the connection screen. */
  content: ComponentType<ServiceScreenProps>;
  /** What the home screen shows for a connection. */
  summary: SummaryReader;
  /**
   * The route of the list that contains the open item, or `null` when no item
   * is open. It keeps the organization or zone of the item.
   */
  listOf: (route: string[]) => string[] | null;
}

/** For a service whose item is always at the same place of the route. */
const itemAt = (index: number) => (route: string[]) =>
  route.length > index ? route.slice(0, index) : null;

const issues: ServiceScreen = {
  content: IssuesScreen,
  summary: readIssueSummary,
  listOf: itemAt(2),
};

export const serviceScreens: Partial<Record<ServiceId, ServiceScreen>> = {
  [ServiceId.Sentry]: issues,
  [ServiceId.Glitchtip]: issues,
  [ServiceId.Grafana]: {
    content: GrafanaScreen,
    summary: readGrafanaSummary,
    listOf: itemAt(1),
  },
  [ServiceId.Cloudflare]: {
    content: CloudflareScreen,
    summary: readCloudflareSummary,
    listOf: cloudflareList,
  },
  [ServiceId.Posthog]: {
    content: PosthogScreen,
    summary: readPosthogSummary,
    listOf: itemAt(2),
  },
  [ServiceId.Supabase]: {
    content: SupabaseScreen,
    summary: readSupabaseSummary,
    listOf: itemAt(1),
  },
  [ServiceId.SearchConsole]: {
    content: SearchConsoleScreen,
    summary: readSearchConsoleSummary,
    listOf: itemAt(1),
  },
  [ServiceId.Firebase]: {
    content: FirebaseScreen,
    summary: readFirebaseSummary,
    listOf: itemAt(1),
  },
};
