// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  AuditAction,
  AuditEventSchema,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { PAGE_SIZE } from "./api.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  settle,
} from "./test-support.tsx";

let releaseHeldReads: (() => void)[] = [];

beforeEach(() => {
  beforeEachConsoleTest();
  rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
  rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  for (const release of releaseHeldReads) release();
  releaseHeldReads = [];
  await afterEachConsoleTest();
  rs.restoreAllMocks();
});

function auditEvent(auditEventId: string) {
  return create(AuditEventSchema, {
    auditEventId,
    organizationId: MOCK_IDS.acme,
    action: AuditAction.DEV_SESSION_CREATED,
    actorUserId: MOCK_USER,
    targetKind: AuditTargetKind.DEV_SESSION,
    targetId: auditEventId,
    subjectUserId: MOCK_USER,
    createTime: timestampFromMs(Date.UTC(2027, 0, 1, 12, 0)),
  });
}

/**
 * A first Audit page of 50 events whose continuation fails with not_found,
 * followed by held first-page recovery reads.
 */
function recoveryAuditFixture() {
  const mock = createMockTransport({
    fillAcmeRoster: false,
    failFirstAcmeMemberContinuation: false,
  });
  const initial = Array.from({ length: PAGE_SIZE }, (_, index) =>
    auditEvent(`audit-${String(index + 1).padStart(2, "0")}`),
  );
  const recovered = auditEvent("audit-recovered");
  let firstPage = initial;
  let holdRecovery = false;
  const pageTokens: string[] = [];
  const heldReads: (() => void)[] = [];
  const audit = createRouterTransport((router) => {
    router.service(AuditService, {
      async listAuditEvents(req) {
        pageTokens.push(req.pageToken);
        if (req.pageToken === "") {
          const response = { events: firstPage, nextPageToken: "cursor-1" };
          if (!holdRecovery) return response;
          let release = () => {};
          const held = new Promise<void>((resolve) => {
            release = resolve;
          });
          heldReads.push(release);
          releaseHeldReads.push(release);
          await held;
          return response;
        }
        if (req.pageToken === "cursor-1") {
          throw new ConnectError("audit page not found", Code.NotFound);
        }
        throw new ConnectError("unexpected page token", Code.InvalidArgument);
      },
    });
  });
  const transport: Transport = {
    ...mock,
    unary(method, ...args) {
      return (
        method.name === AuditService.method.listAuditEvents.name ? audit : mock
      ).unary(method, ...args);
    },
  };
  return {
    transport,
    pageTokens,
    heldReads,
    holdRecovery() {
      holdRecovery = true;
    },
    addRecoveredEvent() {
      firstPage = [recovered, ...initial];
    },
  };
}

test("keeps one pending Audit recovery read when Try again is pressed twice", async () => {
  const fixture = recoveryAuditFixture();
  renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, {
    transport: fixture.transport,
  });

  const table = await screen.findByRole("table", { name: "Audit events" });
  expect(within(table).getAllByRole("row")).toHaveLength(PAGE_SIZE + 1);
  expect(fixture.pageTokens).toEqual([""]);

  await click(screen.getByRole("button", { name: "Show more" }));
  const retry = await screen.findByRole("button", { name: "Try again" });
  expect(screen.queryByRole("table", { name: "Audit events" })).toBeNull();
  expect(fixture.pageTokens).toEqual(["", "cursor-1"]);

  fixture.holdRecovery();
  fixture.addRecoveredEvent();
  await click(retry);
  expect(fixture.pageTokens).toEqual(["", "cursor-1", ""]);
  expect(fixture.heldReads).toHaveLength(1);
  expect(retry.getAttribute("aria-busy")).toBe("true");
  expect(retry.getAttribute("aria-disabled")).toBe("true");
  expect(retry.hasAttribute("data-pending")).toBe(true);

  await act(async () => {
    fireEvent.click(retry);
  });
  await settle();
  expect(fixture.pageTokens).toEqual(["", "cursor-1", ""]);
  expect(fixture.heldReads).toHaveLength(1);

  await act(async () => {
    for (const release of fixture.heldReads) release();
  });
  await settle();
  const restored = await screen.findByRole("table", { name: "Audit events" });
  expect(within(restored).getAllByRole("row")).toHaveLength(PAGE_SIZE + 2);
  expect(restored.textContent).toContain("audit-recovered");
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  expect(fixture.pageTokens).toEqual(["", "cursor-1", ""]);
});
