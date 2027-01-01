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
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  type MockInstance,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./test-support.tsx";

const FIRST_TARGET = MOCK_IDS.queuedDev;
const SECOND_TARGET = MOCK_IDS.devSessionOther;

let success: MockInstance;
let error: MockInstance;

/** A transport whose Audit page returns two dev session events. */
function twoAuditEventsTransport(): Transport {
  const base = createMockTransport();
  const events = [FIRST_TARGET, SECOND_TARGET].map((targetId, index) =>
    create(AuditEventSchema, {
      auditEventId: `019b0000-0000-7000-8000-0000000000c${index + 1}`,
      organizationId: MOCK_IDS.acme,
      action: AuditAction.DEV_SESSION_CREATED,
      actorUserId: MOCK_USER,
      targetKind: AuditTargetKind.DEV_SESSION,
      targetId,
      subjectUserId: MOCK_USER,
      createTime: timestampFromMs(Date.UTC(2027, 0, 1, 21 - index)),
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

async function renderAudit() {
  const initial = await loadInitialLanguage(["en-US"]);
  renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, {
    transport: twoAuditEventsTransport(),
    i18n: { initial, onState: () => {} },
  });
  return {
    first: await screen.findByRole("button", {
      name: `Copy Dev session ${FIRST_TARGET}`,
    }),
    second: await screen.findByRole("button", {
      name: `Copy Dev session ${SECOND_TARGET}`,
    }),
  };
}

async function click(button: HTMLElement) {
  await act(async () => {
    fireEvent.click(button);
  });
}

beforeEach(() => {
  beforeEachConsoleTest();
  document.documentElement.lang = "en";
  toast.dismiss();
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
  error = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  cleanup();
  rs.restoreAllMocks();
  toast.dismiss();
  document.documentElement.lang = "en";
  await afterEachConsoleTest();
});

describe("Audit target ID copy results", () => {
  test("names the first target when its delayed failure follows the second target's copy", async () => {
    let rejectFirst: ((reason: Error) => void) | undefined;
    let resolveSecond: (() => void) | undefined;
    const writeText = rs
      .spyOn(window.navigator.clipboard, "writeText")
      .mockImplementationOnce(
        // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        () =>
          new Promise<void>((_resolve, reject) => {
            rejectFirst = reject;
          }),
      )
      .mockImplementationOnce(
        // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        () =>
          new Promise<void>((resolve) => {
            resolveSecond = resolve;
          }),
      );
    const { first, second } = await renderAudit();

    await click(first);
    await click(second);
    expect(writeText).toHaveBeenNthCalledWith(1, FIRST_TARGET);
    expect(writeText).toHaveBeenNthCalledWith(2, SECOND_TARGET);

    await act(async () => {
      resolveSecond!();
    });
    await waitFor(() => expect(success).toHaveBeenCalledTimes(1));
    expect(success).toHaveBeenCalledWith(`Copied Dev session ${SECOND_TARGET}`);
    expect(error).not.toHaveBeenCalled();

    await act(async () => {
      rejectFirst!(
        new DOMException("Clipboard write denied", "NotAllowedError"),
      );
    });
    await waitFor(() => expect(error).toHaveBeenCalledTimes(1));
    expect(error).toHaveBeenCalledWith(
      `Copy failed for Dev session ${FIRST_TARGET}. Select the text and copy it.`,
    );
    expect(success).toHaveBeenCalledTimes(1);
  });
});
