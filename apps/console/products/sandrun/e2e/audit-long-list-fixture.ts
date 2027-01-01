// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  AuditAction,
  AuditEventSchema,
  AuditService,
  AuditTargetKind,
  type ListAuditEventsResponse,
} from "@delino/sandrun-protos/v1/audit_pb";
import { MOCK_IDS, MOCK_USER } from "../src/mock/mock-api.ts";

export const AUDIT_LONG_LIST_FIXTURE = "sandrun-e2e-audit-long-list";

declare global {
  interface Window {
    auditCopied?: string[];
  }
}

const AUDIT_LONG_LIST_SIZE = 50;
const AUDIT_LONG_LIST_BASE_MS = Date.UTC(2027, 0, 2);

/** The target ID of the audit event at the zero-based `index`. */
export function auditLongListTargetId(index: number): string {
  return `0193b000-0000-7000-8000-${String(index + 1).padStart(12, "0")}`;
}

/**
 * Serves 50 distinct audit events for Acme, newest first, so keyboard focus
 * and scrolling can cross the card breakpoint deep in the list.
 */
export function auditLongListTransport(base: Transport): Transport {
  const events = Array.from({ length: AUDIT_LONG_LIST_SIZE }, (_, index) =>
    create(AuditEventSchema, {
      auditEventId: `0193b100-0000-7000-8000-${String(index + 1).padStart(12, "0")}`,
      organizationId: MOCK_IDS.acme,
      action: AuditAction.DEV_SESSION_CREATED,
      actorUserId: MOCK_USER,
      targetKind: AuditTargetKind.DEV_SESSION,
      targetId: auditLongListTargetId(index),
      subjectUserId: MOCK_USER,
      createTime: timestampFromMs(AUDIT_LONG_LIST_BASE_MS - index * 1000),
    }),
  );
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
        const message = response.message as ListAuditEventsResponse;
        message.events = events;
        message.nextPageToken = "";
      }
      return response;
    },
  };
}
