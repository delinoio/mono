// SPDX-License-Identifier: Apache-2.0
import type { MessageKey } from "../i18n.ts";
import type { CommandFailure } from "../ipc.ts";
import type { Connection, ServiceData } from "../types.ts";
import type { Tone } from "../ui/screen.tsx";

/** A short text about a connection, which the screen translates. */
export type StatusText =
  | { kind: "count"; text: CountKey; count: number; more: boolean }
  | { kind: "ago"; text: MessageKey; atMs: number }
  | { kind: "text"; text: MessageKey };

/** Plural groups of the status texts. */
export type CountKey =
  | "issues.events"
  | "status.unresolved"
  | "status.firing"
  | "status.problems"
  | "status.projects"
  | "status.sites";

export interface AttentionItem {
  id: string;
  title: string;
  /** The state or the number of events. */
  status: StatusText;
  atMs: number | null;
  /** Route segments after the ID of the connection. */
  route: string[];
}

export interface Summary {
  status: StatusText | null;
  tone: Tone;
  /** Problems, the newest one first. */
  attention: AttentionItem[];
  failure: CommandFailure | null;
  /** The time of the oldest data in the summary. */
  fetchedAtMs: number | null;
}

/** Reads what the home screen shows for a connection. */
export type SummaryReader = (connection: Connection) => Promise<Summary>;

/** The age and the first failure of the data that a summary combines. */
export function oldest(
  results: readonly ServiceData<unknown>[],
): Pick<Summary, "failure" | "fetchedAtMs"> {
  const times = results.flatMap(({ fetchedAtMs }) => fetchedAtMs ?? []);
  return {
    failure: results.find(({ failure }) => failure !== null)?.failure ?? null,
    fetchedAtMs: times.length > 0 ? Math.min(...times) : null,
  };
}
