// SPDX-License-Identifier: Apache-2.0
import type { ComponentType } from "react";
import type { Connection, ServiceId } from "../types.ts";
import type { SummaryReader } from "./summary.ts";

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

export const serviceScreens: Partial<Record<ServiceId, ServiceScreen>> = {};
