// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** 100 ASCII bytes, the longest valid display name. */
const ASCII_100 = "a".repeat(100);
/** 33 Korean syllables: 99 UTF-8 bytes but only 33 UTF-16 units. */
const KOREAN_33 = "가".repeat(33);
/** 34 Korean syllables: 102 UTF-8 bytes, above the limit. */
const KOREAN_34 = "가".repeat(34);
const TOO_LONG = "Enter a name of at most 100 bytes.";

/** A mock transport that records the request message of each call. */
function recordingTransport() {
  const mock = createMockTransport();
  const requests: Record<string, unknown[]> = {};
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      (requests[method.name] ??= []).push(input);
      return mock.unary(method, signal, timeout, header, input, contextValues);
    },
  };
  return { transport, requests };
}

async function type(dialog: HTMLElement, label: string, value: string) {
  await act(async () => {
    fireEvent.input(within(dialog).getByRole("textbox", { name: label }), {
      target: { value },
    });
  });
}

async function click(dialog: HTMLElement, name: string) {
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name }));
  });
  await settle(60);
}

describe("API key name byte limit", () => {
  async function openDialog(transport: Transport) {
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/ci-runner/);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
    });
    await settle(60);
    return screen.findByRole("dialog", { name: "Create an API key" });
  }

  test("does not truncate a padded 100-byte name and sends it trimmed", async () => {
    const { transport, requests } = recordingTransport();
    const dialog = await openDialog(transport);
    await type(dialog, "Name", `  ${ASCII_100}  `);
    expect(
      (
        within(dialog).getByRole("textbox", {
          name: "Name",
        }) as HTMLInputElement
      ).value,
    ).toBe(`  ${ASCII_100}  `);
    await click(dialog, "Create key");
    expect(requests.CreateApiKey).toHaveLength(1);
    expect(requests.CreateApiKey![0]).toMatchObject({ name: ASCII_100 });
  });

  test("accepts a multibyte name within the byte limit", async () => {
    const { transport, requests } = recordingTransport();
    const dialog = await openDialog(transport);
    await type(dialog, "Name", KOREAN_33);
    await click(dialog, "Create key");
    expect(requests.CreateApiKey).toHaveLength(1);
    expect(requests.CreateApiKey![0]).toMatchObject({ name: KOREAN_33 });
  });

  test("rejects a name above 100 UTF-8 bytes with a field error and no request", async () => {
    const { transport, requests } = recordingTransport();
    const dialog = await openDialog(transport);
    await type(dialog, "Name", KOREAN_34);
    await click(dialog, "Create key");
    expect(within(dialog).getByText(TOO_LONG)).toBeTruthy();
    expect(requests.CreateApiKey).toBeUndefined();
    // Editing the name clears the error.
    await type(dialog, "Name", KOREAN_33);
    expect(within(dialog).queryByText(TOO_LONG)).toBeNull();
  });

  test("still requires a name", async () => {
    const { transport, requests } = recordingTransport();
    const dialog = await openDialog(transport);
    await type(dialog, "Name", "   ");
    await click(dialog, "Create key");
    expect(
      within(dialog).getByText(/Enter a name, for example the program/),
    ).toBeTruthy();
    expect(requests.CreateApiKey).toBeUndefined();
  });
});

describe("template name byte limit", () => {
  async function openDialog(transport: Transport) {
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: /^Make template/ }),
      );
    });
    await settle(60);
    return screen.findByRole("dialog", { name: "Make a template" });
  }

  test("does not truncate a padded 100-byte name and sends it trimmed", async () => {
    const { transport, requests } = recordingTransport();
    const dialog = await openDialog(transport);
    await type(dialog, "Template name", `  ${ASCII_100}  `);
    await click(dialog, "Create template");
    expect(requests.CreateTemplate).toHaveLength(1);
    expect(requests.CreateTemplate![0]).toMatchObject({ name: ASCII_100 });
  });

  test("accepts a multibyte name within the byte limit", async () => {
    const { transport, requests } = recordingTransport();
    const dialog = await openDialog(transport);
    await type(dialog, "Template name", KOREAN_33);
    await click(dialog, "Create template");
    expect(requests.CreateTemplate).toHaveLength(1);
    expect(requests.CreateTemplate![0]).toMatchObject({ name: KOREAN_33 });
  });

  test("rejects a name above 100 UTF-8 bytes with a field error and no request", async () => {
    const { transport, requests } = recordingTransport();
    const dialog = await openDialog(transport);
    await type(dialog, "Template name", KOREAN_34);
    await click(dialog, "Create template");
    expect(within(dialog).getByText(TOO_LONG)).toBeTruthy();
    expect(requests.CreateTemplate).toBeUndefined();
    await type(dialog, "Template name", KOREAN_33);
    expect(within(dialog).queryByText(TOO_LONG)).toBeNull();
  });
});
