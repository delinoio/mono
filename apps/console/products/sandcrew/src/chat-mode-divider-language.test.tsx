// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { PermissionMode } from "@delino/sandcrew-protos/v1/common_pb";
import {
  ListSessionEventsResponseSchema,
  TranscriptEventSchema,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import source from "../i18n/messages/en.json";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const ACME = MOCK_IDS.acme;
const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOutFailed: false,
  signOut: async () => {},
  getAccessToken: async () => "token",
};

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

async function settle(ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

/** Selects Korean in the language menu. */
async function switchToKorean() {
  await click(screen.getByRole("combobox", { name: "Language" }));
  await click(await screen.findByRole("option", { name: "한국어" }));
  // The Korean catalog is a separate chunk that loads on selection.
  await screen.findByRole("combobox", { name: "언어" });
}

/** A mode snapshot event with an unchanged permission policy. */
function modeSnapshot(sequence: bigint, currentModeId: string, name: string) {
  return create(TranscriptEventSchema, {
    sequence,
    event: {
      case: "modeChanged",
      value: {
        currentModeId,
        availableModes:
          currentModeId === "" ? [] : [{ modeId: currentModeId, name }],
        permissionMode: PermissionMode.ASK,
      },
    },
  });
}

/** Keeps WatchSession open without emitting events. */
function silentWatchSession(base: Transport): Transport {
  return {
    ...base,
    async stream(method, signal, ...rest) {
      const response = await base.stream(method, signal, ...rest);
      if (method.name !== "WatchSession") return response;
      return {
        ...response,
        message: (async function* () {
          await new Promise<void>((resolve) => {
            if (signal?.aborted) resolve();
            else
              signal?.addEventListener("abort", () => resolve(), {
                once: true,
              });
          });
        })(),
      } as never;
    },
  };
}

/** Mock GetSession and ListSessionEvents for the owner chat. */
function ownerChatTransport(snapshots: readonly TranscriptEvent[]) {
  const base = createMockTransport({ agentStepMs: 5 });
  return {
    ...silentWatchSession(base),
    async unary(method, ...rest) {
      const response = await base.unary(method, ...rest);
      if (method.name !== "ListSessionEvents") return response;
      return {
        ...response,
        message: create(ListSessionEventsResponseSchema, {
          events: [...snapshots],
          nextSequence: 0n,
        }),
      } as never;
    },
  } satisfies Transport;
}

function renderOwnerChat(transport: Transport) {
  window.history.replaceState(
    null,
    "",
    `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`,
  );
  render(
    <AuthContextProvider value={auth}>
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <Console
          config={{
            apiOrigin: "https://api.test",
            authMode: AuthMode.Mock,
            logto: undefined,
          }}
          transport={transport}
          queryClient={
            new QueryClient({
              defaultOptions: { queries: { retry: false } },
            })
          }
        />
      </I18nProvider>
    </AuthContextProvider>,
  );
}

describe("chat mode divider language", () => {
  test("identifies an unnamed selected mode by its ID instead of the agent default", async () => {
    const customModeId = "custom-mode";
    const transport = ownerChatTransport([
      modeSnapshot(100n, "alpha", "Alpha"),
      modeSnapshot(101n, "", ""),
      modeSnapshot(102n, "steady", "Steady"),
      modeSnapshot(103n, customModeId, ""),
    ]);
    renderOwnerChat(transport);

    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    await waitFor(() =>
      expect(
        within(transcript).getByText(
          "Mode: custom-mode · Ask before tools run",
        ),
      ).toBeTruthy(),
    );
    expect(
      within(transcript).getByText(
        "Mode: Agent default · Ask before tools run",
      ),
    ).toBeTruthy();
    expect(
      within(transcript).getByText("Mode: Steady · Ask before tools run"),
    ).toBeTruthy();

    await click(await screen.findByRole("button", { name: "Mode and model" }));
    let dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    let mode = within(dialog).getByRole("combobox", { name: "Mode" });
    expect(mode.textContent).toContain(customModeId);
    expect(mode.textContent).not.toContain("Agent default");
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await switchToKorean();
    await waitFor(() =>
      expect(
        within(transcript).getByText("모드: custom-mode · 도구 실행 전 확인"),
      ).toBeTruthy(),
    );
    expect(
      within(transcript).getByText("모드: 에이전트 기본값 · 도구 실행 전 확인"),
    ).toBeTruthy();
    await click(await screen.findByRole("button", { name: "모드 및 모델" }));
    dialog = await screen.findByRole("dialog", { name: "모드 및 모델" });
    mode = within(dialog).getByRole("combobox", { name: "모드" });
    expect(mode.textContent).toContain(customModeId);
    expect(mode.textContent).not.toContain("에이전트 기본값");
  });
});
