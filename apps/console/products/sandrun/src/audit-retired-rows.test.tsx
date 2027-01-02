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
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { PAGE_SIZE } from "./api.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

function auditEvent(auditEventId: string, targetId: string) {
  return create(AuditEventSchema, {
    auditEventId,
    organizationId: MOCK_IDS.acme,
    action: AuditAction.DEV_SESSION_CREATED,
    actorUserId: MOCK_USER,
    targetKind: AuditTargetKind.DEV_SESSION,
    targetId,
    subjectUserId: MOCK_USER,
    createTime: timestampFromMs(Date.UTC(2027, 0, 1, 12, 0)),
  });
}

function auditPage(prefix: string) {
  return Array.from({ length: PAGE_SIZE }, (_, index) =>
    auditEvent(
      `${prefix}-event-${String(index).padStart(2, "0")}`,
      `${prefix}-target-${String(index).padStart(2, "0")}`,
    ),
  );
}

/**
 * An Audit list whose continuation returns not_found, whose first retry fails
 * with an internal error, and whose next retry returns a changed first page.
 */
function retiredAuditFixture() {
  const mock = createMockTransport({
    fillAcmeRoster: false,
    failFirstAcmeMemberContinuation: false,
  });
  const initial = auditPage("initial");
  const recovered = auditPage("recovered");
  let firstPageReads = 0;
  const pageTokens: string[] = [];
  const audit = createRouterTransport((router) => {
    router.service(AuditService, {
      listAuditEvents(req) {
        pageTokens.push(req.pageToken);
        if (req.pageToken === "") {
          firstPageReads += 1;
          if (firstPageReads === 1) {
            return { events: initial, nextPageToken: "cursor-1" };
          }
          if (firstPageReads === 2) {
            throw new ConnectError("audit retry failed", Code.Internal);
          }
          return { events: recovered, nextPageToken: "" };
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
  return { transport, pageTokens };
}

test("keeps retired Audit rows hidden when the first retry also fails", async () => {
  const fixture = retiredAuditFixture();
  renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, {
    transport: fixture.transport,
  });

  const initial = await screen.findByRole("table", { name: "Audit events" });
  expect(within(initial).getAllByRole("row")).toHaveLength(PAGE_SIZE + 1);
  expect(
    within(initial).getByRole("button", {
      name: "Copy Dev session initial-target-00",
    }),
  ).toBeTruthy();
  expect(fixture.pageTokens).toEqual([""]);

  await click(screen.getByRole("button", { name: "Show more" }));
  await screen.findByText(
    "This item was not found, or you no longer have access to it.",
  );
  expect(screen.queryByRole("table", { name: "Audit events" })).toBeNull();
  expect(
    screen.queryByRole("button", { name: /^Copy Dev session / }),
  ).toBeNull();
  expect(fixture.pageTokens).toEqual(["", "cursor-1"]);

  await click(screen.getByRole("button", { name: "Try again" }));
  await screen.findByText("Something went wrong. Try again.");
  expect(screen.queryByRole("table", { name: "Audit events" })).toBeNull();
  expect(
    screen.queryByRole("button", { name: /^Copy Dev session / }),
  ).toBeNull();
  expect(screen.queryByText(/The last refresh failed/)).toBeNull();
  expect(fixture.pageTokens).toEqual(["", "cursor-1", ""]);

  await click(screen.getByRole("button", { name: "Try again" }));
  const recovered = await screen.findByRole("table", { name: "Audit events" });
  expect(within(recovered).getAllByRole("row")).toHaveLength(PAGE_SIZE + 1);
  expect(
    within(recovered).getByRole("button", {
      name: "Copy Dev session recovered-target-00",
    }),
  ).toBeTruthy();
  expect(
    screen.queryByRole("button", {
      name: "Copy Dev session initial-target-00",
    }),
  ).toBeNull();
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  expect(fixture.pageTokens).toEqual(["", "cursor-1", "", ""]);
});
