// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  AuditEventSchema,
  AuditService,
  type ListAuditEventsResponse,
} from "@delino/sandrun-protos/v1/audit_pb";

export const AUDIT_DELEGATED_FIXTURE = "sandrun-e2e-audit-delegated";
/** Logto client ID of the service that acts for the user in this fixture. */
export const AUDIT_SERVICE_CLIENT_ID = "sandcrew-service-client-0193b";

/**
 * Wraps a mock transport so the newest event without an API key becomes a
 * delegated call that the service `AUDIT_SERVICE_CLIENT_ID` made for the user.
 * The other seeded events stay as they are: one with an API key and direct
 * ones. The shared seed stays unchanged.
 */
export function delegatedAuditTransport(base: Transport): Transport {
  return {
    ...base,
    async unary(method, signal, timeoutMs, header, input, contextValues) {
      const response = await base.unary(
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      );
      if (method.name === AuditService.method.listAuditEvents.name) {
        const { events } = response.message as ListAuditEventsResponse;
        const direct = events.findIndex((event) => event.actorApiKeyId === "");
        if (direct !== -1) {
          events[direct] = create(AuditEventSchema, {
            ...events[direct],
            actorClientId: AUDIT_SERVICE_CLIENT_ID,
          });
        }
      }
      return response;
    },
  };
}
