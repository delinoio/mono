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

const EVENT_ID = "019b0000-0000-7000-8000-0000000000cc";
const TARGET_EN = `Dev session ${MOCK_IDS.queuedDev}`;
const TARGET_KO = `개발 세션 ${MOCK_IDS.queuedDev}`;
const COPY_FAILED_EN = `Copy failed for ${TARGET_EN}. Select the text and copy it.`;
const COPY_FAILED_KO = `복사하지 못했습니다: ${TARGET_KO}. 텍스트를 선택해 복사하세요.`;
const COPIED_EN = `Copied ${TARGET_EN}`;
const COPIED_KO = `복사됨: ${TARGET_KO}`;
const COPY_BUTTON_EN = `Copy ${TARGET_EN}`;
const COPY_BUTTON_KO = `${TARGET_KO} 복사`;

let success: MockInstance;
let error: MockInstance;

/** A transport whose Audit page returns one dev session event. */
function singleAuditEventTransport(): Transport {
  const base = createMockTransport();
  const event = create(AuditEventSchema, {
    auditEventId: EVENT_ID,
    organizationId: MOCK_IDS.acme,
    action: AuditAction.DEV_SESSION_CREATED,
    actorUserId: MOCK_USER,
    targetKind: AuditTargetKind.DEV_SESSION,
    targetId: MOCK_IDS.queuedDev,
    subjectUserId: MOCK_USER,
    createTime: timestampFromMs(Date.UTC(2027, 0, 1, 21, 0, 0)),
  });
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
        message.events = [event];
        message.nextPageToken = "";
      }
      return response;
    },
  };
}

async function renderAudit() {
  const initial = await loadInitialLanguage(["en-US"]);
  renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, {
    transport: singleAuditEventTransport(),
    i18n: { initial, onState: () => {} },
  });
  return screen.findByRole("button", { name: COPY_BUTTON_EN });
}

async function selectKoreanLanguage() {
  await act(async () => {
    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
  });
  await act(async () => {
    fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
  });
  await screen.findByRole("combobox", { name: "언어" });
}

async function switchToKorean() {
  await selectKoreanLanguage();
  return screen.findByRole("button", { name: COPY_BUTTON_KO });
}

async function leaveAudit() {
  await act(async () => {
    fireEvent.click(screen.getByRole("link", { name: "Overview" }));
  });
  await waitFor(() =>
    expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}`),
  );
  expect(screen.queryByRole("button", { name: COPY_BUTTON_EN })).toBeNull();
}

async function startCopy(button: HTMLElement) {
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

describe("Audit target ID copy feedback language", () => {
  test("shows the failure notice in Korean after switching while a copy is pending", async () => {
    let reject: ((reason: Error) => void) | undefined;
    const writeText = rs
      .spyOn(window.navigator.clipboard, "writeText")
      .mockImplementationOnce(
        // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        () =>
          new Promise<void>((_resolve, fail) => {
            reject = fail;
          }),
      )
      .mockRejectedValueOnce(
        new DOMException("Clipboard write denied", "NotAllowedError"),
      );
    const englishButton = await renderAudit();
    await startCopy(englishButton);
    expect(writeText).toHaveBeenCalledTimes(1);

    const koreanButton = await switchToKorean();
    expect(screen.queryByText(COPY_FAILED_KO)).toBeNull();

    await act(async () => {
      reject!(new DOMException("Clipboard write denied", "NotAllowedError"));
    });
    await waitFor(() => expect(error).toHaveBeenCalledTimes(1));
    expect(error).toHaveBeenLastCalledWith(COPY_FAILED_KO);
    expect(error).not.toHaveBeenCalledWith(COPY_FAILED_EN);

    await startCopy(koreanButton);
    await waitFor(() => expect(error).toHaveBeenCalledTimes(2));
    expect(error.mock.calls).toEqual([[COPY_FAILED_KO], [COPY_FAILED_KO]]);
    expect(success).not.toHaveBeenCalled();
  });

  test("shows the confirmation notice in Korean after switching while a copy is pending", async () => {
    let resolve: (() => void) | undefined;
    const writeText = rs
      .spyOn(window.navigator.clipboard, "writeText")
      .mockImplementationOnce(
        // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        () =>
          new Promise<void>((done) => {
            resolve = done;
          }),
      )
      .mockResolvedValueOnce(undefined);
    const englishButton = await renderAudit();
    await startCopy(englishButton);
    expect(writeText).toHaveBeenCalledTimes(1);

    const koreanButton = await switchToKorean();
    expect(screen.queryByText(COPIED_KO)).toBeNull();

    await act(async () => {
      resolve!();
    });
    await waitFor(() => expect(success).toHaveBeenCalledTimes(1));
    expect(success).toHaveBeenLastCalledWith(COPIED_KO);
    expect(success).not.toHaveBeenCalledWith(COPIED_EN);

    await startCopy(koreanButton);
    await waitFor(() => expect(success).toHaveBeenCalledTimes(2));
    expect(success.mock.calls).toEqual([[COPIED_KO], [COPIED_KO]]);
    expect(error).not.toHaveBeenCalled();
  });

  test("shows the confirmation notice in Korean with the target after leaving Audit while a copy is pending", async () => {
    let resolve: (() => void) | undefined;
    rs.spyOn(window.navigator.clipboard, "writeText").mockImplementationOnce(
      // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
      // Remove this wrapper when the lib target includes ES2024.
      () =>
        new Promise<void>((done) => {
          resolve = done;
        }),
    );
    await startCopy(await renderAudit());
    await leaveAudit();

    await selectKoreanLanguage();
    expect(screen.queryByText(COPIED_KO)).toBeNull();

    await act(async () => {
      resolve!();
    });
    await waitFor(() => expect(success).toHaveBeenCalledTimes(1));
    expect(success).toHaveBeenLastCalledWith(COPIED_KO);
    expect(success).not.toHaveBeenCalledWith(COPIED_EN);
    expect(error).not.toHaveBeenCalled();
  });

  test("shows the failure notice in Korean with the target after leaving Audit while a copy is pending", async () => {
    let reject: ((reason: Error) => void) | undefined;
    rs.spyOn(window.navigator.clipboard, "writeText").mockImplementationOnce(
      // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
      // Remove this wrapper when the lib target includes ES2024.
      () =>
        new Promise<void>((_resolve, fail) => {
          reject = fail;
        }),
    );
    await startCopy(await renderAudit());
    await leaveAudit();

    await selectKoreanLanguage();
    expect(screen.queryByText(COPY_FAILED_KO)).toBeNull();

    await act(async () => {
      reject!(new DOMException("Clipboard write denied", "NotAllowedError"));
    });
    await waitFor(() => expect(error).toHaveBeenCalledTimes(1));
    expect(error).toHaveBeenLastCalledWith(COPY_FAILED_KO);
    expect(error).not.toHaveBeenCalledWith(COPY_FAILED_EN);
    expect(success).not.toHaveBeenCalled();
  });
});
