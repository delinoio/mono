// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  PermissionOptionKind,
  PermissionOptionSchema,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import { TranscriptEventSchema } from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render, screen, within } from "@testing-library/react";
import { answerableOptions } from "./components/chat-items.tsx";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { TranscriptView } from "./pages/session-chat.tsx";
import { buildTranscript } from "./transcript.ts";

afterEach(cleanup);

function option(optionId: string) {
  return create(PermissionOptionSchema, {
    optionId,
    name: `Name ${optionId.slice(0, 12)}`,
    kind: PermissionOptionKind.ALLOW_ONCE,
  });
}

async function renderRequest(optionIds: string[]) {
  const transcript = buildTranscript([
    create(TranscriptEventSchema, {
      sequence: 1n,
      event: {
        case: "permissionRequest",
        value: {
          permissionRequestId: "perm",
          options: optionIds.map(option),
        },
      },
    }),
  ]);
  const answers: string[] = [];
  const initial = await loadInitialLanguage(["en"]);
  render(
    <I18nProvider initial={initial}>
      <TranscriptView
        transcript={transcript}
        loaded
        loadError={undefined}
        onRetry={() => {}}
        answer={async (_request, optionId) => {
          answers.push(optionId);
        }}
      />
    </I18nProvider>,
  );
  return { request: screen.getByRole("article"), answers };
}

describe("answerableOptions", () => {
  test("keeps the first 100 options with a 1 to 500 byte ID", () => {
    const many = Array.from({ length: 101 }, (_, i) => option(`o${i}`));
    expect(answerableOptions(many)).toHaveLength(100);
    expect(answerableOptions(many).at(-1)?.optionId).toBe("o99");
    expect(
      answerableOptions([option(""), option("ok"), option("x".repeat(501))]),
    ).toEqual([expect.objectContaining({ optionId: "ok" })]);
  });

  test("measures the ID in UTF-8 bytes, not characters", () => {
    // 250 two-byte characters are 500 bytes; 251 are 502 bytes.
    expect(answerableOptions([option("é".repeat(250))])).toHaveLength(1);
    expect(answerableOptions([option("é".repeat(251))])).toHaveLength(0);
    expect(answerableOptions([option("あ".repeat(167))])).toHaveLength(0);
  });

  test("skips an unanswerable option without ending the list", () => {
    const options = [
      option("x".repeat(720)),
      option("a"),
      option(""),
      option("b"),
    ];
    expect(answerableOptions(options).map((o) => o.optionId)).toEqual([
      "a",
      "b",
    ]);
  });
});

describe("permission choices in the transcript", () => {
  test("renders only options that the control plane stores", async () => {
    const ids = [
      "first",
      "",
      "y".repeat(720),
      ...Array.from({ length: 120 }, (_, i) => `id-${i}`),
    ];
    const { request } = await renderRequest(ids);
    const buttons = within(request).getAllByRole("button");
    expect(buttons).toHaveLength(100);
    expect(buttons[0].textContent).toBe("Name first");
    expect(buttons.at(-1)?.textContent).toBe("Name id-98");
  });

  test("shows the waiting text when no option is answerable", async () => {
    const { request } = await renderRequest(["", "z".repeat(501)]);
    expect(within(request).queryAllByRole("button")).toEqual([]);
    expect(within(request).getByText("Waiting for an answer.")).toBeTruthy();
  });
});
