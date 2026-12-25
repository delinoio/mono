// SPDX-License-Identifier: Apache-2.0
import { useQueries } from "@tanstack/react-query";
import { type CommandFailure, ErrorCode, failureOf } from "../ipc.ts";
import { serviceKey } from "../queries.ts";
import type { Connection } from "../types.ts";
import { serviceScreens } from "./screens.ts";
import type { Summary } from "./summary.ts";

export interface ConnectionSummary {
  connection: Connection;
  summary: Summary | undefined;
  failure: CommandFailure | null;
  loading: boolean;
}

/** Reads all connections at the same time. A failed one does not block others. */
export function useSummaries(connections: Connection[]): ConnectionSummary[] {
  const results = useQueries({
    queries: connections.map((connection) => {
      const read = serviceScreens[connection.serviceId]?.summary;
      return {
        queryKey: [...serviceKey(connection.id), "summary"],
        queryFn: () => read?.(connection) ?? null,
        enabled: read !== undefined && connection.credentialState === "stored",
      };
    }),
  });
  return connections.map((connection, index) => {
    const result = results[index];
    return {
      connection,
      summary: result?.data ?? undefined,
      failure:
        connection.credentialState === "missing"
          ? { code: ErrorCode.CredentialMissing }
          : result?.error
            ? failureOf(result.error)
            : (result?.data?.failure ?? null),
      loading: result?.isLoading ?? false,
    };
  });
}
